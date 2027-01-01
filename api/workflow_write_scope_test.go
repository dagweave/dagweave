// The exact-owner clause on Store.Update, Delete and SetLabels is the owner scoping on the three routes below, and with RBAC off (the default) the only one: authorize() decides a role, not a row, and s.Authz is nil. Nothing else on the three answers 404, so bob's own write through the same handler rules out a gate, a body or a fixture as the cause, and proves the write moves the row, without which "alice's row did not move" also holds for a handler that writes nothing. A refused write may already have happened, so every leg reads the victim back.
package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// wfRowState is everything the three writes can move: Get carries the IR, List
// carries the name, folder and labels.
func wfRowState(t *testing.T, st *store.Memory, id, owner string) string {
	t.Helper()
	ir, err := st.Get(id, owner)
	if errors.Is(err, store.ErrNotFound) {
		return "gone"
	}
	if err != nil {
		t.Fatalf("reading %s back as %q: %v", id, owner, err)
	}
	for _, sum := range mustList(t, st, owner) {
		if sum.ID == id {
			return fmt.Sprintf("%s name=%q folder=%q labels=%v", ir, sum.Name, sum.Folder, sum.Labels)
		}
	}
	t.Fatalf("%s reads back for %q but List(%q) does not carry it", id, owner, owner)
	return ""
}

func mustCreateWF(t *testing.T, st *store.Memory, ir, name, owner string) string {
	t.Helper()
	id, err := st.Create([]byte(ir), name, "", owner)
	if err != nil {
		t.Fatalf("Create for %q: %v", owner, err)
	}
	return id
}

func TestWorkflowWritesAreOwnerScoped(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st}

	// Each body goes to bob's own row and then unchanged to alice's, so only the id differs.
	saveBody := `{"name":"taken by bob","folder":"bobs-folder","nodes":[],"edges":[]}`
	labelsBody := `{"labels":["taken-by-bob"]}`

	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		method  string
		body    string
		ok      int
		why     string
	}{
		{"PUT /api/workflows/{id}", s.updateWorkflow, http.MethodPut, saveBody, http.StatusOK,
			"the same body saved his own graph above, so the verification gate, both feature gates and catalog resolution are open for him, and none of them answers 404 anyway"},
		{"PUT /api/workflows/{id}/labels", s.setWorkflowLabels, http.MethodPut, labelsBody, http.StatusOK,
			"the same body relabelled his own row above, and the only other refusals here are a 403 from authorize and a 400 from the decode"},
		{"DELETE /api/workflows/{id}", s.deleteWorkflow, http.MethodDelete, "", http.StatusNoContent,
			"his own delete returned 204 above, and authorize is the only other refusal on the route, which cannot answer 404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A victim row per leg, so a leak in one cannot read as the not-found in the next.
			aliceRow := mustCreateWF(t, st, `{"a":1}`, "alice's graph", "alice")
			bobRow := mustCreateWF(t, st, `{"b":2}`, "bob's graph", "bob")

			// Fatal, and first: the refusal below means nothing unless bob's own write lands.
			bobBefore := wfRowState(t, st, bobRow, "bob")
			w := httptest.NewRecorder()
			tc.handler(w, wfReqAs(tc.method, "bob", bobRow, tc.body))
			if w.Code != tc.ok {
				t.Fatalf("bob writing his own workflow = %d %s, want %d; the refusal below would prove nothing", w.Code, w.Body.String(), tc.ok)
			}
			if got := wfRowState(t, st, bobRow, "bob"); got == bobBefore {
				t.Fatalf("the owner's own write reported %d and left the row at %s, so a refusal that changes nothing proves nothing", tc.ok, got)
			}

			before := wfRowState(t, st, aliceRow, "alice")
			if before == "gone" {
				t.Fatalf("alice's row is not there to be taken, so the refusal below is free")
			}
			w = httptest.NewRecorder()
			tc.handler(w, wfReqAs(tc.method, "bob", aliceRow, tc.body))
			if w.Code != http.StatusNotFound {
				t.Fatalf("bob writing alice's workflow = %d, want 404; %s", w.Code, tc.why)
			}
			if after := wfRowState(t, st, aliceRow, "alice"); after != before {
				t.Fatalf("bob was refused with 404 and wrote into alice's row anyway: %s became %s; %s", before, after, tc.why)
			}
		})
	}
}
