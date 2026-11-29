// The SNS receiver's per-trigger bucket is charged only after the delivery passes the topic compare,
// so knowing a trigger id does not let anyone hold the endpoint at 429. These tests pin both halves: a
// delivery signed by the bound topic is never refused by that bucket, and everything else still runs
// out of it. Every request below carries its own source address, so the per-IP bucket never answers.

package api

import (
	"bytes"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// snsLockoutFixture holds the handler once: snsHandler builds its limiter at mount time, so a fresh
// handler per request would give every request a fresh bucket and prove nothing. The fake getter is
// shared too, because how often it is asked for a certificate is itself an assertion.
type snsLockoutFixture struct {
	handler http.HandlerFunc
	st      *store.Memory
	getter  *fakeSNSGetter
	key     *rsa.PrivateKey
	tid     string
}

const snsLockoutTopic = "arn:aws:sns:us-east-1:111111111111:bound"

func newSNSLockoutFixture(t *testing.T) *snsLockoutFixture {
	t.Helper()
	key, certPEM := testRSACert(t)
	st := store.NewMemory()
	d := NewDispatcher()
	getter := &fakeSNSGetter{certPEM: certPEM}
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		Idempotency: st, SNSHTTPClient: getter}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeSNS, Enabled: true,
		Config: map[string]string{"topicArn": snsLockoutTopic},
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return &snsLockoutFixture{handler: s.snsHandler(), st: st, getter: getter, key: key, tid: tid}
}

// snsFrom delivers one message to tid from its own source address inside subnet.
func snsFrom(f *snsLockoutFixture, tid string, m snsMessage, subnet, host int) int {
	body, _ := json.Marshal(m)
	return snsRawFrom(f, tid, body, subnet, host)
}

// snsRawFrom is snsFrom for a body that is not a marshalled snsMessage.
func snsRawFrom(f *snsLockoutFixture, tid string, body []byte, subnet, host int) int {
	r := httptest.NewRequest(http.MethodPost, "/api/triggers/"+tid+"/sns", bytes.NewReader(body))
	r.SetPathValue("id", tid)
	r.RemoteAddr = fmt.Sprintf("203.0.%d.%d:1111", subnet, host)
	w := httptest.NewRecorder()
	f.handler(w, r)
	return w.Code
}

// strangerTopicMessage is what a stranger holding only the trigger id can send:
// well-formed JSON naming somebody else's topic. The signature is junk, but the
// version and the cert URL are shaped like AWS's, because a message that fails
// the cheap host check never reaches the fetch and the test below is about which
// check refuses first.
func strangerTopicMessage(n int) snsMessage {
	return snsMessage{
		Type:             snsTypeNotification,
		MessageId:        fmt.Sprintf("stranger-%d", n),
		TopicArn:         fmt.Sprintf("arn:aws:sns:us-east-1:999999999999:not-yours-%d", n),
		Message:          "hi",
		Timestamp:        "2026-07-20T00:00:00.000Z",
		SignatureVersion: "1",
		SigningCertURL:   "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-abc.pem",
		Signature:        base64.StdEncoding.EncodeToString([]byte("not a signature")),
	}
}

// forgedSignatureMessage names the bound topic but carries a signature over
// different content, so it is refused one check later than the topic mismatch is.
func forgedSignatureMessage(t *testing.T, f *snsLockoutFixture, n int) snsMessage {
	t.Helper()
	m := signSNS(t, f.key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: fmt.Sprintf("forged-%d", n),
		TopicArn:  snsLockoutTopic,
		Message:   "original",
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	m.Message = "tampered"
	return m
}

// realDelivery is what AWS sends for the topic the trigger is bound to.
func realDelivery(t *testing.T, f *snsLockoutFixture, messageID string) snsMessage {
	t.Helper()
	return signSNS(t, f.key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: messageID,
		TopicArn:  snsLockoutTopic,
		Message:   `{"order":"A-1"}`,
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
}

// The issue. A stranger who has learned a trigger id sprays it from a different
// address every time, so only the per-trigger bucket can be draining, and then
// the real delivery arrives.
func TestSNSFloodCannotSilenceABoundTopicDelivery(t *testing.T) {
	f := newSNSLockoutFixture(t)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		snsFrom(f, f.tid, strangerTopicMessage(i), 113, i+1)
	}

	if code := snsFrom(f, f.tid, realDelivery(t, f, "real-1"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("a delivery from the bound topic after %d strangers' topics = %d, want 202; "+
			"knowing the trigger id is enough to hold the endpoint shut", attempts, code)
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("the bound-topic delivery dispatched %d runs, want 1", n)
	}
}

// The other refusal a stranger can reach: an AWS account can have its own topic
// signed and replay that message here, so a valid-looking signature over the
// bound topic's name must not drain the bucket either.
func TestSNSForgedSignatureFloodCannotSilenceADelivery(t *testing.T) {
	f := newSNSLockoutFixture(t)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		snsFrom(f, f.tid, forgedSignatureMessage(t, f, i), 113, i+1)
	}

	if code := snsFrom(f, f.tid, realDelivery(t, f, "real-2"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("a correctly signed delivery after %d forged ones from strangers = %d, want 202; "+
			"a signature the sender holds must not be refused by a budget a stranger spent", attempts, code)
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("the signed delivery dispatched %d runs, want 1", n)
	}
}

// The other half of the trade. Moving the charge behind the credential must not
// switch the budget off: refusals against one id still run it out, even when every
// request arrives from its own address and the per-IP bucket never binds.
func TestSNSBruteForceStillRefused(t *testing.T) {
	f := newSNSLockoutFixture(t)

	attempts := webhookBurst * 2
	for i := 0; i < attempts; i++ {
		code := snsFrom(f, f.tid, strangerTopicMessage(i), 113, i+1)
		if code == http.StatusTooManyRequests {
			return
		}
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401 or 429", i, code)
		}
	}
	t.Fatalf("%d strangers' topics against one trigger id, each from its own source address, were "+
		"all answered 401; the per-trigger budget is spending nothing", attempts)
}

// attemptsBeforeSNSThrottled counts the refusals a stranger earns against tid
// before the first 429, every request from its own address inside subnet. what
// names the id in the failure, because a raw generated id tells a reader nothing.
func attemptsBeforeSNSThrottled(t *testing.T, f *snsLockoutFixture, subnet int, what, tid string) int {
	t.Helper()
	for i := 0; i < webhookBurst*2; i++ {
		if snsFrom(f, tid, strangerTopicMessage(i), subnet, i+1) == http.StatusTooManyRequests {
			return i
		}
	}
	t.Fatalf("%s (%s) was never throttled in %d attempts", what, tid, webhookBurst*2)
	return 0
}

// The 404 and the 401 are different answers, so the throttle must not be a third. Charging only
// where there is a trigger would make the 429 arrive sooner for an id that exists, a second oracle on
// top of the status codes.
func TestSNSThrottleDoesNotEnumerateTriggerIds(t *testing.T) {
	f := newSNSLockoutFixture(t)

	known := attemptsBeforeSNSThrottled(t, f, 113, "a real trigger id", f.tid)
	unknown := attemptsBeforeSNSThrottled(t, f, 114, "an id nobody issued", "0123456789abcdef")
	if known != unknown {
		t.Fatalf("the throttle arrived after %d attempts on a real trigger id and %d on one nobody "+
			"issued; the 429 says which ids exist on top of whatever the 404 said", known, unknown)
	}
}

// The reason the topic compare sits ahead of the signature check. Verifying a
// signature means fetching a certificate over the network, and the bucket no
// longer gates that, so it must not be reachable by a caller who has only the id.
func TestSNSWrongTopicCostsNoCertificateFetch(t *testing.T) {
	f := newSNSLockoutFixture(t)

	for i := 0; i < webhookBurst; i++ {
		if code := snsFrom(f, f.tid, strangerTopicMessage(i), 113, i+1); code != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, code)
		}
	}
	if n := len(f.getter.certFetches); n != 0 {
		t.Fatalf("a stranger's topic pulled the signing certificate %d times; with the charge off the "+
			"gate the compare has to refuse before the fetch, or the id alone buys an outbound request "+
			"per attempt", n)
	}

	if code := snsFrom(f, f.tid, realDelivery(t, f, "real-3"), 114, 9); code != http.StatusAccepted {
		t.Fatalf("bound-topic delivery = %d, want 202", code)
	}
	if n := len(f.getter.certFetches); n != 1 {
		t.Fatalf("the bound topic's delivery fetched the certificate %d times, want 1", n)
	}
}

// The parse sits ahead of the lookup so a malformed body is one answer for every
// id. Behind the lookup it would be a free existence check: no charge, and a 400
// only for ids that exist.
func TestSNSMalformedBodyAnswersTheSameForEveryId(t *testing.T) {
	f := newSNSLockoutFixture(t)

	junk := []byte("{not json")
	known := snsRawFrom(f, f.tid, junk, 113, 1)
	unknown := snsRawFrom(f, "0123456789abcdef", junk, 114, 1)
	if known != http.StatusBadRequest || unknown != http.StatusBadRequest {
		t.Fatalf("a malformed body = %d on a real trigger id and %d on one nobody issued, want 400 "+
			"for both; an unreadable body must not report whether the id exists", known, unknown)
	}
}
