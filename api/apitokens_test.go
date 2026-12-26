package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// sessionPost sends a cookie-authenticated POST, for refusals mint() would fatal on.
func (f *v1Fixture) sessionPost(path, session, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// del sends a session-authenticated DELETE.
func (f *v1Fixture) del(path, session string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodDelete, path, nil)
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// Reaching for a token that is not yours is refused, and the refusal is on the record.
func TestAPITokenRefusedRevokeIsAudited(t *testing.T) {
	f := newV1Fixture(t)
	_, mine := f.user(t, "mine@test")
	stranger, theirs := f.user(t, "theirs@test")
	tok := f.mint(t, mine, scopeRunsRead)

	if w := f.del("/api/tokens/"+tok.ID, theirs); w.Code != http.StatusNotFound {
		t.Fatalf("cross-user revoke = %d, want 404", w.Code)
	}

	ev := f.auditFor(t, stranger, auditActionAPITokenRevoke)
	if len(ev) != 1 {
		t.Fatalf("%s events for the stranger = %d, want the blocked attempt", auditActionAPITokenRevoke, len(ev))
	}
	if ev[0].Outcome != store.AuditOutcomeDenied {
		t.Errorf("outcome = %q, want %q", ev[0].Outcome, store.AuditOutcomeDenied)
	}
	if ev[0].ObjectType != "api_token" || ev[0].ObjectID != tok.ID {
		t.Errorf("object = %s/%s, want api_token/%s", ev[0].ObjectType, ev[0].ObjectID, tok.ID)
	}
	if detailsOf(t, ev[0])["reason"] != "not_owned" {
		t.Errorf("details = %s, want the refusal reason", ev[0].Details)
	}
	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("the token was killed by a stranger: status %d", w.Code)
	}
}

// A mint the server refuses is an attempt, so it belongs in the trail too.
func TestAPITokenRefusedMintIsAudited(t *testing.T) {
	cases := []struct {
		name, body, reason string
	}{
		{"unknown scope", `{"name":"t","scopes":["admin"]}`, "invalid_scope"},
		{"no scopes", `{"name":"t","scopes":[]}`, "invalid_scope"},
		{"expiry out of range", `{"name":"t","scopes":["runs:read"],"expiresInDays":9999}`, "invalid_expiry"},
		{"unparseable body", `not json`, "malformed_request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newV1Fixture(t)
			uid, sess := f.user(t, "owner@test")

			if w := f.sessionPost("/api/tokens", sess, tc.body); w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
			}

			ev := f.auditFor(t, uid, auditActionAPITokenCreate)
			if len(ev) != 1 {
				t.Fatalf("%s events = %d, want the refused attempt", auditActionAPITokenCreate, len(ev))
			}
			if ev[0].Outcome != store.AuditOutcomeDenied {
				t.Errorf("outcome = %q, want %q", ev[0].Outcome, store.AuditOutcomeDenied)
			}
			if got := detailsOf(t, ev[0])["reason"]; got != tc.reason {
				t.Errorf("reason = %v, want %q", got, tc.reason)
			}
			if stored, _ := f.auth.ListAPITokens(context.Background(), uid); len(stored) != 0 {
				t.Errorf("a refused mint stored %d tokens", len(stored))
			}
		})
	}
}

// Enumerating tokens is an action; the count is recorded, the rows are not.
func TestAPITokenListIsAudited(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	w := f.session("/api/tokens", sess)
	if w.Code != http.StatusOK {
		t.Fatalf("list status %d: %s", w.Code, w.Body.String())
	}

	ev := f.auditFor(t, uid, auditActionAPITokenList)
	if len(ev) != 1 || ev[0].Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("%s events = %+v, want one success", auditActionAPITokenList, ev)
	}
	if got := detailsOf(t, ev[0])["count"]; got != float64(1) {
		t.Errorf("count = %v, want 1", got)
	}
	if bytes.Contains(ev[0].Details, []byte(auth.APITokenPrefix)) {
		t.Errorf("the list audit detail leaked token material: %s", ev[0].Details)
	}
	if bytes.Contains(ev[0].Details, []byte(tok.ID)) {
		t.Errorf("the list audit detail enumerated the rows: %s", ev[0].Details)
	}
}

// The usage view reads the same counters /api/v1 charges, and reading is free.
func TestAPITokenUsageReportsBudgetWithoutSpendingIt(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	const calls = 3
	for i := 0; i < calls; i++ {
		if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
			t.Fatalf("call #%d = %d", i, w.Code)
		}
	}

	usage := f.usage(t, sess)
	if usage.WindowSeconds != 60 {
		t.Errorf("windowSeconds = %d, want 60", usage.WindowSeconds)
	}
	if usage.User.Limit != apiRateLimitDefault.user || usage.Team.Limit != apiRateLimitDefault.team {
		t.Fatalf("limits = user %d / team %d, want %d / %d",
			usage.User.Limit, usage.Team.Limit, apiRateLimitDefault.user, apiRateLimitDefault.team)
	}
	if usage.User.Remaining != apiRateLimitDefault.user-calls {
		t.Errorf("user remaining = %d, want %d", usage.User.Remaining, apiRateLimitDefault.user-calls)
	}
	if usage.Team.Remaining != apiRateLimitDefault.team-calls {
		t.Errorf("team remaining = %d, want %d", usage.Team.Remaining, apiRateLimitDefault.team-calls)
	}
	if usage.User.Reset == "" {
		t.Error("reset was not reported")
	}

	if again := f.usage(t, sess); again.User.Remaining != usage.User.Remaining {
		t.Fatalf("asking twice moved remaining from %d to %d; the view is charging itself",
			usage.User.Remaining, again.User.Remaining)
	}
	if w := f.get("/api/v1/workflows", tok.Token); w.Header().Get("X-RateLimit-Remaining") !=
		strconv.Itoa(apiRateLimitDefault.user-calls-1) {
		t.Errorf("the public API disagrees with the view: header %q", w.Header().Get("X-RateLimit-Remaining"))
	}

	ev := f.auditFor(t, uid, auditActionAPITokenUsage)
	// Two views inside the fold are one row, and it is a read, so "Changes only" hides it.
	if len(ev) != 1 || !ev[0].Read {
		t.Errorf("%s events = %+v, want one read row", auditActionAPITokenUsage, ev)
	}
}

// The usage reply is budget arithmetic and nothing else.
func TestAPITokenUsageCarriesNoTokenMaterial(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	w := f.session("/api/tokens/usage", sess)
	if w.Code != http.StatusOK {
		t.Fatalf("usage status %d: %s", w.Code, w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte(tok.Token)) {
		t.Fatal("the usage view replayed the plaintext")
	}
	if bytes.Contains(w.Body.Bytes(), []byte(auth.APITokenPrefix)) {
		t.Fatalf("the usage view carried token material: %s", w.Body.String())
	}
	stored, _ := f.auth.ListAPITokens(context.Background(), uid)
	if bytes.Contains(w.Body.Bytes(), []byte(stored[0].TokenHash)) {
		t.Fatal("the usage view leaked the storage hash")
	}
}

// usage reads the caller's live budget through the shipped route.
func (f *v1Fixture) usage(t *testing.T, session string) apiUsageView {
	t.Helper()
	w := f.session("/api/tokens/usage", session)
	if w.Code != http.StatusOK {
		t.Fatalf("usage status %d: %s", w.Code, w.Body.String())
	}
	var v apiUsageView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode usage: %v", err)
	}
	return v
}

// The web form asks for a name; the API does not, so scripts that mint without one keep working.
func TestPersonalTokenMayBeUnnamed(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	if w := f.sessionPost("/api/tokens", sess, `{"name":"  ","scopes":["runs:read"]}`); w.Code != http.StatusCreated {
		t.Fatalf("unnamed personal token = %d, want 201: %s", w.Code, w.Body.String())
	}
}
