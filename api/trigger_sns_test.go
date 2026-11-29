package api

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// The SNS receiver is unit-tested without live AWS: a fake snsGetter serves an
// in-test self-signed RSA certificate for the cert fetch and records the
// SubscribeURL confirmations, and messages are signed with the matching test key.

// snsFixtureTopic is the topic every message in this file is published from, and
// the one the fixture triggers bind to.
const snsFixtureTopic = "arn:aws:sns:us-east-1:1:t"

// fakeSNSGetter serves the test signing certificate for any ".pem" URL and
// records every other GET as a subscription-confirmation fetch.
type fakeSNSGetter struct {
	certPEM        []byte
	certErr        error
	certFetches    []string
	subscribeCalls []string
	subscribeCode  int
	// certByURL serves a different certificate at a named URL, which is what an AWS
	// rotation looks like from here: a second key, at a URL nobody has fetched yet.
	certByURL map[string][]byte
}

func (f *fakeSNSGetter) Get(u string) (*http.Response, error) {
	if strings.Contains(u, ".pem") {
		f.certFetches = append(f.certFetches, u)
		if f.certErr != nil {
			return nil, f.certErr
		}
		body := f.certPEM
		if rotated, ok := f.certByURL[u]; ok {
			body = rotated
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	f.subscribeCalls = append(f.subscribeCalls, u)
	code := f.subscribeCode
	if code == 0 {
		code = 200
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("<ok/>"))}, nil
}

// testRSACert generates a throwaway RSA key + self-signed certificate PEM used to
// sign and verify SNS messages in-test.
func testRSACert(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// signSNS fills SignatureVersion + SigningCertURL (unless already set) and signs
// the message's canonical string-to-sign with the test key (SHA1 / version 1).
func signSNS(t *testing.T, key *rsa.PrivateKey, m snsMessage) snsMessage {
	t.Helper()
	m.SignatureVersion = "1"
	if m.SigningCertURL == "" {
		m.SigningCertURL = "https://sns.us-east-1.amazonaws.com/SimpleNotificationService-abc.pem"
	}
	sts, err := snsStringToSign(m)
	if err != nil {
		t.Fatalf("snsStringToSign: %v", err)
	}
	sum := sha1.Sum(sts)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, sum[:])
	if err != nil {
		t.Fatalf("SignPKCS1v15: %v", err)
	}
	m.Signature = base64.StdEncoding.EncodeToString(sig)
	return m
}

// snsTestServer builds an auth-off server with an enrolled connector, a stored
// workflow, and one enabled sns trigger (with optional config), wiring the fake
// getter so the receiver never touches the network.
func snsTestServer(t *testing.T, getter snsGetter, config map[string]string) (*httptest.Server, *store.Memory, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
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
		Namespace: "argo", Type: store.TriggerTypeSNS, Enabled: true, Config: config,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st, tid
}

// postSNS marshals the message and POSTs it to the trigger's sns receiver,
// returning the status code.
func postSNS(t *testing.T, url string, m snsMessage) int {
	t.Helper()
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// snsNotification signs one Notification. Everything except the id and the body
// is held fixed, so a test varies exactly the field it is making a point about.
func snsNotification(t *testing.T, key *rsa.PrivateKey, messageID, body string) snsMessage {
	t.Helper()
	return signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: messageID,
		TopicArn:  "arn:aws:sns:us-east-1:1:t",
		Message:   body,
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
}

func TestSNSSubscriptionConfirmationFetchesSubscribeURL(t *testing.T) {
	key, certPEM := testRSACert(t)
	getter := &fakeSNSGetter{certPEM: certPEM}
	srv, st, tid := snsTestServer(t, getter, map[string]string{"topicArn": snsFixtureTopic})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	subURL := "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription&Token=xyz"
	m := signSNS(t, key, snsMessage{
		Type:         snsTypeSubscriptionConfirmation,
		MessageId:    "m1",
		Token:        "xyz",
		TopicArn:     "arn:aws:sns:us-east-1:1:t",
		Message:      "confirm me",
		Timestamp:    "2026-07-20T00:00:00.000Z",
		SubscribeURL: subURL,
	})
	if code := postSNS(t, url, m); code != http.StatusOK {
		t.Fatalf("SubscriptionConfirmation = %d, want 200", code)
	}
	if len(getter.subscribeCalls) != 1 || getter.subscribeCalls[0] != subURL {
		t.Fatalf("want one SubscribeURL fetch of %q, got %v", subURL, getter.subscribeCalls)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("SubscriptionConfirmation must dispatch nothing, got %d", n)
	}
}

func TestSNSNotificationValidSignatureDispatches(t *testing.T) {
	key, certPEM := testRSACert(t)
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, map[string]string{"topicArn": snsFixtureTopic})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	m := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: "m2",
		TopicArn:  "arn:aws:sns:us-east-1:1:t",
		Subject:   "hello",
		Message:   `{"key":"value"}`,
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	if code := postSNS(t, url, m); code != http.StatusAccepted {
		t.Fatalf("valid Notification = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("valid Notification must dispatch one run, got %d", n)
	}
}

func TestSNSNotificationBadSignatureIs401(t *testing.T) {
	key, certPEM := testRSACert(t)
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, map[string]string{"topicArn": snsFixtureTopic})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	m := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: "m3",
		TopicArn:  "arn:aws:sns:us-east-1:1:t",
		Message:   "original",
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	// Tamper with the signed content after signing: the signature no longer matches.
	m.Message = "tampered"
	if code := postSNS(t, url, m); code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d, want 401", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("bad signature must dispatch nothing, got %d", n)
	}
}

func TestSNSNonCertHostRejected(t *testing.T) {
	key, certPEM := testRSACert(t)
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, map[string]string{"topicArn": snsFixtureTopic})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	// A correctly-signed message whose SigningCertURL points at a non-SNS host is
	// rejected before the cert is ever fetched (SSRF/forged-cert guard).
	m := signSNS(t, key, snsMessage{
		Type:           snsTypeNotification,
		MessageId:      "m4",
		TopicArn:       "arn:aws:sns:us-east-1:1:t",
		Message:        "hi",
		Timestamp:      "2026-07-20T00:00:00.000Z",
		SigningCertURL: "https://evil.example.com/SimpleNotificationService-abc.pem",
	})
	if code := postSNS(t, url, m); code != http.StatusUnauthorized {
		t.Fatalf("non-SNS cert host = %d, want 401", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("non-SNS cert host must dispatch nothing, got %d", n)
	}
}

// SNS resends a notification it did not get a timely 200 for, so the same
// message arriving twice must still produce exactly one run.
func TestSNSNotificationDeliveredTwiceDispatchesOneRun(t *testing.T) {
	key, certPEM := testRSACert(t)
	f := newTriggerFixture(t, store.TriggerTypeSNS, map[string]string{"topicArn": snsFixtureTopic})
	url, _ := f.replica(t, &fakeSNSGetter{certPEM: certPEM})

	m := snsNotification(t, key, "msg-1", `{"order":"A-1"}`)
	if code := postSNS(t, url, m); code != http.StatusAccepted {
		t.Fatalf("first delivery = %d, want 202", code)
	}
	// A retry is the identical bytes: same id, same body, same signature.
	redelivery := postSNS(t, url, m)
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("a notification delivered twice must dispatch ONE run, got %d (redelivery=%d)", n, redelivery)
	}
	if redelivery != http.StatusNoContent {
		t.Fatalf("redelivery = %d, want 204", redelivery)
	}
}

// Two replicas sharing one store must not both dispatch one message, which is
// what the atomic claim in the idempotency store is there to prevent.
func TestSNSSameMessageOnTwoReplicasDispatchesOneRun(t *testing.T) {
	key, certPEM := testRSACert(t)
	f := newTriggerFixture(t, store.TriggerTypeSNS, map[string]string{"topicArn": snsFixtureTopic})
	urlA, _ := f.replica(t, &fakeSNSGetter{certPEM: certPEM})
	urlB, _ := f.replica(t, &fakeSNSGetter{certPEM: certPEM})

	m := snsNotification(t, key, "msg-2", `{"order":"A-2"}`)
	codeA := postSNS(t, urlA, m)
	codeB := postSNS(t, urlB, m)

	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("two replicas on one message must dispatch ONE run, got %d (A=%d B=%d)", n, codeA, codeB)
	}
	// Exactly one replica may dispatch; the other must report nothing to do.
	if !(codeA == http.StatusAccepted && codeB == http.StatusNoContent) &&
		!(codeB == http.StatusAccepted && codeA == http.StatusNoContent) {
		t.Fatalf("want one 202 and one 204 across replicas, got A=%d B=%d", codeA, codeB)
	}
}

// The counterweight to the two tests above: dedup must not swallow real work.
// The identical-body case is the one that matters, because a body hash is the
// obvious wrong key and this is what catches it. Two publishes of "the nightly
// export is ready" are two events and owe two runs.
func TestSNSDifferentNotificationsDispatchTwoRuns(t *testing.T) {
	key, certPEM := testRSACert(t)
	f := newTriggerFixture(t, store.TriggerTypeSNS, map[string]string{"topicArn": snsFixtureTopic})
	url, _ := f.replica(t, &fakeSNSGetter{certPEM: certPEM})

	same := `{"event":"nightly-export-ready"}`
	if code := postSNS(t, url, snsNotification(t, key, "msg-3", same)); code != http.StatusAccepted {
		t.Fatalf("first publish = %d, want 202", code)
	}
	if code := postSNS(t, url, snsNotification(t, key, "msg-4", same)); code != http.StatusAccepted {
		t.Fatalf("second publish of the same text = %d, want 202", code)
	}
	if code := postSNS(t, url, snsNotification(t, key, "msg-5", `{"event":"something-else"}`)); code != http.StatusAccepted {
		t.Fatalf("third publish = %d, want 202", code)
	}
	if n := runCount(t, f.st); n != 3 {
		t.Fatalf("three separate publishes owe three runs, got %d", n)
	}
}

// The key names the message, so the trigger it fires is part of it and nothing
// about the delivery attempt is.
func TestSNSDedupKeyIdentifiesTheMessageNotTheDelivery(t *testing.T) {
	if snsDedupKey("t1", "msg-a") != snsDedupKey("t1", "msg-a") {
		t.Fatal("one message redelivered must claim the same key both times")
	}
	if snsDedupKey("t1", "msg-a") == snsDedupKey("t1", "msg-b") {
		t.Fatal("two published messages must not share a dedup key")
	}
	if snsDedupKey("t1", "msg-a") == snsDedupKey("t2", "msg-a") {
		t.Fatal("two triggers on one topic must not share a dedup key")
	}
}

func TestSNSNotificationTopicMismatchRejected(t *testing.T) {
	key, certPEM := testRSACert(t)
	// The trigger is bound to a specific topic ARN.
	bound := "arn:aws:sns:us-east-1:1:bound-topic"
	srv, st, tid := snsTestServer(t, &fakeSNSGetter{certPEM: certPEM}, map[string]string{"topicArn": bound})
	url := srv.URL + "/api/triggers/" + tid + "/sns"

	// A signature-valid message from a different topic must not fire the trigger.
	m := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: "m5",
		TopicArn:  "arn:aws:sns:us-east-1:1:other-topic",
		Message:   "hi",
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	if code := postSNS(t, url, m); code != http.StatusUnauthorized {
		t.Fatalf("topic mismatch = %d, want 401", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("topic mismatch must dispatch nothing, got %d", n)
	}

	// The same message from the bound topic fires.
	ok := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: "m6",
		TopicArn:  bound,
		Message:   "hi",
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	if code := postSNS(t, url, ok); code != http.StatusAccepted {
		t.Fatalf("bound topic = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("bound topic must dispatch one run, got %d", n)
	}
}
