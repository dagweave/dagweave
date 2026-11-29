package compiler_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"github.com/argoproj/argo-workflows/v4/util/logging"
	"github.com/argoproj/argo-workflows/v4/workflow/validate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/marketplace"
)

const (
	echo   = `{name: echo, script: {image: alpine:3.20, command: [sh], source: echo hi}}`
	script = `script: {image: alpine:3.20, command: [sh], source: echo hi}`
)

func withTemplates(templates ...string) string {
	return "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata: {name: corpus}\nspec: {entrypoint: main, templates: [" +
		strings.Join(append(templates, echo), ", ") + "]}\n"
}

func cronWith(args string) string {
	return "apiVersion: argoproj.io/v1alpha1\nkind: CronWorkflow\nmetadata: {name: corpus}\nspec: {schedules: ['0 * * * *'], workflowSpec: {" + args +
		"entrypoint: main, templates: [{name: main, script: {image: alpine:3.20, command: [sh], source: echo hi}}]}}\n"
}

// stepsOf takes each step group as a YAML list.
func stepsOf(groups ...string) string {
	return withTemplates(`{name: main, steps: [` + strings.Join(groups, ", ") + `]}`)
}

func dagOf(tasks ...string) string {
	return withTemplates(`{name: main, dag: {tasks: [` + strings.Join(tasks, ", ") + `]}}`)
}

func asWorkflowTemplate(manifest string) string {
	return strings.Replace(manifest, "kind: Workflow\n", "kind: WorkflowTemplate\n", 1)
}

// agreementCase is one shape. refused is words Argo's refusal and the gate's both carry, or "" where both take it.
type agreementCase struct {
	name, refused, yaml string
}

var agreementCorpus = []agreementCase{
	// Four shapes Argo refused and the gate took, then two the gate refused and Argo takes.
	{"an input artifact nobody declared", "failed to resolve {{inputs.artifacts.nope.path}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "cat {{inputs.artifacts.nope.path}}"}}`)},
	{"a step output its step does not have", "failed to resolve {{steps.a.outputs.parameters.nope}}", stepsOf(`[{name: a, template: echo}]`, `[{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{steps.a.outputs.parameters.nope}}"}]}}]`)},
	{"a step reading a step in its own group", "failed to resolve {{steps.b.outputs.result}}", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{steps.b.outputs.result}}"}]}}, {name: b, template: echo}]`)},
	{"an item read outside a loop", "failed to resolve {{item.x}}", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{item.x}}"}]}}]`)},
	{"an argument reading an input only its inline template declares", "", stepsOf(`[{name: a, inline: {inputs: {parameters: [{name: x}]}, ` + script + `}, arguments: {parameters: [{name: x, value: "{{inputs.parameters.x}}"}]}}]`)},
	{"an inline template's artifactGC strategy the CRD does not list", "", stepsOf(`[{name: a, inline: {outputs: {artifacts: [{name: a, path: /tmp/a, artifactGC: {strategy: Sometimes}}]}, ` + script + `}}]`)},

	// Inputs.
	{"an input parameter nobody declared", "failed to resolve {{inputs.parameters.nope}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{inputs.parameters.nope}}"}}`)},
	{"an input parameter the template declares", "", withTemplates(`{name: main, inputs: {parameters: [{name: p, default: x}]}, script: {image: alpine:3.20, command: [sh], source: "echo {{inputs.parameters.p}}"}}`)},
	{"an input artifact the template declares", "", withTemplates(`{name: main, inputs: {artifacts: [{name: f, path: /tmp/f, raw: {data: hi}}]}, script: {image: alpine:3.20, command: [sh], source: "cat {{inputs.artifacts.f.path}}"}}`)},
	{"the whole input list with nothing declared", "", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{inputs.parameters}}"}}`)},
	{"a leaf input value reading an item", "", withTemplates(`{name: main, steps: [[{name: a, template: takes}]]}`, `{name: takes, inputs: {parameters: [{name: p, value: "{{item.x}}"}]}, `+script+`}`)},
	{"a dag argument reading its own artifact path", "failed to resolve {{inputs.artifacts.f.path}}", withTemplates(`{name: main, inputs: {artifacts: [{name: f, raw: {data: hi}}]}, dag: {tasks: [{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{inputs.artifacts.f.path}}"}]}}]}}`)},
	{"an inline script reading its own input artifact path", "failed to resolve {{inputs.artifacts.f.path}}", stepsOf(`[{name: a, inline: {inputs: {artifacts: [{name: f, path: /tmp/f, raw: {data: hi}}]}, script: {image: alpine:3.20, command: [sh], source: "cat {{inputs.artifacts.f.path}}"}}}]`)},
	{"an argument reading an input the template does not declare", "failed to resolve {{inputs.parameters.nope}}", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{inputs.parameters.nope}}"}]}}]`)},

	// Steps, which Argo reads in the order they are listed.
	{"a step reading the step before it in its own group", "", stepsOf(`[{name: a, template: echo}, {name: b, template: echo, arguments: {parameters: [{name: p, value: "{{steps.a.outputs.result}}"}]}}]`)},
	{"a step reading a step in the group before", "", stepsOf(`[{name: a, template: echo}]`, `[{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{steps.a.outputs.result}}"}]}}]`)},
	{"a step output nobody produced", "failed to resolve {{steps.nope.outputs.result}}", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{steps.nope.outputs.result}}"}]}}]`)},
	{"a later step's status", "failed to resolve {{steps.b.status}}", stepsOf(`[{name: a, template: echo, when: "{{steps.b.status}} == Succeeded"}]`, `[{name: b, template: echo}]`)},
	{"a step exit hook reading its own step", "", stepsOf(`[{name: a, template: echo, onExit: echo, arguments: {parameters: [{name: p, value: "{{steps.a.id}}"}]}}]`)},
	{"a step reading a steps template's result", "failed to resolve {{steps.a.outputs.result}}", withTemplates(`{name: main, steps: [[{name: a, template: sub}], [{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{steps.a.outputs.result}}"}]}}]]}`, `{name: sub, steps: [[{name: c, template: echo}]]}`)},
	{"a step reading a resource template's result", "failed to resolve {{steps.a.outputs.result}}", withTemplates(`{name: main, steps: [[{name: a, template: res}], [{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{steps.a.outputs.result}}"}]}}]]}`, `{name: res, resource: {action: create, manifest: "kind: ConfigMap"}}`)},
	{"a steps output reading an output its step lacks", "failed to resolve {{steps.a.outputs.parameters.nope}}", withTemplates(`{name: main, outputs: {parameters: [{name: out, valueFrom: {parameter: "{{steps.a.outputs.parameters.nope}}"}}]}, steps: [[{name: a, template: echo}]]}`)},
	{"a steps output reading a step that is not there", "failed to resolve {{steps.nope.outputs.result}}", withTemplates(`{name: main, outputs: {parameters: [{name: out, valueFrom: {parameter: "{{steps.nope.outputs.result}}"}}]}, steps: [[{name: a, template: echo}]]}`)},
	{"nested inline steps reading an inner step", "failed to resolve {{steps.inner.outputs.result}}", stepsOf(`[{name: outer, inline: {steps: [[{name: inner, template: echo}], [{name: after, template: echo, arguments: {parameters: [{name: p, value: "{{steps.inner.outputs.result}}"}]}}]]}}]`)},
	{"a tag starting steps.name", "", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{steps.namely.outputs.result}}"}]}}]`)},
	{"metrics on a steps template reading a step that is not there", "", withTemplates(`{name: main, metrics: {prometheus: [{name: m, help: h, counter: {value: "{{steps.nope.outputs.result}}"}}]}, steps: [[{name: a, template: echo}]]}`)},
	{"a step reading a task", "failed to resolve {{tasks.a.outputs.result}}", stepsOf(`[{name: a, template: echo}]`, `[{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{tasks.a.outputs.result}}"}]}}]`)},
	{"a leaf reading a task", "failed to resolve {{tasks.a.outputs.result}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{tasks.a.outputs.result}}"}}`)},

	// Tasks, whose outputs are all in scope before any task is read.
	{"a task output its task does not have", "failed to resolve {{tasks.a.outputs.parameters.nope}}", dagOf(`{name: a, template: echo}`, `{name: b, template: echo, depends: a, arguments: {parameters: [{name: p, value: "{{tasks.a.outputs.parameters.nope}}"}]}}`)},
	{"a task reading a task that is not there", "failed to resolve {{tasks.nope.outputs.result}}", dagOf(`{name: a, template: echo, when: "{{tasks.nope.outputs.result}} == x"}`)},
	{"a task reading a task it depends on", "", dagOf(`{name: a, template: echo}`, `{name: b, template: echo, depends: a, arguments: {parameters: [{name: p, value: "{{tasks.a.outputs.result}}"}]}}`)},
	{"an aggregate read of a task that loops", "", dagOf(`{name: a, template: echo, withItems: [1, 2]}`, `{name: b, template: echo, depends: a, arguments: {parameters: [{name: p, value: "{{tasks.a.outputs.parameters}}"}]}}`)},
	{"an aggregate read of a task that does not loop", "failed to resolve {{tasks.a.outputs.parameters}}", dagOf(`{name: a, template: echo}`, `{name: b, template: echo, depends: a, arguments: {parameters: [{name: p, value: "{{tasks.a.outputs.parameters}}"}]}}`)},
	{"a task status its dependant reads", "", dagOf(`{name: a, template: echo}`, `{name: b, template: echo, depends: a, when: "{{tasks.a.status}} == Succeeded"}`)},
	{"a task status nobody depends on", "failed to resolve {{tasks.a.status}}", dagOf(`{name: a, template: echo}`, `{name: b, template: echo, when: "{{tasks.a.status}} == Succeeded"}`)},

	// Items.
	{"an item read inside a loop", "", stepsOf(`[{name: a, template: echo, withItems: [{x: 1}], arguments: {parameters: [{name: p, value: "{{item.x}}"}]}}]`)},
	{"any item key under withParam", "", stepsOf(`[{name: a, template: echo, withParam: "[]", arguments: {parameters: [{name: p, value: "{{item.whatever}}"}]}}]`)},
	{"an item key scalar items do not have", "failed to resolve {{item.x}}", stepsOf(`[{name: a, template: echo, withItems: [x, y], arguments: {parameters: [{name: p, value: "{{item.x}}"}]}}]`)},
	{"an item after a looping step", "", stepsOf(`[{name: a, template: echo, withItems: [{x: 1}]}]`, `[{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{item.x}}"}]}}]`)},
	{"an item read in a task with no loop", "failed to resolve {{item.x}}", dagOf(`{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{item.x}}"}]}}`)},

	// A prefix the gate leaves to Argo.
	{"a pod name inside an inline script", "failed to resolve {{pod.name}}", stepsOf(`[{name: a, inline: {script: {image: alpine:3.20, command: [sh], source: "echo {{pod.name}}"}}}]`)},

	{"a pod name in a script template", "", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{pod.name}}"}}`)},
	{"a pod name in a step argument", "failed to resolve {{pod.name}}", stepsOf(`[{name: a, template: echo, arguments: {parameters: [{name: p, value: "{{pod.name}}"}]}}]`)},
	{"a workflow variable nothing sets", "failed to resolve {{workflow.nmae}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{workflow.nmae}}"}}`)},
	{"a workflow variable in a task's when", "failed to resolve {{workflow.stauts}}", dagOf(`{name: a, template: echo, when: "{{workflow.stauts}} == Succeeded"}`)},
	{"the workflow's name", "", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{workflow.name}} {{workflow.namespace}} {{workflow.creationTimestamp}}"}}`)},
	{"a workflow output nothing publishes", "failed to resolve {{workflow.outputs.parameters.nope}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{workflow.outputs.parameters.nope}}"}}`)},
	{"a workflow output a template publishes", "", withTemplates(`{name: main, steps: [[{name: a, template: pub}], [{name: b, template: echo, arguments: {parameters: [{name: p, value: "{{workflow.outputs.parameters.got}}"}]}}]]}`, `{name: pub, outputs: {parameters: [{name: got, globalName: got, value: x}]}, script: {image: alpine:3.20, command: [sh], source: "echo hi"}}`)},

	{"a workflow input artifact read as an argument", "failed to resolve {{workflow.artifacts.f}}", `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata: {generateName: t-}
spec:
  entrypoint: main
  arguments:
    artifacts: [{name: f, raw: {data: hi}}]
  templates:
    - name: main
      steps:
        - - name: a
            template: takes
            arguments:
              artifacts: [{name: f, from: "{{workflow.artifacts.f}}"}]
    - name: takes
      inputs:
        artifacts: [{name: f, path: /tmp/f}]
      script: {image: alpine:3.20, command: [sh], source: "cat /tmp/f"}
`},

	// The gate's other rules.
	{"an input the entrypoint is never given", "inputs.parameters.p was not supplied", withTemplates(`{name: main, inputs: {parameters: [{name: p}]}, ` + script + `}`)},
	{"an input a WorkflowTemplate's entrypoint is never given", "", asWorkflowTemplate(withTemplates(`{name: main, inputs: {parameters: [{name: p}]}, ` + script + `}`))},
	{"a step not passing an input", "inputs.parameters.p was not supplied", withTemplates(`{name: main, steps: [[{name: a, template: takes}]]}`, `{name: takes, inputs: {parameters: [{name: p}]}, `+script+`}`)},
	{"a step not passing an input artifact", "inputs.artifacts.a was not supplied", withTemplates(`{name: main, steps: [[{name: a, template: takes}]]}`, `{name: takes, inputs: {artifacts: [{name: a, path: /tmp/a}]}, `+script+`}`)},
	{"a step not passing an optional input artifact", "", withTemplates(`{name: main, steps: [[{name: a, template: takes}]]}`, `{name: takes, inputs: {artifacts: [{name: a, path: /tmp/a, optional: true}]}, `+script+`}`)},
	{"a workflow parameter nobody declared", "failed to resolve {{workflow.parameters.nope}}", withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{workflow.parameters.nope}}"}}`)},
	{"a cron workflow argument with no value", "spec.arguments.endpoints.value or spec.arguments.endpoints.valueFrom is required", cronWith(`arguments: {parameters: [{name: endpoints}]}, `)},
	{"a cron workflow argument with a value", "", cronWith(`arguments: {parameters: [{name: endpoints, value: a}]}, `)},
	{"a workflow parameter a WorkflowTemplate never declares", "", asWorkflowTemplate(withTemplates(`{name: main, script: {image: alpine:3.20, command: [sh], source: "echo {{workflow.parameters.nope}}"}}`))},
}

// deliberate is every case where the gate and Argo part ways, and why.
var deliberate = map[string]string{}

type namedTemplates map[string]*wfv1.WorkflowTemplate

func (n namedTemplates) Get(_ context.Context, name string) (*wfv1.WorkflowTemplate, error) {
	if t, ok := n[name]; ok {
		return t, nil
	}
	return nil, apierrors.NewNotFound(schema.GroupResource{}, name)
}

type namedClusterTemplates map[string]*wfv1.ClusterWorkflowTemplate

func (n namedClusterTemplates) Get(_ context.Context, name string) (*wfv1.ClusterWorkflowTemplate, error) {
	if t, ok := n[name]; ok {
		return t, nil
	}
	return nil, apierrors.NewNotFound(schema.GroupResource{}, name)
}

// argoRefuses is what validate says when the cluster is handed the document, empty when it takes it. It asks
// with the options the controller uses on a new Workflow (workflow/controller/operator.go:4517).
func argoRefuses(t *testing.T, raw []byte, wfts namedTemplates, cwfts namedClusterTemplates) string {
	t.Helper()
	var head struct {
		Kind string `json:"kind"`
	}
	if err := yaml.Unmarshal(raw, &head); err != nil {
		t.Fatalf("read the kind: %v", err)
	}
	ctx := logging.WithLogger(context.Background(), logging.NewTestLogger(logging.Error, logging.Text))
	var err error
	switch head.Kind {
	case "Workflow":
		var wf wfv1.Workflow
		if err = yaml.Unmarshal(raw, &wf); err == nil {
			err = validate.Workflow(ctx, wfts, cwfts, &wf, nil, validate.Opts{})
		}
	case "WorkflowTemplate":
		var wft wfv1.WorkflowTemplate
		if err = yaml.Unmarshal(raw, &wft); err == nil {
			err = validate.WorkflowTemplate(ctx, wfts, cwfts, &wft, nil, validate.Opts{})
		}
	case "ClusterWorkflowTemplate":
		var cwft wfv1.ClusterWorkflowTemplate
		if err = yaml.Unmarshal(raw, &cwft); err == nil {
			err = validate.ClusterWorkflowTemplate(ctx, wfts, cwfts, &cwft, nil, validate.Opts{})
		}
	case "CronWorkflow":
		var cron wfv1.CronWorkflow
		if err = yaml.Unmarshal(raw, &cron); err == nil {
			err = validate.CronWorkflow(ctx, wfts, cwfts, &cron, nil)
		}
	default:
		t.Fatalf("no validate function for kind %q", head.Kind)
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func splitManifests(data []byte) [][]byte {
	reader := k8syaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(data)))
	var docs [][]byte
	for {
		doc, err := reader.Read()
		if err != nil {
			return docs
		}
		if len(bytes.TrimSpace(doc)) > 0 {
			docs = append(docs, doc)
		}
	}
}

// Every document dagweave already holds, as written and as it compiles back out after an import. Argo takes all of them.
func heldDocuments(t *testing.T) []agreementCase {
	t.Helper()
	var held []agreementCase
	files, err := filepath.Glob(filepath.Join("..", "corpus", "upstream", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no upstream examples found: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, doc := range splitManifests(data) {
			held = append(held, agreementCase{fmt.Sprintf("upstream/%s#%d", filepath.Base(f), i+1), "", string(doc)})
		}
	}
	for _, item := range catalog.List() {
		held = append(held, agreementCase{"catalog/" + item.ID, "", item.WFT})
	}
	for _, source := range held {
		wf, err := decompiler.Decompile([]byte(source.yaml))
		if err != nil {
			t.Fatalf("%s does not import: %v", source.name, err)
		}
		ir, err := json.Marshal(wf)
		if err != nil {
			t.Fatal(err)
		}
		out, err := compiler.Compile(ir)
		if err != nil {
			t.Fatalf("%s does not compile back out: %v", source.name, err)
		}
		held = append(held, agreementCase{source.name + " compiled", "", string(out)})
	}
	// Graph IR, compiled and then imported and compiled again: every marketplace template, and a looping node reading its item wherever a node takes text.
	entries, err := marketplace.List()
	if err != nil || len(entries) == 0 {
		t.Fatalf("no marketplace templates found: %v", err)
	}
	looping, err := os.ReadFile(filepath.Join("testdata", "looping-item-reads.ir.json"))
	if err != nil {
		t.Fatal(err)
	}
	graphs := []struct {
		name string
		ir   []byte
	}{{"a looping node reading its item in args, env and a script", looping}}
	for _, e := range entries {
		graphs = append(graphs, struct {
			name string
			ir   []byte
		}{"marketplace/" + e.ID, e.IR})
	}
	for _, g := range graphs {
		out, err := compiler.Compile(g.ir)
		if err != nil {
			t.Fatalf("%s: %v", g.name, err)
		}
		wf, err := decompiler.Decompile(out)
		if err != nil {
			t.Fatalf("%s does not import: %v", g.name, err)
		}
		ir, err := json.Marshal(wf)
		if err != nil {
			t.Fatal(err)
		}
		again, err := compiler.Compile(ir)
		if err != nil {
			t.Fatalf("%s does not compile back out: %v", g.name, err)
		}
		held = append(held, agreementCase{g.name, "", string(out)}, agreementCase{g.name + " imported and compiled", "", string(again)})
	}
	return held
}

// A shape the gate and Argo 4.1.2 disagree about goes red here unless deliberate says why, and so does a pin bump
// that changes what validate refuses. validate is imported by this test alone, so the server binary never links it.
func TestValidateArgoAcceptsAgreesWithArgo(t *testing.T) {
	cases := append(append([]agreementCase{}, agreementCorpus...), heldDocuments(t)...)
	wfts, cwfts := namedTemplates{}, namedClusterTemplates{}
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.name] {
			t.Fatalf("two cases are called %q", c.name)
		}
		names[c.name] = true
		// Upstream examples call WorkflowTemplates other examples define, which the cluster would hold. The source wins over its compiled copy.
		var wft wfv1.WorkflowTemplate
		if yaml.Unmarshal([]byte(c.yaml), &wft) == nil && wft.Kind == "WorkflowTemplate" && wfts[wft.Name] == nil {
			wfts[wft.Name] = &wft
		}
		var cwft wfv1.ClusterWorkflowTemplate
		if yaml.Unmarshal([]byte(c.yaml), &cwft) == nil && cwft.Kind == "ClusterWorkflowTemplate" && cwfts[cwft.Name] == nil {
			cwfts[cwft.Name] = &cwft
		}
	}
	for name, why := range deliberate {
		if !names[name] || strings.TrimSpace(why) == "" {
			t.Errorf("deliberate lists %q, which is not a case or gives no reason", name)
		}
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			argo := argoRefuses(t, []byte(c.yaml), wfts, cwfts)
			gate := ""
			if err := compiler.ValidateArgoAccepts([]byte(c.yaml)); err != nil {
				gate = err.Error()
			}
			why, parted := deliberate[c.name]
			switch {
			case (gate == "") != (argo == "") && !parted:
				t.Errorf("the gate and Argo disagree, and deliberate does not say why. Make the gate agree, or add this case to deliberate with the reason.\ngate: %q\nArgo: %q", gate, argo)
			case (gate == "") == (argo == "") && parted:
				t.Errorf("deliberate says the gate and Argo part ways here (%s), and they agree. Take it off the list.\ngate: %q\nArgo: %q", why, gate, argo)
			}
			for _, side := range []struct{ who, said string }{{"Argo", argo}, {"the gate", gate}} {
				switch {
				case c.refused == "" && side.said != "" && !parted:
					t.Errorf("%s refuses this, and the case says both take it: %q", side.who, side.said)
				case side.said != "" && !strings.Contains(side.said, c.refused):
					t.Errorf("%s should refuse this with words carrying %q, and said %q", side.who, c.refused, side.said)
				case side.said == "" && c.refused != "" && !parted:
					t.Errorf("%s takes this, and the case says it is refused with %q", side.who, c.refused)
				}
			}
		})
	}
}
