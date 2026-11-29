// The endpoint the two-step login screen asks before it knows what to draw. A team that
// has configured a domain but not enforced it still signs in with a password, so discover
// must not send those people to Google and strand them.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
)

func TestDiscoverNamesTheWayIn(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	s.Auth.Google = fakeOAuth{}
	ctx := context.Background()

	ask := func(email string) discoverResponse {
		t.Helper()
		w := do(t, s, http.MethodPost, "/api/auth/discover", `{"email":"`+email+`"}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("discover %s: status %d, body %s", email, w.Code, w.Body)
		}
		var got discoverResponse
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return got
	}

	if got := ask("nobody@example.com"); got.Method != "password" {
		t.Fatalf("an address at a domain nobody claims was sent to %q", got.Method)
	}

	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "alice@test", HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("save connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, "alice@test", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Configured and proved, but not enforced: these people still use a password.
	if got := ask("someone@acme.co.uk"); got.Method != "password" {
		t.Fatalf("a domain that is configured but unenforced was sent to %q, stranding everyone who still has a password", got.Method)
	}

	if err := as.SetSSOEnforced(ctx, "alice@test", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	got := ask("someone@acme.co.uk")
	if got.Method != "sso" || got.Provider != auth.ProviderGoogle {
		t.Fatalf("an enforced domain answered %+v", got)
	}
	// The domain is matched however it was typed, since the store keys it lowercased.
	if got := ask("Someone@ACME.co.uk"); got.Method != "sso" {
		t.Fatalf("the same address in another case answered %+v", got)
	}

	// Anything that is not an address falls back rather than erroring, so the screen always has a next step.
	for _, junk := range []string{"", "no-at-sign", "trailing@"} {
		if got := ask(junk); got.Method != "password" {
			t.Fatalf("%q answered %+v instead of falling back to a password box", junk, got)
		}
	}
}
