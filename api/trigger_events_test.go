package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dagweave/dagweave/store"
)

const eventTopic = "arn:aws:sns:us-east-1:123456789012:uploads"

func lastEvent(t *testing.T, f *triggerFixture) (string, string) {
	t.Helper()
	tr, err := f.st.GetTriggerByID(f.tid)
	if err != nil {
		t.Fatal(err)
	}
	return tr.LastEventOutcome, tr.LastEventDetail
}

func s3Records(records ...[3]string) string {
	var out []string
	for _, r := range records {
		body := s3EventJSON("landing", r[1], r[2])
		body = strings.Replace(body, "ObjectCreated:Put", r[0], 1)
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(body, `{"Records":[`), `]}`))
	}
	return `{"Records":[` + strings.Join(out, ",") + `]}`
}

func sendSNS(t *testing.T, url string, m snsMessage) (int, string) {
	t.Helper()
	body, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(got)
}

func eventFixture(t *testing.T, extra map[string]string) *triggerFixture {
	t.Helper()
	cfg := map[string]string{"topicArn": eventTopic, "bucket": "landing"}
	for k, v := range extra {
		cfg[k] = v
	}
	return newS3Fixture(t, cfg)
}

func disable(t *testing.T, f *triggerFixture) {
	t.Helper()
	tr, err := f.st.GetTriggerByID(f.tid)
	if err != nil {
		t.Fatal(err)
	}
	tr.Enabled = false
	if err := f.st.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
}

func notification(id, topic, message string) snsMessage {
	return snsMessage{Type: snsTypeNotification, MessageId: id, TopicArn: topic, Message: message,
		Timestamp: "2026-07-20T00:00:00.000Z"}
}

func TestDisabledSNSTriggerConfirmsAndSaysItIsOff(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	disable(t, f)
	url, _ := f.replica(t, getter)

	confirm := signSNS(t, key, snsMessage{Type: snsTypeSubscriptionConfirmation, MessageId: "c1",
		TopicArn: eventTopic, Token: "tok", Message: "confirm", Timestamp: "2026-07-20T00:00:00.000Z",
		SubscribeURL: "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription"})
	if code, _ := sendSNS(t, url, confirm); code != http.StatusOK {
		t.Fatalf("confirmation on a disabled trigger = %d, want 200", code)
	}
	if out, _ := lastEvent(t, f); out != store.EventConfirmed {
		t.Fatalf("outcome = %q, want confirmed", out)
	}
	code, body := sendSNS(t, url, signSNS(t, key, notification("n1", eventTopic, s3EventJSON("landing", "a.csv", "1"))))
	if code != http.StatusConflict || !strings.Contains(body, errTriggerOff.Error()) {
		t.Fatalf("notification on a disabled trigger = %d %s, want 409 saying it is off", code, body)
	}
	if out, _ := lastEvent(t, f); out != store.EventRefused {
		t.Fatalf("outcome = %q, want refused", out)
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("disabled trigger ran %d times", n)
	}

	// A stranger reads the same as a wrong URL: wrong topic, then a bad signature.
	unknownCode, unknown := sendSNS(t, strings.Replace(url, f.tid, "nope", 1),
		signSNS(t, key, notification("x", eventTopic, "hi")))
	wrong := signSNS(t, key, notification("w", "arn:aws:sns:us-east-1:999999999999:theirs", "hi"))
	bad := signSNS(t, key, notification("b", eventTopic, "hi"))
	bad.Message = "tampered"
	for name, m := range map[string]snsMessage{"wrong topic": wrong, "bad signature": bad} {
		if code, body := sendSNS(t, url, m); code != unknownCode || body != unknown {
			t.Errorf("%s on a disabled trigger = %d %s, want %d %s", name, code, body, unknownCode, unknown)
		}
	}
}

func TestDisabledWebhookTellsOnlyItsHolder(t *testing.T) {
	srv, st, tid, secret := webhookTestServer(t)
	signedSrv, signedSt, signedID, signingKey := signedWebhookTestServer(t)
	off := func(st *store.Memory, id string) {
		tr, err := st.GetTriggerByID(id)
		if err != nil {
			t.Fatal(err)
		}
		tr.Enabled = false
		if err := st.UpdateTrigger(tr); err != nil {
			t.Fatal(err)
		}
	}
	off(st, tid)
	off(signedSt, signedID)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	signedURL := signedSrv.URL + "/api/triggers/" + signedID + "/webhook"
	body := []byte("{}")
	now := time.Now()
	cases := []struct {
		name string
		st   *store.Memory
		send func() int
		want int
	}{
		{"right secret", st, func() int { code, _ := postWebhook(t, url, secret, body); return code }, http.StatusConflict},
		{"wrong secret", st, func() int { code, _ := postWebhook(t, url, "wrong", body); return code }, http.StatusNotFound},
		{"right signature", signedSt, func() int { return postSignedWebhook(t, signedURL, signingKey, now, body) }, http.StatusConflict},
		{"wrong signature", signedSt, func() int { return postSignedWebhook(t, signedURL, "wrong", now, body) }, http.StatusNotFound},
	}
	for _, c := range cases {
		if code := c.send(); code != c.want {
			t.Errorf("%s on a disabled webhook = %d, want %d", c.name, code, c.want)
		}
		if n := runCount(t, c.st); n != 0 {
			t.Errorf("%s on a disabled webhook wrote %d runs", c.name, n)
		}
	}
}

func TestOnlyUploadsStartRunsAndTheRestSayWhy(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, map[string]string{"prefix": "incoming/", "suffix": ".csv"})
	url, _ := f.replica(t, getter)
	send := func(id, message string) int {
		code, _ := sendSNS(t, url, signSNS(t, key, notification(id, eventTopic, message)))
		return code
	}
	cases := []struct{ name, message, mention string }{
		{"delete", s3Records([3]string{"ObjectRemoved:Delete", "incoming/a.csv", "1"}), "ObjectRemoved:Delete"},
		{"suffix", s3EventJSON("landing", "incoming/a.txt", "2"), ".csv"},
		{"prefix", s3EventJSON("landing", "data/a.csv", "3"), "incoming/"},
		{"bucket", s3EventJSON("other", "incoming/a.csv", "4"), "other"},
		{"test event", `{"Service":"Amazon S3","Event":"s3:TestEvent"}`, "test event"},
		{"no records", `{"hello":1}`, "no S3 records"},
	}
	for _, c := range cases {
		if code := send(c.name, c.message); code != http.StatusNoContent {
			t.Errorf("%s = %d, want 204", c.name, code)
		}
		if out, detail := lastEvent(t, f); out != store.EventIgnored || !strings.Contains(detail, c.mention) {
			t.Errorf("%s recorded %q %q, want ignored mentioning %q", c.name, out, detail, c.mention)
		}
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("ignored events ran %d times", n)
	}

	mixed := s3Records(
		[3]string{"ObjectRemoved:Delete", "incoming/gone.csv", "5"},
		[3]string{"ObjectCreated:Copy", "incoming/b.csv", "6"},
		[3]string{"ObjectCreated:Put", "incoming/c.csv", "7"})
	if code := send("mixed", mixed); code != http.StatusAccepted {
		t.Fatalf("mixed = %d, want 202", code)
	}
	out, detail := lastEvent(t, f)
	if out != store.EventStarted || !strings.HasPrefix(detail, "2 runs, ignored 1") {
		t.Fatalf("mixed recorded %q %q", out, detail)
	}
	// A redelivery starts nothing and does not overwrite what happened.
	if code := send("mixed", mixed); code != http.StatusNoContent {
		t.Fatalf("duplicate = %d, want 204", code)
	}
	if o, d := lastEvent(t, f); o != out || d != detail || runCount(t, f.st) != 2 {
		t.Fatalf("duplicate changed the record to %q %q", o, d)
	}
}

// failsSecondRun breaks the second run write only.
type failsSecondRun struct {
	*store.Memory
	n atomic.Int32
}

func (r *failsSecondRun) CreateRun(run store.Run) (string, error) {
	if r.n.Add(1) == 2 {
		return "", errors.New("run store down")
	}
	return r.Memory.CreateRun(run)
}

func TestOneFailedRecordAmongSeveralIsRecorded(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	d := NewDispatcher()
	runs := &failsSecondRun{Memory: f.st}
	s := &Server{Store: f.st, Connectors: f.st, Runs: runs, Triggers: f.st,
		Dispatcher: d, Idempotency: f.st, SNSHTTPClient: getter}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(f.st, f.st, d, nil)))
	t.Cleanup(srv.Close)
	url := srv.URL + "/api/triggers/" + f.tid + "/sns"

	body := s3Records([3]string{"ObjectCreated:Put", "a", "1"}, [3]string{"ObjectCreated:Put", "b", "2"},
		[3]string{"ObjectCreated:Put", "c", "3"})
	if code, _ := sendSNS(t, url, signSNS(t, key, notification("m", eventTopic, body))); code != http.StatusAccepted {
		t.Fatalf("= %d, want 202", code)
	}
	out, detail := lastEvent(t, f)
	if out != store.EventStarted || !strings.HasPrefix(detail, "2 runs, 1 failed:") {
		t.Fatalf("recorded %q %q", out, detail)
	}
}

// eventWrites counts record writes and can be told to fail them.
type eventWrites struct {
	*store.Memory
	n    atomic.Int32
	fail bool
}

func (e *eventWrites) RecordTriggerEvent(id string, at time.Time, outcome, detail string) error {
	e.n.Add(1)
	if e.fail {
		return errors.New("disk full")
	}
	return e.Memory.RecordTriggerEvent(id, at, outcome, detail)
}

func eventServer(t *testing.T, f *triggerFixture, w *eventWrites, getter snsGetter) string {
	t.Helper()
	d := NewDispatcher()
	s := &Server{Store: f.st, Connectors: f.st, Runs: f.st, Triggers: w,
		Dispatcher: d, Idempotency: f.st, SNSHTTPClient: getter}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(f.st, f.st, d, nil)))
	t.Cleanup(srv.Close)
	return srv.URL + "/api/triggers/" + f.tid + "/sns"
}

func TestFailedEventRecordChangesNothing(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	w := &eventWrites{Memory: f.st, fail: true}
	url := eventServer(t, f, w, getter)
	m := signSNS(t, key, notification("m", eventTopic, s3EventJSON("landing", "a", "1")))
	first, _ := sendSNS(t, url, m)
	again, _ := sendSNS(t, url, m)
	if first != http.StatusAccepted || again != http.StatusNoContent || runCount(t, f.st) != 1 {
		t.Fatalf("first=%d again=%d runs=%d", first, again, runCount(t, f.st))
	}
	if w.n.Load() == 0 {
		t.Fatal("no record was attempted")
	}
}

func TestWrongTopicIsRecordedAndAFloodIsBounded(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	w := &eventWrites{Memory: f.st}
	url := eventServer(t, f, w, getter)

	unsigned := notification("u", "arn:aws:sns:us-east-1:999999999999:theirs", "hi")
	unsigned.SigningCertURL = "https://sns.us-east-1.amazonaws.com/cert.pem"
	unsigned.SignatureVersion, unsigned.Signature = "1", "bm8="
	if code, _ := sendSNS(t, url, unsigned); code != http.StatusUnauthorized || w.n.Load() != 0 {
		t.Fatalf("unsigned wrong topic = %d with %d writes, want 401 and none", code, w.n.Load())
	}

	wrong := signSNS(t, key, notification("w", "arn:aws:sns:us-east-1:123456789012:theirs", "hi"))
	limited := 0
	for range 4 * webhookBurst {
		if code, _ := sendSNS(t, url, wrong); code == http.StatusTooManyRequests {
			limited++
		}
	}
	out, detail := lastEvent(t, f)
	if out != store.EventRefused || !strings.Contains(detail, ":theirs") {
		t.Fatalf("recorded %q %q", out, detail)
	}
	if limited == 0 || int(w.n.Load()) > 2*webhookBurst {
		t.Fatalf("limited=%d writes=%d", limited, w.n.Load())
	}
}

// Knowing only the id must not make the server fetch; once it holds the key, any account is named.
func TestOtherAccountsTopicIsRecordedWithoutAFetch(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	url, _ := f.replica(t, getter)
	theirs := signSNS(t, key, notification("w", "arn:aws:sns:us-east-1:999999999999:theirs", "hi"))
	sendSNS(t, url, theirs)
	if out, _ := lastEvent(t, f); out != "" || len(getter.certFetches) != 0 {
		t.Fatalf("outcome %q after %d fetches, want nothing", out, len(getter.certFetches))
	}
	sendSNS(t, url, signSNS(t, key, notification("ok", eventTopic, `{}`)))
	sendSNS(t, url, theirs)
	if out, detail := lastEvent(t, f); out != store.EventRefused || !strings.Contains(detail, ":theirs") {
		t.Fatalf("recorded %q %q", out, detail)
	}
}

func TestBadSignatureRecordsNothing(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, nil)
	url, _ := f.replica(t, getter)
	m := signSNS(t, key, notification("m", eventTopic, "x"))
	m.Message = "tampered"
	sendSNS(t, url, m)
	if out, _ := lastEvent(t, f); out != "" {
		t.Fatalf("recorded %q for an unsigned message", out)
	}
}

func TestEventDetailIsCappedOnACharacterBoundary(t *testing.T) {
	key, getter := s3Signing(t)
	f := eventFixture(t, map[string]string{"suffix": ".csv"})
	url, _ := f.replica(t, getter)
	long := "first/" + strings.Repeat("é", 1000) + "%00%ff/last.txt"
	sendSNS(t, url, signSNS(t, key, notification("m", eventTopic, s3EventJSON("landing", long, "1"))))
	_, detail := lastEvent(t, f)
	if !strings.HasPrefix(detail, "Key first/") || !strings.HasSuffix(detail, "last.txt does not end with .csv") ||
		!utf8.ValidString(detail) {
		t.Fatalf("a long key lost an end or the reason: %q", detail)
	}
	if n := utf8.RuneCountInString(eventDetail(strings.Repeat("é", 400))); n != eventDetailMax {
		t.Fatalf("capped detail is %d characters, want %d", n, eventDetailMax)
	}
	if got := eventDetail("a\x00b\xffc"); strings.ContainsRune(got, 0) || !utf8.ValidString(got) {
		t.Fatalf("detail kept bytes a database refuses: %q", got)
	}
}
