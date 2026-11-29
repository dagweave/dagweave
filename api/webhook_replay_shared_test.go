// A deployment can put a load balancer in front of two app instances, and a replay guard held in one process's map would be gone: a replay round-robined onto the other instance meets an empty set and fires the workflow again. These tests build that second instance for real, with its own Server and handler, sharing only the store a second container would.

package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// signedWebhookInstance is the other container: its own Server, dispatcher and
// handler, sharing only the store. triggers is taken separately so a test can
// hand this instance a store whose spend-once record is broken.
func signedWebhookInstance(t *testing.T, st *store.Memory, triggers store.TriggerStore) *httptest.Server {
	t.Helper()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: triggers, Dispatcher: d}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv
}

// postSignedWebhookSpelled signs "timestamp.body" and lets the caller re-spell the
// hex before it goes on the wire, which is how the same MAC arrives looking different.
func postSignedWebhookSpelled(t *testing.T, url, key string, ts time.Time, body []byte, spell func(string) string) int {
	t.Helper()
	tsStr := strconv.FormatInt(ts.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(body)

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(webhookTimestampHeader, tsStr)
	req.Header.Set(webhookSignatureHeader, spell(hex.EncodeToString(mac.Sum(nil))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

// The issue: one signed delivery, accepted by whichever instance the load balancer
// picked, replayed onto the one that never saw it.
func TestSignedWebhookReplayRefusedByTheOtherInstance(t *testing.T) {
	one, st, tid, key := signedWebhookTestServer(t)
	two := signedWebhookInstance(t, st, st)

	ts := time.Now()
	body := []byte(`{"n":1}`)
	if code := postSignedWebhook(t, one.URL+"/api/triggers/"+tid+"/webhook", key, ts, body); code != http.StatusAccepted {
		t.Fatalf("the first signed delivery to instance one = %d, want 202", code)
	}

	if code := postSignedWebhook(t, two.URL+"/api/triggers/"+tid+"/webhook", key, ts, body); code != http.StatusNotFound {
		t.Fatalf("the same signed delivery replayed against instance two = %d, want 404; instance two "+
			"never saw the nonce, so round-robin turns signature replay protection off across the pair "+
			"rather than merely loosening it", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("the replay dispatched a second run: %d runs, want 1; a signed delivery fires once "+
			"however many instances stand behind the load balancer", n)
	}
}

// nonceStoreDown is the shared trigger store with its spend-once record
// unreachable, which is the database blip that must not read as "never seen".
type nonceStoreDown struct{ *store.Memory }

func (nonceStoreDown) ConsumeWebhookNonce(string, time.Time) error {
	return errors.New("dial tcp 10.0.0.5:5432: connect: connection refused")
}

// A check that could not run has not said the delivery is fresh, so nothing may dispatch on it.
func TestSignedWebhookFailsClosedWhenTheNonceStoreErrors(t *testing.T) {
	_, st, tid, key := signedWebhookTestServer(t)
	down := signedWebhookInstance(t, st, nonceStoreDown{st})

	code := postSignedWebhook(t, down.URL+"/api/triggers/"+tid+"/webhook", key, time.Now(), []byte(`{"n":1}`))
	if code != http.StatusServiceUnavailable {
		t.Fatalf("a signed delivery whose replay check errored = %d, want 503; with the record "+
			"unreachable we cannot tell a first delivery from a replay, and the one answer we may "+
			"not give is the one that dispatches", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("a delivery whose replay check errored dispatched %d runs, want 0; an errored check "+
			"that falls through to accept is a replay guard that any outage switches off", n)
	}
}

// One MAC has several legal spellings, so the nonce is keyed on the decoded
// bytes; keying on the header text would let all but the first spelling replay for free.
func TestSignedWebhookNonceIgnoresSignatureSpelling(t *testing.T) {
	srv, st, tid, key := signedWebhookTestServer(t)
	url := srv.URL + "/api/triggers/" + tid + "/webhook"
	ts := time.Now()
	body := []byte(`{"n":1}`)

	if code := postSignedWebhook(t, url, key, ts, body); code != http.StatusAccepted {
		t.Fatalf("the first signed delivery = %d, want 202", code)
	}

	spellings := map[string]func(string) string{
		"uppercase hex":         func(sig string) string { return "sha256=" + strings.ToUpper(sig) },
		"no sha256= prefix":     func(sig string) string { return sig },
		"the same as the first": func(sig string) string { return "sha256=" + sig },
	}
	for name, spell := range spellings {
		if code := postSignedWebhookSpelled(t, url, key, ts, body, spell); code != http.StatusNotFound {
			t.Fatalf("the accepted delivery replayed with its signature written as %s = %d, want 404; "+
				"the same MAC in a second spelling is the same delivery and must be spent already", name, code)
		}
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("re-spelling the signature dispatched extra runs: %d, want 1", n)
	}
}
