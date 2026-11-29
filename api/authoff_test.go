package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// TestAuthOffSingleTenant locks the single-owner contract: with no Auth configured, the
// otherwise-protected workflow routes are public (no session needed) and everything belongs to
// one global owner, while the auth routes are not registered at all.
func TestAuthOffSingleTenant(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	// A protected route works with no session cookie.
	body := `{"name":"wf","nodes":[],"edges":[]}`
	resp, err := http.Post(srv.URL+"/api/workflows", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create status %d, want 200 with auth off", resp.StatusCode)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	resp.Body.Close()
	if created.ID == "" {
		t.Fatal("no workflow id returned")
	}

	// The global owner sees it back: one owner.
	list, err := http.Get(srv.URL + "/api/workflows")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var summaries []map[string]any
	if err := json.NewDecoder(list.Body).Decode(&summaries); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	list.Body.Close()
	if len(summaries) != 1 {
		t.Fatalf("list len %d, want 1", len(summaries))
	}

	// No auth routes exist when auth is off.
	me, err := http.Get(srv.URL + "/api/auth/me")
	if err != nil {
		t.Fatalf("me: %v", err)
	}
	me.Body.Close()
	if me.StatusCode != http.StatusNotFound {
		t.Fatalf("/api/auth/me status %d, want 404 with auth off", me.StatusCode)
	}
}
