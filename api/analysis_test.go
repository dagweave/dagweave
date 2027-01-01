package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

type seedStep struct {
	name  string
	phase string
	secs  int
}

// seedAnalysisRun stores a run of workflowID created ago before now, whose own
// duration is runSecs and whose pod steps are the ones given.
func seedAnalysisRun(t *testing.T, st *store.Memory, owner, workflowID, phase string, ago time.Duration, runSecs int, msg string, steps ...seedStep) string {
	t.Helper()
	created := time.Now().Add(-ago)
	fin := created.Add(time.Duration(runSecs) * time.Second)
	run := store.Run{OwnerID: owner, WorkflowID: workflowID, Phase: phase, CreatedAt: created, StartedAt: &created, FinishedAt: &fin, ArgoName: "wf-x", RootCauseMessage: msg}
	nodes := []runNode{{ID: "root", Name: "wf-x", Type: "DAG", Phase: "Succeeded", Children: []string{"a"}}}
	at := created
	for i, s := range steps {
		end := at.Add(time.Duration(s.secs) * time.Second)
		start := at
		nodes = append(nodes, runNode{ID: string(rune('a' + i)), Name: "wf-x." + s.name, Type: "Pod", Phase: s.phase, StartedAt: &start, FinishedAt: &end})
		at = end
	}
	raw, err := json.Marshal(nodes)
	if err != nil {
		t.Fatal(err)
	}
	run.Nodes = raw
	id, err := st.CreateRun(run)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

func getAnalysis(t *testing.T, s *Server, user, query string) analysisResponse {
	t.Helper()
	w := httptest.NewRecorder()
	s.analysis(w, reqAs(http.MethodGet, "", user))
	if query != "" {
		r := reqAs(http.MethodGet, "", user)
		r.URL.RawQuery = query
		w = httptest.NewRecorder()
		s.analysis(w, r)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("analysis = %d: %s", w.Code, w.Body)
	}
	var got analysisResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

const analysisDay = 24 * time.Hour

func seededAnalysis(t *testing.T) (*Server, string, string) {
	t.Helper()
	st := store.NewMemory()
	etl, _ := st.Create(json.RawMessage(`{}`), "nightly-etl", "", "u1")
	calm, _ := st.Create(json.RawMessage(`{}`), "calm-export", "", "u1")
	// Baseline window: both workflows run in a minute.
	for i := 0; i < 6; i++ {
		seedAnalysisRun(t, st, "u1", etl, "Succeeded", time.Duration(16+i)*analysisDay, 60, "", seedStep{"extract", "Succeeded", 20}, seedStep{"load", "Succeeded", 40})
		seedAnalysisRun(t, st, "u1", calm, "Succeeded", time.Duration(16+i)*analysisDay, 60, "", seedStep{"export", "Succeeded", 60})
	}
	// This window: nightly-etl takes twice as long and its load step keeps flipping.
	for i := 0; i < 12; i++ {
		ago := time.Duration(13-i) * analysisDay
		if i%2 == 0 {
			seedAnalysisRun(t, st, "u1", etl, "Succeeded", ago, 120, "", seedStep{"extract", "Succeeded", 30 + i}, seedStep{"load", "Succeeded", 90})
		} else {
			msg := fmt.Sprintf("connection refused to 10.0.0.%d:5432 after %d0s", i, i)
			seedAnalysisRun(t, st, "u1", etl, "Failed", ago, 50, msg, seedStep{"extract", "Succeeded", 30 + i}, seedStep{"load", "Failed", 20})
		}
	}
	for i := 0; i < 6; i++ {
		seedAnalysisRun(t, st, "u1", calm, "Succeeded", time.Duration(i+1)*analysisDay, 60, "", seedStep{"export", "Succeeded", 60})
	}
	return &Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}, etl, calm
}

func TestAnalysisSeededRuns(t *testing.T) {
	s, etl, calm := seededAnalysis(t)
	got := getAnalysis(t, s, "u1", "")

	byID := map[string]analysisTemplate{}
	for _, tpl := range got.Templates {
		byID[tpl.WorkflowID] = tpl
	}
	if tpl := byID[etl]; !tpl.Regression || tpl.P95Sec < 100 || tpl.BaselineP95Sec > 70 {
		t.Errorf("nightly-etl should be marked as a regression, p95 120s against 60s: %+v", tpl)
	}
	if tpl := byID[calm]; tpl.Regression || tpl.P95Sec != 60 || tpl.BaselineP95Sec != 60 {
		t.Errorf("calm-export is unchanged and must not be marked: %+v", tpl)
	}
	if got.Templates[0].WorkflowID != etl {
		t.Errorf("a regression sorts first, got %s", got.Templates[0].WorkflowName)
	}
	if n := len(byID[etl].Series); n == 0 {
		t.Error("a template carries its history over time")
	}

	if len(got.SlowestSteps) == 0 || got.SlowestSteps[0].Step != "load" || got.SlowestSteps[0].WorkflowID != etl {
		t.Errorf("the slowest step should be load in nightly-etl: %+v", got.SlowestSteps)
	}
	if len(got.FlakySteps) != 1 || got.FlakySteps[0].Step != "load" || got.FlakySteps[0].FlipRate != 1 {
		t.Errorf("only load flips between runs: %+v", got.FlakySteps)
	}
	if strict := getAnalysis(t, s, "u1", "flip=1"); len(strict.FlakySteps) != 1 {
		t.Errorf("a step flipping every run clears a threshold of 1: %+v", strict.FlakySteps)
	}

	if len(got.FailureClusters) != 1 || got.FailureClusters[0].Count != 6 ||
		!strings.HasPrefix(got.FailureClusters[0].Message, "connection refused") ||
		len(got.FailureClusters[0].Steps) != 1 || got.FailureClusters[0].Steps[0] != "load" {
		t.Errorf("six failures with different addresses are one cluster: %+v", got.FailureClusters)
	}

	if got.Grid.WorkflowID != etl || len(got.Grid.Runs) != 12 || len(got.Grid.Steps) != 2 ||
		got.Grid.Steps[0] != "extract" || got.Grid.Steps[1] != "load" {
		t.Fatalf("the grid is drawn for the busiest workflow: %+v", got.Grid)
	}
	failed := 0
	for _, r := range got.Grid.Runs {
		if r.Cells[1] == "failed" {
			failed++
		}
	}
	if failed != 6 {
		t.Errorf("six runs failed the load step, grid shows %d", failed)
	}
	if other := getAnalysis(t, s, "u1", "workflow="+calm); other.Grid.WorkflowID != calm || len(other.Grid.Runs) != 6 {
		t.Errorf("?workflow= picks the grid: %+v", other.Grid)
	}
}

// A user outside the team sees none of its runs, not even as an empty row for the workflow.
func TestAnalysisIsScopedToTheCaller(t *testing.T) {
	s, _, _ := seededAnalysis(t)
	got := getAnalysis(t, s, "outsider", "")
	if len(got.Templates) != 0 || len(got.FailureClusters) != 0 || len(got.Grid.Runs) != 0 {
		t.Errorf("another owner's runs leaked: %+v", got)
	}
}

func TestAnalysisNeedsRunRead(t *testing.T) {
	s, _, _ := seededAnalysis(t)
	s.Authz = allowing(authz.ActionRunLogs)
	w := httptest.NewRecorder()
	s.analysis(w, reqAs(http.MethodGet, "", "u1"))
	if w.Code != http.StatusForbidden {
		t.Fatalf("a caller without run:read = %d, want 403: %s", w.Code, w.Body)
	}
	s.Authz = allowing(authz.ActionRunRead)
	ok := httptest.NewRecorder()
	s.analysis(ok, reqAs(http.MethodGet, "", "u1"))
	if ok.Code != http.StatusOK {
		t.Fatalf("a caller with run:read = %d, want 200: %s", ok.Code, ok.Body)
	}
}

func TestClusterKeyIgnoresWhatVaries(t *testing.T) {
	a := clusterKey("OOMKilled at 4096Mi (pod 7f3a9c21d4e5)")
	b := clusterKey("oomkilled at 8192mi (pod 11aa22bb33cc)")
	if a != b {
		t.Errorf("%q != %q", a, b)
	}
	if clusterKey("exit code 1") == clusterKey("exit code one") {
		t.Error("different words are different failures")
	}
}

func TestAnalysisNamesADeletedWorkflow(t *testing.T) {
	s, etl, calm := seededAnalysis(t)
	st := s.Store.(*store.Memory)
	if err := st.Delete(etl, "u1"); err != nil {
		t.Fatal(err)
	}
	const gone = "0123456789abcdef"
	seedAnalysisRun(t, st, "u1", gone, "Succeeded", analysisDay, 60, "")
	want := map[string]string{etl: "nightly-etl (deleted)", calm: "calm-export", gone: "Deleted workflow #01234567"}
	got := getAnalysis(t, s, "u1", "")
	for _, tpl := range got.Templates {
		if tpl.WorkflowName != want[tpl.WorkflowID] {
			t.Errorf("%s is named %q, want %q", tpl.WorkflowID, tpl.WorkflowName, want[tpl.WorkflowID])
		}
	}
	if len(got.Templates) != len(want) {
		t.Errorf("%d workflows, want %d", len(got.Templates), len(want))
	}
}
