// GitHub delivers at least once, and the receiver's dedup must hold across instances. With
// two instances behind a load balancer, a redelivery sent to the other one must not fire
// the run a second time. These tests build that second instance for real: its own Server,
// dispatcher and handler, sharing only the store.

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// githubWebhookInstance is the other container. triggers is taken separately so a
// test can hand this instance a store whose spend-once record is broken.
func githubWebhookInstance(t *testing.T, st *store.Memory, triggers store.TriggerStore) *httptest.Server {
	t.Helper()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: triggers, Dispatcher: d,
		GitHubWebhookSecret: githubTestSecret}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv
}

// The issue: one delivery, accepted by whichever instance the load balancer picked,
// redelivered onto the one that never saw it.
func TestGithubRedeliveryRefusedByTheOtherInstance(t *testing.T) {
	one, st := githubWebhookTestServer(t)
	two := githubWebhookInstance(t, st, st)
	body := githubPushBody("acme/widget", "refs/heads/main")

	if code := postGithub(t, one.URL+"/api/webhooks/github", githubTestSecret, "push", "dup", body); code != http.StatusAccepted {
		t.Fatalf("the first delivery to instance one = %d, want 202", code)
	}

	if code := postGithub(t, two.URL+"/api/webhooks/github", githubTestSecret, "push", "dup", body); code != http.StatusOK {
		t.Fatalf("the same delivery id redelivered to instance two = %d, want 200; instance two never "+
			"saw the id, so round-robin turns delivery dedup off across the pair rather than merely "+
			"loosening it", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("the redelivery dispatched a second run: %d runs, want 1; GitHub retries every "+
			"delivery it is unsure about and one push must not become two pipelines", n)
	}
}

// A record that could not be read has not said this delivery is new, and the one
// answer we may not give is the one that dispatches. GitHub retries a 503 carrying
// the same id, so refusing costs a delay rather than the run.
func TestGithubDeliveryFailsClosedWhenTheDedupStoreErrors(t *testing.T) {
	_, st := githubWebhookTestServer(t)
	down := githubWebhookInstance(t, st, nonceStoreDown{st})
	body := githubPushBody("acme/widget", "refs/heads/main")

	code := postGithub(t, down.URL+"/api/webhooks/github", githubTestSecret, "push", "d-down", body)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("a delivery whose dedup check errored = %d, want 503; with the record unreachable "+
			"we cannot tell a first delivery from a redelivery", code)
	}
	if n := runCount(t, st); n != 0 {
		t.Fatalf("a delivery whose dedup check errored dispatched %d runs, want 0; an errored check "+
			"that falls through to dispatch is a dedup any outage switches off", n)
	}
}
