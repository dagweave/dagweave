package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// TestListWorkflowRunsWindow is the drill-down's window, applied where the rows are. The store holds far more runs than the window, so a workflow with five runs today and four hundred last month must not spend its page on runs the browser would discard. The response must not contain them at all.
func TestListWorkflowRunsWindow(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "nightly-warehouse-load", "", "")
	now := time.Now()

	inWindow := map[string]bool{}
	for i := 0; i < 3; i++ {
		id, _ := st.CreateRun(store.Run{WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Duration(i+1) * time.Hour)})
		inWindow[id] = true
	}
	outOfWindow := map[string]bool{}
	for i := 0; i < 30; i++ {
		id, _ := st.CreateRun(store.Run{WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: now.Add(-time.Duration(i+2) * 24 * time.Hour)})
		outOfWindow[id] = true
	}

	srv := healthServer(t, st)
	since := now.Add(-24 * time.Hour)
	base := srv.URL + "/api/workflows/" + wf + "/runs"

	var got []runSummary
	getJSON(t, base+"?limit=25&since="+url.QueryEscape(since.Format(time.RFC3339Nano)), &got)
	if len(got) != 3 {
		t.Fatalf("got %d rows, want the 3 inside the window; the server is still sending the rest", len(got))
	}
	for _, r := range got {
		if outOfWindow[r.ID] {
			t.Fatalf("run %s was created before the window and is in the response", r.ID)
		}
		if !inWindow[r.ID] {
			t.Fatalf("unexpected run %s in the response", r.ID)
		}
	}

	// Without the bound the same request still answers over everything.
	var all []runSummary
	getJSON(t, base+"?limit=200", &all)
	if len(all) != 33 {
		t.Fatalf("unwindowed list = %d rows, want all 33", len(all))
	}

	// Paging runs out of window, not out of page: the second page is the last.
	var page1, page2 []runSummary
	q := "&since=" + url.QueryEscape(since.Format(time.RFC3339Nano))
	getJSON(t, base+"?limit=2&offset=0"+q, &page1)
	getJSON(t, base+"?limit=2&offset=2"+q, &page2)
	if len(page1) != 2 || len(page2) != 1 {
		t.Fatalf("paging inside the window: page1=%d page2=%d, want 2 and 1", len(page1), len(page2))
	}
}

// TestListWorkflowRunsBadSince rejects a window it cannot read instead of
// answering the wider question. A dropped filter returns runs the summary above
// the list never counted, and nothing on screen would say so.
func TestListWorkflowRunsBadSince(t *testing.T) {
	st := store.NewMemory()
	wf, _ := st.Create(json.RawMessage(`{}`), "wf", "", "")
	st.CreateRun(store.Run{WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: time.Now()})

	srv := healthServer(t, st)
	resp, err := http.Get(srv.URL + "/api/workflows/" + wf + "/runs?since=last-tuesday")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET with an unparseable since = %d, want 400", resp.StatusCode)
	}
}
