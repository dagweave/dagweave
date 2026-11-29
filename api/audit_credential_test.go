// The trail has to tell an assistant from a browser click even though both resolve to the same email: a token authenticates as the person who minted it. These cover the three cases the Actor column has to separate and the two refusals that can name a token. Reads are in audit_reads_test.go.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// mintNamed is mint with a name of the caller's choosing, because what the Actor
// column prints is the name and a fixture that calls every token "test" cannot
// tell a printed name from a hard-coded one.
func (f *v1Fixture) mintNamed(t *testing.T, session, name string, scopes ...string) apiTokenView {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "scopes": scopes})
	r := httptest.NewRequest(http.MethodPost, "/api/tokens", bytes.NewReader(body))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("mint %s: status %d body %s", name, w.Code, w.Body.String())
	}
	var v apiTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	return v
}

// sessionCreate is the same create through the cookie the browser sends. The
// canvas posts the graph rather than the document, which is what the public write
// compiles to before it delegates here, so both land in createWorkflow.
func (f *v1Fixture) sessionCreate(t *testing.T, cookie, doc string) {
	t.Helper()
	res := validateWorkflowDocument([]byte(doc))
	if !res.Valid {
		t.Fatalf("the fixture draft does not check out: %+v", res.Faults)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/workflows", bytes.NewReader(res.ir))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("session create = %d body %s", w.Code, w.Body.String())
	}
}

// allAudit is the owner's whole trail, for the counts that must not move.
func (f *v1Fixture) allAudit(t *testing.T, owner string) []store.AuditEvent {
	t.Helper()
	events, err := f.store.ListAudit(store.AuditFilter{OwnerID: owner})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	return events
}

// The same person, the same verb and the same email give two rows that must not
// read the same.
func TestATokenWriteAndAClickAreDifferentRows(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI deploy", scopeWorkflowsWrite)

	if w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}); w.Code != http.StatusOK {
		t.Fatalf("token create = %d body %s", w.Code, w.Body.String())
	}
	f.sessionCreate(t, sess, goodDraft)

	events := f.auditFor(t, uid, auditActionWorkflowCreate)
	if len(events) != 2 {
		t.Fatalf("workflow.create events = %d, want the token's and the click's", len(events))
	}
	// Newest first, so the click is index 0.
	click, byToken := events[0], events[1]

	if click.ActorEmail != byToken.ActorEmail || click.ActorEmail != "owner@test" {
		t.Fatalf("actor emails %q and %q, want both owner@test", click.ActorEmail, byToken.ActorEmail)
	}
	if byToken.ActorCredential != store.AuditCredentialToken {
		t.Errorf("the token's row says credential %q, want %q", byToken.ActorCredential, store.AuditCredentialToken)
	}
	if byToken.ActorTokenID != tok.ID {
		t.Errorf("the token's row names token %q, want %q", byToken.ActorTokenID, tok.ID)
	}
	if byToken.ActorTokenName != "CI deploy" {
		t.Errorf("the token's row names %q, want the token's own name", byToken.ActorTokenName)
	}
	if click.ActorCredential != store.AuditCredentialSession {
		t.Errorf("the click says credential %q, want %q", click.ActorCredential, store.AuditCredentialSession)
	}
	if click.ActorTokenID != "" || click.ActorTokenName != "" {
		t.Errorf("the click named a token: %q %q", click.ActorTokenID, click.ActorTokenName)
	}
}

// The Actor column shows a name, so the Actor filter has to take one back.
func TestTheActorFilterTakesBackWhatTheColumnShowed(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI deploy", scopeWorkflowsWrite)

	if w := f.postSave(tok.Token, "key-1", map[string]any{"workflow": goodDraft}); w.Code != http.StatusOK {
		t.Fatalf("token create = %d body %s", w.Code, w.Body.String())
	}
	f.sessionCreate(t, sess, goodDraft)

	for _, actor := range []string{"CI deploy", tok.ID} {
		got, err := f.store.ListAudit(store.AuditFilter{OwnerID: uid, Actor: actor})
		if err != nil {
			t.Fatalf("list audit by %q: %v", actor, err)
		}
		if len(got) != 1 || got[0].ActorTokenID != tok.ID {
			t.Fatalf("actor=%q returned %d rows, want only the token's", actor, len(got))
		}
	}
	// The email still reaches both, because the token's holder did act.
	byEmail, err := f.store.ListAudit(store.AuditFilter{OwnerID: uid, Actor: "owner@test", Action: auditActionWorkflowCreate})
	if err != nil {
		t.Fatalf("list audit by email: %v", err)
	}
	if len(byEmail) != 2 {
		t.Fatalf("actor=owner@test returned %d creates, want the token's and the click's", len(byEmail))
	}
}

// A refusal of an assistant's call names the token, not the person who minted it.
func TestTheScopeRefusalNamesTheToken(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "reader", scopeRunsRead)

	if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusForbidden {
		t.Fatalf("GET workflows = %d, want 403 on a token without the scope", w.Code)
	}
	events := f.auditFor(t, uid, auditActionAPITokenScope)
	if len(events) != 1 {
		t.Fatalf("apitoken.scope events = %d, want one", len(events))
	}
	if events[0].ActorCredential != store.AuditCredentialToken || events[0].ActorTokenName != "reader" {
		t.Fatalf("the refusal says %q / %q, want the token and its name", events[0].ActorCredential, events[0].ActorTokenName)
	}
}

// A token pinned to a team its owner has left was refused and written nowhere.
// It is an authorization decision about an identified caller, so the row must
// name an actor.
func TestATokenWhoseOwnerLeftTheTeamIsRecorded(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	uid, _ := f.user(t, "leaver@test")
	other, _ := f.user(t, "insider@test")

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	tokID, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
		UserID: uid, TeamID: other, Name: "team runner", TokenHash: hash, Scopes: []string{scopeWorkflowsRead},
	})
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	if w := f.get("/api/v1/workflows", plaintext); w.Code != http.StatusForbidden {
		t.Fatalf("GET workflows = %d, want 403 for a token pinned to a team its owner has left", w.Code)
	}
	events := f.auditFor(t, other, auditActionAPITokenTeam)
	if len(events) != 1 {
		t.Fatalf("apitoken.team events = %d, want one", len(events))
	}
	if events[0].ActorTokenID != tokID || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("the refusal is %+v, want a denial naming %s", events[0], tokID)
	}
	if events[0].ActorTokenName != "team runner" {
		t.Errorf("the refusal names %q, want the token's own name", events[0].ActorTokenName)
	}
}

// A cron tick has no request and no credential, so it must not pick one up. The column is what separates it from a click, and a blank there is correct.
func TestARowNobodySentCarriesNoCredential(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.auditCronFire(store.Trigger{OwnerID: "team-1", WorkflowID: "wf-1", ID: "trig-1"}, "run-1", nil)

	events := f.auditFor(t, "team-1", auditActionWorkflowRun)
	if len(events) != 1 {
		t.Fatalf("workflow.run events = %d, want the cron tick", len(events))
	}
	if events[0].ActorCredential != "" || events[0].ActorTokenID != "" {
		t.Fatalf("the cron tick claims credential %q token %q, want neither", events[0].ActorCredential, events[0].ActorTokenID)
	}
}
