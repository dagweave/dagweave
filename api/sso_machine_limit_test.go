// A team that requires single sign-on refuses a member's machines once the member
// has gone longer than the team's limit without signing in through it.
package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/oauth2"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

const oneDay = 24 * time.Hour

type machine struct {
	id  string
	key ed25519.PrivateKey
}

// limitFixture is newDeviceFixture with a verified, enforced connection, a machine for bob and every surface mounted.
type limitFixture struct {
	deviceFixture
	svc  *ConnectorService
	d    *Dispatcher
	loki *fakeLokiPush
	url  string
	bobs machine
	at   *atomic.Pointer[time.Time] // the server's clock; unset is the real one
}

func newLimitFixture(t *testing.T, provider, domain string) limitFixture {
	t.Helper()
	f := limitFixture{deviceFixture: newDeviceFixture(t), d: NewDispatcher(), loki: &fakeLokiPush{}, at: &atomic.Pointer[time.Time]{}}
	ctx := context.Background()
	if err := f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", Provider: provider, HDDomain: domain}); err != nil {
		t.Fatal(err)
	}
	if err := f.as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.enforce(t, true)

	lokiSrv := httptest.NewServer(f.loki)
	t.Cleanup(lokiSrv.Close)
	at := f.at
	f.s.now = func() time.Time {
		if p := at.Load(); p != nil {
			return *p
		}
		return time.Now()
	}
	f.d.Store, f.d.PollInterval = f.ms, 5*time.Millisecond
	f.s.Store, f.s.Runs, f.s.Dispatcher = f.ms, f.ms, f.d
	f.s.LogIngest = NewLokiIngest(lokiSrv.URL, f.ms)
	f.svc = NewConnectorService(f.ms, f.ms, f.d, nil)
	app := httptest.NewServer(f.s.OuterHandler(f.svc))
	t.Cleanup(app.Close)
	f.url = app.URL
	f.bobs = f.machine(t, "acme", f.bob.ID)
	return f
}

func (f limitFixture) machine(t *testing.T, team, userID string) machine {
	t.Helper()
	id, _, err := f.ms.CreateMachine(team, userID, "laptop-"+userID+"-"+team)
	if err != nil {
		t.Fatal(err)
	}
	return f.bind(t, id)
}

func (f limitFixture) bind(t *testing.T, id string) machine {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := f.ms.BindEnrollment(id, pub, "local", "v1"); err != nil {
		t.Fatal(err)
	}
	return machine{id, priv}
}

func (f limitFixture) enforce(t *testing.T, on bool) {
	t.Helper()
	if err := f.as.SetSSOEnforced(context.Background(), "acme", on); err != nil {
		t.Fatal(err)
	}
}

func (f limitFixture) limit(t *testing.T, days int) {
	t.Helper()
	if err := f.as.SetSSOSignInLimit(context.Background(), "acme", days); err != nil {
		t.Fatal(err)
	}
}

func (f limitFixture) setClock(at time.Time) { f.at.Store(&at) }

func (f limitFixture) signedIn(t *testing.T, team, userID string, at time.Time) {
	t.Helper()
	if err := f.as.RecordSSOSignIn(context.Background(), team, userID, at); err != nil {
		t.Fatal(err)
	}
}

// age puts a member's last sign-in ago in the past.
func (f limitFixture) age(t *testing.T, userID string, ago time.Duration) {
	t.Helper()
	f.signedIn(t, "acme", userID, time.Now().Add(-ago))
}

func (f limitFixture) record(t *testing.T, userID string) time.Time {
	t.Helper()
	m, err := f.as.GetMembership(context.Background(), "acme", userID)
	if err != nil {
		t.Fatal(err)
	}
	return m.SSOSignedInAt
}

func (f limitFixture) heartbeat(t *testing.T, m machine) error {
	t.Helper()
	req := connect.NewRequest(&connectorv1.HeartbeatRequest{})
	req.Header().Set("Authorization", bearerFor(t, m.key, m.id))
	_, err := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.url).Heartbeat(context.Background(), req)
	return err
}

// channel asserts what a call on the connector channel gets.
func (f limitFixture) channel(t *testing.T, m machine, admitted bool) {
	t.Helper()
	err := f.heartbeat(t, m)
	if admitted {
		if err != nil {
			t.Fatalf("channel: %v, want admitted", err)
		}
		return
	}
	if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), errLocalSignInTooOld.Error()) {
		t.Fatalf("channel: %v, want permission_denied for an old sign-in", err)
	}
}

func (f limitFixture) post(t *testing.T, path, bearer, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, f.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (f limitFixture) token(t *testing.T, m machine) (int, string) {
	t.Helper()
	return f.post(t, "/api/v1/machine/token", bearerFor(t, m.key, m.id), "")
}

func (f limitFixture) logs(t *testing.T, m machine) (int, string, int) {
	t.Helper()
	before, _ := f.loki.writes()
	code, body := f.post(t, "/api/logs/push", "Bearer "+signAssertion(t, m.key, m.id, logIngestAudience, time.Now().Add(time.Minute)), "{}")
	after, _ := f.loki.writes()
	return code, body, len(after) - len(before)
}

func TestMachineSignInLimit(t *testing.T) {
	surfaces := map[string]func(*testing.T, limitFixture, bool){
		"channel": func(t *testing.T, f limitFixture, admitted bool) { f.channel(t, f.bobs, admitted) },
		"token": func(t *testing.T, f limitFixture, admitted bool) {
			code, body := f.token(t, f.bobs)
			if admitted && code != http.StatusCreated {
				t.Fatalf("token: %d %s, want 201", code, body)
			}
			if !admitted && (code != http.StatusForbidden || !strings.Contains(body, errLocalSignInTooOld.Error())) {
				t.Fatalf("token: %d %s, want 403 for an old sign-in", code, body)
			}
		},
		"logs": func(t *testing.T, f limitFixture, admitted bool) {
			code, body, forwarded := f.logs(t, f.bobs)
			if admitted && (code != http.StatusNoContent || forwarded != 1) {
				t.Fatalf("logs: %d %s, %d forwarded, want 204 and 1", code, body, forwarded)
			}
			if !admitted && (code != http.StatusForbidden || forwarded != 0 || !strings.Contains(body, errLocalSignInTooOld.Error())) {
				t.Fatalf("logs: %d %s, %d forwarded, want 403 and nothing", code, body, forwarded)
			}
		},
	}
	for name, check := range surfaces {
		t.Run(name, func(t *testing.T) {
			// Zero leaves the default of seven days.
			for _, days := range []int{0, 1, 30} {
				f := newLimitFixture(t, auth.ProviderOIDC, "test")
				limit := 7 * oneDay
				if days != 0 {
					f.limit(t, days)
					limit = time.Duration(days) * oneDay
				}
				signed := time.Now()
				f.signedIn(t, "acme", f.bob.ID, signed)
				f.setClock(signed.Add(limit))
				check(t, f, true)
				f.setClock(signed.Add(limit + time.Millisecond))
				check(t, f, false)
			}
		})
	}
}

// openStream attaches a Commands stream that does not ask for keepalives.
func (f limitFixture) openStream(t *testing.T) (<-chan *connectorv1.Command, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.bobs.id})
	req.Header().Set("Authorization", bearerFor(t, f.bobs.key, f.bobs.id))
	got, ended := make(chan *connectorv1.Command, 8), make(chan error, 1)
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.url)
	go func() {
		stream, err := client.Commands(ctx, req)
		if err != nil {
			ended <- err
			return
		}
		defer func() { _ = stream.Close() }()
		for stream.Receive() {
			got <- stream.Msg()
		}
		ended <- stream.Err()
	}()
	waitFor(t, "the stream to attach", func() bool { return f.d.HasSubscriber(f.bobs.id) })
	return got, ended
}

func (f limitFixture) enqueue(t *testing.T, id string) {
	t.Helper()
	if err := f.d.Enqueue(f.bobs.id, &connectorv1.Command{CommandId: id}); err != nil {
		t.Fatal(err)
	}
}

func wantEnded(t *testing.T, ended <-chan error) {
	t.Helper()
	select {
	case err := <-ended:
		if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), errLocalSignInTooOld.Error()) {
			t.Fatalf("the stream ended with %v, want permission_denied for an old sign-in", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream stayed open past the limit")
	}
}

// wantUnsent shows a command never went down the stream and nothing holds a lease on it.
func (f limitFixture) wantUnsent(t *testing.T, got <-chan *connectorv1.Command, id string) {
	t.Helper()
	select {
	case cmd := <-got:
		t.Fatalf("a refused machine was sent %v", cmd)
	default:
	}
	claimed, err := f.ms.ClaimCommands([]string{f.bobs.id}, "somebody-else", time.Minute)
	if err != nil || len(claimed) != 1 || claimed[0].CommandID != id {
		t.Fatalf("claimable = %+v (%v), want %s still waiting", claimed, err, id)
	}
}

func TestMachineSignInLimitEndsOpenStream(t *testing.T) {
	later := func() time.Time { return time.Now().Add(8 * oneDay) }

	// The ticker alone ends an idle stream.
	f := newLimitFixture(t, auth.ProviderOIDC, "test")
	f.svc.localGateEvery = 5 * time.Millisecond
	got, ended := f.openStream(t)
	f.enqueue(t, "before")
	if cmd := nextCommand(t, got, "a command within the limit"); cmd.GetCommandId() != "before" {
		t.Fatalf("got %v", cmd)
	}
	f.setClock(later())
	wantEnded(t, ended)
	f.enqueue(t, "after")
	f.wantUnsent(t, got, "after")

	// With the ticker far off, the check ahead of each send holds back a command queued just after the limit passes.
	f = newLimitFixture(t, auth.ProviderOIDC, "test")
	f.svc.localGateEvery = time.Hour
	got, ended = f.openStream(t)
	f.enqueue(t, "before")
	nextCommand(t, got, "a command within the limit")
	f.setClock(later())
	f.enqueue(t, "after")
	wantEnded(t, ended)
	f.wantUnsent(t, got, "after")

	f = newLimitFixture(t, auth.ProviderOIDC, "test")
	f.svc.localGateEvery = time.Millisecond
	var checks atomic.Int32
	gate := f.svc.localGate
	f.svc.localGate = func(ctx context.Context, c store.Connector) error {
		err := gate(ctx, c)
		checks.Add(1)
		return err
	}
	rs := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.url).ReportStatus(t.Context())
	rs.RequestHeader().Set("Authorization", bearerFor(t, f.bobs.key, f.bobs.id))
	beat := &connectorv1.StatusUpdate{Keepalive: &connectorv1.Keepalive{}}
	waitFor(t, "the open report to be checked again", func() bool {
		if err := rs.Send(beat); err != nil {
			t.Fatalf("send within the limit: %v", err)
		}
		return checks.Load() > 0
	})
	f.setClock(later())
	time.Sleep(5 * time.Millisecond)
	// A send can fail once the server has ended the stream; the reason is read below.
	_ = rs.Send(beat)
	_, err := rs.CloseAndReceive()
	if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), errLocalSignInTooOld.Error()) {
		t.Fatalf("report: %v, want permission_denied for an old sign-in", err)
	}
}

// countingClaims counts how often a stream looks for work.
type countingClaims struct {
	store.CommandStore
	claims atomic.Int32
}

func (c *countingClaims) ClaimCommands(ids []string, holder string, leaseFor time.Duration) ([]store.PendingCommand, error) {
	c.claims.Add(1)
	return c.CommandStore.ClaimCommands(ids, holder, leaseFor)
}

// The dispatcher's sweep wakes every stream several times a second. A wake that
// finds no work must not read the machine, its owner and the connection again.
func TestMachineSignInLimitIdleWakesReadNothing(t *testing.T) {
	f := newLimitFixture(t, auth.ProviderOIDC, "test")
	f.svc.localGateEvery = time.Hour
	var checks atomic.Int32
	gate := f.svc.localGate
	f.svc.localGate = func(ctx context.Context, c store.Connector) error {
		checks.Add(1)
		return gate(ctx, c)
	}
	claims := &countingClaims{CommandStore: f.ms}
	f.d.Store = claims
	got, _ := f.openStream(t)
	go f.d.Run(t.Context())
	waitFor(t, "the sweep to wake the stream", func() bool { return claims.claims.Load() >= 10 })
	if n := checks.Load(); n != 0 {
		t.Fatalf("%d checks over %d idle wakes, want none", n, claims.claims.Load())
	}
	f.enqueue(t, "work")
	nextCommand(t, got, "a command within the limit")
	if checks.Load() == 0 {
		t.Fatal("a command was sent without a check")
	}
}

// callback drives a provider's real sign-in callback.
func (f limitFixture) callback(t *testing.T, ctx context.Context, provider string, extra ...*http.Cookie) {
	t.Helper()
	f.callbackAnswers(t, ctx, provider, http.StatusFound, extra...)
}

func (f limitFixture) callbackAnswers(t *testing.T, ctx context.Context, provider string, want int, extra ...*http.Cookie) {
	t.Helper()
	r := oauthCallbackReq(f.s, provider).WithContext(ctx)
	for _, c := range extra {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.s.Handler().ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s sign-in: %d %s, want %d", provider, w.Code, w.Body, want)
	}
}

// googleSignsIn runs the real Google provider against a faked token and userinfo endpoint.
func (f limitFixture) googleSignsIn(t *testing.T, email, hd string) {
	t.Helper()
	f.googleAnswers(t, email, hd, http.StatusFound)
}

func (f limitFixture) googleAnswers(t *testing.T, email, hd string, want int) {
	t.Helper()
	f.s.Auth.Google = NewGoogleOAuth("id", "secret", "https://app.test/api/auth/google/callback")
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		body := map[string]any{"access_token": "at", "token_type": "Bearer"}
		if strings.HasSuffix(r.URL.Path, "/userinfo") {
			body = map[string]any{"sub": "g-" + email, "email": email, "email_verified": true, "hd": hd}
		}
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
			Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
	})}
	f.callbackAnswers(t, context.WithValue(context.Background(), oauth2.HTTPClient, client), auth.ProviderGoogle, want)
}

// fakeRefresher is fakeOIDC that can also answer the recheck.
type fakeRefresher struct {
	fakeOIDC
	err error
}

func (f fakeRefresher) refreshClaims(context.Context, string) (oidcClaims, error) {
	return f.claims, f.err
}

// noGroups fails the read the membership sync starts with.
type noGroups struct{ *auth.MemoryStore }

func (noGroups) ListGroups(context.Context, string) ([]auth.Group, error) {
	return nil, errors.New("groups are down")
}

// recheck runs the fifteen-minute recheck on a fresh session of bob's.
func (f limitFixture) recheck(t *testing.T, provider string) {
	t.Helper()
	c := f.session(t, f.bob, provider)
	if provider == auth.ProviderOIDC {
		f.s.keepRefreshToken(context.Background(), auth.HashToken(c.Value), f.bob.Email, "rt-1")
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(c)
	f.s.syncSSOGroups(r, "acme")
}

func TestMachineSignInRenews(t *testing.T) {
	refusedThen := func(t *testing.T, f limitFixture, signIn func()) {
		t.Helper()
		f.age(t, f.bob.ID, 8*oneDay)
		f.channel(t, f.bobs, false)
		signIn()
		f.channel(t, f.bobs, true)
	}

	t.Run("google", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderGoogle, "test")
		refusedThen(t, f, func() { f.googleSignsIn(t, f.bob.Email, "test") })
	})
	t.Run("oidc", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		f.s.Auth.OIDC = fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email}}
		refusedThen(t, f, func() { f.callback(t, context.Background(), auth.ProviderOIDC) })
	})
	t.Run("saml", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderSAML, "test")
		sessions, idpTrip := newSAMLTest(t, f.s)
		sessions.session = samlPerson("bob", f.bob.Email)
		refusedThen(t, f, func() {
			w := do(t, f.s, http.MethodGet, "/api/auth/saml", "", nil)
			var state *http.Cookie
			for _, c := range w.Result().Cookies() {
				if c.Name == f.s.oauthStateCookieName(auth.ProviderSAML) {
					state = c
				}
			}
			acs := postACS(f.s, idpTrip(w.Header().Get("Location")))
			if w := doWith(t, f.s, acs.Header().Get("Location"), state); w.Code != http.StatusFound {
				t.Fatalf("saml sign-in: %d %s", w.Code, w.Body)
			}
		})
	})
	t.Run("github", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderGitHub, "acme")
		createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Platform", "platform", auth.RoleEditor.String())
		f.s.Auth.GitHub = fakeGitHubOrg{claims: githubOrgClaims{Sub: "1", Email: f.bob.Email, Member: true, Teams: []string{"platform"}}}
		signIn := func() {
			f.callback(t, context.Background(), auth.ProviderGitHub, &http.Cookie{Name: f.s.oauthOrgCookieName(), Value: "acme"})
		}
		// The organisation's teams are what bind bob, so until a sign-in puts him in one an old record is no matter.
		f.age(t, f.bob.ID, 8*oneDay)
		f.channel(t, f.bobs, true)
		signIn()
		refusedThen(t, f, signIn)
	})
	t.Run("refresh", func(t *testing.T) {
		for _, syncFails := range []bool{false, true} {
			f := newLimitFixture(t, auth.ProviderOIDC, "test")
			f.s.Auth.OIDC = fakeRefresher{fakeOIDC: fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email}}}
			if syncFails {
				f.s.Auth.Store = noGroups{f.as}
			}
			refusedThen(t, f, func() { f.recheck(t, auth.ProviderOIDC) })
		}
	})
}

// noRecord fails the write of a sign-in.
type noRecord struct{ *auth.MemoryStore }

func (noRecord) RecordSSOSignIn(context.Context, string, string, time.Time) error {
	return errReadDown
}

func TestMachineSignInDoesNotRenew(t *testing.T) {
	// unchanged ages bob past the limit, does something, and expects the record left alone.
	unchanged := func(t *testing.T, f limitFixture, do func()) {
		t.Helper()
		f.age(t, f.bob.ID, 8*oneDay)
		before := f.record(t, f.bob.ID)
		do()
		if after := f.record(t, f.bob.ID); !after.Equal(before) {
			t.Fatalf("the sign-in record moved from %v to %v", before, after)
		}
	}
	stillRefused := func(t *testing.T, f limitFixture, do func()) {
		t.Helper()
		unchanged(t, f, do)
		f.channel(t, f.bobs, false)
	}

	t.Run("refused_refresh", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		f.s.Auth.OIDC = fakeRefresher{err: errors.New("invalid_grant")}
		stillRefused(t, f, func() { f.recheck(t, auth.ProviderOIDC) })
	})
	t.Run("google_lookup", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderGoogle, "test")
		if err := f.as.SaveSSOConnection(context.Background(), auth.SSOConnection{TeamID: "acme", Provider: auth.ProviderGoogle, HDDomain: "test", AdminSubject: "it@test"}); err != nil {
			t.Fatal(err)
		}
		// The directory is asked only for a team with a mapped group.
		createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Platform", "platform@test", auth.RoleEditor.String())
		dir := &countingDirectory{groups: []string{"platform@test"}}
		f.s.Directory = dir
		stillRefused(t, f, func() { f.recheck(t, auth.ProviderGoogle) })
		if dir.calls.Load() == 0 {
			t.Fatal("the directory was never asked")
		}
	})
	t.Run("password", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		login := func(want int) func() {
			return func() {
				w := do(t, f.s, http.MethodPost, "/api/auth/login", `{"email":"bob@test","password":"correct-horse"}`, nil)
				if w.Code != want {
					t.Fatalf("password sign-in: %d %s, want %d", w.Code, w.Body, want)
				}
			}
		}
		stillRefused(t, f, login(http.StatusForbidden))
		// A password gets in while the team is not enforcing, and records nothing then either.
		f.enforce(t, false)
		unchanged(t, f, login(http.StatusOK))
	})
	t.Run("other_provider", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		// While the team enforces OpenID Connect, Google is turned away.
		stillRefused(t, f, func() {
			f.s.Auth.Google = fakeOAuth{id: "g-bob", email: f.bob.Email}
			if w := doWith(t, f.s, "/api/auth/google/callback?state=st&code=abc",
				&http.Cookie{Name: f.s.oauthStateCookieName(auth.ProviderGoogle), Value: "st"}); w.Code != http.StatusForbidden {
				t.Fatalf("google sign-in: %d %s, want 403", w.Code, w.Body)
			}
		})
		f.enforce(t, false)
		unchanged(t, f, func() { f.googleSignsIn(t, f.bob.Email, "test") })
	})
	t.Run("failed_record", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		f.s.Auth.OIDC = fakeOIDC{claims: oidcClaims{Sub: "o-bob", Email: f.bob.Email}}
		f.s.Auth.Store = noRecord{f.as}
		stillRefused(t, f, func() {
			w := httptest.NewRecorder()
			f.s.Handler().ServeHTTP(w, oauthCallbackReq(f.s, auth.ProviderOIDC))
			if w.Code != http.StatusFound || sessionCookieFrom(w) == nil {
				t.Fatalf("sign-in with the record failing: %d %s, want 302 and a session", w.Code, w.Body)
			}
		})
	})
	t.Run("google_without_workspace", func(t *testing.T) {
		for _, hd := range []string{"", "other.test"} {
			f := newLimitFixture(t, auth.ProviderGoogle, "test")
			stillRefused(t, f, func() { f.googleAnswers(t, f.bob.Email, hd, http.StatusForbidden) })
			// Let in while the team is not enforcing, and records nothing then either.
			f.enforce(t, false)
			unchanged(t, f, func() { f.googleSignsIn(t, f.bob.Email, hd) })
		}
	})
}

func TestMachineSignInLimitLeavesOthersAlone(t *testing.T) {
	ctx := context.Background()
	// refused is the case every subtest differs from in one way.
	refused := func(t *testing.T) limitFixture {
		t.Helper()
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		f.age(t, f.bob.ID, 8*oneDay)
		f.channel(t, f.bobs, false)
		return f
	}

	t.Run("owner", func(t *testing.T) {
		f := refused(t)
		f.age(t, f.alice.ID, 8*oneDay)
		f.channel(t, f.machine(t, "acme", f.alice.ID), true)
	})
	t.Run("outside_domain", func(t *testing.T) {
		f := refused(t)
		carol := mkTeamUser(t, f.as, "carol@elsewhere.test")
		if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: carol.ID, Role: auth.RoleEditor}); err != nil {
			t.Fatal(err)
		}
		f.age(t, carol.ID, 8*oneDay)
		f.channel(t, f.machine(t, "acme", carol.ID), true)
	})
	t.Run("cluster", func(t *testing.T) {
		f := refused(t)
		id, _, err := f.ms.CreateConnector("acme", "prod")
		if err != nil {
			t.Fatal(err)
		}
		f.channel(t, f.bind(t, id), true)
	})
	t.Run("other_team", func(t *testing.T) {
		f := refused(t)
		if err := f.as.CreateTeam(ctx, auth.Team{ID: "side", Name: "Side"}); err != nil {
			t.Fatal(err)
		}
		if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "side", UserID: f.bob.ID, Role: auth.RoleEditor}); err != nil {
			t.Fatal(err)
		}
		f.signedIn(t, "side", f.bob.ID, time.Now().Add(-8*oneDay))
		f.channel(t, f.machine(t, "side", f.bob.ID), true)
		f.channel(t, f.bobs, false)
	})
	t.Run("not_required", func(t *testing.T) {
		f := refused(t)
		f.enforce(t, false)
		f.channel(t, f.bobs, true)
	})
	t.Run("never", func(t *testing.T) {
		f := refused(t)
		f.limit(t, 0)
		f.channel(t, f.bobs, true)
	})
}

// failingReads is the memory store with one of the rule's reads broken.
type failingReads struct {
	*auth.MemoryStore
	fail string
}

var errReadDown = errors.New("the database is down")

func (s failingReads) SSOConnectionInForce(ctx context.Context, teamID string) (auth.SSOConnection, error) {
	if s.fail == "connection" {
		return auth.SSOConnection{}, errReadDown
	}
	return s.MemoryStore.SSOConnectionInForce(ctx, teamID)
}

func (s failingReads) GetMembership(ctx context.Context, teamID, userID string) (auth.TeamMember, error) {
	if s.fail == "membership" {
		return auth.TeamMember{}, errReadDown
	}
	return s.MemoryStore.GetMembership(ctx, teamID, userID)
}

func (s failingReads) UserByID(ctx context.Context, id string) (auth.User, error) {
	if s.fail == "user" {
		return auth.User{}, errReadDown
	}
	return s.MemoryStore.UserByID(ctx, id)
}

// failingRows is a connector store whose reads by id fail while down is set.
type failingRows struct {
	store.ConnectorStore
	down   atomic.Bool
	failed atomic.Int32
}

func (s *failingRows) GetConnectorByID(id string) (store.Connector, error) {
	if s.down.Load() {
		s.failed.Add(1)
		return store.Connector{}, errReadDown
	}
	return s.ConnectorStore.GetConnectorByID(id)
}

func TestMachineSignInLimitFailedRead(t *testing.T) {
	each := func(t *testing.T, check func(*testing.T, limitFixture)) {
		t.Helper()
		for _, read := range []string{"connection", "membership", "user"} {
			f := newLimitFixture(t, auth.ProviderOIDC, "test")
			f.age(t, f.bob.ID, 8*oneDay)
			f.s.Auth.Store = failingReads{f.as, read}
			check(t, f)
		}
	}
	t.Run("channel", func(t *testing.T) {
		each(t, func(t *testing.T, f limitFixture) { f.channel(t, f.bobs, true) })
	})
	t.Run("logs", func(t *testing.T) {
		each(t, func(t *testing.T, f limitFixture) {
			if code, body, forwarded := f.logs(t, f.bobs); code != http.StatusNoContent || forwarded != 1 {
				t.Fatalf("logs: %d %s, %d forwarded, want let through", code, body, forwarded)
			}
		})
	})
	t.Run("stream", func(t *testing.T) {
		f := newLimitFixture(t, auth.ProviderOIDC, "test")
		f.svc.localGateEvery = 5 * time.Millisecond
		rows := &failingRows{ConnectorStore: f.ms}
		f.svc.connectors = rows
		got, ended := f.openStream(t)
		rows.down.Store(true)
		waitFor(t, "the open stream to meet the failing read", func() bool { return rows.failed.Load() > 1 })
		f.setClock(time.Now().Add(8 * oneDay))
		f.enqueue(t, "during")
		if cmd := nextCommand(t, got, "a command while the connector row cannot be read"); cmd.GetCommandId() != "during" {
			t.Fatalf("got %v", cmd)
		}
		rows.down.Store(false)
		wantEnded(t, ended)
	})
	t.Run("token", func(t *testing.T) {
		each(t, func(t *testing.T, f limitFixture) {
			if code, body := f.token(t, f.bobs); code != http.StatusInternalServerError {
				t.Fatalf("token: %d %s, want 500", code, body)
			}
		})
	})
}
