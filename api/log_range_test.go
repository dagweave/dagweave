package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func rangeReq(uid, runID, nodeID, rawQuery string) *http.Request {
	r := logReqAs(uid, runID, nodeID, rawQuery)
	r.URL.Path = "/api/runs/" + runID + "/nodes/" + nodeID + "/log-range"
	return r
}

// A search and the first error cover the whole log, not the page that was asked for.
func TestRangeOfLogSearchesAndFindsTheFirstErrorOutsideTheWindow(t *testing.T) {
	var lines []string
	for i := 1; i <= 1000; i++ {
		switch i {
		case 40:
			lines = append(lines, "10:00:40 ERROR disk full")
		case 41:
			lines = append(lines, "    at store.Commit (store.go:12)")
		case 900:
			lines = append(lines, "10:15:00 ERROR second failure")
		case 500:
			lines = append(lines, "10:08:20 WARN slow query")
		default:
			lines = append(lines, "10:00:00 INFO processed batch")
		}
	}
	got := rangeOfLog(lines, 0, 0, 100, false, "ERROR", false, false)
	if got.Total != 1000 || got.First != 901 || strings.Count(got.Content, "\n") != 99 {
		t.Fatalf("tail window: total %d first %d lines %d", got.Total, got.First, strings.Count(got.Content, "\n")+1)
	}
	if len(got.Hits) != 2 || got.Hits[0] != 40 || got.Hits[1] != 900 {
		t.Fatalf("hits = %v, want [40 900]: the first is outside the window that was read", got.Hits)
	}
	if got.FirstError == nil || got.FirstError.Line != 40 || got.FirstError.Summary != "ERROR disk full" {
		t.Fatalf("firstError = %+v", got.FirstError)
	}
	if len(got.Slices) != 200 || got.Slices[39*200/1000]&sliceError == 0 || got.Slices[499*200/1000]&sliceWarn == 0 {
		t.Fatalf("slices do not mark the error and the warning: %v", got.Slices)
	}
	// Opened at the error, the window starts above it and not at the end.
	open := rangeOfLog(lines, 1, 200, 0, true, "", false, false)
	if open.First != 1 || open.FirstError == nil {
		t.Fatalf("a window opened at the first error on line 40 starts at %d", open.First)
	}
	// The stack trace line belongs to the error before it.
	if got.Slices[40*200/1000]&sliceError == 0 {
		t.Fatal("a continuation line did not take its error's level")
	}
}

func TestRangeOfLogQueryRules(t *testing.T) {
	lines := []string{"09:00:00 Disk full", "09:00:01 disk ok", "2026-01-02T09:00:02Z other"}
	if h := rangeOfLog(lines, 1, 10, 0, false, "disk", false, false).Hits; len(h) != 2 {
		t.Fatalf("case-insensitive hits = %v", h)
	}
	if h := rangeOfLog(lines, 1, 10, 0, false, "disk", true, false).Hits; len(h) != 1 || h[0] != 2 {
		t.Fatalf("match-case hits = %v", h)
	}
	// The clock is not searched: 09 only occurs in it.
	if h := rangeOfLog(lines, 1, 10, 0, false, "09", false, false).Hits; len(h) != 0 {
		t.Fatalf("a search for the clock matched %v", h)
	}
	if h := rangeOfLog(lines, 1, 10, 0, false, "^other$", false, true).Hits; len(h) != 1 || h[0] != 3 {
		t.Fatalf("regex hits = %v", h)
	}
	if !rangeOfLog(lines, 1, 10, 0, false, "(", false, true).BadQuery {
		t.Fatal("a pattern that does not compile was not reported")
	}
	if r := rangeOfLog(lines, 99, 10, 0, false, "", false, false); r.Content != "" || r.First != 4 {
		t.Fatalf("a range past the end = %+v", r)
	}
	if r := rangeOfLog(nil, 1, 10, 0, false, "", false, false); r.Total != 0 || r.Slices != nil {
		t.Fatalf("an empty log = %+v", r)
	}
	if r := rangeOfLog(lines, 2, 1, 0, false, "", false, false); r.Content != lines[1] || r.First != 2 {
		t.Fatalf("one line from 2 = %+v", r)
	}
}

// Over a log longer than the tail cap, through the handler: the whole log is counted and searched.
func TestLogRangeHandlerReadsAcrossAPagedLog(t *testing.T) {
	const n = 12000
	s, runID := longLogServer(t, n)
	read := func(q string) LogRange {
		t.Helper()
		w := httptest.NewRecorder()
		s.getNodeLogRange(w, rangeReq("team-a", runID, "n1", q))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %.200s", q, w.Code, w.Body.String())
		}
		var out LogRange
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := read("tail=200&q=line+00042")
	if got.Kind != LogResultContent || got.Total != n || got.First != n-199 {
		t.Fatalf("tail: kind %s total %d first %d", got.Kind, got.Total, got.First)
	}
	if !strings.HasSuffix(got.Content, "line 11999") || strings.Count(got.Content, "\n") != 199 {
		t.Fatalf("tail content ends %q", got.Content[max(0, len(got.Content)-20):])
	}
	if len(got.Hits) != 1 || got.Hits[0] != 43 {
		t.Fatalf("hits = %v, want [43]: line 00042 is line 43 and is nowhere in the tail", got.Hits)
	}
	mid := read("from=5001&limit=3")
	if mid.First != 5001 || mid.Content != "line 05000\nline 05001\nline 05002" {
		t.Fatalf("range read = first %d %q", mid.First, mid.Content)
	}
}

func TestLogRangeHandlerGatesLikeTheLogRead(t *testing.T) {
	s, runID := longLogServer(t, 10)
	w := httptest.NewRecorder()
	s.getNodeLogRange(w, rangeReq("someone-else", runID, "n1", "tail=5"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("another owner's run = %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	s.getNodeLogRange(w, rangeReq("team-a", runID, "not-a-node", "tail=5"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("a node the run never reported = %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	s.getNodeLogRange(w, rangeReq("team-a", runID, "n1", "q="+strings.Repeat("x", logRangeMaxQuery+1)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("an over-long query = %d, want 400", w.Code)
	}
}

// A pointer source has no lines to count: its answer passes through unchanged.
func TestLogRangeHandlerPassesAPointerThrough(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Runs: st}
	runID := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "s3://bucket/log", nil)
	w := httptest.NewRecorder()
	s.getNodeLogRange(w, rangeReq("team-a", runID, "n1", "tail=5"))
	var out LogRange
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Kind != LogResultPointer || out.Location != "s3://bucket/log" || out.Total != 0 {
		t.Fatalf("pointer answer = %+v", out)
	}
}

func TestRangeOfLogOpensAboveTheFirstError(t *testing.T) {
	var lines []string
	for i := 1; i <= 3000; i++ {
		if i == 2000 {
			lines = append(lines, "ERROR late failure")
		} else {
			lines = append(lines, "INFO ok")
		}
	}
	got := rangeOfLog(lines, 0, 300, 0, true, "", false, false)
	if got.First != 2000-logRangeAbove || got.FirstError.Line != 2000 || strings.Count(got.Content, "\n") != 299 {
		t.Fatalf("opened at first %d (error on %d), want %d", got.First, got.FirstError.Line, 2000-logRangeAbove)
	}
	// No error: the window is the one asked for, so the reader shows the end.
	if r := rangeOfLog([]string{"a", "b", "c"}, 0, 2, 0, true, "", false, false); r.First != 1 || r.FirstError != nil {
		t.Fatalf("no error: %+v", r)
	}
}
