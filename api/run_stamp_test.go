package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

func manifestMetadata(t *testing.T, manifest []byte) (annotations, labels map[string]string) {
	t.Helper()
	var doc struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
			Labels      map[string]string `json:"labels"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	return doc.Metadata.Annotations, doc.Metadata.Labels
}

// The run endpoint takes the caller's own annotations and puts them on the
// Workflow beside the stamp, which the caller never supplied and cannot change.
func TestARunCarriesTheStampAndTheCallersAnnotations(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	var resp struct {
		RunID string `json:"runId"`
	}
	body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","annotations":{"acme.example.com/env":"pr-123"}}`)
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &resp)

	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("drained %d commands, want the SubmitWorkflow", len(cmds))
	}
	submit := cmds[0].GetSubmitWorkflow()
	stamp := submit.GetRunAnnotations()
	for k, want := range map[string]string{
		stampRunID:           resp.RunID,
		stampTeam:            store.GlobalOwner,
		stampTriggerType:     "manual",
		stampTriggeredByKind: principalSystem,
	} {
		if stamp[k] != want {
			t.Errorf("stamp %s = %q, want %q", k, stamp[k], want)
		}
	}
	if submit.GetRunLabels()[stampRunID] != resp.RunID {
		t.Errorf("run-id label = %q, want the run id", submit.GetRunLabels()[stampRunID])
	}
	// In the manifest too, so a connector older than the stamp still writes it.
	annotations, _ := manifestMetadata(t, submit.GetManifestYaml())
	if annotations["acme.example.com/env"] != "pr-123" || annotations[stampRunID] != resp.RunID {
		t.Fatalf("manifest annotations = %v", annotations)
	}

	var detail runDetail
	getJSON(t, srv.URL+"/api/runs/"+resp.RunID, &detail)
	if detail.TriggeredBy == nil || detail.TriggeredBy.Kind != principalSystem {
		t.Fatalf("detail triggeredBy = %+v", detail.TriggeredBy)
	}
	if detail.Annotations["acme.example.com/env"] != "pr-123" || detail.Annotations[stampTriggerType] != "manual" {
		t.Fatalf("detail annotations = %v", detail.Annotations)
	}
}

func TestTheRunEndpointRefusesAnnotationsItDoesNotOwn(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	many := make([]string, 0, maxRunAnnotations+1)
	for i := 0; i <= maxRunAnnotations; i++ {
		many = append(many, `"example.com/k`+strings.Repeat("x", i)+`":"v"`)
	}
	for name, annotations := range map[string]string{
		"reserved stamp key":  `{"dagweave.com/triggered-by":"user:boss@example.com"}`,
		"reserved subdomain":  `{"eu.dagweave.com/team":"x"}`,
		"kubernetes domain":   `{"kubernetes.io/change-cause":"x"}`,
		"argo domain":         `{"workflows.argoproj.io/description":"x"}`,
		"not a key":           `{"no spaces allowed":"x"}`,
		"value over the cap":  `{"example.com/big":"` + strings.Repeat("v", maxRunAnnotationValueBytes+1) + `"}`,
		"more than the limit": `{` + strings.Join(many, ",") + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"connectorId":"` + connID + `","namespace":"argo","annotations":` + annotations + `}`)
			postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusBadRequest, nil)
			if cmds := d.drain(connID); len(cmds) != 0 {
				t.Fatalf("a refused run still sent %d commands", len(cmds))
			}
		})
	}
}

// A workflow's own settings are the other way an author could write the key.
// The compile strips it, so the only triggered-by on the Workflow is the stamp's.
func TestAWorkflowSettingCannotForgeTheStamp(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, _ := dispatchServer(t, st)
	raw, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	forged := strings.Replace(string(raw), `"workflowId": "hello-world",`,
		`"workflowId": "forged", "settings": {"annotations": {"dagweave.com/triggered-by": "user:boss@example.com"}},`, 1)
	wfID, err := st.Create([]byte(forged), "forged", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "trig-1", "webhook", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	cmds := d.drain(connID)
	if len(cmds) != 1 {
		t.Fatalf("drained %d commands", len(cmds))
	}
	annotations, _ := manifestMetadata(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got := annotations[stampTriggeredBy]; got != "trigger:trig-1" {
		t.Fatalf("triggered-by on the manifest = %q, want the stamp's trigger:trig-1", got)
	}
	if annotations[stampTriggerType] != "webhook" || annotations[stampTriggerID] != "trig-1" {
		t.Fatalf("manifest annotations = %v", annotations)
	}
}

func TestPrincipalOfNamesTheCaller(t *testing.T) {
	user := auth.User{ID: "u1", Email: "ana@example.com"}
	req := func(ctx context.Context) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	}

	p := principalOf(req(contextWithUser(context.Background(), user)))
	if p == nil || p.Kind != principalUser || p.Name != "ana@example.com" || p.ID != "u1" {
		t.Fatalf("session principal = %+v", p)
	}

	tokCtx := contextWithAPIToken(contextWithUser(context.Background(), user), auth.APIToken{ID: "t1", Name: "deploy-bot"})
	p = principalOf(req(tokCtx))
	if p == nil || p.Kind != principalAPIToken || p.Name != "deploy-bot" || p.Email != "ana@example.com" {
		t.Fatalf("token principal = %+v", p)
	}
	run := store.Run{ID: "r1", OwnerID: "team-1", Source: "manual"}
	run.TriggeredBy, _ = json.Marshal(p)
	stamp, _ := runStamp(run)
	if stamp[stampTriggeredBy] != "api-token:deploy-bot" || stamp[stampTriggerType] != "api" || stamp[stampTriggeredByEmail] != "ana@example.com" {
		t.Fatalf("token stamp = %v", stamp)
	}

	runs := store.NewMemory()
	if _, err := runs.CreateRun(run); err != nil {
		t.Fatal(err)
	}
	listed, err := runs.ListRunsPaged("team-1", "", 10, 0, false, store.RunFilter{})
	if err != nil || len(listed) != 1 {
		t.Fatalf("runs = %v, %v", listed, err)
	}
	if got := toRunSummary(listed[0], "").ActorToken; got != "deploy-bot" {
		t.Errorf("the runs list names token %q, want deploy-bot", got)
	}

	impCtx := contextWithImpersonation(contextWithUser(context.Background(), user), impersonation{realAdminEmail: "admin@dagweave.com"})
	if p := principalOf(req(impCtx)); p == nil || p.ImpersonatedBy != "admin@dagweave.com" {
		t.Fatalf("impersonated principal = %+v", p)
	}

	if p := principalOf(req(context.Background())); p != nil {
		t.Fatalf("no caller should be no principal, got %+v", p)
	}
}

// A label value has rules an email breaks; the annotation carries it regardless.
func TestRunStampLabelsOnlyWhatIsALegalLabel(t *testing.T) {
	run := store.Run{ID: "r1", OwnerID: "team 1", Source: "manual", ActorID: "u1"}
	annotations, labels := runStamp(run)
	if annotations[stampTeam] != "team 1" {
		t.Fatalf("team annotation = %q", annotations[stampTeam])
	}
	if _, ok := labels[stampTeam]; ok {
		t.Fatal("an illegal label value was written as a label")
	}
	if labels[stampRunID] != "r1" {
		t.Fatalf("run-id label = %q", labels[stampRunID])
	}
}
