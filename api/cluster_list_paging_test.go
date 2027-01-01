// Paging a namespace. The connector answers one page and a cursor; dagweave sends the cursor
// back until it comes back empty. next_cursor ends the loop, even though counting items would
// also work against the current connector.
package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// pagedConnector stands in for a connector that pages. It answers each ListResources with the next scripted page and records the cursor the command carried, so a test can show dagweave sent back what it was handed. A command past the end of the script goes unanswered, which is how a page that dies mid-loop is arranged.
type pagedConnector struct {
	mu    sync.Mutex
	asked []string
	pages []*connectorv1.ListResourcesResult
}

func playPages(d *Dispatcher, connectorID string, pages ...*connectorv1.ListResourcesResult) *pagedConnector {
	p := &pagedConnector{pages: pages}
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				lr := cmd.GetListResources()
				if lr == nil {
					continue
				}
				if res := p.next(lr.GetCursor()); res != nil {
					d.ResolveList(connectorID, cmd.GetCommandId(), res)
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	return p
}

func (p *pagedConnector) next(cursor string) *connectorv1.ListResourcesResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, cursor)
	if len(p.asked) > len(p.pages) {
		return nil
	}
	return p.pages[len(p.asked)-1]
}

// cursors is the sequence of cursors the connector was asked with, oldest first.
func (p *pagedConnector) cursors() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.asked)
}

// page builds one page: n definitions named after the page, and the cursor that
// fetches the next one ("" ends the enumeration).
func page(name string, n int, next string) *connectorv1.ListResourcesResult {
	items := make([]*connectorv1.ListResourcesResult_Item, 0, n)
	for i := range n {
		items = append(items, &connectorv1.ListResourcesResult_Item{
			Kind: "WorkflowTemplate", Name: fmt.Sprintf("%s-%d", name, i), Namespace: "argo",
			ManifestYaml: []byte(importableTemplateYAML),
		})
	}
	return &connectorv1.ListResourcesResult{Items: items, NextCursor: next}
}

// pagedFixture stands up a server whose one connector answers the scripted pages.
func pagedFixture(t *testing.T, pages ...*connectorv1.ListResourcesResult) (*httptest.Server, string, *pagedConnector, *store.Memory) {
	t.Helper()
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "test-conn")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	servesArgoNamespace(t, mem, connID, "argo-a", "argo")
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	t.Cleanup(srv.Close)
	return srv, connID, playPages(d, connID, pages...), mem
}

// postClusterList runs the picker's POST and hands back the status alongside the
// decoded body, so a case can assert on a refusal without a second helper.
func postClusterList(t *testing.T, srv *httptest.Server, connID string) (int, clusterListResponse, string) {
	t.Helper()
	body, _ := json.Marshal(clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	resp, err := http.Post(srv.URL+"/api/cluster/list", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return resp.StatusCode, clusterListResponse{}, e.Error
	}
	var out clusterListResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.StatusCode, out, ""
}

// names is what the picker would render, in the order the pages arrived.
func names(res clusterListResponse) []string {
	out := make([]string, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, it.Name)
	}
	return out
}

// A namespace bigger than one page has to come back whole. The first case is the shape the
// proto permits and the current connector cannot produce; the second is the phantom last page
// it does produce, off 174 WorkflowTemplates and no CronWorkflows.
func TestClusterListFollowsTheCursorToTheEnd(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages []*connectorv1.ListResourcesResult
		want  []string
		asked []string
	}{
		{
			"the contract lets a page carry no items and a cursor both",
			[]*connectorv1.ListResourcesResult{
				page("a", 2, "p1"),
				page("b", 0, "p2"),
				page("c", 2, ""),
			},
			[]string{"a-0", "a-1", "c-0", "c-1"},
			[]string{"", "p1", "p2"},
		},
		{
			// 174 WorkflowTemplates and 0 CronWorkflows.
			"a kind ending exactly on a page edge leaves a phantom last page",
			[]*connectorv1.ListResourcesResult{
				page("a", 3, "p1"),
				page("b", 0, ""),
			},
			[]string{"a-0", "a-1", "a-2"},
			[]string{"", "p1"},
		},
		{
			"a namespace that fits in one page asks once",
			[]*connectorv1.ListResourcesResult{page("a", 2, "")},
			[]string{"a-0", "a-1"},
			[]string{""},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, connID, conn, _ := pagedFixture(t, tc.pages...)
			status, got, _ := postClusterList(t, srv, connID)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			if !slices.Equal(names(got), tc.want) {
				t.Errorf("listed %v, want %v; the namespace came back short of what the connector paged out", names(got), tc.want)
			}
			if got.Truncated {
				t.Errorf("a namespace the connector paged out whole was reported truncated")
			}
			if asked := conn.cursors(); !slices.Equal(asked, tc.asked) {
				t.Errorf("the connector was asked with cursors %q, want %q", asked, tc.asked)
			}
		})
	}
}

// A cursor the connector will not honour (its snapshot expired, or it was upgraded
// mid-enumeration) is an ordinary event, not a failed import. Restart from an empty
// cursor and keep nothing from the abandoned run, or a definition gets listed twice.
func TestClusterListRestartsOnceOnARefusedCursor(t *testing.T) {
	srv, connID, conn, _ := pagedFixture(t,
		page("stale", 2, "p1"),
		&connectorv1.ListResourcesResult{Error: "cursor was issued for a different namespace; restart the enumeration from an empty cursor"},
		page("fresh", 3, ""),
	)

	status, got, msg := postClusterList(t, srv, connID)
	if status != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200: a refused cursor is a restart, not a failed listing", status, msg)
	}
	want := []string{"fresh-0", "fresh-1", "fresh-2"}
	if !slices.Equal(names(got), want) {
		t.Errorf("listed %v, want %v; the pages read before the refusal belong to a snapshot the connector has abandoned", names(got), want)
	}
	if asked := conn.cursors(); !slices.Equal(asked, []string{"", "p1", ""}) {
		t.Errorf("the connector was asked with cursors %q, want the restart to go back to an empty one", asked)
	}
}

// Restarting once bounds the retry. A connector that refuses the fresh enumeration
// too is telling the caller something they have to read, not something to retry at.
func TestClusterListSurfacesARefusalTheRestartAlsoGets(t *testing.T) {
	refused := &connectorv1.ListResourcesResult{Error: "listing workflowtemplates is forbidden in namespace argo"}
	srv, connID, conn, _ := pagedFixture(t, page("a", 2, "p1"), refused, refused)

	status, _, msg := postClusterList(t, srv, connID)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 once the restart is refused too", status)
	}
	if msg != refused.GetError() {
		t.Errorf("the browser reads %q, not the connector's own %q", msg, refused.GetError())
	}
	if asked := conn.cursors(); len(asked) != 3 {
		t.Errorf("the connector was asked %d times (%q); a refusal that keeps being retried never ends", len(asked), asked)
	}
}

// A refusal on the first page has no cursor to blame, so restarting would only ask
// the same question again. RBAC says no the same way twice.
func TestClusterListDoesNotRestartAFirstPageRefusal(t *testing.T) {
	srv, connID, conn, _ := pagedFixture(t,
		&connectorv1.ListResourcesResult{Error: "listing workflowtemplates is forbidden in namespace argo"},
	)

	status, _, _ := postClusterList(t, srv, connID)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", status)
	}
	if asked := conn.cursors(); len(asked) != 1 {
		t.Errorf("the connector was asked %d times (%q); the first page carried no cursor, so there is nothing to restart from", len(asked), asked)
	}
}

// shortenClusterListBudget brings the whole-loop wait down to something a test can
// sit through. Nothing in this package runs in parallel.
func shortenClusterListBudget(t *testing.T, d time.Duration) {
	t.Helper()
	was := clusterListBudget
	clusterListBudget = d
	t.Cleanup(func() { clusterListBudget = was })
}

// fatPage is a page of n definitions weighing a MiB each, for pushing a paged
// enumeration past what dagweave will hold for one import.
func fatPage(n int, next string) *connectorv1.ListResourcesResult {
	items := make([]*connectorv1.ListResourcesResult_Item, 0, n)
	for i := range n {
		items = append(items, &connectorv1.ListResourcesResult_Item{
			Kind: "WorkflowTemplate", Name: fmt.Sprintf("fat-%d-%s", i, next), Namespace: "argo",
			ManifestYaml: bytes.Repeat([]byte("y"), 1<<20),
		})
	}
	return &connectorv1.ListResourcesResult{Items: items, NextCursor: next}
}

// The cursor gives a namespace its full reach but does not make the import unbounded. The byte
// budget spans the whole enumeration, not one reply, and a namespace that runs past it stops
// with the picker told it is not seeing all of it.
func TestClusterListStopsAtTheByteBudget(t *testing.T) {
	// The last page ends the enumeration, so a budget spent per page reads all 24.
	pages := make([]*connectorv1.ListResourcesResult, 0, 6)
	for i := range 6 {
		next := fmt.Sprintf("p%d", i+1)
		if i == 5 {
			next = ""
		}
		pages = append(pages, fatPage(4, next))
	}
	srv, connID, conn, _ := pagedFixture(t, pages...)

	status, got, _ := postClusterList(t, srv, connID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	want := clusterListMaxBytes / (1 << 20)
	if len(got.Items) != want {
		t.Errorf("kept %d definitions of a MiB each against a %d-byte budget, want %d", len(got.Items), clusterListMaxBytes, want)
	}
	if !got.Truncated {
		t.Errorf("a namespace that ran past the %d-byte budget was reported whole; the picker has no other way to know it is not seeing all of it", clusterListMaxBytes)
	}
	if asked := len(conn.cursors()); asked >= len(pages) {
		t.Errorf("the connector was asked for %d pages; the budget is meant to stop the loop, not to trim what it already fetched", asked)
	}
}

// Fifty thousand CronWorkflow stubs weigh nothing and still cost hundreds of round
// trips, so the byte budget alone leaves a request that hangs. An already-spent
// budget takes the same branch a long enumeration reaches.
func TestClusterListStopsAtItsOwnDeadline(t *testing.T) {
	shortenClusterListBudget(t, 0)
	srv, connID, conn, _ := pagedFixture(t, page("a", 2, "p1"), page("b", 2, "p2"), page("c", 2, ""))

	status, got, _ := postClusterList(t, srv, connID)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !slices.Equal(names(got), []string{"a-0", "a-1"}) {
		t.Errorf("listed %v after the paging budget ran out, want the first page only", names(got))
	}
	if !got.Truncated {
		t.Error("a listing the paging budget cut short was reported whole")
	}
	if asked := conn.cursors(); !slices.Equal(asked, []string{""}) {
		t.Errorf("the connector was asked with cursors %q after the budget ran out; the loop kept paging", asked)
	}
}

// The two bounds stop a listing for different reasons and the caller has to be able
// to tell which, or they go looking for a size problem they do not have.
func TestClusterImportNamesTheBoundThatStoppedTheListing(t *testing.T) {
	shortenClusterListBudget(t, 0)
	srv, connID, _, _ := pagedFixture(t, page("a", 2, "p1"), page("b", 2, ""))

	body, _ := json.Marshal(clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo", Names: []string{"b-0"},
	})
	resp, err := http.Post(srv.URL+"/api/cluster/import", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	var out importBulkResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Results) != 1 {
		t.Fatalf("asking for a definition past the paging budget produced %d result rows, want 1", len(out.Results))
	}
	if msg := out.Results[0].Error; !strings.Contains(msg, "of paging") || strings.Contains(msg, "bytes of manifest") {
		t.Errorf("the caller reads %q, which blames a byte budget for a listing the clock stopped", msg)
	}
}

// A page that never answers fails the whole listing. Import re-lists before it
// creates anything, so the half-read namespace must not become a half-imported one.
func TestClusterImportCreatesNothingWhenAPageNeverAnswers(t *testing.T) {
	shortenListResourcesTimeout(t, 150*time.Millisecond)
	srv, connID, _, mem := pagedFixture(t, page("a", 2, "p1"))

	body, _ := json.Marshal(clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo",
		Names: []string{"a-0", "a-1"},
	})
	resp, err := http.Post(srv.URL+"/api/cluster/import", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: a listing that died on its second page is not a partial import", resp.StatusCode)
	}
	if got := len(mustList(t, mem, "")); got != 0 {
		t.Errorf("%d workflows were created from a listing that never finished; the caller was told the import failed", got)
	}
}
