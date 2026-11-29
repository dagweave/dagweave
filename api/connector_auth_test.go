package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/golang-jwt/jwt/v5"

	"github.com/dagweave/dagweave/store"
)

// mintAssertion signs an EdDSA JWT for sub with the given key and expiry, using
// the connector audience, the wire shape the real connector's TokenSource emits.
func mintAssertion(t *testing.T, key ed25519.PrivateKey, sub string, exp time.Time) string {
	t.Helper()
	return mintAssertionWithJTI(t, key, sub, exp, newTestJTI(t))
}

// newTestJTI returns a jti unique to one minted assertion, as the connector's
// TokenSource does.
func newTestJTI(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("read random: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// mintAssertionWithJTI signs an assertion carrying an explicit jti, so a test can
// present the very same one twice. An empty jti mints the pre-jti wire shape.
func mintAssertionWithJTI(t *testing.T, key ed25519.PrivateKey, sub string, exp time.Time, jti string) string {
	t.Helper()
	claims := jwt.RegisteredClaims{
		ID:        jti,
		Subject:   sub,
		Audience:  jwt.ClaimStrings{connectorAudience},
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(exp),
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign assertion: %v", err)
	}
	return signed
}

// enrolledConnector creates and enrolls a connector, returning its id and the
// private key whose public half is bound to it.
func enrolledConnector(t *testing.T, st *store.Memory) (string, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	id, _, _ := st.CreateConnector("alice", "c")
	if err := st.BindEnrollment(id, pub, "cluster-1", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	return id, priv
}

func TestBearerInterceptorValid(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	token := mintAssertion(t, priv, id, time.Now().Add(time.Minute))
	got, err := i.authenticate("Bearer " + token)
	if err != nil {
		t.Fatalf("authenticate valid: %v", err)
	}
	if got != id {
		t.Fatalf("authenticated id = %q, want %q", got, id)
	}

	// The wrapped unary handler places the id in the request context. It needs its
	// own assertion because the one above has been spent.
	var seen string
	next := func(ctx context.Context, _ connect.AnyRequest) (connect.AnyResponse, error) {
		seen, _ = ConnectorIDFromContext(ctx)
		return connect.NewResponse(&struct{}{}), nil
	}
	req := connect.NewRequest(&struct{}{})
	req.Header().Set("Authorization", "Bearer "+mintAssertion(t, priv, id, time.Now().Add(time.Minute)))
	if _, err := i.WrapUnary(next)(context.Background(), req); err != nil {
		t.Fatalf("WrapUnary: %v", err)
	}
	if seen != id {
		t.Fatalf("context connector id = %q, want %q", seen, id)
	}
}

func TestBearerInterceptorRejections(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	// Missing header.
	if _, err := i.authenticate(""); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("missing token: want Unauthenticated, got %v", err)
	}

	// Expired assertion (well beyond the 30s leeway).
	expired := mintAssertion(t, priv, id, time.Now().Add(-time.Minute))
	if _, err := i.authenticate("Bearer " + expired); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("expired token: want Unauthenticated, got %v", err)
	}

	// Signed by a key that is not the connector's bound key.
	_, wrong, _ := ed25519.GenerateKey(rand.Reader)
	forged := mintAssertion(t, wrong, id, time.Now().Add(time.Minute))
	if _, err := i.authenticate("Bearer " + forged); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("wrong key: want Unauthenticated, got %v", err)
	}

	// Unknown subject (no such connector).
	unknown := mintAssertion(t, priv, "no-such-id", time.Now().Add(time.Minute))
	if _, err := i.authenticate("Bearer " + unknown); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unknown subject: want Unauthenticated, got %v", err)
	}
}

// The audience is the only thing telling a push credential and a channel
// credential apart. log_ingest_test.go covers one direction of that; this covers the
// other. An ingest assertion is minted to sit in a push loop for up to fifteen
// minutes and is never spent by its jti, so one the channel accepted would be a
// long-lived credential for dispatching work.
func TestBearerInterceptorRefusesALogIngestAssertion(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	token := signAssertion(t, priv, id, logIngestAudience, time.Now().Add(time.Minute))
	if _, err := i.authenticate("Bearer " + token); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("an assertion minted for log ingest was accepted on the command channel: %v", err)
	}
}

func TestBearerInterceptorRejectsReplay(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	token := mintAssertion(t, priv, id, time.Now().Add(time.Minute))
	if _, err := i.authenticate("Bearer " + token); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := i.authenticate("Bearer " + token); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("replayed assertion: want Unauthenticated, got %v", err)
	}

	// A second assertion from the same key is a different jti, so the connector is not locked out.
	fresh := mintAssertion(t, priv, id, time.Now().Add(time.Minute))
	if _, err := i.authenticate("Bearer " + fresh); err != nil {
		t.Fatalf("fresh assertion after a replay: %v", err)
	}
}

// The replay record has to be the store, not the process: a captured assertion
// aimed at whichever replica did not see it first must still be refused. Losing
// the replica that authenticated it is the same event as a leader failover.
func TestBearerInterceptorRejectsReplayOnAnotherReplica(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)

	first := newBearerInterceptor(st)
	token := mintAssertion(t, priv, id, time.Now().Add(time.Minute))
	if _, err := first.authenticate("Bearer " + token); err != nil {
		t.Fatalf("first replica: %v", err)
	}

	// The replica that saw it is gone; a brand-new one takes over the same store.
	second := newBearerInterceptor(st)
	if _, err := second.authenticate("Bearer " + token); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("replay against a second replica: want Unauthenticated, got %v", err)
	}
}

// An assertion with no jti leaves nothing to spend, so accepting one reopens the
// replay window the record exists to close.
func TestBearerInterceptorRejectsAssertionWithoutJTI(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	token := mintAssertionWithJTI(t, priv, id, time.Now().Add(time.Minute), "")
	_, err := i.authenticate("Bearer " + token)
	if connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("jti-less assertion: want Unauthenticated, got %v", err)
	}
	// Naming the claim separates this from a signature or expiry failure.
	if !strings.Contains(err.Error(), "jti") {
		t.Fatalf("jti-less assertion: error should name the missing claim, got %v", err)
	}

	// Replay the captured copy: an early return on a missing jti would let it through.
	if _, err := i.authenticate("Bearer " + token); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("replayed jti-less assertion: want Unauthenticated, got %v", err)
	}
}

// An unverifiable assertion must not reach the replay record, or an attacker who
// holds no key can still fill it with jtis of its choosing.
func TestBearerInterceptorDoesNotSpendUnverifiedJTI(t *testing.T) {
	st := store.NewMemory()
	id, priv := enrolledConnector(t, st)
	i := newBearerInterceptor(st)

	jti := newTestJTI(t)
	_, wrong, _ := ed25519.GenerateKey(rand.Reader)
	forged := mintAssertionWithJTI(t, wrong, id, time.Now().Add(time.Minute), jti)
	if _, err := i.authenticate("Bearer " + forged); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("forged assertion: want Unauthenticated, got %v", err)
	}

	// The real connector's assertion carrying that jti is still spendable.
	genuine := mintAssertionWithJTI(t, priv, id, time.Now().Add(time.Minute), jti)
	if _, err := i.authenticate("Bearer " + genuine); err != nil {
		t.Fatalf("genuine assertion after a forgery burned its jti: %v", err)
	}
}

// bearerFor mints one Authorization header value, as the connector's client
// interceptor does for each RPC it sends.
func bearerFor(t *testing.T, key ed25519.PrivateKey, sub string) string {
	t.Helper()
	return "Bearer " + mintAssertion(t, key, sub, time.Now().Add(time.Minute))
}
