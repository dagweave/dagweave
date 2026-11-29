package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/decompiler"
)

// badDraft is the kind of thing a model produces unaided: a task pointing at a
// template that does not exist, a dependency on a task name that was typed
// twice and spelt differently each time, an output read off a task that is not
// there, a misspelt field, and a parameter nothing consumes.
const badDraft = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: nightly-etl-
spec:
  entrypoint: main
  arguments:
    parameters:
      - name: region
        value: eu-west-1
  templates:
    - name: main
      dag:
        tasks:
          - name: extract
            template: extract
          - name: transform
            template: tranform
            dependencies: [extract]
            arguments:
              parameters:
                - name: rows
                  value: "{{tasks.extrac.outputs.parameters.rows}}"
          - name: load
            template: load
            dependencies: [transfrom]
    - name: extract
      outputs:
        parameters:
          - name: rows
            valueFrom:
              path: /tmp/rows
      container:
        image: alpine:3.19
        command: [sh, -c, "echo 12 > /tmp/rows"]
    - name: transform
      inputs:
        parameters:
          - name: rows
      contianer:
        image: alpine:3.19
        command: [sh, -c, "echo transforming"]
    - name: load
      container:
        image: alpine:3.19
        command: [sh, -c, "echo loading"]
`

const goodDraft = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: hello-
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.19
        command: [echo, hi]
`

// postV1 issues a bearer-authenticated write against the public API.
func (f *v1Fixture) postV1(path, token string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// faultAt finds the fault reported at path, if any.
func faultAt(res workflowValidation, path string) (workflowFault, bool) {
	for _, f := range res.Faults {
		if f.Path == path {
			return f, true
		}
	}
	return workflowFault{}, false
}

// A fault is only useful if it names the thing that is wrong and says where it
// is, so every case here asserts on both.
func TestValidateNamesEveryFaultInABadDraftAndWhereItIs(t *testing.T) {
	res := validateWorkflowDocument([]byte(badDraft))
	if res.Valid {
		t.Fatalf("a draft with three broken references validated: %+v", res.Faults)
	}
	if res.Format != formatArgoYAML {
		t.Errorf("format = %q, want %q", res.Format, formatArgoYAML)
	}

	cases := []struct {
		path     string
		rule     string
		severity string
		contains []string
	}{
		{"spec.templates[0].dag.tasks[1].template", ruleTemplateNotFound, severityError,
			[]string{`"tranform"`, "does not define", "transform"}},
		{"spec.templates[0].dag.tasks[2].dependencies[0]", ruleTaskNotFound, severityError,
			[]string{`"load"`, `"transfrom"`, `"main"`}},
		{"spec.templates[0].dag.tasks[1].arguments.parameters[0].value", ruleTaskNotFound, severityError,
			[]string{`"extrac"`, `"main"`}},
		{"spec.templates[2].contianer", ruleUnknownField, severityWarning,
			[]string{`"contianer"`, `Did you mean "container"?`}},
		{"spec.arguments.parameters[0]", ruleUnusedParameter, severityWarning,
			[]string{`"region"`, "{{workflow.parameters.region}}"}},
		{"spec.templates[2].inputs.parameters[0]", ruleUnusedParameter, severityWarning,
			[]string{`"transform"`, `"rows"`}},
	}
	for _, c := range cases {
		got, ok := faultAt(res, c.path)
		if !ok {
			t.Errorf("nothing was reported at %s; faults were %+v", c.path, res.Faults)
			continue
		}
		if got.Rule != c.rule || got.Severity != c.severity {
			t.Errorf("%s = (%s, %s), want (%s, %s)", c.path, got.Rule, got.Severity, c.rule, c.severity)
		}
		for _, want := range c.contains {
			if !strings.Contains(got.Message, want) {
				t.Errorf("%s message %q does not mention %s", c.path, got.Message, want)
			}
		}
	}

}

// A draft that only wastes a parameter still runs, so it is valid with a warning against it.
func TestValidateCallsADeadParameterAWarningAndNotAFailure(t *testing.T) {
	doc := strings.Replace(goodDraft, "  entrypoint: main\n",
		"  entrypoint: main\n  arguments:\n    parameters:\n      - name: region\n        value: eu-west-1\n", 1)
	res := validateWorkflowDocument([]byte(doc))
	if !res.Valid {
		t.Fatalf("an unread parameter made the draft invalid: %+v", res.Faults)
	}
	if len(res.Faults) != 1 || res.Faults[0].Rule != ruleUnusedParameter {
		t.Fatalf("faults = %+v, want one unused-parameter warning", res.Faults)
	}
}

// The compiled manifest comes back so a model can see what its draft becomes.
func TestValidateReturnsTheCompiledManifest(t *testing.T) {
	res := validateWorkflowDocument([]byte(goodDraft))
	if !res.Valid || len(res.Faults) != 0 {
		t.Fatalf("a sound draft reported %+v", res.Faults)
	}
	if res.Manifest == "" {
		t.Fatal("no compiled manifest came back")
	}
	var w wfv1.Workflow
	if err := yaml.Unmarshal([]byte(res.Manifest), &w); err != nil {
		t.Fatalf("the compiled manifest does not parse: %v\n%s", err, res.Manifest)
	}
	if w.Spec.Entrypoint != "main" {
		t.Errorf("compiled entrypoint = %q, want main:\n%s", w.Spec.Entrypoint, res.Manifest)
	}
	if !strings.Contains(res.Manifest, "alpine:3.19") {
		t.Errorf("the compiled manifest lost the image:\n%s", res.Manifest)
	}
}

// IR is checked against the schema that drives the canvas, so an invented field is caught with its location.
func TestValidateReportsIRSchemaViolations(t *testing.T) {
	res := validateWorkflowDocument([]byte(`{"name":"etl","nodes":[{"id":"n1","typeId":"run-container","hgqweight":3,"config":{}}],"edges":[]}`))
	if res.Format != formatIR {
		t.Fatalf("format = %q, want %q", res.Format, formatIR)
	}
	if res.Valid {
		t.Fatal("IR carrying a field the schema forbids validated")
	}
	got, ok := faultAt(res, "/nodes/0")
	if !ok {
		t.Fatalf("nothing was reported at /nodes/0: %+v", res.Faults)
	}
	if got.Rule != ruleSchema || !strings.Contains(got.Message, "hgqweight") {
		t.Errorf("fault = %+v, want a schema fault naming hgqweight", got)
	}
}

// Sound IR compiles, and the manifest comes back with it. The IR is the one the
// importer makes of goodDraft, so it has the shape the canvas really holds.
func TestValidateCompilesSoundIR(t *testing.T) {
	wf, err := decompiler.Decompile([]byte(goodDraft))
	if err != nil {
		t.Fatalf("import the draft: %v", err)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	res := validateWorkflowDocument(raw)
	if res.Format != formatIR {
		t.Fatalf("format = %q, want %q", res.Format, formatIR)
	}
	if !res.Valid || len(res.Faults) != 0 {
		t.Fatalf("sound IR reported %+v", res.Faults)
	}
	if !strings.Contains(res.Manifest, "alpine:3.19") {
		t.Errorf("the compiled manifest lost the image:\n%s", res.Manifest)
	}
}

// A document that is not a workflow at all is reported as such.
func TestValidateRefusesADocumentThatIsNotAWorkflow(t *testing.T) {
	cases := []struct {
		doc  string
		want string
	}{
		{"hello: world\n", "not a workflow manifest"},
		{"apiVersion: apps/v1\nkind: Deployment\nspec:\n  replicas: 2\n", `kind "Deployment"`},
	}
	for _, c := range cases {
		res := validateWorkflowDocument([]byte(c.doc))
		if res.Valid || len(res.Faults) != 1 || res.Faults[0].Rule != ruleParse {
			t.Fatalf("%q gave %+v, want one parse fault", c.doc, res.Faults)
		}
		if !strings.Contains(res.Faults[0].Message, c.want) {
			t.Errorf("%q said %q, want it to mention %s", c.doc, res.Faults[0].Message, c.want)
		}
	}
}

// The vendored upstream examples all work, so a fault against one is this checker being wrong. This keeps the fault list worth reading: a model told that a working workflow is broken learns to ignore the tool.
//
// Unknown fields are the exception. A handful of the examples use keys the vendored Argo version has no type for, which the decompiler's coverage baseline already tracks as round-trip losses, and that set moves every time Argo is bumped.
func TestValidateFindsNothingWrongWithTheUpstreamCorpus(t *testing.T) {
	files, err := filepath.Glob("../corpus/upstream/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no vendored upstream examples found")
	}
	for _, file := range files {
		doc, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range validateWorkflowDocument(doc).Faults {
			if f.Rule != ruleUnknownField {
				t.Errorf("%s: [%s] %s: %s", filepath.Base(file), f.Rule, f.Path, f.Message)
			}
		}
	}
}

// dagweave accepts the v3.5 singular lock and rewrites it on import, so calling
// it an unknown field would be this checker disagreeing with the importer next
// door.
func TestValidateAcceptsTheDeprecatedSingularLock(t *testing.T) {
	res := validateWorkflowDocument([]byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: locked-
spec:
  entrypoint: main
  synchronization:
    mutex:
      name: nightly
  templates:
    - name: main
      container:
        image: alpine:3.19
        command: [echo, hi]
`))
	for _, f := range res.Faults {
		t.Errorf("[%s] %s: %s", f.Rule, f.Path, f.Message)
	}
}

// Faults come out in a fixed order however Go feels like walking the document's maps.
func TestValidateOrdersFaultsTheSameWayEveryTime(t *testing.T) {
	doc := []byte(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: typos-
spec:
  entrypoint: main
  templates:
    - name: main
      contianer:
        image: alpine:3.19
      inupts: {}
      outpust: {}
      metadta: {}
`)
	first, _ := json.Marshal(validateWorkflowDocument(doc))
	if n := strings.Count(string(first), ruleUnknownField); n != 4 {
		t.Fatalf("found %d unknown fields, want 4: %s", n, first)
	}
	for i := 0; i < 20; i++ {
		again, _ := json.Marshal(validateWorkflowDocument(doc))
		if !bytes.Equal(first, again) {
			t.Fatalf("two calls on the same document disagreed:\n%s\n%s", first, again)
		}
	}
}

// The tool is the endpoint, so the two cannot answer differently.
func TestMCPValidateToolMatchesTheEndpointAndNeedsNoKey(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	found := false
	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_validate_workflow" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the validate tool was not advertised to a workflows:read token: %v", f.toolNames(t, tok.Token))
	}

	_, resp := f.callTool(t, tok.Token, "dagweave_validate_workflow", map[string]any{"workflow": badDraft})
	text, isErr := toolText(t, resp)
	if isErr {
		t.Fatalf("the tool reported an error: %s", text)
	}
	w := f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{"workflow": badDraft})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/workflows/validate = %d, body %s", w.Code, w.Body.String())
	}
	if want := strings.TrimSpace(w.Body.String()); text != want {
		t.Errorf("the tool returned\n%s\nbut the endpoint returned\n%s", text, want)
	}

	// A pure computation carries no idempotency key, and repeating it is not a replay of anything.
	var res workflowValidation
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	if res.Valid {
		t.Errorf("the broken draft came back valid: %+v", res.Faults)
	}
	if again := f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{"workflow": badDraft}); again.Code != http.StatusOK {
		t.Fatalf("the second identical call = %d, body %s", again.Code, again.Body.String())
	}
}

// Checking a draft reads no stored workflow, but it is still the workflow scope that opens the door.
func TestMCPValidateToolNeedsTheWorkflowsReadScope(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeRunsRead)

	for _, name := range f.toolNames(t, tok.Token) {
		if name == "dagweave_validate_workflow" {
			t.Fatal("the validate tool was advertised to a token without workflows:read")
		}
	}
	w, _ := f.callTool(t, tok.Token, "dagweave_validate_workflow", map[string]any{"workflow": goodDraft})
	if w.Code != http.StatusForbidden {
		t.Fatalf("the validate tool without the scope = %d, want 403", w.Code)
	}
	if api := f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{"workflow": goodDraft}); api.Code != w.Code {
		t.Fatalf("HTTP refused with %d but MCP refused with %d", api.Code, w.Code)
	}
}

// The tool is read-only, and a client that trusts the annotation must not be told otherwise.
func TestMCPValidateToolIsAnnotatedReadOnly(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)

	resp := decodeRPC(t, f.rpc(t, tok.Token, "tools/list", nil))
	for _, tool := range resp.Result.(map[string]any)["tools"].([]any) {
		m := tool.(map[string]any)
		ann := m["annotations"].(map[string]any)
		decl, ok := mcpToolByName(m["name"].(string))
		if !ok {
			t.Fatalf("tools/list advertised %v, which is in no toolset", m["name"])
		}
		rt, ok := f.srv.v1RouteFor(decl.httpMethod(), decl.route)
		if !ok {
			t.Fatalf("%v names a route this server does not mount", m["name"])
		}
		if ann["readOnlyHint"] != rt.readOnly {
			t.Errorf("%s readOnlyHint = %v, want %v", m["name"], ann["readOnlyHint"], rt.readOnly)
		}
	}
}

// A body field the endpoint does not declare is refused, the same way a tool argument is.
func TestValidateEndpointRefusesAnUndeclaredBody(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeWorkflowsRead)

	if w := f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{"workflow": goodDraft, "save": true}); w.Code != http.StatusBadRequest {
		t.Errorf("an undeclared field = %d, want 400", w.Code)
	}
	if w := f.postV1("/api/v1/workflows/validate", tok.Token, map[string]any{}); w.Code != http.StatusBadRequest {
		t.Errorf("an empty body = %d, want 400", w.Code)
	}
}

// Every draft here parses, imports and compiles, so the checks that read the document as sent find nothing to say about any of them. The cluster refuses all four at admission, so the admission rules run here and report them before a run is started and thrown away.
func TestValidateRefusesADraftTheClusterWouldNotAdmit(t *testing.T) {
	cases := []struct {
		name     string
		doc      string
		contains []string
	}{
		{
			"a body reads an input its template never declares",
			`spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.19
        command: [sh, -c, "echo {{inputs.parameters.tag}}"]`,
			[]string{"{{inputs.parameters.tag}}", "does not declare"},
		},
		{
			"a body reads a workflow parameter spec.arguments never declares",
			`spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.19
        command: [sh, -c, "echo {{workflow.parameters.env}}"]`,
			[]string{"{{workflow.parameters.env}}", "spec.arguments does not declare"},
		},
		{
			"a task supplies no parameter the template it calls requires",
			`spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: build
            template: run
    - name: run
      inputs:
        parameters:
          - name: tag
      container:
        image: alpine:3.19
        command: [sh, -c, "echo {{inputs.parameters.tag}}"]`,
			[]string{`"run"`, "inputs.parameters.tag was not supplied", "no default"},
		},
		{
			"a task supplies no artifact the template it calls requires",
			`spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: build
            template: run
    - name: run
      inputs:
        artifacts:
          - name: src
            path: /src
      container:
        image: alpine:3.19
        command: [sh, -c, "ls /src"]`,
			[]string{`"run"`, "inputs.artifacts.src was not supplied", "not optional"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			doc := "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: draft-\n" + c.doc + "\n"
			res := validateWorkflowDocument([]byte(doc))
			if res.Valid {
				t.Fatalf("a draft the cluster refuses validated: %+v", res.Faults)
			}
			var got workflowFault
			for _, f := range res.Faults {
				if f.Rule == ruleNotAccepted {
					got = f
				} else {
					t.Errorf("unexpected extra fault [%s] %s: %s", f.Rule, f.Path, f.Message)
				}
			}
			if got.Message == "" {
				t.Fatalf("no %s fault: %+v", ruleNotAccepted, res.Faults)
			}
			if got.Severity != severityError {
				t.Errorf("severity = %q, want %q", got.Severity, severityError)
			}
			for _, want := range c.contains {
				if !strings.Contains(got.Message, want) {
					t.Errorf("message %q does not mention %s", got.Message, want)
				}
			}
			// The template the fault names lives in the compiled manifest, so it has to come back.
			if res.Manifest == "" {
				t.Error("refused without returning the manifest the fault names a template in")
			}
			if !strings.Contains(got.Message, "manifest field of this answer") {
				t.Errorf("message %q never says which document the template name is in", got.Message)
			}
		})
	}
}

// IR that arrives as YAML is refused with the reason; YAML 1.1 would read a bare y as true.
func TestValidateRefusesIRThatIsNotJSON(t *testing.T) {
	doc := "nodes:\n  - id: a\n    position: {x: 0, y: 0}\nedges: []\n"
	res := validateWorkflowDocument([]byte(doc))
	if res.Format != formatIR || res.Valid || len(res.Faults) != 1 || res.Faults[0].Rule != ruleParse {
		t.Fatalf("YAML IR gave format %q, faults %+v, want one parse fault on IR", res.Format, res.Faults)
	}
	if !strings.Contains(res.Faults[0].Message, "JSON") || strings.Contains(res.Faults[0].Message, "boolean") {
		t.Errorf("message = %q, want it to say IR is JSON", res.Faults[0].Message)
	}
}

// Argo's validate takes two shapes that are not a missing task: a tag starting steps.name, which resolveAllVariables never looks up, and a Steps template's metrics, which validateSteps never reads. A step that is not there is still a fault in both places that Argo reads.
func TestValidateTakesTheTwoTagShapesArgoTakes(t *testing.T) {
	doc := func(argValue, metricValue string) string {
		return `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: tags-
spec:
  entrypoint: main
  templates:
    - name: main
      metrics:
        prometheus:
          - name: m
            help: h
            counter:
              value: "` + metricValue + `"
      steps:
        - - name: a
            template: echo
            arguments:
              parameters:
                - name: p
                  value: "` + argValue + `"
    - name: echo
      inputs:
        parameters:
          - name: p
            value: x
      container:
        image: alpine:3.19
        command: [echo, hi]
`
	}
	taskFault := func(manifest string) bool {
		for _, f := range manifestFaults([]byte(manifest)) {
			if f.Rule == ruleTaskNotFound {
				return true
			}
		}
		return false
	}
	if taskFault(doc("{{steps.namely.outputs.result}}", "1")) {
		t.Error("a tag starting steps.name was called a missing step, and Argo takes it")
	}
	if taskFault(doc("x", "{{steps.nope.outputs.result}}")) {
		t.Error("a Steps template's metrics were read for steps, and Argo never reads them")
	}
	if !taskFault(doc("{{steps.nope.outputs.result}}", "1")) {
		t.Error("a step argument reading a step that is not there was let through")
	}
}
