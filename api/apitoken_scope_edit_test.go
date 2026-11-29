package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// patchScopes sends the session PATCH the token screen sends.
func (f *v1Fixture) patchScopes(path, session string, scopes ...string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"scopes": scopes})
	return f.sessionWrite(http.MethodPatch, path, session, string(body))
}

func (f *v1Fixture) storedScopes(t *testing.T, id string) []string {
	t.Helper()
	tok, err := f.auth.APITokenByID(context.Background(), id)
	if err != nil {
		t.Fatalf("APITokenByID(%s): %v", id, err)
	}
	return tok.Scopes
}

// A token already in every client gains git:read and git:write, and its very next call has them. Then it loses them just as fast.
func TestAPITokenScopesChangeInPlace(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	if w := f.get("/api/v1/git/status", tok.Token); w.Code != http.StatusForbidden {
		t.Fatalf("git status before the edit = %d, want 403", w.Code)
	}

	w := f.patchScopes("/api/tokens/"+tok.ID, sess, scopeRunsRead, "GIT:READ", scopeGitWrite, scopeGitRead)
	if w.Code != http.StatusOK {
		t.Fatalf("widen = %d %s", w.Code, w.Body.String())
	}
	var got apiTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []string{scopeRunsRead, scopeGitRead, scopeGitWrite}
	if got.ID != tok.ID || got.Name != tok.Name || !slices.Equal(got.Scopes, want) {
		t.Fatalf("reply = %+v, want the same token with %v, normalised as a mint normalises", got, want)
	}
	if got.Token != "" || strings.Contains(w.Body.String(), auth.APITokenPrefix) {
		t.Fatalf("the edit reply carried token material: %s", w.Body.String())
	}

	if w := f.get("/api/v1/git/status", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("git status on the next call = %d, want 200: the new scope has to bite without a new token", w.Code)
	}

	if w := f.patchScopes("/api/tokens/"+tok.ID, sess, scopeGitRead); w.Code != http.StatusOK {
		t.Fatalf("narrow = %d %s", w.Code, w.Body.String())
	}
	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusForbidden {
		t.Fatalf("runs after narrowing to git:read = %d, want 403", w.Code)
	}

	ev := f.auditFor(t, uid, auditActionAPITokenUpdate)
	if len(ev) != 2 {
		t.Fatalf("%s events = %d, want one per edit", auditActionAPITokenUpdate, len(ev))
	}
	var widen map[string]any
	for _, e := range ev {
		if e.Outcome != store.AuditOutcomeSuccess || e.ObjectType != "api_token" || e.ObjectID != tok.ID {
			t.Fatalf("event = %+v, want a success on api_token/%s", e, tok.ID)
		}
		if d := detailsOf(t, e); len(d["scopes"].([]any)) == 3 {
			widen = d
		}
	}
	if widen == nil || len(widen["previousScopes"].([]any)) != 1 || widen["previousScopes"].([]any)[0] != scopeRunsRead {
		t.Fatalf("the widening event = %v, want both the old and the new scopes", widen)
	}
}

func TestAPITokenScopeEditRefusals(t *testing.T) {
	f := newV1Fixture(t)
	_, mine := f.user(t, "mine@test")
	stranger, theirs := f.user(t, "theirs@test")
	tok := f.mint(t, mine, scopeRunsRead)

	t.Run("another user gets 404 and the attempt is on record", func(t *testing.T) {
		if w := f.patchScopes("/api/tokens/"+tok.ID, theirs, scopeTeamWrite); w.Code != http.StatusNotFound {
			t.Fatalf("cross-user edit = %d, want 404", w.Code)
		}
		ev := f.auditFor(t, stranger, auditActionAPITokenUpdate)
		if len(ev) != 1 || ev[0].Outcome != store.AuditOutcomeDenied || ev[0].ObjectID != tok.ID ||
			detailsOf(t, ev[0])["reason"] != "not_owned" {
			t.Fatalf("the stranger's events = %+v, want one denial naming the token", ev)
		}
	})

	for _, tc := range []struct{ name, body, reason string }{
		{"unknown scope", `{"scopes":["admin"]}`, "invalid_scope"},
		{"no scopes", `{"scopes":[]}`, "invalid_scope"},
		{"an undeclared field", `{"scopes":["runs:read"],"name":"x"}`, "malformed_request"},
		{"unparseable body", `not json`, "malformed_request"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := f.sessionWrite(http.MethodPatch, "/api/tokens/"+tok.ID, mine, tc.body); w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
			}
		})
	}

	// A token may never change a token, its own least of all.
	t.Run("a bearer token cannot reach it", func(t *testing.T) {
		for _, path := range []string{"/api/tokens/" + tok.ID, "/api/tokens/team/" + tok.ID} {
			r := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"scopes":["team:write"]}`))
			r.Header.Set("Authorization", "Bearer "+tok.Token)
			r.Header.Set(csrfHeader, "1")
			w := httptest.NewRecorder()
			f.srv.Handler().ServeHTTP(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("PATCH %s with a bearer = %d, want 401", path, w.Code)
			}
		}
	})

	t.Run("a revoked token is refused", func(t *testing.T) {
		if w := f.del("/api/tokens/"+tok.ID, mine); w.Code != http.StatusNoContent {
			t.Fatalf("revoke = %d", w.Code)
		}
		if w := f.patchScopes("/api/tokens/"+tok.ID, mine, scopeRunsRead, scopeRunsWrite); w.Code != http.StatusNotFound {
			t.Fatalf("edit after revoke = %d, want 404", w.Code)
		}
	})

	if got := f.storedScopes(t, tok.ID); !slices.Equal(got, []string{scopeRunsRead}) {
		t.Fatalf("after every refusal the token carries %v, want [runs:read]", got)
	}
}

// Owners and Admins edit team tokens. An Editor cannot, and neither route reaches
// the other kind of token.
func TestTeamTokenScopesChangeInPlace(t *testing.T) {
	f := newTeamTokenFixture(t)
	editorID, editorSess := f.user(t, "editor@acme.test")
	f.join(t, editorID, editorSess, auth.RoleEditor)
	tok := f.mintTeam(t, f.ownerSess, "mcp", scopeWorkflowsRead)
	personal := f.mint(t, f.ownerSess, scopeWorkflowsRead)

	if w := f.get("/api/v1/git/status", tok.Token); w.Code != http.StatusForbidden {
		t.Fatalf("git status before the edit = %d, want 403", w.Code)
	}
	if w := f.patchScopes("/api/tokens/team/"+tok.ID, editorSess, scopeGitRead); w.Code != http.StatusForbidden {
		t.Fatalf("edit as an Editor = %d, want 403", w.Code)
	}
	if w := f.patchScopes("/api/tokens/"+tok.ID, f.ownerSess, scopeGitRead); w.Code != http.StatusNotFound {
		t.Fatalf("personal edit of a team token = %d, want 404", w.Code)
	}
	if w := f.patchScopes("/api/tokens/team/"+personal.ID, f.ownerSess, scopeGitRead); w.Code != http.StatusNotFound {
		t.Fatalf("team edit of a personal token = %d, want 404", w.Code)
	}

	w := f.patchScopes("/api/tokens/team/"+tok.ID, f.ownerSess, scopeWorkflowsRead, scopeGitRead, scopeGitWrite)
	if w.Code != http.StatusOK {
		t.Fatalf("widen = %d %s", w.Code, w.Body.String())
	}
	var got teamTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.ID != tok.ID || got.Kind != auth.APITokenKindTeam || got.CreatedByEmail != "owner@acme.test" ||
		!slices.Equal(got.Scopes, []string{scopeWorkflowsRead, scopeGitRead, scopeGitWrite}) || got.Token != "" {
		t.Fatalf("reply = %+v, want the team token as the list shows it, with the new scopes", got)
	}
	if w := f.get("/api/v1/git/status", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("git status on the next call = %d, want 200", w.Code)
	}
	var outcomes []string
	for _, e := range f.auditFor(t, testTeam, auditActionAPITokenUpdate) {
		if e.ActorUserID != f.ownerID {
			t.Fatalf("event %+v, want every edit here to be the owner's", e)
		}
		outcomes = append(outcomes, e.Outcome)
	}
	slices.Sort(outcomes)
	if want := []string{store.AuditOutcomeDenied, store.AuditOutcomeDenied, store.AuditOutcomeSuccess}; !slices.Equal(outcomes, want) {
		t.Fatalf("%s outcomes = %v, want the two cross-kind refusals and the one edit", auditActionAPITokenUpdate, outcomes)
	}

	if w := f.call(http.MethodDelete, "/api/tokens/team/"+tok.ID, f.ownerSess, nil); w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d", w.Code)
	}
	if w := f.patchScopes("/api/tokens/team/"+tok.ID, f.ownerSess, scopeWorkflowsRead); w.Code != http.StatusNotFound {
		t.Fatalf("edit after revoke = %d, want 404", w.Code)
	}
}
