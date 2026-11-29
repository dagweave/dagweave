package marketplace

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/compiler"
)

// argoFixtures is marketplace/argo-fixtures.json. Every Library entry is in Run or in
// External, never neither.
type argoFixtures struct {
	// Run entries are executed to Succeeded on the test cluster with these parameters.
	Run map[string]struct {
		Parameters map[string]string `json:"parameters"`
		// Standins are started before the entry runs; <name> in a value becomes the stand-in's IP.
		Standins []string `json:"standins"`
		// Env is set on every pod of the entry, for what the cluster would supply in a real run.
		Env map[string]string `json:"env"`
		// Approve resumes the entry's suspend gates, as a person pressing Resume would.
		Approve bool `json:"approve"`
		// Pods names pods the entry must have run to Succeeded, by display-name prefix and a count:
		// a fan-out over an empty list would otherwise pass.
		Pods map[string]int `json:"pods"`
		// Checks run after the entry succeeds and fail it unless their script exits 0.
		Checks []runCheck `json:"checks"`
		// Cluster entries act on workloads in the verify-target namespaces: argo-cluster-fixtures.json
		// says how each is seeded, approved and checked.
		Cluster bool `json:"cluster"`
	} `json:"run"`
	// Standins maps a stand-in, and the helper images it needs, to an image pinned by digest.
	Standins map[string]string `json:"standins"`
	// Secrets are made in the verify namespace for the stand-in entries, named as the entries expect.
	Secrets map[string]map[string]string `json:"secrets"`
	// External entries are admitted by the server and not run, each with the reason.
	External map[string]string `json:"external"`
}

func loadArgoFixtures(t *testing.T) argoFixtures {
	t.Helper()
	raw, err := os.ReadFile("argo-fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var f argoFixtures
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		t.Fatalf("argo-fixtures.json: %v", err)
	}
	return f
}

// TestEveryLibraryEntryIsRunOrExcused is the half that runs on every push: a new entry
// with neither an execution fixture nor an allowlist line fails here, before the
// nightly on the test cluster ever sees it.
func TestEveryLibraryEntryIsRunOrExcused(t *testing.T) {
	f := loadArgoFixtures(t)
	entries, err := List()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		seen[e.ID] = true
		fx, run := f.Run[e.ID]
		reason, ext := f.External[e.ID]
		switch {
		case run && ext:
			t.Errorf("%s is in both run and external", e.ID)
		case !run && !ext:
			t.Errorf("%s has no execution fixture and no external line in marketplace/argo-fixtures.json", e.ID)
		case ext && strings.TrimSpace(reason) == "":
			t.Errorf("%s is external with no reason", e.ID)
		case run:
			for _, n := range fx.Standins {
				if _, err := standinFor(n, f.Standins); err != nil {
					t.Errorf("%s: %v", e.ID, err)
				}
			}
			listed := map[string]bool{}
			for _, n := range fx.Standins {
				listed[n] = true
			}
			for i, ck := range fx.Checks {
				if img := f.Standins[ck.Image]; !strings.Contains(img, "@sha256:") {
					t.Errorf("%s: check %d runs image %q, which is not under standins pinned by digest", e.ID, i, ck.Image)
				}
				if len(fx.Standins) == 0 {
					t.Errorf("%s: check %d reads a stand-in, and the entry lists none", e.ID, i)
				}
				for _, ref := range strings.Split(ck.Script, "<")[1:] {
					if name, _, ok := strings.Cut(ref, ">"); ok && f.Standins[name] != "" && !listed[name] {
						t.Errorf("%s: check %d reads <%s>, which the entry does not list under standins", e.ID, i, name)
					}
				}
			}
			var ir struct {
				Params []struct {
					Name  string  `json:"name"`
					Value *string `json:"value"`
				} `json:"params"`
			}
			if err := json.Unmarshal(e.IR, &ir); err != nil {
				t.Fatalf("%s: %v", e.ID, err)
			}
			declared := map[string]bool{}
			for _, p := range ir.Params {
				declared[p.Name] = true
				if _, ok := fx.Parameters[p.Name]; p.Value == nil && !ok {
					t.Errorf("%s: parameter %q has no default and the fixture gives none", e.ID, p.Name)
				}
			}
			for name := range fx.Parameters {
				if !declared[name] {
					t.Errorf("%s: fixture sets %q, which the entry does not declare", e.ID, name)
				}
			}
		}
	}
	for id := range f.Run {
		if !seen[id] {
			t.Errorf("argo-fixtures.json runs %q, which is not a Library entry", id)
		}
	}
	for id := range f.External {
		if !seen[id] {
			t.Errorf("argo-fixtures.json excuses %q, which is not a Library entry", id)
		}
	}
}

const argoNamespace = "catalog-verify"

type argoClient struct {
	base, token string
	http        *http.Client
	// mainPatch and podVolumes are added to the podSpecPatch of the entry being run, for what its pods need
	// that the cluster would supply (a kubeconfig, say). Only the serial cluster group sets them.
	mainPatch  map[string]any
	podVolumes []any
	// standinWF is the newest stand-ins Workflow startStandins made, for the report of a failed entry.
	standinWF string
}

func (c *argoClient) do(method, path string, body any, out any) error {
	return c.doAt(c.base, "application/json", method, path, body, out)
}

// kubeAPI is the cluster's API; LIBRARY_KUBE_API points a client outside the cluster at it.
var kubeAPI = func() string {
	if v := os.Getenv("LIBRARY_KUBE_API"); v != "" {
		return v
	}
	return "https://kubernetes.default.svc"
}()

// putSecret makes the Secret, or patches it when a run that died left one behind.
func (c *argoClient) putSecret(name string, data map[string]string) error {
	path := "/api/v1/namespaces/" + argoNamespace + "/secrets"
	secret := map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": name}, "stringData": data}
	err := c.doAt(kubeAPI, "application/json", "POST", path, secret, nil)
	if err != nil && strings.Contains(err.Error(), ": 409 ") {
		err = c.doAt(kubeAPI, "application/merge-patch+json", "PATCH", path+"/"+name, secret, nil)
	}
	if err != nil {
		return fmt.Errorf("secret %s: %w", name, err)
	}
	return nil
}

func (c *argoClient) deleteSecret(name string) {
	_ = c.doAt(kubeAPI, "application/json", "DELETE", "/api/v1/namespaces/"+argoNamespace+"/secrets/"+name, nil, nil)
}

func (c *argoClient) doAt(base, contentType, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &e) == nil && e.Message != "" {
			return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, e.Message)
		}
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func newArgoClient(t *testing.T) *argoClient {
	t.Helper()
	base := os.Getenv("ARGO_SERVER")
	if base == "" {
		base = "https://argo-server.argo.svc:2746"
	}
	token := os.Getenv("ARGO_TOKEN")
	if token == "" {
		b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/token")
		if err != nil {
			t.Fatalf("LIBRARY_ARGO is set but there is no ARGO_TOKEN and no service account token: %v", err)
		}
		token = strings.TrimSpace(string(b))
	}
	return &argoClient{base: base, token: token, http: &http.Client{
		// The first lints after a cold start took 72 s under the CI disk cap.
		Timeout: 5 * time.Minute,
		// argo-server serves a self-signed certificate in-cluster.
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}, //nolint:gosec
	}}
}

// lint hands the compiled manifest to the server's own lint endpoint for its kind.
func (c *argoClient) lint(obj map[string]any) error {
	switch kind, _ := obj["kind"].(string); kind {
	case "WorkflowTemplate":
		return c.do("POST", "/api/v1/workflow-templates/"+argoNamespace+"/lint", map[string]any{"template": obj}, nil)
	case "CronWorkflow":
		return c.do("POST", "/api/v1/cron-workflows/"+argoNamespace+"/lint", map[string]any{"cronWorkflow": obj}, nil)
	case "Workflow":
		return c.do("POST", "/api/v1/workflows/"+argoNamespace+"/lint", map[string]any{"workflow": obj}, nil)
	default:
		return fmt.Errorf("unexpected kind %q", kind)
	}
}

// specOf is what a run of the entry executes: a WorkflowTemplate's spec, or a
// CronWorkflow's workflowSpec, as a Workflow with the fixture's arguments.
func specOf(obj map[string]any, params map[string]string) map[string]any {
	spec, _ := obj["spec"].(map[string]any)
	if ws, ok := spec["workflowSpec"].(map[string]any); ok {
		spec = ws
	}
	spec = clone(spec)
	args, _ := spec["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	var list []any
	have := map[string]bool{}
	for _, p := range anySlice(args["parameters"]) {
		pm, _ := p.(map[string]any)
		name, _ := pm["name"].(string)
		have[name] = true
		if v, ok := params[name]; ok {
			pm["value"] = v
			delete(pm, "default")
		}
		list = append(list, pm)
	}
	for name, v := range params {
		if !have[name] {
			list = append(list, map[string]any{"name": name, "value": v})
		}
	}
	args["parameters"] = list
	spec["arguments"] = args
	return spec
}

func anySlice(v any) []any { s, _ := v.([]any); return s }

func clone(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

type argoNode struct {
	PodIP       string `json:"podIP"`
	DisplayName string `json:"displayName"`
	Type        string `json:"type"`
	Phase       string `json:"phase"`
	Message     string `json:"message"`
	StartedAt   string `json:"startedAt"`
	Outputs     struct {
		Parameters []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"parameters"`
	} `json:"outputs"`
}

type argoWorkflow struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Status struct {
		Phase   string              `json:"phase"`
		Message string              `json:"message"`
		Nodes   map[string]argoNode `json:"nodes"`
	} `json:"status"`
}

const (
	executionBudget = 30 * time.Minute
)

// summarize is what to read when an entry did not finish: the counts by phase, then
// every pod node that is not Succeeded with its message and how long it has been going.
// A Pending pod's message is what Argo copies from the pod's waiting reason.
func (w *argoWorkflow) summarize(now time.Time) string {
	counts := map[string]int{}
	type line struct{ started, text string }
	var open []line
	for _, n := range w.Status.Nodes {
		counts[n.Phase]++
		if n.Phase == "Succeeded" || (n.Type != "Pod" && n.Message == "") {
			continue
		}
		text := fmt.Sprintf("  %s [%s] %s", n.DisplayName, n.Phase, n.Message)
		if st, err := time.Parse(time.RFC3339, n.StartedAt); err == nil {
			text += fmt.Sprintf(" (started %s ago)", now.Sub(st).Round(time.Second))
		}
		open = append(open, line{n.StartedAt, text})
	}
	var phases []string
	for p, c := range counts {
		phases = append(phases, fmt.Sprintf("%s=%d", p, c))
	}
	sort.Strings(phases)
	sort.Slice(open, func(i, j int) bool { return open[i].started < open[j].started })
	out := fmt.Sprintf("workflow %s phase=%q message=%q; nodes: %s", w.Metadata.Name, w.Status.Phase, w.Status.Message, strings.Join(phases, " "))
	const most = 30
	for i, l := range open {
		if i == most {
			out += fmt.Sprintf("\n  ... and %d more", len(open)-most)
			break
		}
		out += "\n" + l.text
	}
	return out
}

func randomSuffix() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// execute submits the entry as a Workflow and waits for a terminal phase.
func (c *argoClient) execute(id string, obj map[string]any, params, env map[string]string, approve bool, limit time.Duration) (*argoWorkflow, error) {
	return c.executeWatched(id, obj, params, env, approve, limit, nil)
}

// executeWatched is execute that hands the Workflow to watch on every poll, so an approver can act on it.
func (c *argoClient) executeWatched(id string, obj map[string]any, params, env map[string]string, approve bool, limit time.Duration, watch func(name string, w argoWorkflow)) (*argoWorkflow, error) {
	spec := specOf(obj, params)
	if len(env) > 0 || len(c.mainPatch) > 0 {
		var vars []any
		for n, v := range env {
			vars = append(vars, envVar(n, v))
		}
		main := map[string]any{"name": "main"}
		for k, v := range c.mainPatch {
			main[k] = v
		}
		if len(vars) > 0 {
			if more, ok := main["env"].([]any); ok {
				vars = append(vars, more...)
			}
			main["env"] = vars
		}
		pod := map[string]any{"containers": []any{main}}
		if len(c.podVolumes) > 0 {
			pod["volumes"] = c.podVolumes
		}
		patch, _ := json.Marshal(pod)
		spec["podSpecPatch"] = string(patch)
	}
	return c.runSpecWatched("library-"+strings.ReplaceAll(id, "_", "-")+"-", spec, approve, limit, watch)
}

// runSpec submits the Workflow and waits for a terminal phase. With approve it resumes
// any suspend gate the Workflow reaches.
func (c *argoClient) runSpec(generateName string, spec map[string]any, approve bool, limit time.Duration) (*argoWorkflow, error) {
	return c.runSpecWatched(generateName, spec, approve, limit, nil)
}

func (c *argoClient) runSpecWatched(generateName string, spec map[string]any, approve bool, limit time.Duration, watch func(name string, w argoWorkflow)) (*argoWorkflow, error) {
	wf := map[string]any{
		"apiVersion": "argoproj.io/v1alpha1",
		"kind":       "Workflow",
		"metadata": map[string]any{
			"name":   generateName + randomSuffix(),
			"labels": map[string]any{"dagweave.io/verify": "library"},
		},
		"spec": spec,
	}
	// Under the CI disk cap argo-server can answer 504 after it has created the Workflow
	// (mapreduce-scatter-gather failed at 34s that way while its workflow went on to succeed),
	// so the name is ours and a failed submit is settled by asking whether it exists.
	name := wf["metadata"].(map[string]any)["name"].(string)
	var created argoWorkflow
	if err := c.do("POST", "/api/v1/workflows/"+argoNamespace, map[string]any{"workflow": wf}, &created); err != nil {
		var found argoWorkflow
		var getErr error
		for try := 0; try < 6; try++ {
			if getErr = c.do("GET", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, &found); getErr == nil {
				break
			}
			time.Sleep(10 * time.Second)
		}
		if getErr != nil {
			return nil, fmt.Errorf("submit: %w", err)
		}
	}
	defer func() { _ = c.do("DELETE", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, nil) }()
	deadline := time.Now().Add(limit)
	for {
		var w argoWorkflow
		if err := c.do("GET", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, &w); err != nil {
			return nil, err
		}
		if approve {
			for _, n := range w.Status.Nodes {
				if n.Type == "Suspend" && n.Phase == "Running" {
					_ = c.do("PUT", "/api/v1/workflows/"+argoNamespace+"/"+name+"/resume", map[string]any{"name": name, "namespace": argoNamespace}, nil)
				}
			}
		}
		if watch != nil {
			watch(name, w)
		}
		switch w.Status.Phase {
		case "Succeeded":
			return &w, nil
		case "Failed", "Error":
			var why []string
			for _, n := range w.Status.Nodes {
				if n.Message != "" && n.Phase != "Succeeded" {
					why = append(why, n.DisplayName+": "+n.Message)
				}
			}
			sort.Strings(why)
			return nil, fmt.Errorf("%s as %s: %s %s\n%s", w.Status.Phase, name, w.Status.Message, strings.Join(why, "; "), c.logTail(name))
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("still %q after %s (%s)", w.Status.Phase, limit, name)
		}
		time.Sleep(3 * time.Second)
	}
}

// TestLibraryOnRealArgo compiles every Library entry, has the cluster's argo-server lint
// it (tier a, no exceptions) and runs every entry that is not in the external list to
// Succeeded (tier b). It runs only where LIBRARY_ARGO is set, and then it fails rather
// than skips when the server is unreachable.
func TestLibraryOnRealArgo(t *testing.T) {
	if os.Getenv("LIBRARY_ARGO") == "" {
		t.Skip("LIBRARY_ARGO is not set: this one needs the CI cluster's argo-server")
	}
	f := loadArgoFixtures(t)
	c := newArgoClient(t)
	entries, err := List()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	admitted, ran, excused := 0, 0, 0
	type deferred struct {
		id  string
		obj map[string]any
	}
	var later []deferred
	var cluster []clusterJob
	// LIBRARY_ONLY is a comma-separated list of entries to run, for proving one stand-in change on the cluster.
	only := os.Getenv("LIBRARY_ONLY")
	sem := make(chan struct{}, 2)
	t.Run("entries", func(t *testing.T) {
		for _, e := range entries {
			t.Run(e.ID, func(t *testing.T) {
				if only != "" && !strings.Contains(","+only+",", ","+e.ID+",") {
					t.Skip("LIBRARY_ONLY names other entries")
				}
				t.Parallel()
				sem <- struct{}{}
				defer func() { <-sem }()
				manifest, err := compiler.Compile(e.IR)
				if err != nil {
					t.Fatalf("compile: %v", err)
				}
				var obj map[string]any
				if err := yaml.Unmarshal(manifest, &obj); err != nil {
					t.Fatal(err)
				}
				if err := c.lint(obj); err != nil {
					t.Fatalf("ADMISSION FAIL: %v", err)
				}
				mu.Lock()
				admitted++
				mu.Unlock()
				if reason, ok := f.External[e.ID]; ok {
					mu.Lock()
					excused++
					mu.Unlock()
					t.Logf("ADMITTED, NOT RUN: %s", reason)
					return
				}
				fx, ok := f.Run[e.ID]
				if !ok {
					t.Fatalf("no fixture and no external line")
				}
				if fx.Cluster {
					mu.Lock()
					cluster = append(cluster, clusterJob{e.ID, obj})
					mu.Unlock()
					t.Logf("ADMITTED, RUNS ON THE VERIFY-TARGET NAMESPACES")
					return
				}
				if len(fx.Standins) > 0 {
					mu.Lock()
					later = append(later, deferred{e.ID, obj})
					mu.Unlock()
					t.Logf("ADMITTED, RUNS WITH ITS STAND-INS")
					return
				}
				start := time.Now()
				// Per entry; fanouts need over 8 min under the CI disk cap, the rest finish within 8.
				w, err := c.execute(e.ID, obj, fx.Parameters, fx.Env, fx.Approve, executionBudget)
				if err != nil {
					t.Fatalf("EXECUTION FAIL: %v", err)
				}
				for prefix, want := range fx.Pods {
					if got := w.succeededPods(prefix); got < want {
						t.Fatalf("EFFECT NOT FOUND: %d pods named %s... succeeded, want at least %d", got, prefix, want)
					}
				}
				t.Logf("EXECUTED in %s", time.Since(start).Round(time.Second))
				mu.Lock()
				ran++
				mu.Unlock()
				t.Logf("ADMITTED, SUCCEEDED")
			})
		}
	})
	if len(cluster) > 0 {
		sort.Slice(cluster, func(i, j int) bool { return cluster[i].id < cluster[j].id })
		t.Run("cluster", func(t *testing.T) {
			c.runClusterEntries(t, f, cluster, func() {
				mu.Lock()
				ran++
				mu.Unlock()
			})
		})
	}
	if len(later) > 0 {
		sort.Slice(later, func(i, j int) bool { return later[i].id < later[j].id })
		t.Run("standins", func(t *testing.T) {
			var ids []string
			for _, d := range later {
				ids = append(ids, d.id)
			}
			ips, failed := c.startStandins(t, f, f.standinNamesFor(ids))
			for n, why := range failed {
				t.Errorf("STAND-IN %s NOT READY, so the entries that use it fail: %s", n, why)
			}
			for _, d := range later {
				t.Run(d.id, func(t *testing.T) {
					fx := f.Run[d.id]
					defer c.reportStandinsIfFailed(t, fx.Standins)
					for _, n := range fx.Standins {
						if why := failed[n]; why != "" {
							t.Fatalf("EXECUTION SKIPPED, stand-in %s is not ready: %s", n, why)
						}
					}
					fill := func(in map[string]string) map[string]string {
						out := map[string]string{}
						for k, v := range in {
							out[k] = fillAddresses(v, ips)
						}
						return out
					}
					if d.id == "ci-sbom-sign-image" {
						if err := c.cosignKeys(f.Standins["cosign"]); err != nil {
							t.Fatalf("EXECUTION SKIPPED, no signing key: %v", err)
						}
						t.Cleanup(func() { c.deleteSecret("cosign-key") })
					}
					start := time.Now()
					w, err := c.execute(d.id, d.obj, fill(fx.Parameters), fill(fx.Env), fx.Approve, executionBudget)
					if err != nil {
						t.Fatalf("EXECUTION FAIL: %v", err)
					}
					for prefix, want := range fx.Pods {
						if got := w.succeededPods(prefix); got < want {
							t.Fatalf("EFFECT NOT FOUND: %d pods named %s... succeeded, want at least %d", got, prefix, want)
						}
					}
					for i, ck := range fx.Checks {
						if err := c.check(d.id, i, ck, f.Standins, ips); err != nil {
							t.Fatalf("EFFECT NOT FOUND: %v", err)
						}
					}
					t.Logf("EXECUTED in %s", time.Since(start).Round(time.Second))
					mu.Lock()
					ran++
					mu.Unlock()
					t.Logf("ADMITTED, SUCCEEDED")
				})
			}
		})
	}
	t.Logf("SUMMARY: %d entries, admitted %d, succeeded %d, admitted-only (external) %d", len(entries), admitted, ran, excused)
}

// startStandins runs the stand-in Workflow, makes the entries' Secrets and returns each ready
// stand-in's IP, and why each one that is not ready is not. The stand-ins start one at a time:
// each waits on a suspended gate that is resumed once the one before it is ready or has been
// given up on, because starting every pod at once (image pulls and sidecars) wedged containerd
// on the node's disk. One that never starts costs only the entries that list it. A pod stuck on
// a reserved container name takes the Workflow down and starts it again once. The Workflow and
// the Secrets are removed when the test ends.
func (c *argoClient) startStandins(t *testing.T, f argoFixtures, names []string) (map[string]string, map[string]string) {
	t.Helper()
	start := time.Now()
	ips := map[string]string{}
	failed := map[string]string{}
	restarted := false
	for len(ips)+len(failed) < len(names) {
		var todo []string
		for _, n := range names {
			if failed[n] == "" {
				todo = append(todo, n)
			}
		}
		ips = map[string]string{}
		wf, _, err := standinsWorkflow(todo, f.Standins)
		if err != nil {
			t.Fatal(err)
		}
		var created argoWorkflow
		if err := c.do("POST", "/api/v1/workflows/"+argoNamespace, map[string]any{"workflow": wf}, &created); err != nil {
			t.Fatalf("start stand-ins: %v", err)
		}
		name := created.Metadata.Name
		c.standinWF = name
		t.Cleanup(func() { _ = c.do("DELETE", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, nil) })
		for _, n := range todo {
			part, _ := standinFor(n, f.Standins)
			ip, why, wedged := c.awaitStandin(t, name, n, part, !restarted)
			if wedged {
				t.Logf("stand-in %s: %s, so deleting %s once to start the stand-ins again", n, why, name)
				_ = c.do("DELETE", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, nil)
				restarted = true
				break
			}
			if why != "" {
				failed[n] = why
				continue
			}
			ips[n] = ip
		}
	}
	t.Logf("stand-ins settled in %s: ready %v", time.Since(start).Round(time.Second), ips)
	for secret, data := range f.Secrets {
		filled := map[string]string{}
		for k, v := range data {
			filled[k] = fillAddresses(v, ips)
		}
		if err := c.putSecret(secret, filled); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.deleteSecret(secret) })
	}
	return ips, failed
}

// standinReadyIn is how long one stand-in may take to be ready once its gate is open.
var standinReadyIn = 15 * time.Minute

var standinPoll = 3 * time.Second

// standinEventsAfter is how long a stand-in is not ready before, and how often, its pods' events are read.
var standinEventsAfter = 2 * time.Minute

// reservedName is the containerd wedge under disk load: the runtime holds the container's name for
// a container it never finished creating, so the kubelet cannot create it and does not stop trying.
const reservedName = "failed to reserve container name"

// awaitStandin opens the stand-in's gate and waits for its pods. It returns the IP, or why the
// stand-in is not ready. wedged is true when a pod is stuck on a reserved container name and
// canRestart says that is worth a restart.
func (c *argoClient) awaitStandin(t *testing.T, wf, n string, part standinTasks, canRestart bool) (ip, why string, wedged bool) {
	t.Helper()
	// The controller makes the gate node a moment after the Workflow is created.
	gateBy := time.Now().Add(8 * time.Minute)
	for {
		err := c.do("PUT", "/api/v1/workflows/"+argoNamespace+"/"+wf+"/resume", map[string]any{"name": wf, "namespace": argoNamespace, "nodeFieldSelector": "displayName=gate-" + n}, nil)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "no suspend nodes") || time.Now().After(gateBy) {
			return "", "open the gate: " + err.Error(), false
		}
		time.Sleep(standinPoll)
	}
	start := time.Now()
	var eventsAt time.Time
	for {
		var w argoWorkflow
		if err := c.do("GET", "/api/v1/workflows/"+argoNamespace+"/"+wf, nil, &w); err != nil {
			t.Fatal(err)
		}
		if w.Status.Phase == "Failed" || w.Status.Phase == "Error" {
			t.Fatalf("stand-ins %s as %s: %s", w.Status.Phase, wf, w.summarize(time.Now()))
		}
		reasons := c.podReasons(wf)
		// An init container the kubelet cannot create has no waiting reason, only an event.
		if canRestart && time.Since(start) > standinEventsAfter && time.Since(eventsAt) > standinEventsAfter {
			eventsAt = time.Now()
			for _, d := range part.daemons {
				if line := c.wedgeEvent(wf, d); line != "" {
					reasons[d] += " " + line
				}
			}
		}
		ready := 0
		for _, d := range part.daemons {
			node, ok := w.nodeNamed(d)
			switch {
			case ok && node.Phase == "Running" && node.PodIP != "":
				ip = node.PodIP
				ready++
			case canRestart && strings.Contains(reasons[d], reservedName):
				return "", d + " is stuck: " + reasons[d], true
			case ok && (node.Phase == "Failed" || node.Phase == "Error"):
				return "", fmt.Sprintf("%s is %s: %s %s\n%s", d, node.Phase, node.Message, reasons[d], c.logTail(wf)), false
			case !ok && time.Since(start) > 8*time.Minute:
				return "", d + " has no pod after 8m, so the controller has not started it: " + c.whyNoPod(wf), false
			case reasonIsStuck(reasons[d]):
				return "", d + " is stuck: " + reasons[d], false
			}
		}
		if ready == len(part.daemons) {
			return ip, "", false
		}
		if time.Since(start) > standinReadyIn {
			return "", fmt.Sprintf("not ready after %s: %s %v", standinReadyIn, w.summarize(time.Now()), reasons), false
		}
		time.Sleep(standinPoll)
	}
}

func (w *argoWorkflow) succeededPods(prefix string) int {
	n := 0
	for _, node := range w.Status.Nodes {
		if node.Type == "Pod" && node.Phase == "Succeeded" && strings.HasPrefix(node.DisplayName, prefix) {
			n++
		}
	}
	return n
}

func (w *argoWorkflow) nodeNamed(display string) (argoNode, bool) {
	for _, n := range w.Status.Nodes {
		if n.DisplayName == display {
			return n, true
		}
	}
	return argoNode{}, false
}

// reasonIsStuck names the pod states that do not clear by waiting.
func reasonIsStuck(r string) bool {
	for _, bad := range []string{"ImagePullBackOff", "InvalidImageName", "CrashLoopBackOff", "CreateContainerError", "CreateContainerConfigError"} {
		if strings.Contains(r, bad) {
			return true
		}
	}
	return false
}

// podReasons reads each pod of the Workflow, by node display name, as its phase and any waiting
// or terminated reason, because Argo's node message says only that a pod is Pending. It is best
// effort: the verify account may not read pods, and then nothing is stuck by this test's reading.
func (c *argoClient) podReasons(wf string) map[string]string {
	type containerStatus struct {
		State struct {
			Waiting    struct{ Reason, Message string } `json:"waiting"`
			Terminated struct{ Reason string }          `json:"terminated"`
		} `json:"state"`
	}
	var pods struct {
		Items []struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
			Status struct {
				Phase          string                                           `json:"phase"`
				Conditions     []struct{ Type, Status, Reason, Message string } `json:"conditions"`
				Containers     []containerStatus                                `json:"containerStatuses"`
				InitContainers []containerStatus                                `json:"initContainerStatuses"`
			} `json:"status"`
		} `json:"items"`
	}
	out := map[string]string{}
	path := "/api/v1/namespaces/" + argoNamespace + "/pods?labelSelector=workflows.argoproj.io/workflow%3D" + wf
	if err := c.doAt(kubeAPI, "application/json", "GET", path, nil, &pods); err != nil {
		return out
	}
	for _, p := range pods.Items {
		full := p.Metadata.Annotations["workflows.argoproj.io/node-name"]
		display := full[strings.LastIndex(full, ".")+1:]
		r := "phase " + p.Status.Phase
		// An init container that cannot be created leaves the others at PodInitializing.
		for _, cs := range append(p.Status.InitContainers, p.Status.Containers...) {
			if cs.State.Waiting.Reason != "" {
				r += " waiting " + cs.State.Waiting.Reason + " " + cs.State.Waiting.Message
			}
			if cs.State.Terminated.Reason != "" {
				r += " terminated " + cs.State.Terminated.Reason
			}
		}
		for _, cd := range p.Status.Conditions {
			if cd.Status == "False" && cd.Reason != "" {
				r += " " + cd.Type + "=" + cd.Reason + " " + cd.Message
			}
		}
		out[display] = r
	}
	return out
}

// whyNoPod is what to read when a task never got a pod: the Workflow's own status and the namespace's events.
func (c *argoClient) whyNoPod(name string) string {
	var raw map[string]any
	out := ""
	if err := c.do("GET", "/api/v1/workflows/"+argoNamespace+"/"+name, nil, &raw); err == nil {
		st, _ := raw["status"].(map[string]any)
		delete(st, "nodes")
		b, _ := json.Marshal(st)
		out += "status: " + string(b) + "\n"
	}
	var ev struct {
		Items []struct {
			Reason, Message string
			InvolvedObject  struct{ Name string }
		} `json:"items"`
	}
	if err := c.doAt(kubeAPI, "application/json", "GET", "/api/v1/namespaces/"+argoNamespace+"/events", nil, &ev); err != nil {
		return out + "events: " + err.Error()
	}
	for _, e := range ev.Items {
		if strings.HasPrefix(e.InvolvedObject.Name, name) {
			out += fmt.Sprintf("event %s %s: %s\n", e.InvolvedObject.Name, e.Reason, e.Message)
		}
	}
	return out
}

// wedgeEvent is the event line that says one of the daemon's pods cannot get its container name.
func (c *argoClient) wedgeEvent(wf, daemon string) string {
	for _, line := range strings.Split(c.whyNoPod(wf), "\n") {
		if strings.HasPrefix(line, "event "+wf+"-"+daemon+"-") && strings.Contains(line, reservedName) {
			return line
		}
	}
	return ""
}

func TestSummarizeWorkflow(t *testing.T) {
	var w argoWorkflow
	raw := `{"metadata":{"name":"wf-1"},"status":{"phase":"Running","nodes":{
	 "a":{"displayName":"gen","type":"Pod","phase":"Succeeded","startedAt":"2026-10-22T06:00:00Z"},
	 "b":{"displayName":"work(0)","type":"Pod","phase":"Pending","message":"ContainerCreating","startedAt":"2026-10-22T06:01:00Z"},
	 "c":{"displayName":"work(1)","type":"Pod","phase":"Running","startedAt":"2026-10-22T06:02:00Z"},
	 "d":{"displayName":"wf-1","type":"DAG","phase":"Running"}}}}`
	if err := json.Unmarshal([]byte(raw), &w); err != nil {
		t.Fatal(err)
	}
	got := w.summarize(time.Date(2026, 10, 22, 6, 10, 0, 0, time.UTC))
	for _, want := range []string{"Pending=1 Running=2 Succeeded=1", "work(0) [Pending] ContainerCreating (started 9m0s ago)", "work(1) [Running]"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"gen [", "wf-1 [Running]"} {
		if strings.Contains(got, not) {
			t.Errorf("summary should not list %q:\n%s", not, got)
		}
	}
}

func TestReasonIsStuck(t *testing.T) {
	if !reasonIsStuck("phase Pending waiting ImagePullBackOff back-off pulling image") {
		t.Error("an image that cannot be pulled is stuck")
	}
	if reasonIsStuck("phase Pending waiting ContainerCreating") {
		t.Error("a pod still being created is not stuck")
	}
}
