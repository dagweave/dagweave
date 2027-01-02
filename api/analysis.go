package api

import (
	"cmp"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// The analysis page reads one window of runs and answers six questions from it.
// Everything is computed from what the connector already reports on every status
// update: the run's phase and timestamps, its failure message, and its node list.
const (
	// analysisRunCap bounds how many runs one request reads, nodes included.
	analysisRunCap = 2000
	// analysisMinSamples is how many timed runs each window needs before a p95 is
	// compared; web/src/workflowHealth.ts holds the same floor for its trend.
	analysisMinSamples = 5
	// analysisRegressionRatio is how much slower the p95 has to be than the
	// baseline's to count as a regression, and analysisRegressionMinSec keeps a
	// jump from 0.2s to 0.3s from reading as one.
	analysisRegressionRatio  = 1.25
	analysisRegressionMinSec = 1.0
	// A step is ranked as slow on at least this many timed runs, and judged flaky on
	// at least analysisFlakyMinRuns finished ones.
	analysisSlowMinSamples = 3
	analysisFlakyMinRuns   = 5
	analysisDefaultFlip    = 0.3
	analysisSlowestSteps   = 10
	analysisListCap        = 20
	analysisGridRuns       = 30
	analysisGridSteps      = 30
)

// analysisPoint is one bucket of a template's history: how its runs in that slice
// of the window ended and how long the successful ones took.
type analysisPoint struct {
	Start       time.Time `json:"start"`
	Runs        int       `json:"runs"`
	Failed      int       `json:"failed"`
	SuccessRate float64   `json:"successRate"`
	P95Sec      float64   `json:"p95Sec"`
	Samples     int       `json:"samples"`
}

// analysisTemplate is one workflow's row: its p95 and success rate over the window
// next to the same figures over the window before it.
type analysisTemplate struct {
	WorkflowID   string  `json:"workflowId"`
	WorkflowName string  `json:"workflowName"`
	Runs         int     `json:"runs"`
	SuccessRate  float64 `json:"successRate"`
	P50Sec       float64 `json:"p50Sec"`
	P95Sec       float64 `json:"p95Sec"`
	Samples      int     `json:"samples"`
	// Baseline* describe the window of the same length that ended where this one began.
	BaselineRuns        int     `json:"baselineRuns"`
	BaselineSuccessRate float64 `json:"baselineSuccessRate"`
	BaselineP95Sec      float64 `json:"baselineP95Sec"`
	BaselineSamples     int     `json:"baselineSamples"`
	// Regression is set when the p95 rose against the baseline by more than the
	// ratio and floor above, over enough timed runs in both windows.
	Regression  bool            `json:"regression"`
	LatestRunID string          `json:"latestRunId,omitempty"`
	Series      []analysisPoint `json:"series"`
}

// analysisStep is one step of one workflow over the window.
type analysisStep struct {
	WorkflowID   string  `json:"workflowId"`
	WorkflowName string  `json:"workflowName"`
	Step         string  `json:"step"`
	Runs         int     `json:"runs"`
	Failures     int     `json:"failures"`
	Samples      int     `json:"samples"`
	P50Sec       float64 `json:"p50Sec"`
	P95Sec       float64 `json:"p95Sec"`
	// FlipRate is how often the step's outcome differed from the run before it, over
	// the runs it finished in: 0 for one that always passes or always fails.
	FlipRate    float64 `json:"flipRate"`
	LatestRunID string  `json:"latestRunId,omitempty"`
}

// analysisCluster is the failures that share an error message once the numbers,
// ids and hashes in it are set aside.
type analysisCluster struct {
	Message   string    `json:"message"`
	Count     int       `json:"count"`
	Workflows []string  `json:"workflows"`
	Steps     []string  `json:"steps"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	RunIDs    []string  `json:"runIds"`
}

// analysisGridRun is one row of the runs-by-steps grid. Cells line up with the
// grid's Steps; an empty cell is a step that run did not have.
type analysisGridRun struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	Phase     string    `json:"phase"`
	Cells     []string  `json:"cells"`
}

type analysisGrid struct {
	WorkflowID   string            `json:"workflowId"`
	WorkflowName string            `json:"workflowName"`
	Steps        []string          `json:"steps"`
	Runs         []analysisGridRun `json:"runs"`
}

type analysisResponse struct {
	Since time.Time `json:"since"`
	Days  int       `json:"days"`
	// BaselineSince is where the comparison window starts; it ends at Since.
	BaselineSince time.Time `json:"baselineSince"`
	FlipThreshold float64   `json:"flipThreshold"`
	// Truncated is set when the window held more runs than one request reads, so
	// the oldest ones are missing from every figure.
	Truncated       bool               `json:"truncated"`
	Templates       []analysisTemplate `json:"templates"`
	SlowestSteps    []analysisStep     `json:"slowestSteps"`
	FlakySteps      []analysisStep     `json:"flakySteps"`
	FailureClusters []analysisCluster  `json:"failureClusters"`
	Grid            analysisGrid       `json:"grid"`
}

// analysis is GET /api/analysis: the run history of every workflow the caller can
// read, read as a whole. ?days=N sets the window (default 14, at most 90), the
// window before it is the baseline, ?flip= the flaky threshold and ?workflow= the
// workflow the grid is drawn for.
func (s *Server) analysis(w http.ResponseWriter, r *http.Request) {
	// The same gate and the same owner as the health table, since it reads the same runs.
	if err := s.authorize(r, authz.ActionRunRead, authz.Object{Type: "run"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	days := atoiOr(r.URL.Query().Get("days"), 14)
	if days <= 0 {
		days = 14
	}
	if days > 90 {
		days = 90
	}
	flip := analysisDefaultFlip
	if f, err := strconv.ParseFloat(r.URL.Query().Get("flip"), 64); err == nil && f > 0 && f <= 1 {
		flip = f
	}
	now := time.Now()
	window := time.Duration(days) * 24 * time.Hour
	since := now.Add(-window)
	baselineSince := since.Add(-window)

	rows, err := s.Runs.AnalysisRuns(owner, baselineSince, analysisRunCap+1)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	truncated := len(rows) > analysisRunCap
	if truncated {
		rows = rows[:analysisRunCap]
	}

	names := map[string]string{}
	list, err := s.Store.List(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("analysis: the workflow names", err))
		return
	}
	for _, sum := range list {
		names[sum.ID] = sum.Name
	}
	deleted := s.deletedWorkflowNames(r.Context(), owner)
	nameOf := func(id string) string {
		if n, live := names[id]; live || id == "" {
			return cmp.Or(n, id)
		}
		if n := deleted[id]; n != "" {
			return n + " (deleted)"
		}
		return "Deleted workflow #" + id[:min(8, len(id))]
	}

	// Rows come newest first. current and baseline keep that order per workflow.
	current := map[string][]store.Run{}
	baseline := map[string][]store.Run{}
	var currentAll []store.Run
	for _, run := range rows {
		if run.CreatedAt.Before(since) {
			baseline[run.WorkflowID] = append(baseline[run.WorkflowID], run)
			continue
		}
		current[run.WorkflowID] = append(current[run.WorkflowID], run)
		currentAll = append(currentAll, run)
	}

	out := analysisResponse{
		Since: since, Days: days, BaselineSince: baselineSince, FlipThreshold: flip, Truncated: truncated,
		Templates: []analysisTemplate{}, FailureClusters: []analysisCluster{},
	}

	nBuckets, bucket := stripBuckets(days)
	ids := map[string]bool{}
	for id := range current {
		ids[id] = true
	}
	for id := range baseline {
		ids[id] = true
	}
	for id := range ids {
		cur := store.WorkflowHealthOf(id, current[id], since)
		base := store.WorkflowHealthOf(id, baseline[id], baselineSince)
		t := analysisTemplate{
			WorkflowID: id, WorkflowName: nameOf(id),
			Runs: cur.Total, SuccessRate: cur.SuccessRate, P50Sec: cur.RuntimeP50Sec, P95Sec: cur.RuntimeP95Sec, Samples: cur.RuntimeSamples,
			BaselineRuns: base.Total, BaselineSuccessRate: base.SuccessRate, BaselineP95Sec: base.RuntimeP95Sec, BaselineSamples: base.RuntimeSamples,
			Series: make([]analysisPoint, nBuckets),
		}
		t.Regression = cur.RuntimeSamples >= analysisMinSamples && base.RuntimeSamples >= analysisMinSamples &&
			cur.RuntimeP95Sec >= base.RuntimeP95Sec*analysisRegressionRatio &&
			cur.RuntimeP95Sec-base.RuntimeP95Sec >= analysisRegressionMinSec
		if runs := current[id]; len(runs) > 0 {
			t.LatestRunID = runs[0].ID
		}
		perBucket := make([][]store.Run, nBuckets)
		for _, run := range current[id] {
			i := int(run.CreatedAt.Sub(since) / bucket)
			if i < 0 {
				i = 0
			}
			if i >= nBuckets {
				i = nBuckets - 1
			}
			perBucket[i] = append(perBucket[i], run)
		}
		for i := range t.Series {
			h := store.WorkflowHealthOf(id, perBucket[i], since)
			t.Series[i] = analysisPoint{
				Start: since.Add(time.Duration(i) * bucket), Runs: h.Total, Failed: h.Failed + h.Errored,
				SuccessRate: h.SuccessRate, P95Sec: h.RuntimeP95Sec, Samples: h.RuntimeSamples,
			}
		}
		out.Templates = append(out.Templates, t)
	}
	sort.Slice(out.Templates, func(i, j int) bool {
		a, b := out.Templates[i], out.Templates[j]
		if a.Regression != b.Regression {
			return a.Regression
		}
		if a.WorkflowName != b.WorkflowName {
			return a.WorkflowName < b.WorkflowName
		}
		return a.WorkflowID < b.WorkflowID
	})

	out.SlowestSteps, out.FlakySteps = stepFindings(currentAll, nameOf, flip)
	out.FailureClusters = failureClusters(currentAll, nameOf)

	gridID := r.URL.Query().Get("workflow")
	if len(current[gridID]) == 0 {
		gridID = ""
		for id, runs := range current {
			if gridID == "" || len(runs) > len(current[gridID]) || (len(runs) == len(current[gridID]) && id < gridID) {
				gridID = id
			}
		}
	}
	out.Grid = runsByStepsGrid(gridID, nameOf(gridID), current[gridID])
	writeJSON(w, http.StatusOK, out)
}

// stepKey names a node the way a person does: the step, without the generated name
// of the run in front of it. ok is false for the root and for nodes that are not a
// step of their own (a DAG or steps group, a retry parent).
func stepKey(run store.Run, n runNode) (string, bool) {
	if n.Type != "" && n.Type != "Pod" {
		return "", false
	}
	if n.HasPod != nil && !*n.HasPod {
		return "", false
	}
	if n.Type == "" && len(n.Children) > 0 {
		return "", false
	}
	name := n.Name
	if run.ArgoName != "" {
		if name == run.ArgoName {
			return "", false
		}
		name = strings.TrimPrefix(name, run.ArgoName+".")
	}
	return name, name != ""
}

// nodeClass folds Argo's node phases into the four a grid cell can show.
func nodeClass(phase string) string {
	switch strings.ToLower(phase) {
	case "succeeded":
		return "succeeded"
	case "failed", "error":
		return "failed"
	case "running", "pending":
		return "running"
	case "skipped", "omitted":
		return "skipped"
	}
	return ""
}

func runNodes(run store.Run) []runNode {
	if len(run.Nodes) == 0 {
		return nil
	}
	var nodes []runNode
	if err := json.Unmarshal(run.Nodes, &nodes); err != nil {
		return nil
	}
	return nodes
}

type stepAcc struct {
	analysisStep
	durations []float64
	last      string // outcome in the previous run, "" before the first
	flips     int
	finished  int
}

// stepFindings reads every step of every run once and returns the slowest by p95
// and the ones whose outcome keeps flipping. runs are newest first.
func stepFindings(runs []store.Run, nameOf func(string) string, flipThreshold float64) (slow, flaky []analysisStep) {
	acc := map[string]*stepAcc{}
	for i := len(runs) - 1; i >= 0; i-- { // oldest first, so a flip is a change from the run before
		run := runs[i]
		outcome := map[string]string{}
		for _, n := range runNodes(run) {
			key, ok := stepKey(run, n)
			if !ok {
				continue
			}
			a := acc[run.WorkflowID+"\x00"+key]
			if a == nil {
				a = &stepAcc{analysisStep: analysisStep{WorkflowID: run.WorkflowID, WorkflowName: nameOf(run.WorkflowID), Step: key}}
				acc[run.WorkflowID+"\x00"+key] = a
			}
			class := nodeClass(n.Phase)
			if class == "succeeded" && n.StartedAt != nil && n.FinishedAt != nil {
				a.durations = append(a.durations, n.FinishedAt.Sub(*n.StartedAt).Seconds())
			}
			if class == "failed" || (class == "succeeded" && outcome[key] != "failed") {
				outcome[key] = class
			}
			a.LatestRunID = run.ID
		}
		for key, class := range outcome {
			a := acc[run.WorkflowID+"\x00"+key]
			a.Runs++
			a.finished++
			if class == "failed" {
				a.Failures++
			}
			if a.last != "" && a.last != class {
				a.flips++
			}
			a.last = class
		}
	}
	for _, a := range acc {
		sort.Float64s(a.durations)
		a.Samples = len(a.durations)
		a.P50Sec = store.PercentileCont(a.durations, 0.5)
		a.P95Sec = store.PercentileCont(a.durations, 0.95)
		if a.finished > 1 {
			a.FlipRate = float64(a.flips) / float64(a.finished-1)
		}
		if a.Samples >= analysisSlowMinSamples {
			slow = append(slow, a.analysisStep)
		}
		if a.finished >= analysisFlakyMinRuns && a.Failures > 0 && a.FlipRate >= flipThreshold {
			flaky = append(flaky, a.analysisStep)
		}
	}
	byName := func(a, b analysisStep) bool {
		if a.WorkflowName != b.WorkflowName {
			return a.WorkflowName < b.WorkflowName
		}
		return a.Step < b.Step
	}
	sort.Slice(slow, func(i, j int) bool {
		if slow[i].P95Sec != slow[j].P95Sec {
			return slow[i].P95Sec > slow[j].P95Sec
		}
		return byName(slow[i], slow[j])
	})
	if len(slow) > analysisSlowestSteps {
		slow = slow[:analysisSlowestSteps]
	}
	sort.Slice(flaky, func(i, j int) bool {
		if flaky[i].FlipRate != flaky[j].FlipRate {
			return flaky[i].FlipRate > flaky[j].FlipRate
		}
		return byName(flaky[i], flaky[j])
	})
	if len(flaky) > analysisListCap {
		flaky = flaky[:analysisListCap]
	}
	if slow == nil {
		slow = []analysisStep{}
	}
	if flaky == nil {
		flaky = []analysisStep{}
	}
	return slow, flaky
}

var (
	clusterUUID = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	clusterHex  = regexp.MustCompile(`\b[0-9a-f]{8,}\b`)
	clusterNum  = regexp.MustCompile(`\d+`)
	clusterWS   = regexp.MustCompile(`\s+`)
)

// clusterKey is a failure message with what varies from run to run taken out, so
// "exit code 137 after 61s" and "exit code 137 after 74s" are one finding.
func clusterKey(msg string) string {
	k := strings.ToLower(strings.TrimSpace(msg))
	k = clusterUUID.ReplaceAllString(k, "#")
	k = clusterHex.ReplaceAllString(k, "#")
	k = clusterNum.ReplaceAllString(k, "#")
	return clusterWS.ReplaceAllString(k, " ")
}

// failureText is why a failed run failed: the root cause the store kept, else the
// first failed step's message, else the run's own.
func failureText(run store.Run) (msg, step string) {
	var failedStep, failedMsg string
	for _, n := range runNodes(run) {
		if key, ok := stepKey(run, n); ok && nodeClass(n.Phase) == "failed" {
			failedStep, failedMsg = key, n.Message
			break
		}
	}
	step = run.RootCauseNode
	if step == "" {
		step = failedStep
	}
	switch stop := run.Stop(); {
	case stop != nil:
		return stop.Words(), step
	case run.RootCauseMessage != "":
		return run.RootCauseMessage, step
	case failedMsg != "":
		return failedMsg, step
	}
	return run.Message, step
}

// failureClusters groups the window's failed runs by what they said. runs are newest first.
func failureClusters(runs []store.Run, nameOf func(string) string) []analysisCluster {
	type acc struct {
		c         analysisCluster
		workflows map[string]bool
		steps     map[string]bool
	}
	byKey := map[string]*acc{}
	for _, run := range runs {
		if !strings.EqualFold(run.Phase, "FAILED") && !strings.EqualFold(run.Phase, "ERROR") {
			continue
		}
		msg, step := failureText(run)
		msg = strings.TrimSpace(msg)
		if msg == "" {
			msg = "No error message reported"
		}
		if len(msg) > 300 {
			msg = msg[:300] + "..."
		}
		key := clusterKey(msg)
		a := byKey[key]
		if a == nil {
			a = &acc{c: analysisCluster{Message: msg, FirstSeen: run.CreatedAt, LastSeen: run.CreatedAt}, workflows: map[string]bool{}, steps: map[string]bool{}}
			byKey[key] = a
		}
		a.c.Count++
		if run.CreatedAt.Before(a.c.FirstSeen) {
			a.c.FirstSeen = run.CreatedAt
		}
		if run.CreatedAt.After(a.c.LastSeen) {
			a.c.LastSeen = run.CreatedAt
		}
		a.workflows[nameOf(run.WorkflowID)] = true
		if step != "" {
			a.steps[strings.TrimPrefix(step, run.ArgoName+".")] = true
		}
		if len(a.c.RunIDs) < 3 {
			a.c.RunIDs = append(a.c.RunIDs, run.ID)
		}
	}
	out := make([]analysisCluster, 0, len(byKey))
	for _, a := range byKey {
		a.c.Workflows = sortedKeys(a.workflows)
		a.c.Steps = sortedKeys(a.steps)
		out = append(out, a.c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Message < out[j].Message
	})
	if len(out) > analysisListCap {
		out = out[:analysisListCap]
	}
	return out
}

// runsByStepsGrid lays one workflow's newest runs against its steps, in the order
// the steps usually start. runs are newest first.
func runsByStepsGrid(workflowID, name string, runs []store.Run) analysisGrid {
	g := analysisGrid{WorkflowID: workflowID, WorkflowName: name, Steps: []string{}, Runs: []analysisGridRun{}}
	if len(runs) > analysisGridRuns {
		runs = runs[:analysisGridRuns]
	}
	type pos struct {
		sum   float64
		count int
	}
	offsets := map[string]*pos{}
	classes := make([]map[string]string, len(runs))
	for i, run := range runs {
		nodes := runNodes(run)
		var first *time.Time
		for _, n := range nodes {
			if _, ok := stepKey(run, n); ok && n.StartedAt != nil && (first == nil || n.StartedAt.Before(*first)) {
				first = n.StartedAt
			}
		}
		classes[i] = map[string]string{}
		for _, n := range nodes {
			key, ok := stepKey(run, n)
			if !ok {
				continue
			}
			if c := nodeClass(n.Phase); c != "" && (classes[i][key] != "failed") {
				classes[i][key] = c
			}
			p := offsets[key]
			if p == nil {
				p = &pos{}
				offsets[key] = p
			}
			if first != nil && n.StartedAt != nil {
				p.sum += n.StartedAt.Sub(*first).Seconds()
				p.count++
			}
		}
	}
	for key := range offsets {
		g.Steps = append(g.Steps, key)
	}
	mean := func(k string) float64 {
		if p := offsets[k]; p.count > 0 {
			return p.sum / float64(p.count)
		}
		return 1e18
	}
	sort.Slice(g.Steps, func(i, j int) bool {
		if mi, mj := mean(g.Steps[i]), mean(g.Steps[j]); mi != mj {
			return mi < mj
		}
		return g.Steps[i] < g.Steps[j]
	})
	if len(g.Steps) > analysisGridSteps {
		g.Steps = g.Steps[:analysisGridSteps]
	}
	for i, run := range runs {
		cells := make([]string, len(g.Steps))
		for j, step := range g.Steps {
			cells[j] = classes[i][step]
		}
		g.Runs = append(g.Runs, analysisGridRun{ID: run.ID, CreatedAt: run.CreatedAt, Phase: run.Phase, Cells: cells})
	}
	return g
}
