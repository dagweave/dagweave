// The S3 trigger is tested with no live AWS and no AWS SDK. Deliveries are real
// SNS-wire-format JSON, genuinely signed with a throwaway in-test RSA key and
// served over an httptest.Server, reusing the fixtures in trigger_sns_test.go.
// Nothing here opens a socket to Amazon.

package api

import (
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// triggerFixture is one store holding an enrolled connector, a workflow and an
// enabled trigger of the given type. Replicas are stood up against it separately,
// so a test can put two API processes on the same store. Both types this receiver serves use it.
type triggerFixture struct {
	st     *store.Memory
	tid    string
	connID string
}

func newTriggerFixture(t *testing.T, triggerType string, config map[string]string) *triggerFixture {
	t.Helper()
	st := store.NewMemory()
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: triggerType, Enabled: true, Config: config,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return &triggerFixture{st: st, tid: tid, connID: connID}
}

// s3FixtureTopic is the topic every event in this file arrives on, and the one
// the fixture triggers bind to.
const s3FixtureTopic = "arn:aws:sns:us-east-1:1:s3-events"

func newS3Fixture(t *testing.T, config map[string]string) *triggerFixture {
	t.Helper()
	return newTriggerFixture(t, store.TriggerTypeS3, config)
}

// replica stands up one API process against the fixture's store. Each gets its own
// Dispatcher, as separate replicas would; the store and the idempotency records
// are the only things they share.
func (f *triggerFixture) replica(t *testing.T, getter snsGetter) (string, *Dispatcher) {
	t.Helper()
	d := NewDispatcher()
	s := &Server{Store: f.st, Connectors: f.st, Runs: f.st, Triggers: f.st,
		Dispatcher: d, Idempotency: f.st, SNSHTTPClient: getter}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(f.st, f.st, d, nil)))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/triggers/" + f.tid + "/sns", d
}

// s3EventJSON builds an S3 event notification exactly as S3 writes it into the SNS
// Message body, including the URL-encoded object key.
func s3EventJSON(bucket, encodedKey, sequencer string) string {
	return fmt.Sprintf(`{"Records":[{"eventVersion":"2.1","eventSource":"aws:s3",`+
		`"awsRegion":"us-east-1","eventTime":"2026-07-20T00:00:00.000Z",`+
		`"eventName":"ObjectCreated:Put","s3":{"s3SchemaVersion":"1.0",`+
		`"bucket":{"name":%q,"arn":"arn:aws:s3:::%s"},`+
		`"object":{"key":%q,"size":42,"eTag":"d41d8cd9","sequencer":%q}}}]}`,
		bucket, bucket, encodedKey, sequencer)
}

// deliverS3 signs an S3 event as an SNS Notification and POSTs it to the receiver.
func deliverS3(t *testing.T, url string, key *rsa.PrivateKey, messageID, body string) int {
	t.Helper()
	m := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: messageID,
		TopicArn:  "arn:aws:sns:us-east-1:1:s3-events",
		Message:   body,
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	return postSNS(t, url, m)
}

// s3Signing returns the in-test signing key plus the fake getter that serves its
// certificate, which is every piece of AWS this file needs.
func s3Signing(t *testing.T) (*rsa.PrivateKey, *fakeSNSGetter) {
	t.Helper()
	priv, certPEM := testRSACert(t)
	return priv, &fakeSNSGetter{certPEM: certPEM}
}

func TestS3NotificationThreadsObjectParams(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	url, d := f.replica(t, getter)

	// A key S3 URL-encodes on the wire must reach the run decoded.
	body := s3EventJSON("landing", "incoming/my+report+2026.csv", "0A1B")
	if code := deliverS3(t, url, key, "m1", body); code != http.StatusAccepted {
		t.Fatalf("S3 notification = %d, want 202", code)
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("want 1 run, got %d", n)
	}
	cmds := d.drain(f.connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("want 1 SubmitWorkflow, got %d", len(cmds))
	}
	got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got["s3Bucket"] != "landing" || got["s3Key"] != "incoming/my report 2026.csv" ||
		got["s3EventName"] != "ObjectCreated:Put" || got["s3Size"] != "42" ||
		got["s3Region"] != "us-east-1" || got["s3ETag"] != "d41d8cd9" {
		t.Fatalf("threaded s3 params = %+v", got)
	}
}

// SNS delivery is at-least-once, so the identical event arriving twice must still
// produce exactly one run.
func TestS3EventDeliveredTwiceDispatchesOneRun(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	url, _ := f.replica(t, getter)

	body := s3EventJSON("landing", "a/b.csv", "SEQ-1")
	if code := deliverS3(t, url, key, "m1", body); code != http.StatusAccepted {
		t.Fatalf("first delivery = %d, want 202", code)
	}
	// Same S3 sequencer under a new MessageId: the same event, not a second one.
	redelivery := deliverS3(t, url, key, "m2-redelivery", body)
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("an event delivered twice must dispatch ONE run, got %d (redelivery=%d)", n, redelivery)
	}
	if redelivery != http.StatusNoContent {
		t.Fatalf("redelivery = %d, want 204", redelivery)
	}
}

// Two replicas sharing one store must not both dispatch the same event, which the
// atomic claim in the idempotency store prevents.
func TestS3SameEventOnTwoReplicasDispatchesOneRun(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	urlA, _ := f.replica(t, getter)
	urlB, _ := f.replica(t, getter)

	body := s3EventJSON("landing", "a/b.csv", "SEQ-2")
	codeA := deliverS3(t, urlA, key, "m1", body)
	codeB := deliverS3(t, urlB, key, "m1", body)

	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("two replicas on one event must dispatch ONE run, got %d (A=%d B=%d)", n, codeA, codeB)
	}
	// Exactly one replica may dispatch; the other must report nothing to do.
	if !(codeA == http.StatusAccepted && codeB == http.StatusNoContent) &&
		!(codeB == http.StatusAccepted && codeA == http.StatusNoContent) {
		t.Fatalf("want one 202 and one 204 across replicas, got A=%d B=%d", codeA, codeB)
	}
}

func TestS3PrefixAndSuffixFilterObjects(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing", "prefix": "incoming/", "suffix": ".csv"})
	url, _ := f.replica(t, getter)

	cases := []struct {
		name, objectKey, sequencer string
		want                       int
	}{
		{"wrong prefix", "archive/x.csv", "S1", http.StatusNoContent},
		{"wrong suffix", "incoming/x.parquet", "S2", http.StatusNoContent},
		{"both match", "incoming/x.csv", "S3", http.StatusAccepted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := s3EventJSON("landing", tc.objectKey, tc.sequencer)
			if code := deliverS3(t, url, key, "msg-"+tc.sequencer, body); code != tc.want {
				t.Fatalf("%s = %d, want %d", tc.name, code, tc.want)
			}
		})
	}
	if n := runCount(t, f.st); n != 1 {
		t.Fatalf("only the matching object may fire, got %d runs", n)
	}
}

// An event from another bucket on a shared topic must not fire the trigger.
func TestS3OtherBucketDoesNotFire(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	url, _ := f.replica(t, getter)

	body := s3EventJSON("someone-elses-bucket", "a/b.csv", "SEQ-9")
	if code := deliverS3(t, url, key, "m1", body); code != http.StatusNoContent {
		t.Fatalf("other bucket = %d, want 204", code)
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("another bucket must dispatch nothing, got %d", n)
	}
}

// S3 sends this when notifications are first configured. It is a valid delivery
// with nothing to fire on, so it must be accepted and ignored.
func TestS3ConfigurationTestEventDispatchesNothing(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	url, _ := f.replica(t, getter)

	body := `{"Service":"Amazon S3","Event":"s3:TestEvent","Time":"2026-07-20T00:00:00.000Z",` +
		`"Bucket":"landing","RequestId":"abc","HostId":"def"}`
	if code := deliverS3(t, url, key, "m1", body); code != http.StatusNoContent {
		t.Fatalf("s3:TestEvent = %d, want 204", code)
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("the setup test event must dispatch nothing, got %d", n)
	}
}

// A bad signature is rejected on an s3 trigger for the same reason it is on an sns
// one: the signature is the only authority the receiver has.
func TestS3BadSignatureIs401(t *testing.T) {
	key, getter := s3Signing(t)
	f := newS3Fixture(t, map[string]string{"topicArn": s3FixtureTopic, "bucket": "landing"})
	url, _ := f.replica(t, getter)

	m := signSNS(t, key, snsMessage{
		Type:      snsTypeNotification,
		MessageId: "m1",
		TopicArn:  "arn:aws:sns:us-east-1:1:s3-events",
		Message:   s3EventJSON("landing", "a/b.csv", "SEQ-1"),
		Timestamp: "2026-07-20T00:00:00.000Z",
	})
	m.Message = s3EventJSON("landing", "evil/take-over.csv", "SEQ-1")
	if code := postSNS(t, url, m); code != http.StatusUnauthorized {
		t.Fatalf("tampered s3 event = %d, want 401", code)
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("bad signature must dispatch nothing, got %d", n)
	}
}

func TestS3RecordParsingAndMatching(t *testing.T) {
	if recs := parseS3Event(`not json at all`); len(recs) != 0 {
		t.Fatalf("a non-JSON body must yield no records, got %d", len(recs))
	}
	if recs := parseS3Event(`{"Records":[{"s3":{"bucket":{"name":"b"},"object":{"key":""}}}]}`); len(recs) != 0 {
		t.Fatalf("a record with no object key must be dropped, got %d", len(recs))
	}
	recs := parseS3Event(s3EventJSON("landing", "a%2Fb+c.csv", "S1"))
	if len(recs) != 1 {
		t.Fatalf("want 1 record, got %d", len(recs))
	}
	// The decoded key is what filters and params both see.
	if got := s3ObjectKey(recs[0].S3.Object.Key); got != "a/b c.csv" {
		t.Fatalf("decoded key = %q, want %q", got, "a/b c.csv")
	}
	if s3Ignored(map[string]string{"prefix": "a/b"}, recs[0]) != "" {
		t.Fatal("prefix must match against the DECODED key")
	}
	// A delete event carries no size, which must not surface as "0".
	del := parseS3Event(`{"Records":[{"eventName":"ObjectRemoved:Delete","s3":{"bucket":{"name":"b"},` +
		`"object":{"key":"gone.csv","sequencer":"S2"}}}]}`)
	if len(del) != 1 {
		t.Fatalf("want 1 delete record, got %d", len(del))
	}
	if _, ok := s3RecordParams(del[0])["s3Size"]; ok {
		t.Fatal("a delete event has no size, so s3Size must be absent rather than 0")
	}
}

// The dedup key names the event, so the same object event redelivered under a new
// SNS MessageId collides, while a genuinely later event on the same key does not.
func TestS3DedupKeyIdentifiesTheEventNotTheDelivery(t *testing.T) {
	first := parseS3Event(s3EventJSON("b", "k.csv", "SEQ-1"))[0]
	later := parseS3Event(s3EventJSON("b", "k.csv", "SEQ-2"))[0]

	if s3DedupKey("t1", "msg-a", first) != s3DedupKey("t1", "msg-b", first) {
		t.Fatal("one event redelivered under two message ids must share a dedup key")
	}
	if s3DedupKey("t1", "msg-a", first) == s3DedupKey("t1", "msg-a", later) {
		t.Fatal("two different events on one object key must not share a dedup key")
	}
	if s3DedupKey("t1", "msg-a", first) == s3DedupKey("t2", "msg-a", first) {
		t.Fatal("two triggers on one event must not share a dedup key")
	}
}

// The refusal below carries a topic ARN. Without one the body also trips the
// unbound-topic check immediately under the bucket guard, which answers 400 too, so
// this test would pass without the guard it is named for. Everything else in the
// body is what the accepted create below it sends.
func TestCreateS3TriggerRequiresBucketAndReturnsReceiverURL(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)

	noBucket := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"s3","enabled":true,` +
		`"snsTopicArn":"arn:aws:sns:us-east-1:123456789012:s3-events"}`)
	refusal := postForError(t, "an s3 trigger with a topic ARN and an empty bucket, the shape "+
		"s3Ignored stops filtering and fires on every bucket riding the topic,",
		srv.URL+"/api/triggers", noBucket)
	if !strings.Contains(refusal, "s3Bucket") {
		t.Fatalf("the create was refused with %q, which is not the bucket requirement; some other "+
			"guard is answering and the s3Bucket one is again untested", refusal)
	}

	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"s3","enabled":true,` +
		`"s3Bucket":"landing","s3Prefix":"incoming/","s3Suffix":".csv",` +
		`"snsTopicArn":"arn:aws:sns:us-east-1:123456789012:s3-events"}`)
	var resp map[string]any
	postJSON(t, srv.URL+"/api/triggers", body, http.StatusOK, &resp)

	if resp["snsUrl"] == nil || resp["snsUrl"].(string) == "" {
		t.Fatalf("an s3 trigger must return the receiver URL to subscribe, got %v", resp["snsUrl"])
	}
	// An s3 trigger mints no secret: the SNS message signature is the authority.
	if resp["secret"] != nil || resp["signingKey"] != nil {
		t.Fatal("an s3 trigger must not mint a secret")
	}
	stored, err := st.GetTriggerByID(resp["id"].(string))
	if err != nil {
		t.Fatalf("GetTriggerByID: %v", err)
	}
	want := map[string]string{"bucket": "landing", "prefix": "incoming/", "suffix": ".csv",
		"topicArn": "arn:aws:sns:us-east-1:123456789012:s3-events"}
	if len(stored.Config) != len(want) {
		t.Fatalf("stored config = %+v, want %+v", stored.Config, want)
	}
	for k, v := range want {
		if stored.Config[k] != v {
			t.Fatalf("stored config[%s] = %q, want %q", k, stored.Config[k], v)
		}
	}
	// The config is non-secret and surfaced, so the UI can show what it is bound to.
	raw, _ := json.Marshal(resp["config"])
	if len(raw) == 0 || string(raw) == "null" {
		t.Fatal("an s3 trigger's config must be surfaced in the view")
	}
}
