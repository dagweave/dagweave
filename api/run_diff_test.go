package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// nodesJSON builds the stored nodes blob for a run, one entry per step, with
// resource requests only where the connector reported them.
func nodesJSON(steps map[string]string) json.RawMessage {
	nodes := []runNode{}
	for name, cpu := range steps {
		n := runNode{ID: name, Name: name, Phase: "SUCCEEDED"}
		if cpu != "" {
			n.Resources = &runNodeResources{Requests: &runResourceQty{CPU: cpu}}
		}
		nodes = append(nodes, n)
	}
	b, _ := json.Marshal(nodes)
	return b
}

func changeFor(d runDiff, kind, name string) (runDiffChange, bool) {
	for _, c := range d.Changes {
		if c.Kind == kind && c.Name == name {
			return c, true
		}
	}
	return runDiffChange{}, false
}

func TestDiffRunsParams(t *testing.T) {
	prev := store.Run{ID: "a", Params: json.RawMessage(`{"env":"staging","batch":"10"}`)}
	next := store.Run{ID: "b", Params: json.RawMessage(`{"env":"prod","region":"eu"}`)}

	d := diffRuns(prev, next)
	if c, ok := changeFor(d, "param", "env"); !ok || c.From != "staging" || c.To != "prod" {
		t.Fatalf("changed param = %+v (ok=%v)", c, ok)
	}
	if c, ok := changeFor(d, "param", "batch"); !ok || c.From != "10" || c.To != "" {
		t.Fatalf("removed param = %+v (ok=%v)", c, ok)
	}
	if c, ok := changeFor(d, "param", "region"); !ok || c.From != "" || c.To != "eu" {
		t.Fatalf("added param = %+v (ok=%v)", c, ok)
	}
}

// TestDiffRunsNothingChanged must be distinguishable from "we cannot tell":
// compared is populated, changes is empty.
func TestDiffRunsNothingChanged(t *testing.T) {
	nodes := nodesJSON(map[string]string{"extract": "500m"})
	prev := store.Run{ID: "a", ConnectorID: "c1", ArgoNamespace: "prod", Nodes: nodes}
	next := store.Run{ID: "b", ConnectorID: "c1", ArgoNamespace: "prod", Nodes: nodes}

	d := diffRuns(prev, next)
	if len(d.Changes) != 0 {
		t.Fatalf("want no changes, got %+v", d.Changes)
	}
	if len(d.Compared) != 3 {
		t.Fatalf("compared = %v, want parameters, target and resources", d.Compared)
	}
	if len(d.Unknown) != 2 || !containsReason(d.Unknown, "container images") || !containsReason(d.Unknown, "the workflow definition") {
		t.Fatalf("unknown = %v, want the manifest and definition caveats and nothing else", d.Unknown)
	}
}

func TestDiffRunsResourceRequests(t *testing.T) {
	prev := store.Run{ID: "a", Nodes: nodesJSON(map[string]string{"extract": "500m", "load": "1"})}
	next := store.Run{ID: "b", Nodes: nodesJSON(map[string]string{"extract": "2", "load": "1"})}

	d := diffRuns(prev, next)
	c, ok := changeFor(d, "requests", "extract cpu")
	if !ok || c.From != "500m" || c.To != "2" {
		t.Fatalf("cpu change = %+v (ok=%v)", c, ok)
	}
	if _, ok := changeFor(d, "requests", "load cpu"); ok {
		t.Fatalf("an unchanged step must not appear: %+v", d.Changes)
	}
}

// TestDiffRunsStepOnlyInOneRunIsNotAChange: a run that failed early is missing
// steps, and reporting those as removed would be wrong.
func TestDiffRunsStepOnlyInOneRunIsNotAChange(t *testing.T) {
	prev := store.Run{ID: "a", Nodes: nodesJSON(map[string]string{"extract": "500m", "load": "1"})}
	next := store.Run{ID: "b", Nodes: nodesJSON(map[string]string{"extract": "500m"})}

	d := diffRuns(prev, next)
	for _, c := range d.Changes {
		if strings.HasPrefix(c.Name, "load") {
			t.Fatalf("a step absent from one run reported as a change: %+v", c)
		}
	}
}

// TestDiffRunsUnknownWhenNoResourcesReported: with nothing to compare, the answer
// is "could not tell", not "nothing changed".
func TestDiffRunsUnknownWhenNoResourcesReported(t *testing.T) {
	prev := store.Run{ID: "a", Nodes: nodesJSON(map[string]string{"extract": ""})}
	next := store.Run{ID: "b", Nodes: nodesJSON(map[string]string{"extract": "500m"})}

	d := diffRuns(prev, next)
	for _, c := range d.Compared {
		if strings.Contains(c, "resource") {
			t.Fatalf("resources must not be listed as compared: %v", d.Compared)
		}
	}
	if !containsReason(d.Unknown, "resource requests") {
		t.Fatalf("unknown = %v, want a resource reason", d.Unknown)
	}
}

// TestDiffRunsWorkflowDefinition covers the three states of the stamped IR hash.
// Two runs of one definition say so, two of different definitions say the workflow
// was edited, and a run with no hash gets neither answer, since reading a missing
// hash as "same" would certify every older run as unedited.
func TestDiffRunsWorkflowDefinition(t *testing.T) {
	const before = "1f0c3a5e7b9d2c4a6e8f0b1d3f5a7c9e1b3d5f70123456789abcdef012345678"
	const after = "9e7c5a3f1d0b8e6c4a2f0d8b6e4c2a09876543210fedcba9876543210fedcba9"

	t.Run("same hash reads as unchanged", func(t *testing.T) {
		d := diffRuns(store.Run{ID: "a", IRHash: before}, store.Run{ID: "b", IRHash: before})
		if _, ok := changeFor(d, "definition", "workflow definition"); ok {
			t.Fatalf("an untouched workflow reported an edit: %+v", d.Changes)
		}
		if !containsReason(d.Compared, "the workflow definition") {
			t.Fatalf("compared = %v, want the definition named as looked at", d.Compared)
		}
		if containsReason(d.Unknown, "workflow definition") {
			t.Fatalf("unknown = %v, want nothing about the definition", d.Unknown)
		}
	})

	t.Run("different hash reads as changed", func(t *testing.T) {
		d := diffRuns(store.Run{ID: "a", IRHash: before}, store.Run{ID: "b", IRHash: after})
		c, ok := changeFor(d, "definition", "workflow definition")
		if !ok {
			t.Fatalf("an edited workflow reported no change: %+v", d.Changes)
		}
		if c.From != before[:12] || c.To != after[:12] {
			t.Fatalf("definition change = %+v, want the two short hashes", c)
		}
		if containsReason(d.Unknown, "workflow definition") {
			t.Fatalf("unknown = %v, want nothing about the definition", d.Unknown)
		}
	})

	t.Run("a run without a hash reads as not compared", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			prev, run store.Run
		}{
			{"earlier run", store.Run{ID: "a"}, store.Run{ID: "b", IRHash: after}},
			{"this run", store.Run{ID: "a", IRHash: before}, store.Run{ID: "b"}},
			{"neither run", store.Run{ID: "a"}, store.Run{ID: "b"}},
		} {
			d := diffRuns(tc.prev, tc.run)
			if _, ok := changeFor(d, "definition", "workflow definition"); ok {
				t.Fatalf("%s: invented a definition change out of a missing hash: %+v", tc.name, d.Changes)
			}
			if containsReason(d.Compared, "the workflow definition") {
				t.Fatalf("%s: compared = %v, must not claim the definition was compared", tc.name, d.Compared)
			}
			if !containsReason(d.Unknown, "the workflow definition") {
				t.Fatalf("%s: unknown = %v, want the definition named as uncomparable", tc.name, d.Unknown)
			}
		}
	})
}

func containsReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if strings.Contains(r, want) {
			return true
		}
	}
	return false
}

// TestDiffRunsIgnoresPerRunNamespaceSuffix: under per-run ephemeral namespaces the
// namespace carries the run id, which must not show up as a change.
func TestDiffRunsIgnoresPerRunNamespaceSuffix(t *testing.T) {
	prev := store.Run{ID: "AAAA", ArgoNamespace: "team-prod-aaaa"}
	next := store.Run{ID: "BBBB", ArgoNamespace: "team-prod-bbbb"}
	if len(diffRuns(prev, next).Changes) != 0 {
		t.Fatalf("per-run namespaces reported as a change: %+v", diffRuns(prev, next).Changes)
	}

	moved := store.Run{ID: "BBBB", ArgoNamespace: "team-staging-bbbb"}
	c, ok := changeFor(diffRuns(prev, moved), "target", "namespace")
	if !ok || c.From != "team-prod" || c.To != "team-staging" {
		t.Fatalf("a real namespace move = %+v (ok=%v)", c, ok)
	}
}

func TestDiffRunsTargetMoved(t *testing.T) {
	prev := store.Run{ID: "a", ConnectorID: "conn-eu", ArgoInstanceID: "inst-1"}
	next := store.Run{ID: "b", ConnectorID: "conn-us", ArgoInstanceID: "inst-1"}
	c, ok := changeFor(diffRuns(prev, next), "target", "connector")
	if !ok || c.From != "conn-eu" || c.To != "conn-us" {
		t.Fatalf("connector change = %+v (ok=%v)", c, ok)
	}
}

// TestRunDiffEndpointNoPreviousRun covers the oldest run, which has nothing behind
// it: a 200 with an empty previousRunId.
func TestRunDiffEndpointNoPreviousRun(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.CreateRun(store.Run{WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: time.Now()})
	srv := healthServer(t, st)

	var d runDiff
	getJSON(t, srv.URL+"/api/runs/"+id+"/diff", &d)
	if d.PreviousRunID != "" {
		t.Fatalf("previousRunId = %q, want empty", d.PreviousRunID)
	}
	if len(d.Compared) != 0 {
		t.Fatalf("compared = %v, want nothing compared", d.Compared)
	}
	if len(d.Unknown) != 0 {
		t.Fatalf("unknown = %v, want nothing: there is no earlier run to fail to compare against", d.Unknown)
	}
}

func TestRunDiffEndpointComparesAgainstThePreviousRun(t *testing.T) {
	st := store.NewMemory()
	now := time.Now()
	st.CreateRun(store.Run{
		WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now.Add(-2 * time.Hour),
		Params: json.RawMessage(`{"env":"staging"}`),
	})
	id, _ := st.CreateRun(store.Run{
		WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: now,
		Params: json.RawMessage(`{"env":"prod"}`),
	})
	srv := healthServer(t, st)

	var d runDiff
	getJSON(t, srv.URL+"/api/runs/"+id+"/diff", &d)
	if d.PreviousRunID == "" || d.PreviousAt == nil {
		t.Fatalf("diff did not find the earlier run: %+v", d)
	}
	if c, ok := changeFor(d, "param", "env"); !ok || c.From != "staging" || c.To != "prod" {
		t.Fatalf("param change = %+v (ok=%v)", c, ok)
	}
}

type previousRunDown struct{ *store.Memory }

func (previousRunDown) PreviousSuccess(string, string, time.Time) (store.Run, error) {
	return store.Run{}, driverOutage
}

func TestRunDiffEndpointTellsAnOutageFromNoPreviousRun(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.CreateRun(store.Run{WorkflowID: "wf", Phase: "SUCCEEDED", CreatedAt: time.Now()})
	srv := httptest.NewServer((&Server{Store: st, Runs: previousRunDown{st}, Dispatcher: NewDispatcher()}).Handler())
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + "/api/runs/" + id + "/diff")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("the previous-run read failing: %d %s, want 503, not an empty diff that reads as nothing changed", resp.StatusCode, body)
	}
	if strings.Contains(string(body), driverOutage.Error()) || !strings.Contains(string(body), errStoreUnavailable.Error()) {
		t.Errorf("the 503 said %s, want the store sentence and none of the driver's words", body)
	}
}
