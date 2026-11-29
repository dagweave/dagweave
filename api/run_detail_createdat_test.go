package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// A run that has not started has no startedAt, so createdAt is the only clock it
// has. The detail endpoint carries it like the list endpoint, so the viewer can
// say something about a run sitting at PENDING.
func TestRunDetailCarriesCreatedAt(t *testing.T) {
	s, _, _, _, run := adoptedRunsServer(t, "u1", auth.RoleAdmin)

	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", "u1")
	r.SetPathValue("id", run.ID)
	s.getRun(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/{id} status %d, body %s", w.Code, w.Body)
	}

	// Decoded as a bare map to check the wire shape, not the Go struct.
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	created, ok := got["createdAt"]
	if !ok {
		t.Fatalf("no createdAt on the run detail; keys are %v", keysOf(got))
	}
	if s, _ := created.(string); s == "" || s[:2] != "20" {
		t.Fatalf("createdAt = %v, want an RFC3339 stamp", created)
	}
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
