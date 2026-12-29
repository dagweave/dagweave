package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// templateRig is the place harness with connectors that answer a listing the way a
// live one does: from what is in the namespace they were asked about.
type templateRig struct {
	*placeHarness
	conns []*templateConn
}

// templateConn is one connector. It keeps the submits it is sent, because answering
// listings drains the same queue.
type templateConn struct {
	id string

	mu     sync.Mutex
	has    map[string][]string // namespace to the WorkflowTemplates in it
	err    string              // what every listing is refused with
	cut    bool                // every page says there is another, so the listing ends on its budget
	silent bool                // listings are held and not answered
	held   []*connectorv1.Command
	lists  map[string]int
	sent   []*connectorv1.SubmitWorkflow
}

// newTemplateRig sets every timing before the first listing starts, and puts them
// back once the last one has ended.
func newTemplateRig(t *testing.T, fresh, kept, wait time.Duration) *templateRig {
	t.Helper()
	oldFresh, oldKept, oldWait := templateListingFresh, templateListingKept, templateListingWait
	oldTimeout, oldBudget := listResourcesTimeout, clusterListBudget
	templateListingFresh, templateListingKept, templateListingWait = fresh, kept, wait
	r := &templateRig{placeHarness: newPlaceHarness(t, 9)}
	r.srv.Templates = r.store
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			r.srv.templateListings.mu.Lock()
			conns := slices.Clone(r.conns)
			r.srv.templateListings.mu.Unlock()
			for _, c := range conns {
				c.answer(r.dispatcher)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() {
		for _, c := range r.conns {
			c.set(func() { c.silent = false })
		}
		waitFor(t, "the last listing to end", func() bool {
			r.srv.templateListings.mu.Lock()
			defer r.srv.templateListings.mu.Unlock()
			for _, e := range r.srv.templateListings.byTarget {
				if e.reading != nil {
					return false
				}
			}
			return true
		})
		close(stop)
		<-stopped
		templateListingFresh, templateListingKept, templateListingWait = oldFresh, oldKept, oldWait
		listResourcesTimeout, clusterListBudget = oldTimeout, oldBudget
	})
	return r
}

// connector enrols one connector serving the given namespaces.
func (r *templateRig) connector(t *testing.T, name string, has map[string][]string) *templateConn {
	t.Helper()
	c := &templateConn{id: r.cluster(t, name, true), has: has, lists: map[string]int{}}
	r.serveNamespaces(t, c, true)
	r.srv.templateListings.mu.Lock()
	r.conns = append(r.conns, c)
	r.srv.templateListings.mu.Unlock()
	return c
}

func (r *templateRig) serveNamespaces(t *testing.T, c *templateConn, healthy bool) {
	t.Helper()
	served := []store.ServedInstance{}
	for ns := range c.has {
		served = append(served, store.ServedInstance{ArgoInstanceID: "inst-1", Namespace: ns, Healthy: healthy})
	}
	if err := r.store.TouchHeartbeat(c.id, "v1", served, nil, store.ConnectorStatusOnline); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
}

func (c *templateConn) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *templateConn) answer(d *Dispatcher) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cmds := d.drain(c.id)
	for _, cmd := range cmds {
		if sub := cmd.GetSubmitWorkflow(); sub != nil {
			c.sent = append(c.sent, sub)
		}
		if lr := cmd.GetListResources(); lr != nil {
			c.lists[lr.GetTarget().GetNamespace()]++
			c.held = append(c.held, cmd)
		}
	}
	if c.silent {
		return
	}
	for _, cmd := range c.held {
		res := &connectorv1.ListResourcesResult{Error: c.err}
		if c.err == "" {
			ns := cmd.GetListResources().GetTarget().GetNamespace()
			for _, name := range c.has[ns] {
				res.Items = append(res.Items, &connectorv1.ListResourcesResult_Item{Kind: "WorkflowTemplate", Name: name, Namespace: ns})
			}
			// The same name under another kind is not the template.
			res.Items = append(res.Items, &connectorv1.ListResourcesResult_Item{Kind: "CronWorkflow", Name: "restore", Namespace: ns})
			if c.cut {
				res.NextCursor = "more"
			}
		}
		d.ResolveList(c.id, cmd.GetCommandId(), res)
	}
	c.held = nil
}

func (c *templateConn) in(namespace string) store.RunTarget {
	return store.RunTarget{ConnectorID: c.id, ArgoInstanceID: "inst-1", Namespace: namespace}
}

func (c *templateConn) listings() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, k := range c.lists {
		n += k
	}
	return n
}

// workflow stores a workflow and makes it the one runRanked starts.
func (r *templateRig) workflow(t *testing.T, name, settings string) string {
	t.Helper()
	ir := fmt.Sprintf(`{"workflowId":"wf","name":%q,"kind":"Workflow","settings":{%s},"nodes":[],"edges":[]}`, name, settings)
	id, err := r.store.Create([]byte(ir), name, "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	r.wfID = id
	return id
}

const needsRestore = `"workflowTemplateRef":{"name":"restore"}`

func (r *templateRig) link(t *testing.T, workflowID, kind, name string) {
	t.Helper()
	if err := r.store.PutGitLink(store.GitLink{
		WorkflowID: workflowID, OwnerID: store.GlobalOwner, Repo: "acme/flows", Ref: "main",
		Path: "wft/" + name + ".yaml", Name: name, Kind: kind, State: store.GitLinkOK,
	}); err != nil {
		t.Fatalf("PutGitLink: %v", err)
	}
}

// hold puts a body in the registry and returns the name it is referenced by.
func (r *templateRig) hold(t *testing.T, owner string) string {
	t.Helper()
	name, _, err := r.store.ResolveOrMint(owner, "restore", "hash-"+owner, []byte(wftWithImage("restore", "alpine:3")), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	return name
}

func (r *templateRig) wantOn(t *testing.T, runID string, want store.RunTarget, skipped ...string) {
	t.Helper()
	run := r.run(t, runID)
	got := store.RunTarget{ConnectorID: run.ConnectorID, ArgoInstanceID: run.ArgoInstanceID, Namespace: run.ArgoNamespace}
	if run.Phase == store.PhaseQueued || got != want {
		t.Fatalf("run is %s on %+v, want it sent to %+v", run.Phase, got, want)
	}
	reasons := []string{}
	for _, sk := range store.DecodePlacement(run.Placement).Skipped {
		reasons = append(reasons, sk.Namespace+" "+sk.Reason)
	}
	if !slices.Equal(reasons, skipped) {
		t.Fatalf("skipped %q, want %q", reasons, skipped)
	}
}

func (r *templateRig) wantQueued(t *testing.T, runID string) {
	t.Helper()
	if run := r.run(t, runID); run.Phase != store.PhaseQueued {
		t.Fatalf("run is %s on %s, want it still queued", run.Phase, run.ArgoNamespace)
	}
}

// queueWaitOf is the wait the run page shows.
func (r *templateRig) queueWaitOf(t *testing.T, runID string) runQueueWait {
	t.Helper()
	var v struct {
		QueueWait *runQueueWait `json:"queueWait"`
	}
	getJSON(t, r.http.URL+"/api/runs/"+runID, &v)
	if v.QueueWait == nil {
		t.Fatal("the run page shows no wait")
	}
	return *v.QueueWait
}

// tickUntilSent sweeps the queue until the run leaves it.
func (r *templateRig) tickUntilSent(t *testing.T, runID string) {
	t.Helper()
	waitFor(t, "the run to leave the queue", func() bool {
		r.queue.tick()
		return r.run(t, runID).Phase != store.PhaseQueued
	})
}

const (
	long  = time.Hour
	short = 20 * time.Millisecond
)

// The case this exists for: hello ran in argo, so argo tops the team's order, and
// the next restore needs a template that is only in ops.
func TestTemplatePlacementSkipsNamespaceWithoutTemplate(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	c := r.connector(t, "prod", map[string][]string{"argo": {"other"}, "ops": {"other", "restore"}})
	r.workflow(t, "do-restore", needsRestore)

	runID := r.runRanked(t, c.in("argo"), c.in("ops"))

	r.wantOn(t, runID, c.in("ops"), "argo missing-template")
	eventually(t, "the submit to reach ops", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.sent) == 1 && c.sent[0].GetTarget().GetNamespace() == "ops"
	})
	order, err := r.store.LastRankedTargets(store.GlobalOwner)
	if err != nil || !slices.Equal(order, []store.RunTarget{c.in("argo"), c.in("ops")}) {
		t.Fatalf("saved order = %+v (%v), want it as it was sent", order, err)
	}
}

// A template kept in Git is not installed by dagweave, even when the registry holds
// a body under the same name.
func TestTemplatePlacementGitTemplate(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	name := r.hold(t, store.GlobalOwner)
	c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {name}})
	r.link(t, r.workflow(t, "the-template", ""), "WorkflowTemplate", name)
	r.workflow(t, "do-restore", `"workflowTemplateRef":{"name":"`+name+`"}`)

	r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("ops"), "argo missing-template")
}

func TestTemplatePlacementLinkedWorkflowNamespace(t *testing.T) {
	// linked stores a runnable workflow that is itself kept in Git as restore.
	linked := func(t *testing.T, r *templateRig, settings map[string]any, kind string) {
		t.Helper()
		id := r.workflowIR(t, func(wf map[string]any) { wf["settings"] = settings })
		r.wfID = id
		r.link(t, id, kind, "restore")
	}

	t.Run("Git names another namespace", func(t *testing.T) {
		r := newTemplateRig(t, long, long, 5*time.Second)
		c := r.connector(t, "prod", map[string][]string{"argo": {"restore"}, "ops": {"restore"}})
		linked(t, r, map[string]any{"namespace": "ops"}, "WorkflowTemplate")
		r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("ops"), "argo missing-template")
		if n := c.lists["argo"]; n != 0 {
			t.Fatalf("argo was listed %d times, and Git already ruled it out", n)
		}
	})
	t.Run("its own name is missing", func(t *testing.T) {
		r := newTemplateRig(t, long, long, 5*time.Second)
		c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {"restore"}})
		linked(t, r, map[string]any{}, "WorkflowTemplate")
		r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("ops"), "argo missing-template")
	})
	t.Run("a ClusterWorkflowTemplate is not checked", func(t *testing.T) {
		r := newTemplateRig(t, long, long, 5*time.Second)
		c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {}})
		linked(t, r, map[string]any{"namespace": "ops"}, kindClusterWorkflowTemplate)
		r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("argo"))
		if n := c.listings(); n != 0 {
			t.Fatalf("listed %d times for a cluster-wide template", n)
		}
	})
}

func TestTemplatePlacementHeldTemplateStaysEligible(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {}})
	own := r.hold(t, store.GlobalOwner)
	wfID := r.workflow(t, "own-copy", `"workflowTemplateRef":{"name":"`+own+`"}`)
	r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("argo"))

	if err := r.store.SetVisibility(store.GlobalOwner, own, store.VisibilityTeam); err != nil {
		t.Fatal(err)
	}
	// Another team's workflow, by somebody who is in both.
	ir, err := r.store.Get(wfID, store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := r.store.Create(ir, "shared-copy", "", "team-b")
	if err != nil {
		t.Fatal(err)
	}
	run := store.Run{OwnerID: "team-b", WorkflowID: theirs}
	if got := r.srv.needsOf(run).templates; !slices.Equal(got, []string{own}) {
		t.Fatalf("outside the team the templates to check are %q, want %q", got, own)
	}
	run.TeamIDs = []string{store.GlobalOwner}
	if got := r.srv.needsOf(run).templates; len(got) != 0 {
		t.Fatalf("a team-mate's shared template is checked: %q", got)
	}
	if n := c.listings(); n != 0 {
		t.Fatalf("listed %d times for templates dagweave installs", n)
	}
	r.srv.Templates = nil
	if got := r.srv.needsOf(run).templates; !slices.Equal(got, []string{own}) {
		t.Fatalf("with no registry the templates to check are %q, want %q", got, own)
	}
}

func TestTemplatePlacementFailedListingStaysEligible(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		r := newTemplateRig(t, long, long, 5*time.Second)
		c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {"restore"}})
		c.set(func() { c.err = "status feature disabled" })
		r.workflow(t, "do-restore", needsRestore)
		r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("argo"))
		r.runRanked(t, c.in("argo"))
		if n := c.lists["argo"]; n != 1 {
			t.Fatalf("a failed listing was asked for %d times, want it kept", n)
		}
	})
	t.Run("timed out", func(t *testing.T) {
		r := newTemplateRig(t, long, long, 5*time.Second)
		listResourcesTimeout = short
		c := r.connector(t, "prod", map[string][]string{"argo": {}})
		c.set(func() { c.silent = true })
		r.workflow(t, "do-restore", needsRestore)
		r.wantOn(t, r.runRanked(t, c.in("argo")), c.in("argo"))
	})
}

func TestTemplatePlacementTruncatedListingStaysEligible(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	clusterListBudget = -time.Second
	c := r.connector(t, "prod", map[string][]string{"argo": {"other"}, "ops": {"restore"}})
	c.set(func() { c.cut = true })
	r.workflow(t, "do-restore", needsRestore)

	r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("argo"))
}

func TestTemplatePlacementWaitsThenStarts(t *testing.T) {
	r := newTemplateRig(t, short, long, 5*time.Second)
	c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {}})
	r.workflow(t, "do-restore", needsRestore)

	runID := r.runRanked(t, c.in("argo"), c.in("ops"))
	r.queue.tick()
	r.wantQueued(t, runID)
	w := r.queueWaitOf(t, runID)
	if w.Reason != queueWaitNoCluster || len(w.Clusters) != 2 ||
		w.Clusters[0].Reason != "missing-template" || w.Clusters[1].Reason != "missing-template" {
		t.Fatalf("the run page shows %+v, want both namespaces with missing-template", w)
	}

	cancelled := r.runRanked(t, c.in("argo"))
	postJSON(t, r.http.URL+"/api/runs/"+cancelled+"/cancel", nil, http.StatusNoContent, nil)

	c.set(func() { c.has["ops"] = []string{"restore"} })
	r.tickUntilSent(t, runID)
	r.wantOn(t, runID, c.in("ops"), "argo missing-template")
}

// A connector that stops answering says nothing about a template it just said was
// missing, so the run is not sent to be refused.
func TestTemplatePlacementFailureKeepsLastAnswer(t *testing.T) {
	r := newTemplateRig(t, short, time.Second, 5*time.Second)
	c := r.connector(t, "prod", map[string][]string{"argo": {}})
	r.workflow(t, "do-restore", needsRestore)
	runID := r.runRanked(t, c.in("argo"))
	r.wantQueued(t, runID)

	before := c.listings()
	c.set(func() { c.err = "etcd is unhappy" })
	waitFor(t, "three more listings", func() bool {
		r.queue.tick()
		return c.listings() >= before+3
	})
	r.wantQueued(t, runID)
	// It only counts for so long.
	r.tickUntilSent(t, runID)
}

func TestTemplatePlacementNothingToCheckListsNothing(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	c := r.connector(t, "prod", map[string][]string{"argo": {}, "ops": {}})
	plain := r.wfID
	for name, settings := range map[string]string{
		"plain":        "",
		"cluster-wide": `"workflowTemplateRef":{"name":"restore","clusterScope":true}`,
	} {
		r.wfID = plain
		if settings != "" {
			r.workflow(t, name, settings)
		}
		r.wantOn(t, r.runRanked(t, c.in("argo"), c.in("ops")), c.in("argo"))
		byConnector(t, r.placeHarness)
	}

	// Something to check, and a namespace a cheaper check already rules out.
	r.workflow(t, "do-restore", needsRestore)
	r.serveNamespaces(t, c, false)
	runID := r.runRanked(t, c.in("argo"))
	r.queue.tick()
	if w := r.queueWaitOf(t, runID); len(w.Clusters) != 1 || w.Clusters[0].Reason != clusterUnhealthy {
		t.Fatalf("the run page shows %+v, want unhealthy", w)
	}
	if n := c.listings(); n != 0 {
		t.Fatalf("listed %d times with nothing to check", n)
	}
}

func TestTemplatePlacementRepeatedViewsShareOneListing(t *testing.T) {
	r := newTemplateRig(t, long, long, time.Millisecond)
	c := r.connector(t, "prod", map[string][]string{"argo": {}})
	c.set(func() { c.silent = true })
	r.workflow(t, "do-restore", needsRestore)
	runID := r.runRanked(t, c.in("argo"))

	// While the listing is in flight, and from several readers at once.
	run := r.run(t, runID)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			r.srv.queueWait(run)
			r.queue.tick()
		})
	}
	wg.Wait()
	c.set(func() { c.silent = false })
	waitFor(t, "the reason to show", func() bool { return r.queueWaitOf(t, runID).Reason == queueWaitNoCluster })
	for range 5 {
		r.queueWaitOf(t, runID)
		r.queue.tick()
		byConnector(t, r.placeHarness)
	}
	if n := c.listings(); n != 1 {
		t.Fatalf("listed %d times, want one listing shared by all", n)
	}
}

func TestTemplatePlacementSilentClusterDoesNotHoldQueue(t *testing.T) {
	r := newTemplateRig(t, long, long, time.Millisecond)
	dead := r.connector(t, "dead", map[string][]string{"argo": {}})
	live := r.connector(t, "live", map[string][]string{"argo": {"restore"}})
	dead.set(func() { dead.silent = true })
	live.set(func() { live.silent = true })
	r.workflow(t, "do-restore", needsRestore)

	stuck := r.runRanked(t, dead.in("argo"), live.in("argo"))
	behind := r.runRanked(t, live.in("argo"))
	r.wantQueued(t, stuck)
	r.wantQueued(t, behind)

	live.set(func() { live.silent = false })
	start := time.Now()
	r.tickUntilSent(t, behind)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the run behind the silent cluster waited %s", took)
	}
	r.wantOn(t, behind, live.in("argo"))
	// dead is the first choice and has not answered, so nothing is decided or claimed.
	r.wantQueued(t, stuck)
	if w := r.queueWaitOf(t, stuck); w.Reason != "" || len(w.Clusters) != 0 || w.Unlimited {
		t.Fatalf("the run page claims %+v while the listing is out", w)
	}
	dead.set(func() { dead.silent = false })
	r.tickUntilSent(t, stuck)
	r.wantOn(t, stuck, live.in("argo"), "argo missing-template")
}

// A cluster still being read is not compared on load, and its marker never reaches
// the record.
func TestTemplatePlacementUnreadClusterIsNotCompared(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	has := map[string][]string{"argo": {"restore"}}
	slow, unread, quick := r.connector(t, "slow", has), r.connector(t, "unread", has), r.connector(t, "quick", has)
	unread.set(func() { unread.silent = true })
	waits := func(d time.Duration) []time.Duration { return slices.Repeat([]time.Duration{d}, podWaitSamplesFloor) }
	r.waited(t, slow.id, waits(5*time.Minute)...)
	r.waited(t, quick.id, waits(time.Second)...)
	r.workflow(t, "do-restore", needsRestore)

	start := time.Now()
	r.wantOn(t, r.runRanked(t, slow.in("argo"), unread.in("argo"), quick.in("argo")), slow.in("argo"))
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the start took %s, and its first choice answered at once", took)
	}
}

// Without a queue a run has nowhere to wait for the answer, so it goes out.
func TestTemplatePlacementWithoutAQueueSendsTheRun(t *testing.T) {
	r := newTemplateRig(t, long, long, short)
	c := r.connector(t, "prod", map[string][]string{"argo": {}})
	c.set(func() { c.silent = true })
	r.srv.Queue = nil
	r.workflow(t, "do-restore", needsRestore)

	r.wantOn(t, r.runRanked(t, c.in("argo")), c.in("argo"))
}

func TestTemplatePlacementPickerShowsReason(t *testing.T) {
	r := newTemplateRig(t, long, long, 200*time.Millisecond)
	lacks := r.connector(t, "lacks", map[string][]string{"argo": {}})
	has := r.connector(t, "has", map[string][]string{"argo": {"restore"}})
	silent := r.connector(t, "silent", map[string][]string{"argo": {}})
	silent.set(func() { silent.silent = true })
	r.workflow(t, "do-restore", needsRestore)

	got := byConnector(t, r.placeHarness)
	if o := got[lacks.id]; o.Available || o.Reason != "missing-template" {
		t.Errorf("lacks = %+v, want unavailable with missing-template", o)
	}
	for _, id := range []string{has.id, silent.id} {
		if o := got[id]; !o.Available || o.Reason != "" {
			t.Errorf("%s = %+v, want available", o.ConnectorName, o)
		}
	}
}

// The order a new team opens on becomes the team's order with its first run, so it
// can't leave out a namespace only because this workflow's template is not there.
func TestTemplatePlacementFirstOrderKeepsNamespacesWithoutTemplate(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	lacks := r.connector(t, "lacks", map[string][]string{"argo": {}})
	has := r.connector(t, "has", map[string][]string{"argo": {"restore"}})
	down := r.connector(t, "down", map[string][]string{"argo": {"restore"}})
	r.serveNamespaces(t, down, false)
	r.workflow(t, "do-restore", needsRestore)

	got := byConnector(t, r.placeHarness)
	if o := got[lacks.id]; o.Available || o.Rank == 0 {
		t.Errorf("lacks = %+v, want it unavailable and still in the order", o)
	}
	if o := got[has.id]; !o.Available || o.Rank == 0 {
		t.Errorf("has = %+v, want it available and in the order", o)
	}
	if o := got[down.id]; o.Rank != 0 {
		t.Errorf("down = %+v, want it left out of the order", o)
	}
}

// A template a team-mate shares is one dagweave installs, and only the caller's own
// teams say so.
func TestTemplatePlacementPickerKnowsTheCallersTeams(t *testing.T) {
	s, mem := teamTemplatesServer(t, true)
	s.Connectors, s.Runs, s.Dispatcher = mem, mem, NewDispatcher()
	shared := publishAs(t, s, "alice", "alice", "restore", store.VisibilityTeam)
	h := &placeHarness{srv: s, store: mem, dispatcher: s.Dispatcher}
	connID, _, err := mem.CreateConnector("acme", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.BindEnrollment(connID, []byte("k"), "cluster-prod", "v1"); err != nil {
		t.Fatal(err)
	}
	h.serve(t, connID, true)
	ir := fmt.Sprintf(`{"workflowId":"wf","name":"wf","kind":"Workflow","settings":{"workflowTemplateRef":{"name":%q}},"nodes":[],"edges":[]}`, shared)
	wfID, err := mem.Create([]byte(ir), "wf", "", "acme")
	if err != nil {
		t.Fatal(err)
	}
	oldWait := templateListingWait
	templateListingWait = short
	defer func() { templateListingWait = oldWait }()

	w, req := httptest.NewRecorder(), reqAsTeam(http.MethodGet, "", "alice", "acme")
	req.SetPathValue("id", wfID)
	s.listRunClusters(w, req)
	var got runClustersView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
		t.Fatalf("picker = %d %s (%v)", w.Code, w.Body, err)
	}
	if len(got.Clusters) != 1 || !got.Clusters[0].Available {
		t.Fatalf("picker = %+v, want prod available", got.Clusters)
	}
	for _, cmd := range s.Dispatcher.drain(connID) {
		if cmd.GetListResources() != nil {
			t.Fatal("the picker listed the namespace for a template dagweave installs")
		}
	}
}

// Each run under a per-run scope gets a new, empty namespace, whatever its base holds.
func TestTemplatePlacementPerRunNamespaceHoldsNothing(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: NewDispatcher(), DispatchScopes: mem, EphemeralNamespaces: mem}
	target := store.RunTarget{ConnectorID: "conn", ArgoInstanceID: "inst-1", Namespace: "base"}
	if got := s.namespaceBlocked("acme", runNeeds{templates: []string{"restore"}}, target); got != "" {
		t.Fatalf("an ordinary namespace is blocked with %q", got)
	}
	ephemeralScope(t, mem, "conn", "base", store.EphemeralNSPerRun)
	if got := s.namespaceBlocked("acme", runNeeds{templates: []string{"restore"}}, target); got != clusterNoTemplate {
		t.Fatalf("a per-run namespace gives %q, want %q", got, clusterNoTemplate)
	}
	if got := s.namespaceBlocked("acme", runNeeds{}, target); got != "" {
		t.Fatalf("a run with nothing to check is blocked with %q", got)
	}
}

// Argo fills the name in while the run is going, so no listing can hold it.
func TestTemplatePlacementIgnoresAnExpressionAsName(t *testing.T) {
	r := newTemplateRig(t, long, long, 5*time.Second)
	id := r.workflow(t, "dynamic", `"workflowTemplateRef":{"name":"{{workflow.parameters.which}}"}`)
	if got := r.srv.needsOf(store.Run{OwnerID: store.GlobalOwner, WorkflowID: id}).templates; len(got) != 0 {
		t.Fatalf("templates to check = %q, want none", got)
	}
}
