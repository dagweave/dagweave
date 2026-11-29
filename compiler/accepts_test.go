package compiler

import (
	"strings"
	"testing"
)

// The shape half the gallery is built from: a script reached by control edges
// alone, with no producer anywhere in the workflow to hand it a working tree. It
// compiled before this fix and Argo refused it at admission.
const unwiredScript = `{"workflowId":"w","name":"x","nodes":[
	{"id":"n1","typeId":"run-script","name":"Do Thing","config":{"language":"bash","source":"echo hi"},"position":{"x":0,"y":0}}
],"edges":[]}`

// git-checkout -> run-container with the repo artifact actually wired.
const wiredCheckout = `{"workflowId":"w","name":"x","nodes":[
	{"id":"n1","typeId":"git-checkout","name":"Checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
	{"id":"n2","typeId":"run-container","name":"Tests","config":{"image":"busybox:1.36","command":"sh","args":["-c","make test"]},"position":{"x":0,"y":0}}
],"edges":[
	{"id":"e1","kind":"data","from":{"nodeId":"n1","port":"repo"},"to":{"nodeId":"n2","port":"repo"}}
]}`

func TestUnsuppliedArtifactCompilesOptional(t *testing.T) {
	out, err := Compile([]byte(unwiredScript))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "optional: true") {
		t.Errorf("an unsupplied repo input must be emitted optional, got:\n%s", out)
	}
	if err := ValidateArgoAccepts(out); err != nil {
		t.Errorf("Argo would refuse this: %v", err)
	}
}

// The flag is derived from the graph, not stamped on every artifact input: a
// wired one stays required, so a producer that stops producing is still an error.
func TestSuppliedArtifactStaysRequired(t *testing.T) {
	out, err := Compile([]byte(wiredCheckout))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if strings.Contains(string(out), "optional: true") {
		t.Errorf("a wired repo input must stay required, got:\n%s", out)
	}
	if err := ValidateArgoAccepts(out); err != nil {
		t.Errorf("Argo would refuse this: %v", err)
	}
}

// What the gate is for. Without this the two tests above would both pass against
// a ValidateArgoAccepts that returned nil unconditionally, which is the shape of
// gate this bug got past in the first place.
func TestArgoAcceptsRefusesAnUnsuppliedArtifact(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: build
        template: needs-repo
  - name: needs-repo
    inputs:
      artifacts:
      - name: repo
        path: /work
    container:
      image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a task supplying no repo artifact must be refused")
	}
	if !strings.Contains(err.Error(), "needs-repo") || !strings.Contains(err.Error(), "inputs.artifacts.repo was not supplied") {
		t.Errorf("the error should name the template and quote Argo's own message, got: %v", err)
	}
}

// An input carrying its own location needs no caller, which is the other half of
// Argo's test and the half a name-only check would get wrong.
func TestArgoAcceptsArtifactWithItsOwnLocation(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: build
        template: has-location
  - name: has-location
    inputs:
      artifacts:
      - name: repo
        path: /work
        git:
          repo: https://github.com/public/repo.git
    container:
      image: busybox:1.36
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("an artifact with its own location is supplied already, got: %v", err)
	}
}

// The parameter twin of the artifact case: this gate accepted it and the cluster
// refused it.
func TestArgoAcceptsRefusesAnUnsuppliedParameter(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: needs-env
  - name: needs-env
    inputs:
      parameters:
      - name: env
    container:
      image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a task supplying no env parameter must be refused")
	}
	if !strings.Contains(err.Error(), "needs-env") || !strings.Contains(err.Error(), "inputs.parameters.env was not supplied") {
		t.Errorf("the error should name the template and quote Argo's own message, got: %v", err)
	}
}

// An input carrying its own default needs no caller, and a name-only check would
// get that wrong. An empty default counts.
func TestArgoAcceptsAParameterWithItsOwnDefault(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: has-default
  - name: has-default
    inputs:
      parameters:
      - name: env
        default: ""
    container:
      image: busybox:1.36
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("a parameter with its own default is supplied already, got: %v", err)
	}
}

// The case a name-only check gets wrong in the other direction. An argument that
// names the input but carries no value of its own does not fall back to the
// default: overwriteWithArguments clears the value it had just been given, so the
// input reaches the supplied-or-not test empty.
func TestArgoAcceptsRefusesAValuelessArgumentOverADefault(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: has-default
        arguments:
          parameters:
          - name: env
            valueFrom:
              supplied: {}
  - name: has-default
    inputs:
      parameters:
      - name: env
        default: prod
    container:
      image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("an argument with no value of its own overwrites the default with nothing")
	}
	if !strings.Contains(err.Error(), "inputs.parameters.env was not supplied") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
}

// The third way an input is satisfied: it reads a ConfigMap itself. Argo looks
// this one up instead of asking whether anything supplied it, so no caller and no
// default is still admissible.
func TestArgoAcceptsAParameterReadingAConfigMap(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: reads-configmap
  - name: reads-configmap
    inputs:
      parameters:
      - name: env
        valueFrom:
          configMapKeyRef:
            name: settings
            key: env
    container:
      image: busybox:1.36
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("an input reading a ConfigMap needs no argument, got: %v", err)
	}
}

// A WorkflowTemplate's entrypoint is validated against placeholder arguments
// instead of spec.arguments, so its declared inputs are whatever submits it fills
// in, and refusing the document here would refuse a shape the cluster takes. The
// same spec as a Workflow is the shape the cluster refuses.
func TestArgoAcceptsAWorkflowTemplateEntrypointInput(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    inputs:
      parameters:
      - name: env
    container:
      image: busybox:1.36
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("a WorkflowTemplate entrypoint input is supplied at submission, got: %v", err)
	}
	asWorkflow := strings.Replace(manifest, "kind: WorkflowTemplate", "kind: Workflow", 1)
	err := ValidateArgoAccepts([]byte(asWorkflow))
	if err == nil {
		t.Fatal("a Workflow entrypoint input nothing supplies must be refused")
	}
	if !strings.Contains(err.Error(), "inputs.parameters.env was not supplied") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
}

// The shape every k8s-resource node compiled to until the CRD refused it: a
// parameter reference where the schema wants one of six words.
func TestArgoAcceptsRefusesAParameterInAnEnumeratedField(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: act
        template: k8s-resource
        arguments:
          parameters:
          - name: action
            value: apply
  - name: k8s-resource
    inputs:
      parameters:
      - name: action
    resource:
      action: '{{inputs.parameters.action}}'
      manifest: |
        kind: ConfigMap
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a parameter reference in resource.action must be refused")
	}
	if !strings.Contains(err.Error(), "resource.action") || !strings.Contains(err.Error(), "Unsupported value") {
		t.Errorf("the error should name the field and quote the API server, got: %v", err)
	}
}

// The enum check is membership, not a placeholder hunt, so a plain typo in a
// field nothing parameterizes is refused by the same rule.
func TestArgoAcceptsRefusesAnOffEnumLiteral(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  podGC:
    strategy: OnPodCompleted
  templates:
  - name: main
    container:
      image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("podGC.strategy OnPodCompleted is not one the CRD lists")
	}
	if !strings.Contains(err.Error(), "podGC.strategy") {
		t.Errorf("the error should name the field, got: %v", err)
	}
}

// A condition on a task the compiler renamed. Argo refuses the whole workflow
// over it rather than skipping the step, so it costs every run.
func TestArgoAcceptsRefusesAnUnresolvableTaskReference(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: poll-app-health
        template: probe
      - name: confirm
        template: probe
        depends: poll-app-health
        when: '{{tasks.health.outputs.result}} =~ Healthy'
  - name: probe
    container:
      image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a condition on a task that does not exist must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{tasks.health") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
}

// A reference to a real sibling stays accepted, which is the half a check that
// refused every {{tasks.…}} would get wrong.
func TestArgoAcceptsAResolvableTaskReference(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: poll-app-health
        template: probe
      - name: confirm
        template: probe
        depends: poll-app-health
        when: '{{tasks.poll-app-health.outputs.result}} =~ Healthy'
  - name: probe
    container:
      image: busybox:1.36
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("this reference resolves, got: %v", err)
	}
}

// A CronWorkflow's own fields are enumerated too, and nothing unwraps
// workflowSpec before the API server reads the document.
func TestArgoAcceptsRefusesAnOffEnumCronField(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: CronWorkflow
metadata:
  name: refused
spec:
  schedules:
  - '0 * * * *'
  concurrencyPolicy: Skip
  workflowSpec:
    entrypoint: main
    templates:
    - name: main
      container:
        image: busybox:1.36
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("concurrencyPolicy Skip is not one the CRD lists")
	}
	if !strings.Contains(err.Error(), "spec.concurrencyPolicy") {
		t.Errorf("the error should name the field, got: %v", err)
	}
}

// A run-script node whose source reads an input nothing declared. Argo resolves a
// leaf's whole body against that template's own scope (validateLeaf,
// workflow/validate/validate.go:860) and refuses the submission, so this costs
// every run of the workflow.
func TestArgoAcceptsRefusesABodyReadingAnUndeclaredInput(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
  - name: leaf
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{inputs.parameters.rows}}"]
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a body reading an input it does not declare must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{inputs.parameters.rows}}") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
}

// The other half. Declaring the input is what makes the same source legal, and a
// rule that refused every {{inputs.parameters.…}} would get this wrong.
func TestArgoAcceptsABodyReadingItsOwnInput(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
        arguments:
          parameters:
          - name: rows
            value: "10"
  - name: leaf
    inputs:
      parameters:
      - name: rows
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{inputs.parameters.rows}}"]
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("the template declares rows, got: %v", err)
	}
}

// Same Argo rule, other scope: workflow.parameters resolves against
// spec.arguments, which globalParams is built from (validate.go:215).
func TestArgoAcceptsRefusesABodyReadingAnUndeclaredWorkflowParameter(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
  - name: leaf
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{workflow.parameters.nope}}"]
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a body reading a workflow parameter nothing declares must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{workflow.parameters.nope}}") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
	declared := strings.Replace(manifest, "  entrypoint: main\n",
		"  entrypoint: main\n  arguments:\n    parameters:\n    - name: nope\n      value: fine\n", 1)
	if err := ValidateArgoAccepts([]byte(declared)); err != nil {
		t.Errorf("spec.arguments declares it, got: %v", err)
	}
}

// The kind split, the same one parametersSupplied honours for a different
// reason. validate.go:828 lets any workflow.parameters reference stand while a
// WorkflowTemplate is being validated on its own, because whatever submits it
// supplies them. Refusing this document would refuse a shape the cluster stores.
func TestArgoAcceptsAWorkflowTemplateBodyReadingAWorkflowParameter(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{workflow.parameters.env}}"]
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("a WorkflowTemplate leaves workflow parameters to whatever submits it, got: %v", err)
	}
	asWorkflow := strings.Replace(manifest, "kind: WorkflowTemplate", "kind: Workflow", 1)
	err := ValidateArgoAccepts([]byte(asWorkflow))
	if err == nil {
		t.Fatal("the identical spec as a Workflow must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{workflow.parameters.env}}") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
}

// Argo returns before its validator for an expression tag
// (util/template/validate.go:17), so an undeclared reference inside {{=…}} is
// admissible however dead it looks. Refusing it would be refusing what runs.
func TestArgoAcceptsAnExpressionReadingAnUndeclaredParameter(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
  - name: leaf
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{=sprig.default('none', inputs.parameters.rows)}}"]
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("Argo does not validate expression templates, got: %v", err)
	}
}

// An input reading a ConfigMap holds no value at validation time, so nothing
// substitutes the reference away, but validateInputs put the name in scope
// anyway (validate.go:750). The declaration is what counts, not the value.
func TestArgoAcceptsABodyReadingAConfigMapInput(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        template: leaf
  - name: leaf
    inputs:
      parameters:
      - name: rows
        valueFrom:
          configMapKeyRef:
            name: sizes
            key: rows
    container:
      image: alpine:3.20
      command: [echo]
      args: ["{{inputs.parameters.rows}}"]
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("a declared input reading a ConfigMap resolves, got: %v", err)
	}
}

// An inline template's own inputs go into the scope its task is read in
// (validate.go:1545), so a task body reading one resolves even though the
// template around it declares nothing.
func TestArgoAcceptsATaskInlineTemplateReadingItsOwnInput(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: load
        arguments:
          parameters:
          - name: rows
            value: "10"
        inline:
          inputs:
            parameters:
            - name: rows
          container:
            image: alpine:3.20
            command: [echo]
            args: ["{{inputs.parameters.rows}}"]
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("the inline template declares rows, got: %v", err)
	}
}

// Artifacts are inputs too. validateInputs (validate.go:756) puts a declared
// artifact and its path in scope, and nothing else under inputs.artifacts.
func TestArgoAcceptsRefusesABodyReadingAnUndeclaredInputArtifact(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    script:
      image: alpine:3.20
      command: [sh]
      source: cat {{inputs.artifacts.data.path}}
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("a body reading an input artifact it does not declare must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{inputs.artifacts.data.path}}") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
	declared := strings.Replace(manifest, "  - name: main\n", "  - name: main\n    inputs:\n      artifacts:\n      - name: data\n        path: /tmp/data\n        raw:\n          data: hi\n", 1)
	if err := ValidateArgoAccepts([]byte(declared)); err != nil {
		t.Errorf("the template declares data, got: %v", err)
	}
}

// A step that exists is not enough. addOutputsToScope (validate.go:1186) adds
// only the outputs the step's template declares.
func TestArgoAcceptsRefusesAStepOutputItsStepDoesNotHave(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: build
        template: build
    - - name: report
        template: report
        arguments:
          parameters:
          - name: version
            value: '{{steps.build.outputs.parameters.tag}}'
  - name: build
    outputs:
      parameters:
      - name: version
        valueFrom:
          path: /tmp/version
    container:
      image: alpine:3.20
  - name: report
    inputs:
      parameters:
      - name: version
    container:
      image: alpine:3.20
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("build outputs version, not tag, so the read must be refused")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{steps.build.outputs.parameters.tag}}") || !strings.Contains(err.Error(), `step "build" has no such output`) {
		t.Errorf("the error should quote Argo's own message and say what is missing, got: %v", err)
	}
	fixed := strings.Replace(manifest, "outputs.parameters.tag", "outputs.parameters.version", 1)
	if err := ValidateArgoAccepts([]byte(fixed)); err != nil {
		t.Errorf("build outputs version, got: %v", err)
	}
}

// Argo reads steps in the order they are listed (validateSteps, validate.go:1062)
// and adds a step's outputs only once it has read that step, so a group runs in
// parallel but a step can still read one listed before it.
func TestArgoAcceptsRefusesAStepReadingALaterStep(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: report
        template: echo
        arguments:
          parameters:
          - name: said
            value: '{{steps.build.outputs.result}}'
      - name: build
        template: echo
  - name: echo
    inputs:
      parameters:
      - name: said
        default: ""
    container:
      image: alpine:3.20
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("report is listed before build, so it cannot read build's result")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{steps.build.outputs.result}}") || !strings.Contains(err.Error(), `step "build" has not run yet`) {
		t.Errorf("the error should quote Argo's own message and say why, got: %v", err)
	}
	const buildFirst = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: build
        template: echo
      - name: report
        template: echo
        arguments:
          parameters:
          - name: said
            value: '{{steps.build.outputs.result}}'
  - name: echo
    inputs:
      parameters:
      - name: said
        default: ""
    container:
      image: alpine:3.20
`
	if err := ValidateArgoAccepts([]byte(buildFirst)); err != nil {
		t.Errorf("build is listed first, got: %v", err)
	}
}

// {{item.x}} only resolves inside a loop whose items carry x (addItemsToScope,
// validate.go:1139).
func TestArgoAcceptsRefusesAnItemReadOutsideALoop(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: greet
        template: echo
        arguments:
          parameters:
          - name: said
            value: '{{item.name}}'
  - name: echo
    inputs:
      parameters:
      - name: said
    container:
      image: alpine:3.20
`
	err := ValidateArgoAccepts([]byte(manifest))
	if err == nil {
		t.Fatal("greet does not loop, so there is no item to read")
	}
	if !strings.Contains(err.Error(), "failed to resolve {{item.name}}") {
		t.Errorf("the error should quote Argo's own message, got: %v", err)
	}
	looped := strings.Replace(manifest, "        template: echo\n        arguments:", "        template: echo\n        withItems:\n        - name: ada\n        arguments:", 1)
	if err := ValidateArgoAccepts([]byte(looped)); err != nil {
		t.Errorf("greet loops over items carrying name, got: %v", err)
	}
}

// An inline template's own inputs are in scope where its step's arguments are
// read (validate.go:1114), so an argument may fill one from itself. The gate
// refused this until the inline inputs were counted.
func TestArgoAcceptsAStepArgumentReadingAnInputItsInlineTemplateDeclares(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: load
        arguments:
          parameters:
          - name: rows
            value: '{{inputs.parameters.rows}}'
        inline:
          inputs:
            parameters:
            - name: rows
          container:
            image: alpine:3.20
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("the inline template declares rows, got: %v", err)
	}
}

// The CRD marks an inline template x-kubernetes-preserve-unknown-fields, so the
// API server checks no enum inside one, and validate never looks at artifactGC.
func TestArgoAcceptsAnOffEnumValueInsideAnInlineTemplate(t *testing.T) {
	const manifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: accepted
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: save
        inline:
          outputs:
            artifacts:
            - name: report
              path: /tmp/report
              artifactGC:
                strategy: Sometimes
          container:
            image: alpine:3.20
`
	if err := ValidateArgoAccepts([]byte(manifest)); err != nil {
		t.Errorf("nothing checks an enum inside an inline template, got: %v", err)
	}
	const named = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: refused
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: save
        template: save
  - name: save
    outputs:
      artifacts:
      - name: report
        path: /tmp/report
        artifactGC:
          strategy: Sometimes
    container:
      image: alpine:3.20
`
	if err := ValidateArgoAccepts([]byte(named)); err == nil || !strings.Contains(err.Error(), "artifactGC.strategy") {
		t.Errorf("the same value in a named template is checked, got: %v", err)
	}
}
