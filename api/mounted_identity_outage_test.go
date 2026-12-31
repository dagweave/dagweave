// A store that couldn't say who is asking hasn't said they are nobody. Each test
// here fails one read that identifies the caller and wants a 503 whose body names
// nothing about the store, beside the same request with the thing really absent,
// which keeps the refusal and the bytes it always had. The last test reads the mux,
// so a route mounted later is held to this without anyone adding a row.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// signInRefusal is the 401 body every refusal on these paths sends, byte for byte.
const signInRefusal = "{\"error\":\"unauthorized\"}\n"

// identityOutage is a MemoryStore whose named reads answer driverOutage instead of reading.
type identityOutage struct {
	*auth.MemoryStore
	fail map[string]bool
	// onlyUser narrows a failing UserByID or GetMembership to one account.
	onlyUser string
}

func (o identityOutage) down(read string) error {
	if o.fail[read] {
		return driverOutage
	}
	return nil
}

func (o identityOutage) UserByEmail(ctx context.Context, email string) (auth.User, error) {
	if err := o.down("UserByEmail"); err != nil {
		return auth.User{}, err
	}
	return o.MemoryStore.UserByEmail(ctx, email)
}

func (o identityOutage) UserByID(ctx context.Context, id string) (auth.User, error) {
	if err := o.down("UserByID"); err != nil && (o.onlyUser == "" || o.onlyUser == id) {
		return auth.User{}, err
	}
	return o.MemoryStore.UserByID(ctx, id)
}

func (o identityOutage) SessionByTokenHash(ctx context.Context, hash string) (auth.Session, error) {
	if err := o.down("SessionByTokenHash"); err != nil {
		return auth.Session{}, err
	}
	return o.MemoryStore.SessionByTokenHash(ctx, hash)
}

func (o identityOutage) GetMembership(ctx context.Context, teamID, userID string) (auth.TeamMember, error) {
	if err := o.down("GetMembership"); err != nil && (o.onlyUser == "" || o.onlyUser == userID) {
		return auth.TeamMember{}, err
	}
	return o.MemoryStore.GetMembership(ctx, teamID, userID)
}

func (o identityOutage) APITokenByHash(ctx context.Context, hash string) (auth.APIToken, error) {
	if err := o.down("APITokenByHash"); err != nil {
		return auth.APIToken{}, err
	}
	return o.MemoryStore.APITokenByHash(ctx, hash)
}

func (o identityOutage) MFATokenByHash(ctx context.Context, hash string) (auth.MFAToken, error) {
	if err := o.down("MFATokenByHash"); err != nil {
		return auth.MFAToken{}, err
	}
	return o.MemoryStore.MFATokenByHash(ctx, hash)
}

func (o identityOutage) TOTPSecret(ctx context.Context, userID string) (string, error) {
	if err := o.down("TOTPSecret"); err != nil {
		return "", err
	}
	return o.MemoryStore.TOTPSecret(ctx, userID)
}

func (o identityOutage) WebAuthnSession(ctx context.Context, key string) ([]byte, error) {
	if err := o.down("WebAuthnSession"); err != nil {
		return nil, err
	}
	return o.MemoryStore.WebAuthnSession(ctx, key)
}

func (o identityOutage) WebAuthnCredentialsByUser(ctx context.Context, userID string) ([]auth.WebAuthnCredential, error) {
	if err := o.down("WebAuthnCredentialsByUser"); err != nil {
		return nil, err
	}
	return o.MemoryStore.WebAuthnCredentialsByUser(ctx, userID)
}

func (o identityOutage) ConsumeToken(ctx context.Context, hash, kind string) (auth.UserToken, error) {
	if err := o.down("ConsumeToken"); err != nil {
		return auth.UserToken{}, err
	}
	return o.MemoryStore.ConsumeToken(ctx, hash, kind)
}

func (o identityOutage) TokenByHash(ctx context.Context, hash string) (auth.UserToken, error) {
	if err := o.down("TokenByHash"); err != nil {
		return auth.UserToken{}, err
	}
	return o.MemoryStore.TokenByHash(ctx, hash)
}

func (o identityOutage) SSOConnectionsInForceByDomain(ctx context.Context, domain string) ([]auth.SSOConnection, error) {
	if err := o.down("SSOConnectionsInForceByDomain"); err != nil {
		return nil, err
	}
	return o.MemoryStore.SSOConnectionsInForceByDomain(ctx, domain)
}

func (o identityOutage) ListTeamsForUser(ctx context.Context, userID string) ([]auth.Team, error) {
	if err := o.down("ListTeamsForUser"); err != nil {
		return nil, err
	}
	return o.MemoryStore.ListTeamsForUser(ctx, userID)
}

func (o identityOutage) FailedStepUps(ctx context.Context, userID string, window time.Duration) (int, error) {
	if err := o.down("FailedStepUps"); err != nil {
		return 0, err
	}
	return o.MemoryStore.FailedStepUps(ctx, userID, window)
}

func (o identityOutage) ChargeFailedStepUp(ctx context.Context, userID string, window time.Duration, max int) (int, bool, error) {
	if err := o.down("ChargeFailedStepUp"); err != nil {
		return 0, false, err
	}
	return o.MemoryStore.ChargeFailedStepUp(ctx, userID, window, max)
}

func (o identityOutage) IncMFATokenAttempts(ctx context.Context, hash string) (int, error) {
	if err := o.down("IncMFATokenAttempts"); err != nil {
		return 0, err
	}
	return o.MemoryStore.IncMFATokenAttempts(ctx, hash)
}

func (o identityOutage) InviteByHash(ctx context.Context, hash string) (auth.TeamInvite, error) {
	if err := o.down("InviteByHash"); err != nil {
		return auth.TeamInvite{}, err
	}
	return o.MemoryStore.InviteByHash(ctx, hash)
}

func (o identityOutage) GetTeam(ctx context.Context, id string) (auth.Team, error) {
	if err := o.down("GetTeam"); err != nil {
		return auth.Team{}, err
	}
	return o.MemoryStore.GetTeam(ctx, id)
}

// failIdentityReads points every auth seam on s at as with the named reads failing; naming none puts every read back.
func failIdentityReads(s *Server, as *auth.MemoryStore, onlyUser string, reads ...string) {
	o := identityOutage{MemoryStore: as, fail: map[string]bool{}, onlyUser: onlyUser}
	for _, read := range reads {
		o.fail[read] = true
	}
	s.Auth.Store = o
	s.Auth.Sessions = auth.NewSessions(o, 0)
	if s.Auth.MFAStore != nil {
		s.Auth.MFAStore = o
	}
	if s.Auth.Tokens != nil {
		s.Auth.Tokens = o
	}
}

// serveOn sends one request, with a deadline so a route that got past its gate cannot hang the run.
func serveOn(h http.Handler, method, target, body string, dress func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(csrfHeader, "1")
	if dress != nil {
		dress(r)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r.WithContext(ctx))
	return w
}

func sessionOn(token string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token}) }
}

func bearerOn(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

// wantSignInOutage wants a 503 carrying the sign-in sentence and none of the driver's words.
func wantSignInOutage(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("%s: %d %s, want 503", what, w.Code, w.Body)
		return
	}
	body := w.Body.String()
	if strings.Contains(body, driverOutage.Error()) || !strings.Contains(body, errSignInUnavailable.Error()) {
		t.Errorf("%s: the 503 said %s, want the sign-in sentence and none of the driver's words", what, body)
	}
}

// pendingTokenFor signs in with the password and returns the token the second factor is asked against.
func pendingTokenFor(t *testing.T, s *Server, email string) string {
	t.Helper()
	w := serveOn(s.Handler(), http.MethodPost, "/api/auth/login", fmt.Sprintf(`{"email":%q,"password":"correct-horse"}`, email), nil)
	var body struct {
		MFARequired  bool   `json:"mfaRequired"`
		PendingToken string `json:"pendingToken"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || !body.MFARequired || body.PendingToken == "" {
		t.Fatalf("password login for %s: %d %s, want a second factor asked for", email, w.Code, w.Body)
	}
	return body.PendingToken
}

// TestLoginTellsAnOutageFromAnAddressWithNoAccount covers an account read that
// cannot get a connection: it must not tell the owner their password is wrong,
// spend their per-address budget or file unknown_email against them.
func TestLoginTellsAnOutageFromAnAddressWithNoAccount(t *testing.T) {
	s, as, aud := auditAuthServer()
	seedUser(t, as, "known@test", "correct-horse")
	next := ipPool()
	login := func(email, password string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"email":%q,"password":%q}`, email, password)
		return serveOn(s.Handler(), http.MethodPost, "/api/auth/login", body, func(r *http.Request) { fromIP(r, next()) })
	}

	if w := login("known@test", "correct-horse"); w.Code != http.StatusOK {
		t.Fatalf("the right password with every read working: %d %s, want 200", w.Code, w.Body)
	}
	for _, c := range []struct{ name, email, password string }{
		{"an address with no account", "nobody@test", "whatever"},
		{"a wrong password", "known@test", "wrong-password"},
	} {
		if w := login(c.email, c.password); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
			t.Errorf("%s: %d %q, want the 401 %q it always sent", c.name, w.Code, w.Body, signInRefusal)
		}
	}

	failIdentityReads(s, as, "", "UserByEmail")
	// One more than the per-address burst, so an outage charged to the address leaves its next refusal a 429.
	for i := 0; i <= authBurst; i++ {
		wantSignInOutage(t, "login with the account read failing", login("known@test", "correct-horse"))
	}

	failIdentityReads(s, as, "")
	if w := login("known@test", "wrong-password"); w.Code != http.StatusUnauthorized {
		t.Errorf("a wrong password once the read works again: %d, want 401; anything else means the outage spent the address's budget", w.Code)
	}
	events, err := aud.ListAudit(store.AuditFilter{OwnerID: store.GlobalOwner})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, e := range events {
		if e.ActorEmail == "known@test" {
			t.Errorf("the outage filed %+v against an address that has an account", e)
		}
	}
}

// TestOpenRoutesThatReadASessionTellAnOutageFromNone covers routes mounted without
// the session gate that still read a session. A cookie naming no session keeps its
// old answer; a live one whose read fails gets a 503 instead of being served as a stranger.
func TestOpenRoutesThatReadASessionTellAnOutageFromNone(t *testing.T) {
	type fixture struct {
		s        *Server
		as       *auth.MemoryStore
		session  string
		onlyUser string
	}
	plain := func(t *testing.T) fixture {
		s := productionConfigServer(t)
		as := s.Auth.Store.(*auth.MemoryStore)
		u := mkTeamUser(t, as, "reader@test")
		token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
		if err != nil {
			t.Fatalf("Issue: %v", err)
		}
		return fixture{s: s, as: as, session: token}
	}
	impersonated := func(t *testing.T) fixture {
		s := productionConfigServer(t)
		as := s.Auth.Store.(*auth.MemoryStore)
		target := mkTeamUser(t, as, "target@test")
		admin := mkTeamUser(t, as, "admin@test")
		token, err := s.Auth.Sessions.IssueImpersonation(context.Background(), target.ID, admin.ID, time.Hour)
		if err != nil {
			t.Fatalf("IssueImpersonation: %v", err)
		}
		return fixture{s: s, as: as, session: token, onlyUser: admin.ID}
	}
	pinned := func(t *testing.T) fixture {
		s, as, _, editor := compileRegistryServer(t)
		return fixture{s: s, as: as, session: pinnedSession(t, s, as, editor)}
	}

	rows := []struct {
		name         string
		build        func(*testing.T) fixture
		method, path string
		body         string
		reads        []string
		works, miss  int
	}{
		{"GET /api/auth/me", plain, http.MethodGet, "/api/auth/me", "", []string{"SessionByTokenHash", "UserByID"}, http.StatusOK, http.StatusUnauthorized},
		{"GET /api/auth/me as an impersonator", impersonated, http.MethodGet, "/api/auth/me", "", []string{"UserByID"}, http.StatusOK, http.StatusUnauthorized},
		{"POST /api/compile?mode=registry", pinned, http.MethodPost, "/api/compile?mode=registry", registryCompileIR, []string{"SessionByTokenHash", "UserByID", "GetMembership"}, http.StatusOK, http.StatusUnauthorized},
		{"POST /api/auth/password/reset-request", plain, http.MethodPost, "/api/auth/password/reset-request", `{"email":"someone@test"}`, []string{"SessionByTokenHash"}, http.StatusOK, http.StatusOK},
	}
	for _, row := range rows {
		for _, read := range row.reads {
			t.Run(row.name+" with "+read+" failing", func(t *testing.T) {
				f := row.build(t)
				if w := serveOn(f.s.Handler(), row.method, row.path, row.body, sessionOn(f.session)); w.Code != row.works {
					t.Fatalf("with every read working: %d %s, want %d", w.Code, w.Body, row.works)
				}
				miss := serveOn(f.s.Handler(), row.method, row.path, row.body, sessionOn("no-such-session"))
				if miss.Code != row.miss || (row.miss == http.StatusUnauthorized && miss.Body.String() != signInRefusal) {
					t.Errorf("a cookie naming no session: %d %q, want the %d it always got", miss.Code, miss.Body, row.miss)
				}
				failIdentityReads(f.s, f.as, f.onlyUser, read)
				wantSignInOutage(t, row.name, serveOn(f.s.Handler(), row.method, row.path, row.body, sessionOn(f.session)))
			})
		}
	}
}

// TestHandlersThatReadTheSessionAgainTellAnOutageFromNone drives the handlers that
// read the session a second time behind the gate, where the first read can succeed
// and the second fail.
func TestHandlersThatReadTheSessionAgainTellAnOutageFromNone(t *testing.T) {
	s := productionConfigServer(t)
	as := s.Auth.Store.(*auth.MemoryStore)
	u := mkTeamUser(t, as, "reader@test")
	token, err := s.Auth.Sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	for name, handler := range map[string]http.HandlerFunc{
		"listTeams":               s.listTeams,
		"stopImpersonation":       s.stopImpersonation,
		"startImpersonation":      s.startImpersonation,
		"impersonatePasskeyBegin": s.impersonatePasskeyBegin,
	} {
		call := func() *httptest.ResponseRecorder {
			r := reqAsUser(http.MethodPost, "{}", u)
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
			w := httptest.NewRecorder()
			handler(w, r)
			return w
		}
		failIdentityReads(s, as, "")
		if w := call(); w.Code == http.StatusServiceUnavailable {
			t.Fatalf("%s answered 503 with every read working: %s", name, w.Body)
		}
		failIdentityReads(s, as, "", "SessionByTokenHash")
		wantSignInOutage(t, name, call())
	}
}

// TestSignInStepsTellAnOutageFromAMiss covers the second factor, the passkey, the
// domain lookup and the two emailed links. Each keeps its refusal for a token or a
// domain that really isn't there, and answers a failed read with a 503.
func TestSignInStepsTellAnOutageFromAMiss(t *testing.T) {
	ctx := context.Background()
	post := func(s *Server, path, body string) *httptest.ResponseRecorder {
		return serveOn(s.Handler(), http.MethodPost, path, body, nil)
	}
	const linkRefusal = "{\"error\":\"This link has expired or was already used. Ask for a new one.\"}\n"

	t.Run("the code step", func(t *testing.T) {
		for _, read := range []string{"MFATokenByHash", "UserByID", "ChargeFailedStepUp", "TOTPSecret"} {
			s, as := mfaServer()
			seedUser(t, as, "factor@test", "correct-horse")
			u, _ := as.UserByEmail(ctx, "factor@test")
			secret, _ := enrollAndConfirm(t, s, u)
			pending := pendingTokenFor(t, s, "factor@test")
			body := fmt.Sprintf(`{"pendingToken":%q,"code":%q}`, pending, totpCode(t, secret))

			if w := post(s, "/api/auth/login/mfa", `{"pendingToken":"no-such-token","code":"000000"}`); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
				t.Errorf("a pending token that doesn't exist: %d %q, want the 401 it always got", w.Code, w.Body)
			}
			failIdentityReads(s, as, "", read)
			wantSignInOutage(t, "the code step with "+read+" failing", post(s, "/api/auth/login/mfa", body))
			failIdentityReads(s, as, "")
			if w := post(s, "/api/auth/login/mfa", body); w.Code != http.StatusOK {
				t.Errorf("the same code once %s works again: %d %s, want 200", read, w.Code, w.Body)
			}
		}
	})

	t.Run("the passkey step", func(t *testing.T) {
		for _, read := range []string{"MFATokenByHash", "UserByID", "ChargeFailedStepUp", "WebAuthnSession", "WebAuthnCredentialsByUser"} {
			s, as := webauthnServer(t)
			seedUser(t, as, "passkey@test", "correct-horse")
			u, _ := as.UserByEmail(ctx, "passkey@test")
			enrollAndConfirm(t, s, u)
			key := newSoftKey(t, "login-cred")
			key.register(t, as, u.ID, auth.UVEvidenceRequired)
			pending := pendingTokenFor(t, s, "passkey@test")
			begin := fmt.Sprintf(`{"pendingToken":%q}`, pending)

			if w := post(s, "/api/auth/login/mfa/webauthn/finish", `{"pendingToken":"no-such-token","credential":{}}`); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
				t.Errorf("a pending token that doesn't exist: %d %q, want the 401 it always got", w.Code, w.Body)
			}
			// Begin reads the token and the account too, and a failed passkey read there is already a 500.
			if read == "MFATokenByHash" || read == "UserByID" {
				failIdentityReads(s, as, "", read)
				wantSignInOutage(t, "passkey begin with "+read+" failing", post(s, "/api/auth/login/mfa/webauthn/begin", begin))
				failIdentityReads(s, as, "")
			}

			w := post(s, "/api/auth/login/mfa/webauthn/begin", begin)
			var opts struct {
				PublicKey struct {
					Challenge string `json:"challenge"`
				} `json:"publicKey"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &opts); err != nil || w.Code != http.StatusOK || opts.PublicKey.Challenge == "" {
				t.Fatalf("passkey begin with every read working: %d %s, want a challenge", w.Code, w.Body)
			}
			finish := fmt.Sprintf(`{"pendingToken":%q,"credential":%s}`, pending, key.assert(t, opts.PublicKey.Challenge, u.ID, true))

			failIdentityReads(s, as, "", read)
			wantSignInOutage(t, "passkey finish with "+read+" failing", post(s, "/api/auth/login/mfa/webauthn/finish", finish))
			failIdentityReads(s, as, "")
			if w := post(s, "/api/auth/login/mfa/webauthn/finish", finish); w.Code != http.StatusOK {
				t.Errorf("the same assertion once %s works again: %d %s, want 200", read, w.Code, w.Body)
			}
		}
	})

	t.Run("the domain lookup", func(t *testing.T) {
		s, as := teamServer()
		owner := mkTeamUser(t, as, "owner@test")
		tid := createTeamAs(t, s, owner, "Acme")
		if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: tid, HDDomain: "acme.co.uk"}); err != nil {
			t.Fatalf("connection: %v", err)
		}
		if err := as.VerifySSOConnection(ctx, tid, time.Now()); err != nil {
			t.Fatalf("verify: %v", err)
		}
		if err := as.SetSSOEnforced(ctx, tid, true); err != nil {
			t.Fatalf("enforce: %v", err)
		}

		if w := post(s, "/api/auth/discover", `{"email":"someone@acme.co.uk"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sso"`) {
			t.Fatalf("an enforced domain with every read working: %d %s, want sso", w.Code, w.Body)
		}
		if w := post(s, "/api/auth/discover", `{"email":"someone@elsewhere.test"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"password"`) {
			t.Errorf("a domain with no connection: %d %s, want the password answer it always got", w.Code, w.Body)
		}
		failIdentityReads(s, as, "", "SSOConnectionsInForceByDomain")
		wantSignInOutage(t, "discover with the domain read failing", post(s, "/api/auth/discover", `{"email":"someone@acme.co.uk"}`))
	})

	t.Run("the verification link", func(t *testing.T) {
		for _, read := range []string{"TokenByHash", "UserByID", "ListTeamsForUser", "ConsumeToken"} {
			s, _, as := verifyServer()
			seedUser(t, as, "fresh@test", "correct-horse")
			u, _ := as.UserByEmail(ctx, "fresh@test")
			plaintext, err := s.issueToken(ctx, u.ID, auth.TokenKindVerify, auth.DefaultVerifyTTL)
			if err != nil {
				t.Fatalf("issueToken: %v", err)
			}
			link := fmt.Sprintf(`{"token":%q}`, plaintext)

			if w := post(s, "/api/auth/verify", `{"token":"no-such-token"}`); w.Code != http.StatusBadRequest || w.Body.String() != linkRefusal {
				t.Errorf("a link that doesn't exist: %d %q, want the 400 it always got", w.Code, w.Body)
			}
			failIdentityReads(s, as, "", read)
			wantSignInOutage(t, "the verification link with "+read+" failing", post(s, "/api/auth/verify", link))
			failIdentityReads(s, as, "")
			// The retry an outage asks for has to find the link still working.
			if w := post(s, "/api/auth/verify", link); w.Code != http.StatusOK {
				t.Errorf("the same link once %s works again: %d %s, want 200", read, w.Code, w.Body)
			}
		}
	})

	t.Run("the reset link", func(t *testing.T) {
		s, _, as := verifyServer()
		seedUser(t, as, "forgot@test", "correct-horse")
		u, _ := as.UserByEmail(ctx, "forgot@test")
		reset := func(token string) *httptest.ResponseRecorder {
			return post(s, "/api/auth/password/reset", fmt.Sprintf(`{"token":%q,"password":"a-new-password-1"}`, token))
		}
		link := func() string {
			plaintext, err := s.issueToken(ctx, u.ID, auth.TokenKindReset, auth.DefaultResetTTL)
			if err != nil {
				t.Fatalf("issueToken: %v", err)
			}
			return plaintext
		}

		if w := reset(link()); w.Code != http.StatusOK {
			t.Fatalf("a live link with every read working: %d %s, want 200", w.Code, w.Body)
		}
		if w := reset("no-such-token"); w.Code != http.StatusBadRequest || w.Body.String() != linkRefusal {
			t.Errorf("a link that doesn't exist: %d %q, want the 400 it always got", w.Code, w.Body)
		}
		failIdentityReads(s, as, "", "TokenByHash")
		wantSignInOutage(t, "the reset link with the token read failing", reset(link()))
	})
}

// TestImpersonationTellsAnOutageFromNoSuchTarget: the account being impersonated is read after the step-up passes, and a read that failed is not a user who does not exist.
func TestImpersonationTellsAnOutageFromNoSuchTarget(t *testing.T) {
	notFound, err := json.Marshal(map[string]string{"error": "user not found"})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	for _, c := range []struct {
		name   string
		target func(auth.User) string
		fail   bool
		want   int
	}{
		{"a target that exists", func(u auth.User) string { return u.ID }, false, http.StatusOK},
		{"no such user", func(auth.User) string { return "no-such-user" }, false, http.StatusNotFound},
		{"the target read failing", func(u auth.User) string { return u.ID }, true, http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, as, _, secret := impServer(t)
			target, _ := as.UserByEmail(context.Background(), "target@test")
			admin := issueCookie(t, s, as, "admin@test")
			if c.fail {
				failIdentityReads(s, as, target.ID, "UserByID")
			}
			body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, c.target(target), totpCode(t, secret))
			w := do(t, s, http.MethodPost, "/api/admin/impersonate", body, admin)
			if w.Code != c.want {
				t.Fatalf("%s: %d %s, want %d", c.name, w.Code, w.Body, c.want)
			}
			switch c.want {
			case http.StatusNotFound:
				if w.Body.String() != string(notFound)+"\n" {
					t.Errorf("no such user answered %q, want the %s it always sent", w.Body, notFound)
				}
			case http.StatusServiceUnavailable:
				wantSignInOutage(t, "impersonation with the target read failing", w)
				if sessionCookieFrom(w) != nil {
					t.Error("the target read failed and an impersonation session was minted anyway")
				}
			}
		})
	}
}

// TestTokenCallersTellAnOutageFromAnUnknownToken covers /api/v1 and MCP, whose bearer
// token, owner and pinned team are read on every call.
func TestTokenCallersTellAnOutageFromAnUnknownToken(t *testing.T) {
	denied, err := json.Marshal(map[string]string{"error": errAPITokenDenied.Error()})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	for _, read := range []string{"APITokenByHash", "UserByID", "GetMembership"} {
		t.Run(read, func(t *testing.T) {
			f := newV1Fixture(t)
			f.srv.TeamsEnabled = true
			ctx := context.Background()
			uid, _ := f.user(t, "runner@test")
			if err := f.auth.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
				t.Fatalf("CreateTeam: %v", err)
			}
			if err := f.auth.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: uid, Role: auth.RoleEditor}); err != nil {
				t.Fatalf("AddMember: %v", err)
			}
			plaintext, hash, err := auth.NewAPIToken()
			if err != nil {
				t.Fatalf("new token: %v", err)
			}
			if _, err := f.auth.CreateAPIToken(ctx, auth.APIToken{UserID: uid, TeamID: "acme", Name: "runner", TokenHash: hash, Scopes: allScopes()}); err != nil {
				t.Fatalf("create token: %v", err)
			}

			if w := f.get("/api/v1/workflows", plaintext); w.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/workflows with every read working: %d %s, want 200", w.Code, w.Body)
			}
			if w := f.rpc(t, plaintext, "tools/list", nil); w.Code != http.StatusOK {
				t.Fatalf("MCP tools/list with every read working: %d %s, want 200", w.Code, w.Body)
			}
			if w := f.get("/api/v1/workflows", "not-a-real-token"); w.Code != http.StatusUnauthorized || w.Body.String() != string(denied)+"\n" {
				t.Errorf("a token that doesn't exist: %d %q, want the 401 %s it always got", w.Code, w.Body, denied)
			}

			failIdentityReads(f.srv, f.auth, "", read)
			wantSignInOutage(t, "GET /api/v1/workflows", f.get("/api/v1/workflows", plaintext))
			w := f.rpc(t, plaintext, "tools/list", nil)
			wantSignInOutage(t, "MCP tools/list", w)
			if resp := decodeRPC(t, w); resp.Error == nil || resp.Error.Code != mcpInternalError {
				t.Errorf("MCP with %s failing carried %+v, want code %d rather than the refusal code", read, resp.Error, mcpInternalError)
			}
			if got := w.Header().Get("WWW-Authenticate"); got != "" {
				t.Errorf("MCP with %s failing asked for a new token with %q, when the token was never read", read, got)
			}
		})
	}
}

// TestEveryGatedRouteAnswersAnIdentityOutageWith503 drives every route behind the
// session, superadmin and token gates, read off the mux, with each read that
// resolves the caller failing in turn. None of them reaches a handler, so the
// answer is the gate's alone.
func TestEveryGatedRouteAnswersAnIdentityOutageWith503(t *testing.T) {
	s := productionConfigServer(t)
	as := s.Auth.Store.(*auth.MemoryStore)
	ctx := context.Background()
	alice := mkTeamUser(t, as, "alice@test")
	admin := mkTeamUser(t, as, "admin@test")
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: alice.ID, Role: auth.RoleEditor}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	pinned, err := s.Auth.Sessions.Issue(ctx, alice.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if err := as.SetActiveTeam(ctx, auth.HashToken(pinned), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	impersonating, err := s.Auth.Sessions.IssueImpersonation(ctx, alice.ID, admin.ID, time.Hour)
	if err != nil {
		t.Fatalf("IssueImpersonation: %v", err)
	}
	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if _, err := as.CreateAPIToken(ctx, auth.APIToken{UserID: alice.ID, TeamID: "acme", Name: "runner", TokenHash: hash, Scopes: allScopes()}); err != nil {
		t.Fatalf("create token: %v", err)
	}

	// These refuse a stranger without the session gate, because each checks its own credential.
	ownCredential := map[string]string{
		"GET /api/auth/me":                         "reads the session itself; TestOpenRoutesThatReadASessionTellAnOutageFromNone holds it",
		"POST /api/auth/login/mfa":                 "reads the pending token in the body; TestSignInStepsTellAnOutageFromAMiss holds it",
		"POST /api/auth/login/mfa/webauthn/begin":  "reads the pending token in the body; TestSignInStepsTellAnOutageFromAMiss holds it",
		"POST /api/auth/login/mfa/webauthn/finish": "reads the pending token in the body; TestSignInStepsTellAnOutageFromAMiss holds it",
	}
	// Classified by what each route tells a caller holding nothing, which no handler is reached to answer.
	mux := s.browserMux()
	var sessionGated, adminGated, tokenGated []string
	for _, p := range registeredPatterns(t, mux) {
		if _, open := openBrowserRoutes[p]; open {
			continue
		}
		if _, own := ownCredential[p]; own {
			delete(ownCredential, p)
			continue
		}
		method, target, unprobeable := probeFor(p)
		if unprobeable != "" {
			continue
		}
		route := method + " " + target
		switch w := serveOn(mux, method, target, "{}", nil); {
		case strings.HasPrefix(target, v1Prefix):
			tokenGated = append(tokenGated, route)
		case w.Code == http.StatusUnauthorized:
			sessionGated = append(sessionGated, route)
		case w.Code == http.StatusNotFound:
			adminGated = append(adminGated, route)
		}
	}
	for p := range ownCredential {
		t.Errorf("%s is listed as checking its own credential, but browserMux no longer mounts it", p)
	}
	// A fixture that stopped mounting the surface would classify nothing and pass.
	if len(sessionGated) < 100 || len(adminGated) < 3 || len(tokenGated) < 5 {
		t.Fatalf("classified %d session routes, %d superadmin routes and %d token routes; the fixture is not mounting the surface this guards",
			len(sessionGated), len(adminGated), len(tokenGated))
	}
	everySession := append(append([]string(nil), sessionGated...), adminGated...)

	for _, row := range []struct {
		name     string
		read     string
		onlyUser string
		cred     func(*http.Request)
		routes   []string
	}{
		{"the session read", "SessionByTokenHash", "", sessionOn(pinned), everySession},
		{"the account read", "UserByID", "", sessionOn(pinned), everySession},
		{"the pinned team's membership read", "GetMembership", "", sessionOn(pinned), sessionGated},
		{"the impersonator's account read", "UserByID", admin.ID, sessionOn(impersonating), sessionGated},
		{"the token read", "APITokenByHash", "", bearerOn(plaintext), tokenGated},
		{"the token owner's account read", "UserByID", "", bearerOn(plaintext), tokenGated},
		{"the token team's membership read", "GetMembership", "", bearerOn(plaintext), tokenGated},
	} {
		failIdentityReads(s, as, row.onlyUser, row.read)
		for _, route := range row.routes {
			method, target, _ := strings.Cut(route, " ")
			if w := serveOn(mux, method, target, "{}", row.cred); w.Code != http.StatusServiceUnavailable {
				t.Errorf("%s failing: %s answered %d, want 503", row.name, route, w.Code)
			}
		}
	}

	// Credentials that name nothing still get what they always got.
	failIdentityReads(s, as, "")
	for _, route := range sessionGated {
		method, target, _ := strings.Cut(route, " ")
		if w := serveOn(mux, method, target, "{}", sessionOn("no-such-session")); w.Code != http.StatusUnauthorized || w.Body.String() != signInRefusal {
			t.Errorf("%s with a cookie naming no session: %d %q, want the 401 it always sent", route, w.Code, w.Body)
		}
	}
	for _, route := range adminGated {
		method, target, _ := strings.Cut(route, " ")
		if w := serveOn(mux, method, target, "{}", sessionOn("no-such-session")); w.Code != http.StatusNotFound {
			t.Errorf("%s with a cookie naming no session: %d, want the 404 that hides it", route, w.Code)
		}
	}
	for _, route := range tokenGated {
		method, target, _ := strings.Cut(route, " ")
		if w := serveOn(mux, method, target, "{}", bearerOn("no-such-token")); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with a token naming nothing: %d, want 401", route, w.Code)
		}
	}
}
