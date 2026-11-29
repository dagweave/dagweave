package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/store"
)

// train is a typed step, build keeps a sidecar and so stays raw, and ship calls
// a template in the build-image WorkflowTemplate.
const nightlyYAML = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: nightly-etl
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: extract
            template: train
          - name: load
            template: build
            dependencies: [extract]
          - name: ship
            templateRef: {name: build-image, template: main}
            dependencies: [load]
    - name: train
      container:
        image: python:3.12
        command: [python, train.py]
        resources:
          requests: {memory: 1Gi, cpu: 500m}
          limits: {memory: 2Gi}
    - name: build
      container:
        image: alpine:3.20
        command: [sh, -c, echo hi]
        resources:
          requests: {memory: 512Mi}
      sidecars:
        - name: db
          image: postgres:16
`

const buildImageYAML = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: build-image
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.20
        command: [echo]
        resources:
          requests: {memory: 1Gi}
          limits: {memory: 1Gi}
`

func irFromYAML(t *testing.T, doc string) []byte {
	t.Helper()
	wf, err := decompiler.Decompile([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func memSample(peak, request, limit string) templateSample {
	return templateSample{
		peak:     parseAmounts(&runResourceQty{Memory: peak}),
		requests: parseAmounts(&runResourceQty{Memory: request}),
		limits:   parseAmounts(&runResourceQty{Memory: limit}),
	}
}

func cpuSample(peak, request, limit string) templateSample {
	return templateSample{
		peak:     parseAmounts(&runResourceQty{CPU: peak}),
		requests: parseAmounts(&runResourceQty{CPU: request}),
		limits:   parseAmounts(&runResourceQty{CPU: limit}),
	}
}

func three(s templateSample) []templateSample { return []templateSample{s, s, s} }

func TestRecommendNeedsThreeRunsWithPeaks(t *testing.T) {
	s := memSample("140Mi", "1Gi", "")
	if rec := recommend([]templateSample{s, s}); rec != nil {
		t.Fatalf("two runs recommended %+v, want nothing", rec)
	}
	rec := recommend(three(s))
	if rec == nil || rec.Requests == nil || rec.Requests.Memory != "192Mi" || rec.Limits != nil {
		t.Fatalf("three runs = %+v, want a 192Mi memory request and no limit", rec)
	}
	if b := rec.Basis; b.Runs != 3 || b.Peak.Memory != "140Mi" || b.HeadroomPct.Memory != 30 || b.HeadroomPct.CPU != 0 {
		t.Fatalf("basis = %+v, want peak 140Mi over 3 runs plus 30%%", b)
	}
}

// 100Mi plus 30% rounds to 144Mi. Against 200Mi that is a 72% request, too
// small a cut to bother anyone with; against 256Mi it is 56%.
func TestRecommendLowersOnlyAtSeventyPercentOrLess(t *testing.T) {
	if rec := recommend(three(memSample("100Mi", "200Mi", ""))); rec != nil {
		t.Fatalf("a cut to 72%% was offered: %+v", rec)
	}
	if rec := recommend(three(memSample("100Mi", "256Mi", ""))); rec == nil || rec.Requests.Memory != "144Mi" {
		t.Fatalf("a cut to 56%% = %+v, want 144Mi", rec)
	}
	// 40m plus 20% rounds to 50m: 71% of 70m, 50% of 100m.
	if rec := recommend(three(cpuSample("40m", "70m", ""))); rec != nil {
		t.Fatalf("a cpu cut to 71%% was offered: %+v", rec)
	}
	if rec := recommend(three(cpuSample("40m", "100m", ""))); rec == nil || rec.Requests.CPU != "50m" || rec.Basis.HeadroomPct.CPU != 20 {
		t.Fatalf("a cpu cut to 50%% = %+v, want 50m with 20%% headroom", rec)
	}
}

func TestRecommendRounding(t *testing.T) {
	for _, tc := range []struct {
		name     string
		s        templateSample
		req, lim string
	}{
		{"memory rounds up to 16Mi", memSample("160Mi", "1Gi", ""), "208Mi", ""},
		{"memory floor", memSample("5Mi", "1Gi", ""), "32Mi", ""},
		{"cpu rounds up to 10m", cpuSample("41m", "500m", ""), "50m", ""},
		{"cpu floor", cpuSample("1302363n", "500m", ""), "10m", ""},
		{"memory near its limit", memSample("950Mi", "512Mi", "1Gi"), "", "1440Mi"},
		{"cpu near its limit", cpuSample("950m", "250m", "1"), "", "1430m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := recommend(three(tc.s))
			if rec == nil {
				t.Fatal("no recommendation")
			}
			var req, lim string
			if rec.Requests != nil {
				req = rec.Requests.Memory + rec.Requests.CPU
			}
			if rec.Limits != nil {
				lim = rec.Limits.Memory + rec.Limits.CPU
			}
			// A raised limit leaves the request alone, and a lowered request the limit.
			if req != tc.req || lim != tc.lim {
				t.Fatalf("request %q limit %q, want %q and %q", req, lim, tc.req, tc.lim)
			}
		})
	}
	// Peaks in metrics-server's own units read back rounded up.
	if got := peakQty(parseAmounts(&runResourceQty{CPU: "1302363n", Memory: "19208Ki"})); got.CPU != "2m" || got.Memory != "19Mi" {
		t.Fatalf("peak shown as %+v, want 2m and 19Mi", got)
	}
}

func podNode(id, parent, template string, ref *runNodeTemplateRef, request, peak string) runNode {
	has := true
	return runNode{
		ID: id, Name: id, Phase: "SUCCEEDED", ParentID: parent, TemplateName: template, TemplateRef: ref, HasPod: &has, Type: "Pod",
		Resources: &runNodeResources{Requests: &runResourceQty{Memory: request}, Peak: &runResourceQty{Memory: peak}},
	}
}

// A fan-out runs one template in many steps, and the template has to fit the biggest.
func TestRunSamplesTakeTheLargestStepOfEachTemplate(t *testing.T) {
	nodes := []runNode{
		{ID: "wf", Type: "DAG", TemplateName: "main"},
		podNode("wf-1", "wf", "train", nil, "1Gi", "100Mi"),
		podNode("wf-2", "wf", "train", nil, "1Gi", "400Mi"),
		podNode("wf-3", "wf", "build", nil, "1Gi", "50Mi"),
		// Inside a WorkflowTemplate a steps template called, where "compile" is that WorkflowTemplate's own.
		{ID: "wf-4", Type: "Steps", ParentID: "wf", TemplateRef: &runNodeTemplateRef{Name: "build-image", Template: "pipeline"}},
		{ID: "wf-5", Type: "StepGroup", ParentID: "wf-4", TemplateName: "pipeline"},
		podNode("wf-6", "wf-4", "compile", nil, "1Gi", "700Mi"),
	}
	got := runSamples(nodes)
	if s := got[templateKey{name: "train"}]; s.peak.mem != 400<<20 {
		t.Fatalf("train peak = %d bytes, want 400Mi", s.peak.mem)
	}
	if s, ok := got[templateKey{wft: "build-image", name: "compile"}]; !ok || s.peak.mem != 700<<20 {
		t.Fatalf("samples = %+v, want compile filed under build-image at 700Mi", got)
	}
	if _, ok := got[templateKey{name: "compile"}]; ok {
		t.Fatal("compile was filed under the workflow's own templates")
	}
	rec := recommend([]templateSample{got[templateKey{name: "train"}], memSample("10Mi", "1Gi", ""), memSample("10Mi", "1Gi", "")})
	if rec == nil || rec.Requests.Memory != "528Mi" {
		t.Fatalf("recommendation = %+v, want 400Mi plus 30%%, so 528Mi", rec)
	}
}

func TestArgoStem(t *testing.T) {
	for name, want := range map[string]string{
		"etl-x7k2q":          "etl",
		"nightly-1727481600": "nightly",
		"etl-daily":          "etl-daily", // vowels: no generated suffix has one
		"hello":              "hello",
	} {
		if got := argoStem(name); got != want {
			t.Errorf("argoStem(%s) = %s, want %s", name, got, want)
		}
	}
}

func postRightsize(s *Server, id, uid string, body map[string]any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := reqAs(http.MethodPost, string(b), uid)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.rightsizeWorkflow(w, r)
	return w
}

func compiled(t *testing.T, st *store.Memory, id, owner string) string {
	t.Helper()
	doc, err := st.Get(id, owner)
	if err != nil {
		t.Fatal(err)
	}
	out, err := compiler.Compile(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestRightsizeSavesANewVersionOfAStoredWorkflow(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st}
	doc := irFromYAML(t, nightlyYAML)
	id, _ := st.Create(doc, "nightly-etl", "", "u1")

	// A typed step: its Advanced block.
	w := postRightsize(s, id, "u1", map[string]any{"template": "train", "requests": map[string]string{"memory": "192Mi"}, "baseVersion": workflowVersion(doc)})
	var res rightsizeResult
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.Outcome != "saved" {
		t.Fatalf("typed step = %d %s, want 200 saved", w.Code, w.Body)
	}
	stored, _ := st.Get(id, "u1")
	if res.Version != workflowVersion(stored) || res.Version == workflowVersion(doc) {
		t.Fatalf("version %s, want the new stored one", res.Version)
	}
	yaml := compiled(t, st, id, "u1")
	train := yaml[strings.Index(yaml, "python:3.12"):]
	for _, want := range []string{"memory: 192Mi", "cpu: 500m", "memory: 2Gi"} {
		if !strings.Contains(train, want) {
			t.Fatalf("train compiles without %s, so a key nobody asked about moved:\n%s", want, yaml)
		}
	}

	// A raw step: the verbatim body the Inspector's resources grid edits.
	w = postRightsize(s, id, "u1", map[string]any{"template": "build", "requests": map[string]string{"memory": "256Mi"}, "baseVersion": res.Version})
	if w.Code != http.StatusOK {
		t.Fatalf("raw step = %d %s", w.Code, w.Body)
	}
	if yaml := compiled(t, st, id, "u1"); !strings.Contains(yaml[strings.Index(yaml, "alpine:3.20"):], "memory: 256Mi") {
		t.Fatalf("build compiles without 256Mi:\n%s", yaml)
	}

	// Asking again for what it already asks for writes nothing.
	stored, _ = st.Get(id, "u1")
	w = postRightsize(s, id, "u1", map[string]any{"template": "build", "requests": map[string]string{"memory": "256Mi"}, "baseVersion": workflowVersion(stored)})
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"unchanged"`) {
		t.Fatalf("repeat = %d %s, want unchanged", w.Code, w.Body)
	}
}

// A typed step whose Advanced block has no resources yet compiles its container's
// own. The block replaces those wholesale, so it has to start from them or the
// limit nobody asked to change would go.
func TestRightsizeKeepsWhatATypedStepCompiledTo(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st}
	var doc map[string]any
	_ = json.Unmarshal(irFromYAML(t, nightlyYAML), &doc)
	for _, n := range doc["nodes"].([]any) {
		delete(n.(map[string]any), "advanced")
	}
	raw, _ := json.Marshal(doc)
	id, _ := st.Create(raw, "nightly-etl", "", "u1")
	if yaml := compiled(t, st, id, "u1"); !strings.Contains(yaml, "memory: 2Gi") {
		t.Fatalf("fixture lost the limit before the resize:\n%s", yaml)
	}
	w := postRightsize(s, id, "u1", map[string]any{"template": "train", "requests": map[string]string{"memory": "192Mi"}, "baseVersion": workflowVersion(raw)})
	if w.Code != http.StatusOK {
		t.Fatalf("resize = %d %s", w.Code, w.Body)
	}
	yaml := compiled(t, st, id, "u1")
	for _, want := range []string{"memory: 192Mi", "cpu: 500m", "memory: 2Gi"} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("train compiles without %s:\n%s", want, yaml)
		}
	}
}

// Two tasks that call one template share it, so both steps change or the
// compile would split them into two templates and only one would be resized.
func TestRightsizePatchesEveryStepThatRunsTheTemplate(t *testing.T) {
	doc := irFromYAML(t, strings.Replace(nightlyYAML, `          - name: load
            template: build`, `          - name: again
            template: train
            dependencies: [extract]
          - name: load
            template: build`, 1))
	leaves, err := compiler.LeafTemplates(doc)
	if err != nil || len(leaves["train"].Nodes) != 2 {
		t.Fatalf("leaves = %+v %v, want train run by two steps", leaves, err)
	}
	out, changed, err := patchTemplateResources(doc, "train", &runResourceQty{Memory: "192Mi"}, nil)
	if err != nil || !changed {
		t.Fatalf("patch = %v %v", changed, err)
	}
	after, err := compiler.LeafTemplates(out)
	train := after["train"]
	if err != nil || len(train.Nodes) != 2 || train.Resources.Requests.Memory().String() != "192Mi" {
		t.Fatalf("after = %+v %v, want both steps still on one train asking for 192Mi", after, err)
	}
}

func TestRightsizeRefusesAStaleVersionWith409(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st}
	doc := irFromYAML(t, nightlyYAML)
	id, _ := st.Create(doc, "nightly-etl", "", "u1")
	w := postRightsize(s, id, "u1", map[string]any{"template": "train", "requests": map[string]string{"memory": "192Mi"}, "baseVersion": "an-older-version"})
	if w.Code != http.StatusConflict {
		t.Fatalf("stale version = %d %s, want 409", w.Code, w.Body)
	}
	if now, _ := st.Get(id, "u1"); string(now) != string(doc) {
		t.Fatal("a refused resize still wrote the workflow")
	}
}

func TestRightsizeWithoutEditPermissionIs403(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Authz: checkerFor("u1", authz.RoleViewer)}
	doc := irFromYAML(t, nightlyYAML)
	id, _ := st.Create(doc, "nightly-etl", "", "u1")
	w := postRightsize(s, id, "u1", map[string]any{"template": "train", "requests": map[string]string{"memory": "192Mi"}, "baseVersion": workflowVersion(doc)})
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer = %d %s, want 403", w.Code, w.Body)
	}
	if now, _ := st.Get(id, "u1"); string(now) != string(doc) {
		t.Fatal("a refused resize still wrote the workflow")
	}
	// The run view greys the button out for the same reason, before anyone clicks.
	_, obj, _ := store.OwnedWorkflow(st, id, "u1")
	if ok, why := s.mayRightsize(reqAs(http.MethodGet, "", "u1"), obj, nil); ok || why == "" {
		t.Fatalf("mayRightsize for a viewer = %v %q, want a refusal with a reason", ok, why)
	}
}

func TestRightsizeOpensAPullRequestForAGitLinkedWorkflow(t *testing.T) {
	srv, st, _, pub := newLinkFixture(t)
	id := idOf(t, linkFolderOK(t, srv.URL), "notify")
	doc, _ := st.Get(id, store.GlobalOwner)

	body, _ := json.Marshal(map[string]any{"template": "main", "requests": map[string]string{"memory": "64Mi"}, "baseVersion": workflowVersion(doc)})
	var res rightsizeResult
	postJSON(t, srv.URL+"/api/workflows/"+id+"/resources", body, 200, &res)
	if res.Outcome != "pull-request" || res.URL != "https://github.com/acme/repo/pull/1" {
		t.Fatalf("result = %+v, want the pull request", res)
	}
	if pub.got.Repo != "acme/flows" || pub.got.Path != "wft/notify.yaml" || pub.got.Branch != "main" || pub.got.Mode != git.ModePR {
		t.Fatalf("pushed to %+v, want a pull request on the linked file", pub.got)
	}
	if !strings.Contains(string(pub.content), "memory: 64Mi") {
		t.Fatalf("the pull request's file has no 64Mi request:\n%s", pub.content)
	}
	if now, _ := st.Get(id, store.GlobalOwner); string(now) != string(doc) {
		t.Fatal("Dagweave's copy changed before the pull request merged")
	}
}

// createPeakRun stores a Succeeded run of nightly-etl whose steps peaked at
// peak. A run with an argoName is an adopted one Argo named that.
func createPeakRun(t *testing.T, st *store.Memory, wfID, owner string, at time.Time, peak, argoName string) string {
	t.Helper()
	nodes := []runNode{
		{ID: "n", Name: "nightly-etl", Type: "DAG", TemplateName: "main", Phase: "SUCCEEDED"},
		podNode("n-1", "n", "train", nil, "1Gi", peak),
		podNode("n-2", "n", "", &runNodeTemplateRef{Name: "build-image", Template: "main"}, "1Gi", peak),
	}
	raw, _ := json.Marshal(nodes)
	run := store.Run{OwnerID: owner, WorkflowID: wfID, Phase: "SUCCEEDED", Nodes: raw, CreatedAt: at}
	if argoName != "" {
		run = store.Run{OwnerID: owner, Adopted: true, ConnectorID: "c1", ArgoNamespace: "argo", ArgoName: argoName,
			Phase: "SUCCEEDED", Nodes: raw, CreatedAt: at}
	}
	id, err := st.CreateRun(run)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func getRunDetail(t *testing.T, s *Server, runID, uid string) runDetail {
	t.Helper()
	r := reqAs(http.MethodGet, "", uid)
	r.SetPathValue("id", runID)
	w := httptest.NewRecorder()
	s.getRun(w, r)
	var d runDetail
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &d) != nil {
		t.Fatalf("run detail = %d %s", w.Code, w.Body)
	}
	return d
}

func recOn(t *testing.T, d runDetail, nodeID string) *runNodeRecommendation {
	t.Helper()
	for _, n := range d.Nodes {
		if n.ID == nodeID {
			return n.Recommendation
		}
	}
	t.Fatalf("no node %s", nodeID)
	return nil
}

// A step that calls a WorkflowTemplate is resized in that WorkflowTemplate, and
// the workflow that called it is left as it was.
func TestRightsizeLandsInTheWorkflowTemplateAStepCalls(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st}
	wf := irFromYAML(t, nightlyYAML)
	wfID, _ := st.Create(wf, "nightly-etl", "", "u1")
	wftID, _ := st.Create(irFromYAML(t, buildImageYAML), "build-image", "", "u1")
	start := time.Now().Add(-time.Hour)
	var last string
	for i, peak := range []string{"200Mi", "300Mi", "250Mi"} {
		last = createPeakRun(t, st, wfID, "u1", start.Add(time.Duration(i)*time.Minute), peak, "")
	}

	d := getRunDetail(t, s, last, "u1")
	ship := recOn(t, d, "n-2")
	if ship == nil || ship.Target == nil {
		t.Fatalf("ship recommendation = %+v, want one with a target", ship)
	}
	if ship.Target.WorkflowID != wftID || ship.Target.Template != "main" || ship.TemplateRef == nil || ship.TemplateRef.Name != "build-image" {
		t.Fatalf("ship lands in %+v via %+v, want build-image's main", ship.Target, ship.TemplateRef)
	}
	// 300Mi plus 30% is 390Mi, rounded up to 400Mi.
	if ship.Requests.Memory != "400Mi" || ship.Basis.Runs != 3 || !ship.Target.CanApply {
		t.Fatalf("ship = %+v, want 400Mi from 3 runs, applicable", ship)
	}
	if train := recOn(t, d, "n-1"); train == nil || train.Target == nil || train.Target.WorkflowID != wfID {
		t.Fatalf("train = %+v, want it to land in the workflow itself", train)
	}

	w := postRightsize(s, ship.Target.WorkflowID, "u1", map[string]any{"template": ship.Target.Template,
		"requests": ship.Requests, "baseVersion": ship.Target.Version})
	if w.Code != http.StatusOK {
		t.Fatalf("apply = %d %s", w.Code, w.Body)
	}
	if yaml := compiled(t, st, wftID, "u1"); !strings.Contains(yaml, "memory: 400Mi") || !strings.Contains(yaml, "memory: 1Gi") {
		t.Fatalf("build-image after the resize, want a 400Mi request and its 1Gi limit kept:\n%s", yaml)
	}
	if now, _ := st.Get(wfID, "u1"); string(now) != string(wf) {
		t.Fatal("the calling workflow changed too")
	}
}

// Dagweave holds no workflow for an adopted run, so it gets the numbers and no
// target: the viewer shows a snippet to paste wherever the template lives.
func TestAnAdoptedRunGetsARecommendationWithNoTarget(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Runs: st}
	start := time.Now().Add(-time.Hour)
	var last string
	names := []string{"nightly-etl-x7k2q", "nightly-etl-b4n9z", "nightly-etl-q2w5t"}
	for i, peak := range []string{"200Mi", "300Mi", "250Mi"} {
		last = createPeakRun(t, st, "", "u1", start.Add(time.Duration(i)*time.Minute), peak, names[i])
	}
	// Another CronWorkflow on the same cluster is not one of its runs.
	createPeakRun(t, st, "", "u1", start.Add(time.Hour), "900Mi", "weekly-report-1727481600")
	rec := recOn(t, getRunDetail(t, s, last, "u1"), "n-1")
	if rec == nil || rec.Target != nil || rec.Requests.Memory != "400Mi" {
		t.Fatalf("adopted recommendation = %+v, want 400Mi and no target", rec)
	}
}
