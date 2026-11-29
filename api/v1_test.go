package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// v1Fixture is one server plus the two stores its tests reach into directly.
type v1Fixture struct {
	srv   *Server
	auth  *auth.MemoryStore
	store *store.Memory
}

// newV1Fixture builds an auth-on server carrying the whole public surface.
func newV1Fixture(t *testing.T) *v1Fixture {
	t.Helper()
	as := auth.NewMemoryStore()
	ws := store.NewMemory()
	s := &Server{
		Store:       ws,
		Runs:        ws,
		Audit:       ws,
		Connectors:  ws,
		Idempotency: ws,
		Triggers:    ws,
		Dispatcher:  NewDispatcher(),
		Auth:        &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
	}
	return &v1Fixture{srv: s, auth: as, store: ws}
}

// user creates an account and returns its id plus a live session token.
func (f *v1Fixture) user(t *testing.T, email string) (string, string) {
	t.Helper()
	seedUser(t, f.auth, email, "correct-horse")
	u, err := f.auth.UserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("lookup %s: %v", email, err)
	}
	sess, err := f.srv.Auth.Sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	return u.ID, sess
}

// mint calls the real POST /api/tokens so every test uses the shipped path.
func (f *v1Fixture) mint(t *testing.T, session string, scopes ...string) apiTokenView {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": "test", "scopes": scopes})
	r := httptest.NewRequest(http.MethodPost, "/api/tokens", bytes.NewReader(body))
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("mint token: status %d body %s", w.Code, w.Body.String())
	}
	var v apiTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	return v
}

// get issues a bearer-authenticated call against the public API.
func (f *v1Fixture) get(path, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// session issues the equivalent call through the cookie-authenticated UI route.
func (f *v1Fixture) session(path, cookie string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// seedRun stores one run owned by owner and returns its id.
func (f *v1Fixture) seedRun(t *testing.T, owner, phase string) string {
	t.Helper()
	id, err := f.store.CreateRun(store.Run{OwnerID: owner, WorkflowID: "wf-1", ConnectorID: "c1", Phase: phase})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	return id
}

// seedRunWithNode stores a run carrying one node and its log pointer.
func (f *v1Fixture) seedRunWithNode(t *testing.T, owner, nodeID string) string {
	t.Helper()
	return seedRun(t, f.store, owner, "wf-1", nodeID, "FAILED", "s3://logs/"+nodeID, nil)
}

// nodeLogsPath is the public log read for one node of one run.
func nodeLogsPath(prefix, runID, nodeID string) string {
	return prefix + "/runs/" + runID + "/nodes/" + nodeID + "/logs"
}

func TestAPITokenPlaintextShownOnceAndOnlyHashedStored(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	if tok.Token == "" {
		t.Fatal("create response carried no plaintext token")
	}
	if len(tok.Token) < len(auth.APITokenPrefix)+16 || tok.Token[:len(auth.APITokenPrefix)] != auth.APITokenPrefix {
		t.Fatalf("token %q does not carry the dwk_ prefix", tok.Token)
	}

	stored, err := f.auth.ListAPITokens(context.Background(), uid)
	if err != nil || len(stored) != 1 {
		t.Fatalf("ListAPITokens = %v, %v; want one row", stored, err)
	}
	if stored[0].TokenHash != auth.HashToken(tok.Token) {
		t.Error("stored hash does not match the plaintext hash")
	}
	if stored[0].TokenHash == tok.Token {
		t.Fatal("the plaintext token itself was persisted")
	}

	w := f.session("/api/tokens", sess)
	if bytes.Contains(w.Body.Bytes(), []byte(tok.Token)) {
		t.Fatal("the token list replayed the plaintext")
	}
	if bytes.Contains(w.Body.Bytes(), []byte(stored[0].TokenHash)) {
		t.Fatal("the token list leaked the storage hash")
	}
}

func TestV1ValidTokenReadsItsOwnData(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRun(t, uid, "Succeeded")
	tok := f.mint(t, sess, scopeRunsRead)

	w := f.get("/api/v1/runs", tok.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/runs = %d, body %s", w.Code, w.Body.String())
	}
	var runs []runSummary
	if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode runs: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != runID {
		t.Fatalf("runs = %+v, want the one seeded run", runs)
	}

	w = f.get("/api/v1/runs/"+runID, tok.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/runs/{id} = %d, body %s", w.Code, w.Body.String())
	}
	var detail runDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if detail.Phase != "Succeeded" {
		t.Fatalf("run phase = %q, want Succeeded", detail.Phase)
	}
}

// Delegating gives identical bodies; re-querying would not.
func TestV1MatchesTheSessionResponse(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.seedRun(t, uid, "Failed")
	tok := f.mint(t, sess, scopeRunsRead)

	viaSession := f.session("/api/runs", sess)
	viaToken := f.get("/api/v1/runs", tok.Token)
	if viaSession.Body.String() != viaToken.Body.String() {
		t.Fatalf("session body %s != token body %s", viaSession.Body.String(), viaToken.Body.String())
	}
}

func TestV1RevokedTokenIsRefusedImmediately(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.seedRun(t, uid, "Succeeded")
	tok := f.mint(t, sess, scopeRunsRead)

	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("pre-revocation status %d, want 200", w.Code)
	}

	r := httptest.NewRequest(http.MethodDelete, "/api/tokens/"+tok.ID, nil)
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke status %d, want 204", w.Code)
	}

	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusUnauthorized {
		t.Fatalf("post-revocation status %d, want 401", w.Code)
	}
}

func TestV1ExpiredTokenIsRefused(t *testing.T) {
	f := newV1Fixture(t)
	uid, _ := f.user(t, "owner@test")
	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	past := time.Now().Add(-time.Hour)
	if _, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
		UserID: uid, TeamID: uid, TokenHash: hash,
		Scopes: []string{scopeRunsRead}, ExpiresAt: &past,
	}); err != nil {
		t.Fatalf("create token: %v", err)
	}
	if w := f.get("/api/v1/runs", plaintext); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired token status %d, want 401", w.Code)
	}
}

func TestV1UnknownAndMissingTokensAreRefused(t *testing.T) {
	f := newV1Fixture(t)
	f.user(t, "owner@test")
	if w := f.get("/api/v1/runs", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no Authorization header: status %d, want 401", w.Code)
	}
	if w := f.get("/api/v1/runs", "dwk_not-a-real-token"); w.Code != http.StatusUnauthorized {
		t.Fatalf("forged token: status %d, want 401", w.Code)
	}
}

// A scope narrows below what its owner may do in the UI; it can never widen.
func TestV1ScopeOnlyNarrows(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.seedRun(t, uid, "Succeeded")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	if w := f.get("/api/v1/workflows", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("in-scope call = %d, want 200", w.Code)
	}
	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusForbidden {
		t.Fatalf("out-of-scope call = %d, want 403", w.Code)
	}
	if ui := f.session("/api/runs", sess); ui.Code != http.StatusOK {
		t.Fatalf("the same user reads runs in the UI = %d, want 200", ui.Code)
	}
}

// The owner a token resolves to is the team pinned at mint time, nothing wider.
func TestV1TokenCannotCrossATeamBoundary(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	mine, sess := f.user(t, "mine@test")
	theirs, _ := f.user(t, "theirs@test")

	f.seedRun(t, mine, "Succeeded")
	f.seedRun(t, theirs, "Succeeded")
	f.seedRun(t, theirs, "Failed")

	tok := f.mint(t, sess, scopeRunsRead)
	if tok.TeamID != mine {
		t.Fatalf("token pinned to %q, want the minting user's team %q", tok.TeamID, mine)
	}

	w := f.get("/api/v1/runs", tok.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	var runs []runSummary
	if err := json.Unmarshal(w.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("saw %d runs, want only the caller's 1", len(runs))
	}
}

// Repointing a token at a team the holder does not belong to buys nothing.
func TestV1TokenPinnedToAForeignTeamIsRefused(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.TeamsEnabled = true
	uid, _ := f.user(t, "outsider@test")
	other, _ := f.user(t, "insider@test")
	f.seedRun(t, other, "Succeeded")

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if _, err := f.auth.CreateAPIToken(context.Background(), auth.APIToken{
		UserID: uid, TeamID: other, TokenHash: hash, Scopes: []string{scopeRunsRead},
	}); err != nil {
		t.Fatalf("create token: %v", err)
	}
	if w := f.get("/api/v1/runs", plaintext); w.Code != http.StatusForbidden {
		t.Fatalf("foreign-team token status %d, want 403", w.Code)
	}
}

// The node-log read is the same body the UI gets, for a token that carries runs:logs.
func TestV1NodeLogsMatchesTheSessionResponse(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRunWithNode(t, uid, "n1")
	tok := f.mint(t, sess, scopeRunsLogs)

	viaToken := f.get(nodeLogsPath("/api/v1", runID, "n1"), tok.Token)
	if viaToken.Code != http.StatusOK {
		t.Fatalf("GET node logs = %d, body %s", viaToken.Code, viaToken.Body.String())
	}
	var res LogResult
	if err := json.Unmarshal(viaToken.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	if res.Kind != LogResultPointer || res.NodeID != "n1" {
		t.Fatalf("logs = %+v, want the n1 pointer", res)
	}
	viaSession := f.session(nodeLogsPath("/api", runID, "n1"), sess)
	if viaSession.Body.String() != viaToken.Body.String() {
		t.Fatalf("session body %s != token body %s", viaSession.Body.String(), viaToken.Body.String())
	}
}

// Auth, scope and ownership refuse the log read exactly as they refuse the run list.
func TestV1NodeLogsRefusesWithoutTokenScopeOrOwnership(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	other, _ := f.user(t, "stranger@test")
	runID := f.seedRunWithNode(t, uid, "n1")
	foreign := f.seedRunWithNode(t, other, "n1")

	if w := f.get(nodeLogsPath("/api/v1", runID, "n1"), ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no Authorization header = %d, want 401", w.Code)
	}
	if w := f.get(nodeLogsPath("/api/v1", runID, "n1"), "dwk_not-a-real-token"); w.Code != http.StatusUnauthorized {
		t.Fatalf("forged token = %d, want 401", w.Code)
	}

	wrongScope := f.mint(t, sess, scopeWorkflowsRead)
	if w := f.get(nodeLogsPath("/api/v1", runID, "n1"), wrongScope.Token); w.Code != http.StatusForbidden {
		t.Fatalf("token without runs:logs = %d, want 403", w.Code)
	}
	// The run list is open to this one, and the lines a step printed are not the same read.
	readOnly := f.mint(t, sess, scopeRunsRead)
	if w := f.get("/api/v1/runs", readOnly.Token); w.Code != http.StatusOK {
		t.Fatalf("runs:read on the run list = %d, want 200; the refusal below would prove nothing", w.Code)
	}
	if w := f.get(nodeLogsPath("/api/v1", runID, "n1"), readOnly.Token); w.Code != http.StatusForbidden {
		t.Fatalf("runs:read on the node logs = %d, want 403", w.Code)
	}

	tok := f.mint(t, sess, scopeRunsLogs)
	// Another owner's run is indistinguishable from one that does not exist.
	if w := f.get(nodeLogsPath("/api/v1", foreign, "n1"), tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("foreign run = %d, want 404", w.Code)
	}
	if w := f.get(nodeLogsPath("/api/v1", "no-such-run", "n1"), tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("unknown run = %d, want 404", w.Code)
	}
}

// The workflow read hands back the very document the builder loads, for a token carrying workflows:read.
func TestV1GetWorkflowMatchesTheSessionResponse(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	id := f.workflow(t, uid, "nightly etl")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	viaToken := f.get("/api/v1/workflows/"+id, tok.Token)
	if viaToken.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/workflows/{id} = %d, body %s", viaToken.Code, viaToken.Body.String())
	}
	viaSession := f.session("/api/workflows/"+id, sess)
	if viaSession.Code != http.StatusOK {
		t.Fatalf("the same read in the UI = %d, body %s", viaSession.Code, viaSession.Body.String())
	}
	if viaSession.Body.String() != viaToken.Body.String() {
		t.Fatalf("session body %s != token body %s", viaSession.Body.String(), viaToken.Body.String())
	}
	// Two empty bodies compare equal, and a drift check reading nothing is the failure it must catch.
	if !bytes.Contains(viaToken.Body.Bytes(), []byte(`"nightly etl"`)) {
		t.Fatalf("the read answered %s, which is not the stored document", viaToken.Body.String())
	}
}

// Auth, scope and ownership refuse the workflow read exactly as they refuse the node logs.
func TestV1GetWorkflowRefusesWithoutTokenScopeOrOwnership(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	other, _ := f.user(t, "stranger@test")
	id := f.workflow(t, uid, "mine")
	foreign := f.workflow(t, other, "theirs")

	if w := f.get("/api/v1/workflows/"+id, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("no Authorization header = %d, want 401", w.Code)
	}
	if w := f.get("/api/v1/workflows/"+id, "dwk_not-a-real-token"); w.Code != http.StatusUnauthorized {
		t.Fatalf("forged token = %d, want 401", w.Code)
	}

	wrongScope := f.mint(t, sess, scopeRunsRead)
	if w := f.get("/api/v1/runs", wrongScope.Token); w.Code != http.StatusOK {
		t.Fatalf("runs:read on the run list = %d, want 200; the refusal below would prove nothing", w.Code)
	}
	if w := f.get("/api/v1/workflows/"+id, wrongScope.Token); w.Code != http.StatusForbidden {
		t.Fatalf("token without workflows:read = %d, want 403", w.Code)
	}
	// Overwriting a workflow was never permission to read one, which is the shape of the hole this closes.
	writeOnly := f.mint(t, sess, scopeWorkflowsWrite)
	if w := f.get("/api/v1/workflows/"+id, writeOnly.Token); w.Code != http.StatusForbidden {
		t.Fatalf("token carrying only workflows:write = %d, want 403", w.Code)
	}

	tok := f.mint(t, sess, scopeWorkflowsRead)
	// Another team's workflow is indistinguishable from one that was never there.
	if w := f.get("/api/v1/workflows/"+foreign, tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("another owner's workflow = %d, want 404", w.Code)
	}
	if w := f.get("/api/v1/workflows/no-such-workflow", tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("unknown workflow = %d, want 404", w.Code)
	}
}

// A team reads its own run records, and the API, the UI and the run list all agree on that.
func TestV1RunHistoryReadsAgree(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	runID := f.seedRunWithNode(t, uid, "n1")
	tok := f.mint(t, sess, scopeRunsRead, scopeRunsLogs)
	path := nodeLogsPath("/api/v1", runID, "n1")

	w := f.get(path, tok.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("node logs = %d, want 200", w.Code)
	}
	if runs := f.get("/api/v1/runs", tok.Token); runs.Code != w.Code {
		t.Fatalf("the run list answered %d but its logs %d; the two must not diverge", runs.Code, w.Code)
	}
	if ui := f.session(nodeLogsPath("/api", runID, "n1"), sess); ui.Code != w.Code {
		t.Fatalf("UI status %d != API status %d; the two gates have drifted", ui.Code, w.Code)
	}
}

func TestV1RateLimiterLimitsAndReportsUsage(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "free@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	perUser := apiRateLimitDefault.user
	for i := 0; i < perUser; i++ {
		w := f.get("/api/v1/workflows", tok.Token)
		if w.Code != http.StatusOK {
			t.Fatalf("call #%d = %d, want 200 (under the cap)", i, w.Code)
		}
		if got := w.Header().Get("X-RateLimit-Limit"); got != strconv.Itoa(perUser) {
			t.Fatalf("X-RateLimit-Limit = %q, want %d", got, perUser)
		}
		want := strconv.Itoa(perUser - i - 1)
		if got := w.Header().Get("X-RateLimit-Remaining"); got != want {
			t.Fatalf("call #%d X-RateLimit-Remaining = %q, want %q", i, got, want)
		}
		if w.Header().Get("X-RateLimit-Reset") == "" {
			t.Fatal("X-RateLimit-Reset was not set")
		}
	}

	w := f.get("/api/v1/workflows", tok.Token)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("call over the cap = %d, want 429", w.Code)
	}
	if w.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Fatalf("over-cap remaining = %q, want 0", w.Header().Get("X-RateLimit-Remaining"))
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("Retry-After was not set on the 429")
	}
}

// The per-user cap sits under the team ceiling, so one member cannot spend it all.
func TestAPIRateTeamCeilingBindsBeforeTheUserCap(t *testing.T) {
	s := &Server{Auth: &Auth{Store: auth.NewMemoryStore()}}
	ctx := context.Background()
	now := time.Now()
	for i := 0; i < apiRateLimitDefault.team; i++ {
		if _, err := s.chargeAPIRate(ctx, "u"+strconv.Itoa(i), "team", now); err != nil {
			t.Fatalf("charge #%d: %v", i, err)
		}
	}
	st, err := s.chargeAPIRate(ctx, "fresh-user", "team", now)
	if err != nil {
		t.Fatalf("charge past the ceiling: %v", err)
	}
	if st.allowed {
		t.Fatal("a fresh user was served past the exhausted team ceiling")
	}
	if st.limit != apiRateLimitDefault.team {
		t.Fatalf("reported limit %d, want the binding team ceiling %d", st.limit, apiRateLimitDefault.team)
	}
}

func TestAPITokenScopeValidation(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	for _, scopes := range [][]string{nil, {}, {"runs:delete"}, {"admin"}} {
		body, _ := json.Marshal(map[string]any{"name": "t", "scopes": scopes})
		r := httptest.NewRequest(http.MethodPost, "/api/tokens", bytes.NewReader(body))
		r.Header.Set(csrfHeader, "1")
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
		w := httptest.NewRecorder()
		f.srv.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("scopes %v: status %d, want 400", scopes, w.Code)
		}
	}
}

func TestAPITokenRevokeIsScopedToItsOwner(t *testing.T) {
	f := newV1Fixture(t)
	_, mine := f.user(t, "mine@test")
	_, theirs := f.user(t, "theirs@test")
	tok := f.mint(t, mine, scopeRunsRead)

	r := httptest.NewRequest(http.MethodDelete, "/api/tokens/"+tok.ID, nil)
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: theirs})
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-user revoke = %d, want 404", w.Code)
	}
	if w := f.get("/api/v1/runs", tok.Token); w.Code != http.StatusOK {
		t.Fatalf("the token was killed by a stranger: status %d", w.Code)
	}
}

func TestAPITokenCreateIsAudited(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.mint(t, sess, scopeRunsRead)

	events, err := f.store.ListAudit(store.AuditFilter{OwnerID: uid, Action: auditActionAPITokenCreate})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("apitoken.create events = %d, want 1", len(events))
	}
	if bytes.Contains(events[0].Details, []byte(auth.APITokenPrefix)) {
		t.Fatal("the audit detail leaked the token plaintext")
	}
}
