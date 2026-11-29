package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// TestKeyedLimiterBounded proves the per-key limiter map cannot grow without bound: the id key is unauthenticated and attacker-controlled, so after inserting far more distinct keys than the cap, the active generation stays within the cap and total tracked keys stay within ~2x it.
func TestKeyedLimiterBounded(t *testing.T) {
	k := newKeyedLimiter(webhookRatePerSec, webhookBurst, webhookLimiterMax)
	for i := 0; i < webhookLimiterMax*3; i++ {
		k.allow("key-" + strconv.Itoa(i))
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.cur) > webhookLimiterMax {
		t.Fatalf("active generation grew past cap: %d > %d", len(k.cur), webhookLimiterMax)
	}
	if len(k.cur)+len(k.prev) > 2*webhookLimiterMax {
		t.Fatalf("total tracked keys exceed 2x cap: %d", len(k.cur)+len(k.prev))
	}
}

// webhookTestServer builds an auth-off server with an enrolled connector, a
// stored workflow, and one enabled webhook trigger with a known secret.
func webhookTestServer(t *testing.T) (*httptest.Server, *store.Memory, string, string) {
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

	secret := "test-webhook-secret-abc123"
	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true,
		SecretHash: store.HashToken(secret),
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	_ = tid
	return srv, st, tid, secret
}

// postWebhook sends a webhook POST with an optional secret header and returns the
// status code and (on 202) the runId.
func postWebhook(t *testing.T, url, secret string, body []byte) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set(webhookSecretHeader, secret)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		RunID string `json:"runId"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out.RunID
}

func runCount(t *testing.T, st *store.Memory) int {
	t.Helper()
	runs, _ := st.ListRuns(store.GlobalOwner)
	return len(runs)
}

// signedWebhookTestServer mirrors webhookTestServer but the trigger opts into
// HMAC signing: it carries a known raw SigningKey and no bearer secret.
func signedWebhookTestServer(t *testing.T) (*httptest.Server, *store.Memory, string, string) {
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

	key := "test-signing-key-xyz"
	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true,
		SigningKey: key,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st, tid, key
}

// postSignedWebhook signs "timestamp.body" with key and sends the timestamp +
// signature headers (no bearer secret), returning the status code.
func postSignedWebhook(t *testing.T, url, key string, ts time.Time, body []byte) int {
	t.Helper()
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(webhookTimestampHeader, tsStr)
	req.Header.Set(webhookSignatureHeader, sig)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestSignedWebhookValidSignatureDispatches(t *testing.T) {
	srv, st, tid, key := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	code := postSignedWebhook(t, url, key, time.Now(), []byte(`{"hello":"world"}`))
	if code != http.StatusAccepted {
		t.Fatalf("valid signature = %d, want 202", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("want 1 run created, got %d", n)
	}
}

func TestSignedWebhookBadSignatureIs404(t *testing.T) {
	srv, st, tid, _ := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	// Correct headers but the MAC is computed with the wrong key.
	code := postSignedWebhook(t, url, "wrong-key", time.Now(), []byte(`{}`))
	if code != http.StatusNotFound {
		t.Fatalf("bad signature = %d, want 404", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("bad signature must write no run, got %d", n)
	}
}

func TestSignedWebhookStaleAndFutureTimestampIs404(t *testing.T) {
	srv, st, tid, key := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	// Stale: 6 minutes in the past (outside the ±300s window).
	if code := postSignedWebhook(t, url, key, time.Now().Add(-6*time.Minute), []byte(`{}`)); code != http.StatusNotFound {
		t.Fatalf("stale timestamp = %d, want 404", code)
	}
	// Future: 6 minutes ahead (symmetric window).
	if code := postSignedWebhook(t, url, key, time.Now().Add(6*time.Minute), []byte(`{}`)); code != http.StatusNotFound {
		t.Fatalf("future timestamp = %d, want 404", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("out-of-window timestamps must write no run, got %d", n)
	}
}

func TestSignedWebhookReplayIs404(t *testing.T) {
	srv, st, tid, key := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	ts := time.Now()
	body := []byte(`{"n":1}`)
	// First send is accepted.
	if code := postSignedWebhook(t, url, key, ts, body); code != http.StatusAccepted {
		t.Fatalf("first signed send = %d, want 202", code)
	}
	// Byte-identical replay (same ts + signature) is rejected.
	if code := postSignedWebhook(t, url, key, ts, body); code != http.StatusNotFound {
		t.Fatalf("replayed signed send = %d, want 404", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("replay must dispatch nothing, want 1 run got %d", n)
	}
}

func TestSignedWebhookMissingHeadersIs404(t *testing.T) {
	srv, st, tid, _ := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	// No signature headers (and no bearer secret) against a signed trigger.
	code, _ := postWebhook(t, url, "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("missing signature headers = %d, want 404", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("missing headers must write no run, got %d", n)
	}
}

func TestWebhookUnsignedTriggerIgnoresSignature(t *testing.T) {
	srv, st, tid, secret := webhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	// Signed with the trigger's own key, which on an unsigned trigger is the empty string, so anyone holding the id can compute it.
	if code := postSignedWebhook(t, url, "", time.Now(), nil); code != http.StatusNotFound {
		t.Fatalf("a signature valid under the trigger's empty signing key = %d, want 404; the branch on SigningKey is all that keeps an unsigned trigger shut to a caller who knows its id", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("want no run, got %d", n)
	}
	// The correct bearer secret still governs and dispatches.
	if code, _ := postWebhook(t, url, secret, nil); code != http.StatusAccepted {
		t.Fatalf("correct secret on unsigned trigger = %d, want 202", code)
	}
}

func TestWebhookCorrectSecretDispatches(t *testing.T) {
	srv, st, tid, secret := webhookTestServer(t)
	code, runID := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", secret, nil)
	if code != http.StatusAccepted {
		t.Fatalf("correct secret = %d, want 202", code)
	}
	if runID == "" {
		t.Fatal("want a runId")
	}
	if runCount(t, st) != 1 {
		t.Fatalf("want 1 run created, got %d", runCount(t, st))
	}
	run, _ := st.GetRun(runID, store.GlobalOwner)
	if run.TriggerID != tid {
		t.Fatalf("run.TriggerID = %q, want %q", run.TriggerID, tid)
	}
}

// webhookPayloadParams maps a webhook body's top-level JSON scalars to run params:
// strings/numbers/bools become string params (numbers keep
// their exact token), nested objects/arrays/null are skipped, and a non-object /
// empty / malformed body yields nil (a param-free dispatch stays byte-identical).
func TestWebhookPayloadParams(t *testing.T) {
	tests := []struct {
		name string
		body string
		want map[string]string
	}{
		{"flat scalars", `{"region":"eu-west","retries":3,"dryRun":true,"ratio":1.5}`,
			map[string]string{"region": "eu-west", "retries": "3", "dryRun": "true", "ratio": "1.5"}},
		{"nested, array, null skipped", `{"keep":"yes","obj":{"a":1},"arr":[1,2],"nul":null}`,
			map[string]string{"keep": "yes"}},
		{"empty body", ``, nil},
		{"whitespace only", "  \n ", nil},
		{"json array not object", `[1,2,3]`, nil},
		{"json scalar not object", `"hello"`, nil},
		{"malformed", `{not json`, nil},
		{"only non-scalars", `{"obj":{},"arr":[]}`, nil},
		{"large int kept exact", `{"id":900719925474099300}`,
			map[string]string{"id": "900719925474099300"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := webhookPayloadParams([]byte(tc.body))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("webhookPayloadParams(%q) = %+v, want %+v", tc.body, got, tc.want)
			}
		})
	}
}

// End-to-end: a webhook's JSON body is threaded into the dispatched run as
// parameters: its top-level scalar fields land in the submitted Workflow's
// spec.arguments.parameters, so the workflow reads the event.
func TestWebhookBodyThreadedAsRunParams(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	secret := "test-webhook-secret-abc123"
	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeWebhook, Enabled: true,
		SecretHash: store.HashToken(secret),
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)

	body := []byte(`{"region":"eu-west","retries":3,"dryRun":true}`)
	code, runID := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", secret, body)
	if code != http.StatusAccepted || runID == "" {
		t.Fatalf("webhook dispatch = %d runID=%q, want 202 + runId", code, runID)
	}
	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("webhook dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	got := paramMapFromManifest(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
	if got["region"] != "eu-west" || got["retries"] != "3" || got["dryRun"] != "true" {
		t.Fatalf("threaded params = %+v, want region=eu-west retries=3 dryRun=true", got)
	}
}

func TestWebhookWrongSecretIs404AndWritesNoRun(t *testing.T) {
	srv, st, tid, _ := webhookTestServer(t)
	code, _ := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", "wrong-secret", nil)
	if code != http.StatusNotFound {
		t.Fatalf("wrong secret = %d, want 404", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("wrong secret must write no run, got %d", n)
	}
}

func TestWebhookUnknownIdIsIdentical404(t *testing.T) {
	srv, _, tid, _ := webhookTestServer(t)
	// Bad secret on a real id and any secret on an unknown id are indistinguishable.
	bad, _ := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", "wrong", nil)
	unknown, _ := postWebhook(t, srv.URL+"/api/triggers/does-not-exist/webhook", "whatever", nil)
	if bad != http.StatusNotFound || unknown != http.StatusNotFound {
		t.Fatalf("want identical 404s, got bad=%d unknown=%d", bad, unknown)
	}
}

func TestWebhookDisabledIs404(t *testing.T) {
	srv, st, tid, secret := webhookTestServer(t)
	// Disable the trigger; a correct secret must now be a 404.
	tr, _ := st.GetTrigger(tid, store.GlobalOwner)
	tr.Enabled = false
	if err := st.UpdateTrigger(tr); err != nil {
		t.Fatalf("disable: %v", err)
	}
	code, _ := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", secret, nil)
	if code != http.StatusNotFound {
		t.Fatalf("disabled trigger = %d, want 404", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("disabled trigger must write no run, got %d", n)
	}
}

func TestWebhookOversizedBodyRejected(t *testing.T) {
	srv, st, tid, secret := webhookTestServer(t)
	big := bytes.Repeat([]byte("x"), maxBody+1024)
	code, _ := postWebhook(t, srv.URL+"/api/triggers/"+tid+"/webhook", secret, big)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body = %d, want 413", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("oversized body must write no run, got %d", n)
	}
}

func TestWebhookRateLimited(t *testing.T) {
	srv, _, tid, _ := webhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	// Hammer well past the burst with a wrong secret (never dispatches). Some
	// requests must be rejected with 429.
	got429 := false
	for i := 0; i < webhookBurst*3; i++ {
		code, _ := postWebhook(t, url, "wrong", nil)
		if code == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("expected a 429 once the per-trigger/per-IP burst is exhausted")
	}
}
