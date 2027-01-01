package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// duplicateReq builds a POST /api/workflows/{id}/duplicate for uid.
func duplicateReq(id, uid string) *http.Request {
	r := reqAs(http.MethodPost, "", uid)
	r.SetPathValue("id", id)
	return r
}

// A viewer may read a workflow but not create one, so duplicating it is a 403,
// the same answer POST /api/workflows gives that role.
func TestDuplicateWorkflowRefusesViewer(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w"}`), "w", "", "u1")
	s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleViewer)}

	w := httptest.NewRecorder()
	s.duplicateWorkflow(w, duplicateReq(id, "u1"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer duplicate: status %d, want 403", w.Code)
	}
	if got := len(mustList(t, st, "u1")); got != 1 {
		t.Fatalf("workflows owned after a refused duplicate = %d, want 1", got)
	}

	// One refusal, recorded at the central choke point, under the capability it wanted.
	e := onlyEvent(t, st, "u1")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != "workflow.create" {
		t.Fatalf("event = %q/%q, want workflow.create denied", e.Action, e.Outcome)
	}
	d := detailsOf(t, e)
	if d["authzAction"] != string(authz.ActionWorkflowCreate) || d["reason"] != "rbac_denied" {
		t.Errorf("details = %v, want the raw authz action and a denial reason", d)
	}
}

// An editor may duplicate, and the copy lands in the trail like any other create.
func TestDuplicateWorkflowAuditsSuccess(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(emptyIR), "w", "", "u1")
	s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleEditor)}

	w := httptest.NewRecorder()
	s.duplicateWorkflow(w, duplicateReq(id, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("editor duplicate: status %d: %s", w.Code, w.Body)
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode duplicate response: %v", err)
	}

	e := onlyEvent(t, st, "u1")
	if e.Action != auditActionWorkflowCreate || e.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("event = %q/%q, want workflow.create success", e.Action, e.Outcome)
	}
	if e.ObjectType != "workflow" || e.ObjectID != res.ID {
		t.Errorf("event on %s/%s, want the COPY's id %s", e.ObjectType, e.ObjectID, res.ID)
	}
	// The row the workspace lists is still the " copy" one.
	var names []string
	for _, sum := range mustList(t, st, "u1") {
		names = append(names, sum.Name)
	}
	if len(names) != 2 || !contains(names, "w copy") {
		t.Fatalf("workflow names = %v, want the original plus \"w copy\"", names)
	}
}

// The onboarding gate holds too: an unverified user allowed exactly one workflow
// cannot mint a second by copying the first.
func TestDuplicateWorkflowHonoursVerificationGate(t *testing.T) {
	s, _, _ := verifyServer()
	unverified := auth.User{ID: "u1", Email: "u@test"}

	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(3), unverified))
	if w.Code != http.StatusOK {
		t.Fatalf("first create: status %d, want 200", w.Code)
	}
	var res struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)

	w = httptest.NewRecorder()
	r := reqAsUser(http.MethodPost, "", unverified)
	r.SetPathValue("id", res.ID)
	s.duplicateWorkflow(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("unverified duplicate: status %d, want 403", w.Code)
	}
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body["code"] != verifiedGateCode {
		t.Fatalf("gate code = %q, want %q so the SPA can prompt for verification", body["code"], verifiedGateCode)
	}
}

// Both routes go through authorize, which refuses every non-read action an
// impersonator takes and records what it blocked.
func TestDuplicateAndUpgradeRefuseAnImpersonator(t *testing.T) {
	for _, tc := range []struct {
		name    string
		call    func(*Server, http.ResponseWriter, *http.Request)
		auditAs string
	}{
		{"duplicate", (*Server).duplicateWorkflow, "workflow.create"},
		{"upgrade", (*Server).upgradeWorkflow, "workflow.write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := store.NewMemory()
			id, _ := st.Create([]byte(pinnedIR), "w", "", "target")
			s := &Server{Store: st, Audit: st}

			r := reqAs(http.MethodPost, "", "target")
			r = r.WithContext(contextWithImpersonation(r.Context(),
				impersonation{realAdminID: "admin", realAdminEmail: "admin@test"}))
			r.SetPathValue("id", id)

			w := httptest.NewRecorder()
			tc.call(s, w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("impersonated %s: status %d, want 403", tc.name, w.Code)
			}
			e := onlyEvent(t, st, "target")
			if e.Outcome != store.AuditOutcomeDenied || e.Action != tc.auditAs {
				t.Fatalf("event = %q/%q, want %s denied", e.Action, e.Outcome, tc.auditAs)
			}
			// The trail names the admin who did it, not the user they were acting as.
			if e.ActorUserID != "admin" {
				t.Errorf("actor = %q, want the real admin", e.ActorUserID)
			}
			inner, _ := detailsOf(t, e)["details"].(map[string]any)
			if inner["reason"] != "impersonation_read_only" {
				t.Errorf("details = %s, want the impersonation refusal reason", e.Details)
			}
		})
	}
}

// upgradeReq builds a POST /api/workflows/{id}/upgrade for uid.
func upgradeReq(id, uid string) *http.Request {
	r := reqAs(http.MethodPost, "", uid)
	r.SetPathValue("id", id)
	return r
}

const pinnedIR = `{"name":"w","nodes":[{"id":"n1","nodeVersion":"pinned-v1"}]}`

// Moving steps to a newer template rewrites the workflow, so it is a write and a viewer is refused.
func TestUpgradeWorkflowRefusesViewer(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(pinnedIR), "w", "", "u1")
	s := &Server{Store: st, Audit: st, Authz: checkerFor("u1", authz.RoleViewer)}

	w := httptest.NewRecorder()
	s.upgradeWorkflow(w, upgradeReq(id, "u1"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer upgrade: status %d, want 403", w.Code)
	}
	// The refusal held: the node is still pinned.
	body, _ := st.Get(id, "u1")
	if string(body) != pinnedIR {
		t.Fatalf("IR after a refused upgrade = %s, want it untouched", body)
	}

	e := onlyEvent(t, st, "u1")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != "workflow.write" {
		t.Fatalf("event = %q/%q, want workflow.write denied", e.Action, e.Outcome)
	}
	d := detailsOf(t, e)
	if d["authzAction"] != string(authz.ActionWorkflowWrite) || d["reason"] != "rbac_denied" {
		t.Errorf("details = %v, want the raw authz action and a denial reason", d)
	}
	if e.ObjectID != id {
		t.Errorf("event on %q, want the workflow %q", e.ObjectID, id)
	}
}

// An upgrade that lands leaves a record, which is what /teams says the audit log is for.
func TestUpgradeWorkflowAuditsSuccess(t *testing.T) {
	st := store.NewMemory()
	for _, hash := range []string{"h1", "h2"} {
		name, _, err := st.ResolveOrMint("u1", "greeter", hash, json.RawMessage("spec:\n  entrypoint: main\n"), nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = st.SetPublished("u1", name, true)
	}
	id, _ := st.Create(usesTemplate("greeter-v1", "main"), "w", "", "u1")
	s := &Server{Store: st, Templates: st, Audit: st, Authz: checkerFor("u1", authz.RoleEditor)}

	w := httptest.NewRecorder()
	s.upgradeWorkflow(w, upgradeReq(id, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("editor upgrade: status %d: %s", w.Code, w.Body)
	}

	e := onlyEvent(t, st, "u1")
	if e.Action != auditActionWorkflowUpgrade || e.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("event = %q/%q, want workflow.upgrade success", e.Action, e.Outcome)
	}
	if e.ObjectType != "workflow" || e.ObjectID != id {
		t.Errorf("event on %s/%s, want the workflow %s", e.ObjectType, e.ObjectID, id)
	}
	// The count is the whole event.
	if got := detailsOf(t, e)["upgraded"]; got != float64(2) {
		t.Errorf("details upgraded = %v, want 2", got)
	}
}
