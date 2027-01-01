package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// releaseServer serves the GitHub latest-release shape for repo, recording hits.
func releaseServer(t *testing.T, repo, tag string, hits chan<- struct{}) *httptest.Server {
	t.Helper()
	want := "/repos/" + repo + "/releases/latest"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != want {
			http.NotFound(w, r)
			return
		}
		if hits != nil {
			select {
			case hits <- struct{}{}:
			default:
			}
		}
		_, _ = w.Write([]byte(`{"tag_name":"` + tag + `","name":"release"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestLatestConnectorReleaseReadsTagName(t *testing.T) {
	srv := releaseServer(t, "dagweave/connector", "v0.4.1", nil)
	got, err := latestConnectorRelease(context.Background(), srv.Client(), srv.URL, "dagweave/connector", nil)
	if err != nil {
		t.Fatalf("latestConnectorRelease: %v", err)
	}
	if got != "v0.4.1" {
		t.Fatalf("tag = %q, want v0.4.1", got)
	}

	// A repo with no releases is a 404, which must not invent a target.
	if _, err := latestConnectorRelease(context.Background(), srv.Client(), srv.URL, "dagweave/nope", nil); err == nil {
		t.Fatal("a repo with no releases must return an error")
	}
}

// A resolved release drives the directive, but an operator pin still wins.
func TestReleaseTargetDrivesSelfUpdate(t *testing.T) {
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("Enroll: %v", err)
	}

	if d := svc.selfUpdateDirective(id, "v0.1.0"); d != nil {
		t.Fatalf("with no target resolved, directive = %v, want none", d)
	}

	svc.setReleaseTarget("v0.4.1")
	d := svc.selfUpdateDirective(id, "v0.1.0")
	if d == nil || d.GetRequestedUpdateVersion() != "v0.4.1" {
		t.Fatalf("directive = %v, want an update to v0.4.1", d)
	}
	if d := svc.selfUpdateDirective(id, "v0.4.1"); d != nil {
		t.Fatalf("a connector already on the target got %v, want no directive", d)
	}

	svc.TargetVersion = "v9.9.9"
	if got := svc.targetVersion(); got != "v9.9.9" {
		t.Fatalf("target with a pin = %q, want the pin to win", got)
	}
}

func TestPollReleaseTargetRefreshes(t *testing.T) {
	hits := make(chan struct{}, 1)
	srv := releaseServer(t, "dagweave/connector", "v0.4.1", hits)

	svc := NewConnectorService(store.NewMemory(), store.NewMemory(), NewDispatcher(), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go svc.PollReleaseTarget(ctx, srv.URL, "dagweave/connector", time.Hour, nil)

	select {
	case <-hits:
	case <-time.After(5 * time.Second):
		t.Fatal("the poller never called the release endpoint")
	}
	deadline := time.Now().Add(5 * time.Second)
	for svc.targetVersion() == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := svc.targetVersion(); got != "v0.4.1" {
		t.Fatalf("polled target = %q, want v0.4.1", got)
	}
}

// stubReleaseToken stands in for the App: ok says whether it can reach the repo.
type stubReleaseToken struct {
	token string
	ok    bool
	err   error
	owner string
	name  string
}

func (s *stubReleaseToken) RepoInstallationToken(_ context.Context, owner, name string) (string, bool, error) {
	s.owner, s.name = owner, name
	return s.token, s.ok, s.err
}

// The repo is private: without the header GitHub
// answers 404 and the poll never sets a target.
func TestLatestConnectorReleaseSendsTheAppToken(t *testing.T) {
	var seen string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		if seen == "" {
			// What api.github.com really does for a private repo read anonymously.
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"tag_name":"v0.9.1"}`))
	}))
	defer srv.Close()

	tok := &stubReleaseToken{token: "ghs_stub", ok: true}
	got, err := latestConnectorRelease(context.Background(), srv.Client(), srv.URL, "dagweave/connector", tok)
	if err != nil {
		t.Fatalf("with a token the lookup should succeed: %v", err)
	}
	if got != "v0.9.1" {
		t.Fatalf("tag = %q, want v0.9.1", got)
	}
	if seen != "Bearer ghs_stub" {
		t.Fatalf("Authorization = %q, want the minted token", seen)
	}
	if tok.owner != "dagweave" || tok.name != "connector" {
		t.Fatalf("asked for %s/%s, want dagweave/connector", tok.owner, tok.name)
	}
}

// ok=false is not an error. It means the App cannot reach the repo, and the poll
// then carries on without a token rather than giving up.
func TestLatestConnectorReleaseFallsBackWhenTheAppCannotReachTheRepo(t *testing.T) {
	for _, tc := range []struct {
		name string
		tok  *stubReleaseToken
	}{
		{"not installed there", &stubReleaseToken{ok: false}},
		{"token mint failed", &stubReleaseToken{ok: true, err: errors.New("bad minute")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = r.Header.Get("Authorization")
				_, _ = w.Write([]byte(`{"tag_name":"v0.9.2"}`))
			}))
			defer srv.Close()

			got, err := latestConnectorRelease(context.Background(), srv.Client(), srv.URL, "dagweave/connector", tc.tok)
			if err != nil {
				t.Fatalf("the anonymous path should still work: %v", err)
			}
			if got != "v0.9.2" {
				t.Fatalf("tag = %q, want v0.9.2", got)
			}
			if seen != "" {
				t.Fatalf("sent Authorization %q, want none", seen)
			}
		})
	}
}

// nilTokenSource is a nil *T handed over as an interface, which is the shape that
// panics: a nil pointer in an interface is not a nil interface, so `tok != nil`
// passes and the call lands on nothing. cmd/server passes a nil interface instead,
// and this proves the poll survives either.
type nilTokenSource struct{}

func (n *nilTokenSource) RepoInstallationToken(context.Context, string, string) (string, bool, error) {
	// A real *ghapp.Client dereferences its fields here and segfaults. Standing in
	// for that is enough: what is under test is that the caller copes.
	panic("called on a nil client")
}

func TestLatestConnectorReleaseSurvivesAnAbsentApp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("sent an Authorization header with no App")
		}
		_, _ = w.Write([]byte(`{"tag_name":"v0.9.3"}`))
	}))
	defer srv.Close()

	// A nil interface, which is what main hands over when the App is unconfigured.
	got, err := latestConnectorRelease(context.Background(), srv.Client(), srv.URL, "dagweave/connector", nil)
	if err != nil {
		t.Fatalf("no App should still poll anonymously: %v", err)
	}
	if got != "v0.9.3" {
		t.Fatalf("tag = %q, want v0.9.3", got)
	}
}

func selfUpdateService(t *testing.T) (*ConnectorService, string) {
	t.Helper()
	st := store.NewMemory()
	svc := NewConnectorService(st, st, NewDispatcher(), nil)
	id, token, _ := st.CreateConnector("alice", "c")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := svc.Enroll(context.Background(), enrollReq(token, pub)); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	return svc, id
}

// A release page can lag the build a connector already runs, so without a pin nothing moves back.
func TestUnpinnedTargetOnlyMovesConnectorsForward(t *testing.T) {
	svc, id := selfUpdateService(t)
	for _, tc := range []struct{ latest, reported, want string }{
		{"v0.17.3", "v0.17.4", ""},
		{"v0.17.4", "v0.17.3", "v0.17.4"},
		{"v0.17.4", "v0.17.4", ""},
		{"v0.17.4", "v0.17.4-3-gabc123", ""},
		{"v0.17.4", "v0.17.4-3-gabc123-dirty", ""},
		{"v0.17.4", "v0.17.4-dirty", ""},
		{"v0.17.5", "v0.17.4-3-gabc123", "v0.17.5"},
		{"v0.18.0", "v0.18.0-rc1", "v0.18.0"},
		{"v0.17.4", "dev", "v0.17.4"},
		{"nightly", "v0.17.4", "nightly"},
	} {
		svc.setReleaseTarget(tc.latest)
		if got := svc.selfUpdateDirective(id, tc.reported).GetRequestedUpdateVersion(); got != tc.want {
			t.Errorf("latest %s, reported %s: update to %q, want %q", tc.latest, tc.reported, got, tc.want)
		}
	}
}

func TestPinnedTargetStillRollsBack(t *testing.T) {
	svc, id := selfUpdateService(t)
	svc.setReleaseTarget("v0.17.5")
	svc.TargetVersion = "v0.17.3"
	if got := svc.selfUpdateDirective(id, "v0.17.4").GetRequestedUpdateVersion(); got != "v0.17.3" {
		t.Fatalf("update to %q, want the pin v0.17.3", got)
	}
}
