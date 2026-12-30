package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// fakeLokiPush stands in for the Loki behind the ingest endpoint, recording what
// arrived so a test can ask which tenant the bytes were written to.
type fakeLokiPush struct {
	mu     sync.Mutex
	orgs   []string
	bodies []string
	status int
}

func (f *fakeLokiPush) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.orgs = append(f.orgs, r.Header.Get("X-Scope-OrgID"))
	f.bodies = append(f.bodies, string(body))
	status := f.status
	f.mu.Unlock()
	if status == 0 {
		status = http.StatusNoContent
	}
	w.WriteHeader(status)
}

func (f *fakeLokiPush) writes() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.orgs...), append([]string(nil), f.bodies...)
}

// signAssertion mints an EdDSA assertion for one audience, which is what tells an
// ingest credential and a channel credential apart on the wire.
func signAssertion(t *testing.T, key ed25519.PrivateKey, sub, audience string, exp time.Time) string {
	t.Helper()
	claims := jwt.RegisteredClaims{
		ID:        newTestJTI(t),
		Subject:   sub,
		Audience:  jwt.ClaimStrings{audience},
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(exp),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign assertion: %v", err)
	}
	return signed
}

// connectorFor enrolls a connector owned by team and returns its id and key.
func connectorFor(t *testing.T, st *store.Memory, team string) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id, _, err := st.CreateConnector(team, "c-"+team)
	if err != nil {
		t.Fatalf("CreateConnector(%s): %v", team, err)
	}
	if err := st.BindEnrollment(id, pub, "cluster-"+team, "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	return id, priv
}

// ingestFixture wires the ingest endpoint in front of a fake Loki, through the
// real OuterHandler so the route is exercised where it actually mounts.
func ingestFixture(t *testing.T) (*store.Memory, *fakeLokiPush, string) {
	t.Helper()
	st := store.NewMemory()
	loki := &fakeLokiPush{}
	lokiSrv := httptest.NewServer(loki)
	t.Cleanup(lokiSrv.Close)

	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(),
		LogIngest: NewLokiIngest(lokiSrv.URL, st)}
	app := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, s.Dispatcher, nil)))
	t.Cleanup(app.Close)
	return st, loki, app.URL + "/api/logs/push"
}

// push sends one batch, optionally naming a tenant of its own.
func push(t *testing.T, url, auth, namedTenant, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build push: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if namedTenant != "" {
		req.Header.Set("X-Scope-OrgID", namedTenant)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// The legitimate case: an enrolled connector ships a batch and it lands in its own
// team's tenant, byte for byte.
func TestLogIngestAcceptsAnEnrolledConnector(t *testing.T) {
	st, loki, url := ingestFixture(t)
	id, key := connectorFor(t, st, "team-a")

	const batch = `{"streams":[{"stream":{"workflow":"w1"},"values":[["1","hello"]]}]}`
	resp := push(t, url, "Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)), "", batch)
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("an enrolled connector's push was answered %d (%s), want 204: the cluster that proved its identity cannot ship logs",
			resp.StatusCode, strings.TrimSpace(string(body)))
	}

	orgs, bodies := loki.writes()
	if len(orgs) != 1 {
		t.Fatalf("loki saw %d writes, want 1", len(orgs))
	}
	if orgs[0] != "team-a" {
		t.Fatalf("loki wrote the batch to tenant %q, want team-a: the connector's own team", orgs[0])
	}
	if bodies[0] != batch {
		t.Fatalf("loki received %q, want the batch verbatim %q", bodies[0], batch)
	}
}

// A caller who has proven no identity must not be able to write anywhere, however
// confidently it names a tenant.
func TestLogIngestRefusesACallerThatProvedNothing(t *testing.T) {
	st, loki, url := ingestFixture(t)
	_, otherKey := connectorFor(t, st, "team-b")

	cases := []struct {
		name string
		auth string
	}{
		{"no credential at all", ""},
		{"a bearer that is not a token", "Bearer not-a-jwt"},
		{"an assertion for a connector that does not exist", "Bearer " + signAssertion(t, otherKey, "no-such-connector", logIngestAudience, time.Now().Add(time.Minute))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := push(t, url, tc.auth, "team-a", `{"streams":[]}`)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("a caller with %s, naming tenant team-a, was answered %d, want 401", tc.name, resp.StatusCode)
			}
		})
	}

	if orgs, _ := loki.writes(); len(orgs) != 0 {
		t.Fatalf("loki was written to %d times by callers who proved nothing, want 0; the tenants written were %v", len(orgs), orgs)
	}
}

// Proving one identity is not proving another. X-Scope-OrgID is a tenant selector
// and the caller does not get to set it, so team-b's connector writes to team-b
// whatever it asks for.
func TestLogIngestIgnoresTheTenantTheCallerNames(t *testing.T) {
	st, loki, url := ingestFixture(t)
	id, key := connectorFor(t, st, "team-b")

	resp := push(t, url, "Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)),
		"team-a", `{"streams":[]}`)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("push answered %d, want 204", resp.StatusCode)
	}

	orgs, _ := loki.writes()
	if len(orgs) != 1 {
		t.Fatalf("loki saw %d writes, want 1", len(orgs))
	}
	if orgs[0] != "team-b" {
		t.Fatalf("team-b's connector asked for tenant team-a and loki wrote to %q, want team-b: the header is a request, not a claim anyone proved", orgs[0])
	}
}

// The channel credential is not an ingest credential. Audience separation is what
// stops one leaking into the other's job.
func TestLogIngestRefusesAChannelAssertion(t *testing.T) {
	st, loki, url := ingestFixture(t)
	id, key := connectorFor(t, st, "team-a")

	resp := push(t, url, "Bearer "+signAssertion(t, key, id, connectorAudience, time.Now().Add(time.Minute)), "", `{"streams":[]}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an assertion minted for the command channel was accepted at log ingest with %d, want 401", resp.StatusCode)
	}
	if orgs, _ := loki.writes(); len(orgs) != 0 {
		t.Fatalf("loki was written to %d times on a channel assertion, want 0", len(orgs))
	}
}

// Revoking a connector deletes its row, so the key its assertions are checked
// against stops resolving and the next batch is refused. There is no second
// credential to remember to withdraw.
func TestLogIngestRefusesARevokedConnector(t *testing.T) {
	st, loki, url := ingestFixture(t)
	id, key := connectorFor(t, st, "team-a")

	auth := "Bearer " + signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute))
	if resp := push(t, url, auth, "", `{"streams":[]}`); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("push before revocation answered %d, want 204", resp.StatusCode)
	}
	if err := st.DeleteConnector(id, "team-a"); err != nil {
		t.Fatalf("DeleteConnector: %v", err)
	}
	if resp := push(t, url, auth, "", `{"streams":[]}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a revoked connector's assertion was still accepted with %d, want 401", resp.StatusCode)
	}
	if orgs, _ := loki.writes(); len(orgs) != 1 {
		t.Fatalf("loki saw %d writes, want 1: the one from before revocation", len(orgs))
	}
}

// An ingest assertion is not spent by its jti, so its expiry is the only thing
// bounding a captured copy. A connector does not get to mint itself a year.
func TestLogIngestRefusesAnAssertionThatOutlivesTheCeiling(t *testing.T) {
	st, loki, url := ingestFixture(t)
	id, key := connectorFor(t, st, "team-a")

	long := signAssertion(t, key, id, logIngestAudience, time.Now().Add(maxLogIngestTTL+time.Hour))
	if resp := push(t, url, "Bearer "+long, "", `{"streams":[]}`); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an assertion expiring an hour past the %s ceiling was answered %d, want 401", maxLogIngestTTL, resp.StatusCode)
	}
	if orgs, _ := loki.writes(); len(orgs) != 0 {
		t.Fatalf("loki was written to %d times on an over-long assertion, want 0", len(orgs))
	}

	// Right up to the ceiling still works, so clock skew does not lock a cluster out.
	ok := signAssertion(t, key, id, logIngestAudience, time.Now().Add(maxLogIngestTTL-time.Minute))
	if resp := push(t, url, "Bearer "+ok, "", `{"streams":[]}`); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("an assertion inside the ceiling was answered %d, want 204", resp.StatusCode)
	}
}

// Loki's answer is the connector's retry decision, so it has to survive the relay.
func TestLogIngestRelaysLokisRefusal(t *testing.T) {
	st, loki, url := ingestFixture(t)
	loki.status = http.StatusTooManyRequests
	id, key := connectorFor(t, st, "team-a")

	resp := push(t, url, "Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)), "", `{"streams":[]}`)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("loki answered 429 and the endpoint relayed %d; a status that is not retryable turns a throttle into lost logs", resp.StatusCode)
	}
}

// Two instances behind a load balancer share the stores and nothing else, so the
// batch has to be accepted by whichever one the balancer picked.
func TestLogIngestWorksOnEitherInstance(t *testing.T) {
	st := store.NewMemory()
	loki := &fakeLokiPush{}
	lokiSrv := httptest.NewServer(loki)
	defer lokiSrv.Close()

	instance := func() *httptest.Server {
		s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(),
			LogIngest: NewLokiIngest(lokiSrv.URL, st)}
		return httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, s.Dispatcher, nil)))
	}
	one, two := instance(), instance()
	defer one.Close()
	defer two.Close()

	id, key := connectorFor(t, st, "team-a")
	for i, inst := range []*httptest.Server{one, two} {
		resp := push(t, inst.URL+"/api/logs/push",
			"Bearer "+signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute)), "", `{"streams":[]}`)
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("instance %d answered %d, want 204", i+1, resp.StatusCode)
		}
	}
	orgs, _ := loki.writes()
	if len(orgs) != 2 || orgs[0] != "team-a" || orgs[1] != "team-a" {
		t.Fatalf("one loki saw %v, want both instances writing to team-a", orgs)
	}
}

// membershipDown is a team store that cannot answer a membership lookup.
type membershipDown struct{ *auth.MemoryStore }

func (membershipDown) GetMembership(context.Context, string, string) (auth.TeamMember, error) {
	return auth.TeamMember{}, errors.New("store down")
}

func TestLogIngestChecksTheMachineOwnersMembership(t *testing.T) {
	f := newDeviceFixture(t)
	loki := &fakeLokiPush{}
	lokiSrv := httptest.NewServer(loki)
	t.Cleanup(lokiSrv.Close)
	f.s.Dispatcher = NewDispatcher()
	f.s.LogIngest = NewLokiIngest(lokiSrv.URL, f.ms)
	app := httptest.NewServer(f.s.OuterHandler(NewConnectorService(f.ms, f.ms, f.s.Dispatcher, nil)))
	t.Cleanup(app.Close)

	enroll := func(id string) ed25519.PrivateKey {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		if err := f.ms.BindEnrollment(id, pub, id, "v1"); err != nil {
			t.Fatalf("BindEnrollment: %v", err)
		}
		return priv
	}
	machine, _, err := f.ms.CreateMachine("acme", f.bob.ID, "bobs-mac")
	if err != nil {
		t.Fatalf("CreateMachine: %v", err)
	}
	machineKey := enroll(machine)
	cluster, clusterKey := connectorFor(t, f.ms, "acme")
	status := func(id string, key ed25519.PrivateKey) int {
		token := signAssertion(t, key, id, logIngestAudience, time.Now().Add(time.Minute))
		return push(t, app.URL+"/api/logs/push", "Bearer "+token, "", "{}").StatusCode
	}

	if got := status(machine, machineKey); got != http.StatusNoContent {
		t.Fatalf("a current member's machine: %d, want 204", got)
	}
	if err := f.as.RemoveMember(context.Background(), "acme", f.bob.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := status(machine, machineKey); got != http.StatusForbidden {
		t.Fatalf("a departed owner's machine: %d, want 403", got)
	}
	if orgs, _ := loki.writes(); len(orgs) != 1 {
		t.Fatalf("loki saw %d writes, want only the member's", len(orgs))
	}
	if got := status(cluster, clusterKey); got != http.StatusNoContent {
		t.Fatalf("a cluster connector: %d, want 204", got)
	}
	f.s.Auth.Store = membershipDown{f.as}
	if got := status(machine, machineKey); got != http.StatusNoContent {
		t.Fatalf("a failed membership lookup: %d, want 204", got)
	}
}
