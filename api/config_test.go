package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

func getConfig(t *testing.T, srv *httptest.Server) map[string]bool {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	defer resp.Body.Close()
	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// The flags only; oidcName is a label.
	cfg := map[string]bool{}
	for k, v := range raw {
		if b, ok := v.(bool); ok {
			cfg[k] = b
		}
	}
	return cfg
}

// TestConfigEndpoint checks the frontend feature flags: off with no Auth, and
// both on when auth and GitHub OAuth are configured.
func TestConfigEndpoint(t *testing.T) {
	off := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer off.Close()
	if cfg := getConfig(t, off); cfg["authEnabled"] || cfg["githubOAuth"] {
		t.Fatalf("auth off: got %v, want both false", cfg)
	}

	as := auth.NewMemoryStore()
	on := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
			GitHub:   fakeOAuth{},
		},
	}).Handler())
	defer on.Close()
	if cfg := getConfig(t, on); !cfg["authEnabled"] || !cfg["githubOAuth"] {
		t.Fatalf("auth+github: got %v, want both true", cfg)
	}
}
