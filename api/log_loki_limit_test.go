package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A step with no lines (an approval step) makes the range read fall back to Fetch. Loki
// refuses a limit above 5000, so the fallback must not ask for more.
func TestLogRangeForAnEmptyStepStaysUnderLokisLimit(t *testing.T) {
	var mu sync.Mutex
	var limits []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		mu.Lock()
		limits = append(limits, limit)
		mu.Unlock()
		if limit > 5000 {
			http.Error(w, "max entries limit per query exceeded: 2147483647 > 5000", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "streams", "result": []any{}}})
	}))
	t.Cleanup(srv.Close)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(srv.URL)}
	runID := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", nil)
	w := httptest.NewRecorder()
	s.getNodeLogRange(w, rangeReq("team-a", runID, "n1", "open=error"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %.200s", w.Code, w.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range limits {
		if l > 5000 {
			t.Fatalf("asked Loki for limit %d", l)
		}
	}
}

// Loki's own words never reach the caller.
func TestLogReadHidesLokisErrorText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "max entries limit per query exceeded", http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)
	st := store.NewMemory()
	s := &Server{Runs: st, LogSource: NewLokiLogSource(srv.URL)}
	runID := seedRun(t, st, "team-a", "wf-1", "n1", "SUCCEEDED", "", nil)
	for name, h := range map[string]func(http.ResponseWriter, *http.Request){"logs": s.getNodeLogs, "range": s.getNodeLogRange} {
		w := httptest.NewRecorder()
		if name == "range" {
			h(w, rangeReq("team-a", runID, "n1", ""))
		} else {
			h(w, logReqAs("team-a", runID, "n1", ""))
		}
		if w.Code != http.StatusBadGateway {
			t.Fatalf("%s: status %d", name, w.Code)
		}
		if body := w.Body.String(); !strings.Contains(body, "The log store did not answer.") || strings.Contains(strings.ToLower(body), "max entries") {
			t.Fatalf("%s: body %q", name, body)
		}
	}
}

// A failed step reports its last error; an early non-fatal one is not the failure.
func TestRangeOfLogLastError(t *testing.T) {
	lines := []string{"ERROR retrying", "ok", "ok", "ERROR the real one", "exit status 1"}
	r := rangeOfLog(lines, 1, 0, 0, false, "", false, false)
	if r.FirstError == nil || r.FirstError.Line != 1 || r.LastError == nil || r.LastError.Line != 5 {
		t.Fatalf("first %+v last %+v", r.FirstError, r.LastError)
	}
}

func TestLogRangeReturnsLastErrorOnlyForAFailedStep(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		values := [][2]string{{"1000", "ERROR retrying"}, {"2000", "ok"}, {"3000", "ERROR the real one"}}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{
			"resultType": "streams", "result": []any{map[string]any{"stream": map[string]string{}, "values": values}}}})
	}))
	t.Cleanup(srv.Close)
	for phase, want := range map[string]bool{"FAILED": true, "ERROR": true, "SUCCEEDED": false} {
		st := store.NewMemory()
		s := &Server{Runs: st, LogSource: NewLokiLogSource(srv.URL)}
		runID := seedRun(t, st, "team-a", "wf-1", "n1", phase, "", nil)
		w := httptest.NewRecorder()
		s.getNodeLogRange(w, rangeReq("team-a", runID, "n1", ""))
		var out LogRange
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.FirstError == nil || out.FirstError.Line != 1 {
			t.Fatalf("%s: first %+v", phase, out.FirstError)
		}
		if got := out.LastError != nil && out.LastError.Line == 3; got != want {
			t.Fatalf("%s: last %+v, want present=%v", phase, out.LastError, want)
		}
	}
}
