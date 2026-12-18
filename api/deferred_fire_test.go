package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// flipConnStore reports every owner's connectors but those of staysOnline as gone quiet while offline is set.
type flipConnStore struct {
	store.ConnectorStore
	offline     atomic.Bool
	staysOnline string
}

func (f *flipConnStore) GetConnector(id, owner string) (store.Connector, error) {
	c, err := f.ConnectorStore.GetConnector(id, owner)
	if err == nil && f.offline.Load() && (f.staysOnline == "" || owner != f.staysOnline) {
		stale := time.Now().Add(-5 * time.Minute)
		c.Status, c.LastSeenAt = store.ConnectorStatusOnline, &stale
	}
	return c, err
}

type deferredWorld struct {
	url       string
	st        *store.Memory
	srv       *Server
	conn      *flipConnStore
	wfID      string
	connID    string
	prTrigger bool
}

func newDeferredWorld(t *testing.T) *deferredWorld {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	conn := &flipConnStore{ConnectorStore: st}
	s := &Server{Store: st, Connectors: conn, Runs: st, Triggers: st, Dispatcher: d, Audit: st, GitHubWebhookSecret: githubTestSecret}
	s.Queue = s.NewRunQueue(time.Hour)
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	_, err = st.CreateTrigger(store.Trigger{OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true, GitRepo: "acme/widget", GitBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return &deferredWorld{url: srv.URL, st: st, srv: s, conn: conn, wfID: wfID, connID: connID}
}

func (w *deferredWorld) push(t *testing.T, branch, sha string) {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"ref":"refs/heads/%s","after":"%s","repository":{"full_name":"acme/widget"}}`, branch, sha))
	if code := postGithub(t, w.url+"/api/webhooks/github", githubTestSecret, "push", "d-"+sha, body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}
}

func (w *deferredWorld) pull(t *testing.T, number int, sha string) {
	t.Helper()
	if !w.prTrigger {
		w.prTrigger = true
		if _, err := w.st.CreateTrigger(store.Trigger{OwnerID: store.GlobalOwner, WorkflowID: w.wfID, ConnectorID: w.connID,
			Namespace: "argo", Type: store.TriggerTypeGithub, GitEvent: store.GitEventPullRequest, Enabled: true, GitRepo: "acme/widget", GitBranch: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte(fmt.Sprintf(`{"action":"synchronize","number":%d,"pull_request":{"number":%d,"head":{"sha":"%s"},"base":{"ref":"main"}},"repository":{"full_name":"acme/widget"}}`, number, number, sha))
	if code := postGithub(t, w.url+"/api/webhooks/github", githubTestSecret, "pull_request", "d-pr-"+sha, body); code != http.StatusAccepted {
		t.Fatalf("pull_request = %d, want 202", code)
	}
}

// runs lists "<sha>:<PHASE>" for every run of the owner.
func (w *deferredWorld) runs(t *testing.T, owner string) []string {
	t.Helper()
	rows, err := w.st.ListRuns(owner)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		full, _ := w.st.GetRun(r.ID, owner)
		p := map[string]string{}
		_ = json.Unmarshal(full.Params, &p)
		out = append(out, p[paramGitHubSha]+":"+strings.ToUpper(full.Phase))
	}
	return out
}

func sameSet(got []string, want ...string) bool {
	if len(got) != len(want) {
		return false
	}
	n := map[string]int{}
	for _, g := range got {
		n[g]++
	}
	for _, x := range want {
		n[x]--
	}
	for _, c := range n {
		if c != 0 {
			return false
		}
	}
	return true
}

func TestOfflinePushIsHeldAndRunsOnceWhenTheConnectorReturns(t *testing.T) {
	w := newDeferredWorld(t)
	w.conn.offline.Store(true)
	w.push(t, "main", "aaa111")

	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "aaa111:QUEUED") {
		t.Fatalf("after an offline push runs = %v, want one held run", got)
	}
	w.srv.Queue.tick()
	w.srv.Queue.tick()
	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "aaa111:QUEUED") {
		t.Fatalf("sweeps while offline released it: runs = %v", got)
	}

	w.conn.offline.Store(false)
	w.srv.Queue.tick()
	w.srv.Queue.tick()
	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "aaa111:PENDING") {
		t.Fatalf("after the connector returned runs = %v, want exactly one dispatched run for the head", got)
	}
}

func TestPushesDuringAnOutageLeaveOneRunPerBranch(t *testing.T) {
	w := newDeferredWorld(t)
	w.conn.offline.Store(true)
	w.push(t, "main", "aaa111")
	w.push(t, "main", "bbb222")
	w.push(t, "main", "ccc333")

	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "ccc333:QUEUED") {
		t.Fatalf("runs = %v, want only the newest head held: a superseded fire gets no run", got)
	}
	w.conn.offline.Store(false)
	w.srv.Queue.tick()
	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "ccc333:PENDING") {
		t.Fatalf("runs = %v, want one run, for the head", got)
	}
}

func TestPullRequestFiresCoalescePerPullRequest(t *testing.T) {
	w := newDeferredWorld(t)
	w.conn.offline.Store(true)
	w.pull(t, 7, "p7-old")
	w.pull(t, 8, "p8-only")
	w.pull(t, 7, "p7-new")

	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "p7-new:QUEUED", "p8-only:QUEUED") {
		t.Fatalf("runs = %v, want the newest head of each pull request", got)
	}
}

func TestFireAfterTheConnectorReturnsReplacesAStillQueuedOne(t *testing.T) {
	w := newDeferredWorld(t)
	w.conn.offline.Store(true)
	w.pull(t, 7, "p7-old")
	w.conn.offline.Store(false)
	w.pull(t, 7, "p7-new")

	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "p7-new:PENDING") {
		t.Fatalf("runs = %v, want the stale head gone and only the new one dispatched", got)
	}
}

func TestOnlinePushDispatchesAtOnce(t *testing.T) {
	w := newDeferredWorld(t)
	w.push(t, "main", "aaa111")
	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "aaa111:PENDING") {
		t.Fatalf("online push runs = %v, want it dispatched without queueing", got)
	}
}

func TestOfflineFireOfAnotherSourceIsStillRefused(t *testing.T) {
	w := newDeferredWorld(t)
	w.conn.offline.Store(true)
	_, err := w.srv.dispatchRun(store.GlobalOwner, w.wfID, w.connID, "argo", "", "", "cron", "", nil, nil, nil, false, nil)
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("a cron fire while offline: err = %v, want errConnectorOffline", err)
	}
	if got := w.runs(t, store.GlobalOwner); len(got) != 0 {
		t.Fatalf("runs = %v, want none: only a GitHub fire is held", got)
	}
}

func TestAnotherTeamsHeldRunIsNeitherDroppedNorHeldBack(t *testing.T) {
	w := newDeferredWorld(t)
	otherConn, _ := enrolledOwnedConnector(t, w.st, "team-b")
	ir, _ := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	otherWf, _ := w.st.Create(ir, "hello-world", "", "team-b")
	// Team B holds a run for the very same repo and branch, on a connector that is up.
	held := store.Run{OwnerID: "team-b", ConnectorID: otherConn, WorkflowID: otherWf, TriggerID: "trig-b",
		Source: runSourceGitHub, Phase: store.PhaseQueued, ArgoNamespace: "argo", ArgoInstanceID: "inst-1",
		Params:    []byte(`{"githubRepo":"acme/widget","githubEvent":"push","githubBranch":"main","githubSha":"bbbbbb"}`),
		CreatedAt: time.Now().Add(-time.Hour)}
	// Release holds a run to the fingerprint it was queued with.
	var err error
	if held.StartFingerprint, err = w.srv.startFingerprint(held, ir); err != nil {
		t.Fatal(err)
	}
	otherID, err := w.st.CreateRun(held)
	if err != nil {
		t.Fatal(err)
	}

	w.conn.staysOnline = "team-b"
	w.conn.offline.Store(true)
	w.push(t, "main", "aaa111")
	w.push(t, "main", "ccc333")
	if _, err := w.st.GetRun(otherID, "team-b"); err != nil {
		t.Fatalf("team B's held run was touched by team A's fires: %v", err)
	}
	w.srv.Queue.tick()
	if got := w.runs(t, "team-b"); !sameSet(got, "bbbbbb:PENDING") {
		t.Fatalf("team B runs = %v, want its run released: team A's outage must not hold it back", got)
	}
	if got := w.runs(t, store.GlobalOwner); !sameSet(got, "ccc333:QUEUED") {
		t.Fatalf("team A runs = %v, want its newest head still held", got)
	}
}
