// The webhook receiver's per-trigger bucket must not be charged on an id out of the URL before anything about the request is checked, or anyone who learned an id could hold that endpoint at 429 for as long as they kept sending. These tests pin the two halves of the trade: a delivery that authenticates is never refused by that bucket, and a delivery that does not still runs out of it. Every request carries its own source address, so the per-IP bucket never answers and the per-trigger one is the only candidate.

package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// lockoutFixture holds the handler once: webhookHandler builds its limiter at mount time, so a fresh handler per request would hand every request a fresh bucket and prove nothing.
type lockoutFixture struct {
	handler  http.HandlerFunc
	st       *store.Memory
	signedID string
	key      string
	plainID  string
	secret   string
}

// newLockoutFixture builds one server carrying both flavours of webhook trigger: a signed one whose credential is an HMAC, and an unsigned one whose credential is the bearer secret. The charge comes after both credentials are checked, and each needs its own test.
func newLockoutFixture(t *testing.T) *lockoutFixture {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	key, secret := "test-signing-key-xyz", "test-webhook-secret-abc123"
	signedID, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true,
		SigningKey: key,
	})
	if err != nil {
		t.Fatalf("CreateTrigger signed: %v", err)
	}
	plainID, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true,
		SecretHash: store.HashToken(secret),
	})
	if err != nil {
		t.Fatalf("CreateTrigger unsigned: %v", err)
	}
	return &lockoutFixture{handler: s.webhookHandler(), st: st,
		signedID: signedID, key: key, plainID: plainID, secret: secret}
}

// freshWebhookHost puts one request on its own source address inside a chosen /24.
func freshWebhookHost(subnet, host int) string {
	return fmt.Sprintf("203.0.%d.%d:1111", subnet, host)
}

// webhookReqFrom is a bare receiver request: the mux would fill the path value in,
// so a direct handler call has to.
func webhookReqFrom(tid, remote string, body []byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/triggers/"+tid+"/webhook", bytes.NewReader(body))
	r.SetPathValue("id", tid)
	r.RemoteAddr = remote
	return r
}

// signedWebhookFrom signs "timestamp.body" with key, whether or not key is the one
// the trigger holds.
func signedWebhookFrom(f *lockoutFixture, key, remote string, body []byte) int {
	tsStr := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(body)

	r := webhookReqFrom(f.signedID, remote, body)
	r.Header.Set(webhookTimestampHeader, tsStr)
	r.Header.Set(webhookSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	f.handler(w, r)
	return w.Code
}

// plainWebhookFrom presents a bearer secret against tid, which need not exist.
func plainWebhookFrom(f *lockoutFixture, tid, secret, remote string) int {
	r := webhookReqFrom(tid, remote, nil)
	r.Header.Set(webhookSecretHeader, secret)
	w := httptest.NewRecorder()
	f.handler(w, r)
	return w.Code
}

// The issue. A stranger who has learned a trigger id sprays it with signatures they
// cannot compute, from a different address every time so only the per-trigger
// bucket can be draining, and then the real sender's delivery arrives.
func TestWebhookFloodCannotSilenceASignedTrigger(t *testing.T) {
	f := newLockoutFixture(t)
	body := []byte(`{"n":1}`)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		signedWebhookFrom(f, "not-the-signing-key", freshWebhookHost(113, i+1), body)
	}

	if code := signedWebhookFrom(f, f.key, freshWebhookHost(114, 9), body); code != http.StatusAccepted {
		t.Fatalf("a correctly signed delivery after %d forged ones from strangers = %d, want 202; "+
			"knowing the trigger id is enough to hold the endpoint shut", attempts, code)
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("the signed delivery dispatched %d runs, want 1", n)
	}
}

// The unsigned trigger has no HMAC, only the bearer secret, and the charge comes after that compare. Same property, different credential.
func TestWebhookFloodCannotSilenceAnUnsignedTrigger(t *testing.T) {
	f := newLockoutFixture(t)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		plainWebhookFrom(f, f.plainID, "not-the-secret", freshWebhookHost(113, i+1))
	}

	if code := plainWebhookFrom(f, f.plainID, f.secret, freshWebhookHost(114, 9)); code != http.StatusAccepted {
		t.Fatalf("the correct bearer secret after %d wrong ones from strangers = %d, want 202; "+
			"a secret the sender holds must not be refused by a budget a stranger spent", attempts, code)
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("the authenticated delivery dispatched %d runs, want 1", n)
	}
}

// The other half of the trade. Charging only after the credential check must not switch the budget off: wrong secrets against one id still run it out, even when every request arrives from its own address and the per-IP bucket never binds.
func TestWebhookBruteForceStillRefused(t *testing.T) {
	f := newLockoutFixture(t)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		code := plainWebhookFrom(f, f.plainID, fmt.Sprintf("guess-%d", i), freshWebhookHost(113, i+1))
		if code == http.StatusTooManyRequests {
			return
		}
		if code != http.StatusNotFound {
			t.Fatalf("attempt %d = %d, want 404 or 429", i, code)
		}
	}
	t.Fatalf("%d wrong secrets against one trigger id, each from its own source address, were all "+
		"answered 404; the per-trigger budget is spending nothing", attempts)
}

// attemptsBeforeWebhookThrottled counts the 404s a wrong secret against tid earns
// before the first 429, every request from its own address inside subnet. what
// names the id in the failure, because a raw generated id tells a reader nothing.
func attemptsBeforeWebhookThrottled(t *testing.T, f *lockoutFixture, subnet int, what, tid string) int {
	t.Helper()
	for i := 0; i < webhookBurst*2; i++ {
		if plainWebhookFrom(f, tid, "not-the-secret", freshWebhookHost(subnet, i+1)) == http.StatusTooManyRequests {
			return i
		}
	}
	t.Fatalf("%s (%s) was never throttled in %d attempts", what, tid, webhookBurst*2)
	return 0
}

// Charging only where there is a trigger to charge would hand back the enumeration the uniform 404 denies: the id that 429s sooner is the id that exists. Both refusal paths spend the same key at the same point.
func TestWebhookThrottleDoesNotEnumerateTriggerIds(t *testing.T) {
	f := newLockoutFixture(t)

	known := attemptsBeforeWebhookThrottled(t, f, 113, "a real trigger id", f.plainID)
	unknown := attemptsBeforeWebhookThrottled(t, f, 114, "an id nobody issued", "0123456789abcdef")
	if known != unknown {
		t.Fatalf("the throttle arrived after %d attempts on a real trigger id and %d on one nobody "+
			"issued; the 429 says which ids exist", known, unknown)
	}
}
