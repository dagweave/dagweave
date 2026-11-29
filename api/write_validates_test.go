// What a caller who PUTs a document nobody can draw gets back. Both write paths funnel through two calls: createOwnedWorkflow for POST, duplicate, bulk import, git and cluster import, v1 and MCP, and updateWorkflow for PUT. The check sits in those two, not inside Store.Create and Store.Update, so no implementation under the store can change the answer and NewMemory is the whole test.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The exact body authz_test.go PUTs, which the store takes and hands back.
const wasAccepted = `{"name":"w2"}`

func TestUpdateRefusesADocumentTheSchemaDoesNotKnow(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"w","nodes":[],"edges":[]}`), "w", "", "u1")
	s := &Server{Store: st}

	w := httptest.NewRecorder()
	r := reqAs(http.MethodPut, wasAccepted, "u1")
	r.SetPathValue("id", id)
	s.updateWorkflow(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("PUT of %s = %d, want 400; this body was stored and served back before", wasAccepted, w.Code)
	}
	var body struct {
		Error  string `json:"error"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("refusal is not JSON (%q): %v", w.Body, err)
	}
	if !strings.Contains(body.Error, "Nothing was saved") || strings.Contains(body.Error, "schema") {
		t.Errorf("refusal %q does not say plainly that nothing was saved", body.Error)
	}
	// A caller told only that it failed has to guess which of forty nodes did it.
	for _, want := range []string{"nodes", "edges", "wasn't saved"} {
		if !strings.Contains(body.Detail, want) {
			t.Errorf("refusal %q does not mention %q, so it does not say what is wrong", body.Error, want)
		}
	}

	got, err := st.Get(id, "u1")
	if err != nil {
		t.Fatalf("Get after a refused PUT: %v", err)
	}
	if strings.Contains(string(got), `"w2"`) {
		t.Fatalf("the refusal said nothing was stored and the row now reads %s", got)
	}
}

func TestCreateRefusesTheSameDocument(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAs(http.MethodPost, wasAccepted, "u1"))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST of %s = %d, want 400", wasAccepted, w.Code)
	}
	if !strings.Contains(w.Body.String(), "doesn't match the schema") {
		t.Errorf("refusal %q does not say the document is the problem", w.Body)
	}

	// The bulk importer reports this per item rather than as one status, so the tag has to reach it.
	_, err := s.createOwnedWorkflow(reqAs(http.MethodPost, wasAccepted, "u1"), "u1", []byte(wasAccepted), "w")
	var blocked *createBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("createOwnedWorkflow returned %v, want a *createBlockedError", err)
	}
	if blocked.code != invalidIRCode {
		t.Errorf("blocked with code %q, want %q", blocked.code, invalidIRCode)
	}
}

// Without this the pair above passes on a write path that refuses everything.
func TestTheWritePathsStillTakeARealDocument(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		why  string
	}{
		{"a plain workflow", `{"name":"w","nodes":[],"edges":[],"settings":{"namespace":"argo"}}`,
			"the shape the canvas saves on every autosave"},
		{"one that has been filed", `{"name":"w","folder":"pipelines","nodes":[],"edges":[]}`,
			"Move to folder writes folder into the body, so a gate that refused it would refuse every filed workflow in the store"},
		{"one carrying the canvas trigger hint", `{"name":"w","nodes":[],"edges":[],"trigger":{"kind":"manual","position":{"x":0,"y":0}}}`,
			"a top-level key the canvas owns and the Go structs do not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{Store: store.NewMemory()}
			w := httptest.NewRecorder()
			s.createWorkflow(w, reqAs(http.MethodPost, tc.body, "u1"))
			if w.Code != http.StatusOK {
				t.Fatalf("POST = %d %s, want 200; %s", w.Code, w.Body, tc.why)
			}
		})
	}
}

// A node is where a hand-written document goes wrong, and the pointer is the only way back to it.
func TestARefusalNamesWhereInTheDocument(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	w := httptest.NewRecorder()
	s.createWorkflow(w, reqAs(http.MethodPost,
		`{"name":"w","edges":[],"nodes":[{"id":"n1","typeId":"run-container","config":{},"when":7}]}`, "u1"))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST with a numeric when = %d, want 400", w.Code)
	}
	if !strings.Contains(w.Body.String(), "/nodes/0/when") {
		t.Fatalf("refusal %q does not locate the fault, so the author has to find it by eye", w.Body)
	}
}
