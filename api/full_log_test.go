package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// longLoki is a Loki that holds n lines and answers like the real one: pages capped
// at 5000 entries, start inclusive, end exclusive, newest first when backward. Seven
// lines share one timestamp across a page boundary, which is where a paging reader
// loses or doubles lines.
func longLoki(t *testing.T, n int) *httptest.Server {
	t.Helper()
	base := time.Now().Add(-time.Hour).UnixNano()
	ts := make([]int64, n)
	for i := range ts {
		ts[i] = base + int64(i)*1000
		if i >= 1995 && i <= 2001 {
			ts[i] = base + 1995*1000
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit > 5000 {
			http.Error(w, "max entries limit per query exceeded", http.StatusBadRequest)
			return
		}
		start, _ := strconv.ParseInt(q.Get("start"), 10, 64)
		end, _ := strconv.ParseInt(q.Get("end"), 10, 64)
		var in []int
		for i := range ts {
			if ts[i] >= start && (end == 0 || ts[i] < end) {
				in = append(in, i)
			}
		}
		if len(in) > limit {
			if q.Get("direction") == "forward" {
				in = in[:limit]
			} else {
				in = in[len(in)-limit:]
			}
		}
		values := make([][2]string, 0, len(in))
		for _, i := range in {
			values = append(values, [2]string{strconv.FormatInt(ts[i], 10), fmt.Sprintf("line %05d", i)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{
			"resultType": "streams", "result": []any{map[string]any{"stream": map[string]string{}, "values": values}}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func longLogServer(t *testing.T, n int) (*Server, string) {
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(longLoki(t, n).URL)}
	return s, seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", nil)
}

func wantLines(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("line %05d", i))
	}
	return out
}

// A log longer than the old 5000-line cap downloads whole, once, in order.
func TestDownloadReturnsALogLongerThanTheTailCap(t *testing.T) {
	const n = 12000
	s, runID := longLogServer(t, n)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", runID, "n1", "download=1"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %.200s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("content-type %q, want text/plain", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Fatalf("content-disposition %q, want an attachment", cd)
	}
	got := strings.Split(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
	want := wantLines(0, n)
	if len(got) != len(want) {
		t.Fatalf("downloaded %d lines, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// Paging back with the cursor reaches every line the tail left out.
func TestEarlierCursorPagesBackThroughALongLog(t *testing.T) {
	const n = 12000
	s, runID := longLogServer(t, n)
	var all []string
	query := "tail=5000"
	for page := 0; ; page++ {
		if page > 5 {
			t.Fatal("still paging after 5 pages")
		}
		w := httptest.NewRecorder()
		s.getNodeLogs(w, logReqAs("team-a", runID, "n1", query))
		var res struct {
			Content string `json:"content"`
			Earlier string `json:"earlier"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode: %v", err)
		}
		all = append(strings.Split(res.Content, "\n"), all...)
		if res.Earlier == "" {
			break
		}
		query = "tail=5000&before=" + res.Earlier
	}
	// Lines that share a timestamp across a cursor can double, never vanish: every line is there.
	seen := map[string]bool{}
	for _, l := range all {
		seen[l] = true
	}
	for _, l := range wantLines(0, n) {
		if !seen[l] {
			t.Fatalf("paging back never returned %q", l)
		}
	}
}

// A short log carries no cursor, so the view can say it is whole.
func TestShortLogHasNoEarlierCursor(t *testing.T) {
	s, runID := longLogServer(t, 40)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", runID, "n1", "tail=200"))
	var res map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if _, ok := res["earlier"]; ok {
		t.Fatalf("a log shorter than its tail has an earlier cursor: %v", res["earlier"])
	}
}

// A run with no lines is still answered with the usual explanation, not an empty file.
func TestDownloadOfAnEmptyLogIsTheUsualAnswer(t *testing.T) {
	s, runID := longLogServer(t, 0)
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs("team-a", runID, "n1", "download=1"))
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("content-type %q, want the JSON explanation", w.Header().Get("Content-Type"))
	}
}

// The download reaches the client through the audit and usage writers that wrap the real
// routes. Both must pass Flush through, or the stream stops after its first page.
func TestDownloadStreamsThroughTheRouteWrappers(t *testing.T) {
	const n = 12000
	s, runID := longLogServer(t, n)
	for name, h := range map[string]http.HandlerFunc{
		"session": s.sessionLogRead(s.getNodeLogs),
		"token":   func(w http.ResponseWriter, r *http.Request) { s.getNodeLogs(&statusWriter{ResponseWriter: w}, r) },
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h(w, logReqAs("team-a", runID, "n1", "download=1"))
			}))
			defer srv.Close()
			resp, err := http.Get(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("transfer broke after %d bytes: %v", len(body), err)
			}
			if got := strings.Count(string(body), "\n"); got != n {
				t.Fatalf("downloaded %d lines, want %d", got, n)
			}
		})
	}
}
