package compiler

import (
	"flag"
	"os"
	"strings"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"
)

var update = flag.Bool("update", false, "update golden files")

// TestCompileHelloWorld: the one-repo git round-trip (checkout -> edit ->
// commit&push) must compile to a stable, Argo-parseable WorkflowTemplate.
func TestCompileHelloWorld(t *testing.T) {
	raw, err := os.ReadFile("testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}

	got, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	const golden = "testdata/hello-world.golden.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("output does not match golden.\n--- got ---\n%s", got)
	}

	// Correctness by construction: the output must round-trip through Argo's own
	// type, i.e. Argo can parse what we emit.
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(got, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}
	if wft.Kind != "WorkflowTemplate" {
		t.Errorf("kind = %q, want WorkflowTemplate", wft.Kind)
	}
	if wft.Spec.Entrypoint != entrypoint {
		t.Errorf("entrypoint = %q, want %q", wft.Spec.Entrypoint, entrypoint)
	}
	// main DAG template + one template per node type (3 types).
	if got, want := len(wft.Spec.Templates), 4; got != want {
		t.Errorf("templates = %d, want %d", got, want)
	}
}

// TestCompileSettings: a populated settings block maps onto the WorkflowTemplate
// metadata/spec (namespace, serviceAccountName, parallelism, synchronization,
// ttlStrategy). Golden-file backed and round-tripped through Argo's own type.
func TestCompileSettings(t *testing.T) {
	raw, err := os.ReadFile("testdata/settings.ir.json")
	if err != nil {
		t.Fatal(err)
	}

	got, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	const golden = "testdata/settings.golden.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("output does not match golden.\n--- got ---\n%s", got)
	}

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(got, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}
	if wft.Namespace != "ci" {
		t.Errorf("namespace = %q, want ci", wft.Namespace)
	}
	if wft.Spec.ServiceAccountName != "argo-runner" {
		t.Errorf("serviceAccountName = %q, want argo-runner", wft.Spec.ServiceAccountName)
	}
	if wft.Spec.Parallelism == nil || *wft.Spec.Parallelism != 3 {
		t.Errorf("parallelism = %v, want 3", wft.Spec.Parallelism)
	}
	if wft.Spec.Synchronization == nil ||
		len(wft.Spec.Synchronization.Semaphores) != 1 ||
		len(wft.Spec.Synchronization.Mutexes) != 1 {
		t.Fatalf("synchronization not set as expected: %+v", wft.Spec.Synchronization)
	}
	if wft.Spec.TTLStrategy == nil || wft.Spec.TTLStrategy.SecondsAfterCompletion == nil ||
		*wft.Spec.TTLStrategy.SecondsAfterCompletion != 3600 {
		t.Errorf("ttlStrategy.secondsAfterCompletion not 3600: %+v", wft.Spec.TTLStrategy)
	}
}

// TestNodeNamesBecomeTaskNames: a node's user Name drives the Argo task name
// (sanitized + unique), and dependencies/data tokens reference that name, not
// the internal node id. Two nodes sharing a name get de-duplicated.
func TestNodeNamesBecomeTaskNames(t *testing.T) {
	ir := `{"workflowId":"w","name":"named","nodes":[
		{"id":"n1","typeId":"git-checkout","name":"Checkout Repo","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"n2","typeId":"run-script","name":"Do Thing!","config":{"language":"bash","source":"echo hi"},"position":{"x":0,"y":0}},
		{"id":"n3","typeId":"run-script","name":"Do Thing!","config":{"language":"bash","source":"echo bye"},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"data","from":{"nodeId":"n1","port":"repo"},"to":{"nodeId":"n2","port":"repo"}}
	]}`
	out, err := Compile([]byte(ir))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	// Sanitized names present; raw ids absent as task names.
	for _, want := range []string{"name: checkout-repo", "name: do-thing", "name: do-thing-2"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing task name %q in:\n%s", want, s)
		}
	}
	// The data edge's dependency + token must reference the task name, not n1.
	if !strings.Contains(s, "depends: checkout-repo") {
		t.Errorf("dependency should reference task name checkout-repo:\n%s", s)
	}
	if !strings.Contains(s, "{{tasks.checkout-repo.outputs.artifacts.repo}}") {
		t.Errorf("data token should reference producer task name:\n%s", s)
	}
	if strings.Contains(s, "tasks.n1.") || strings.Contains(s, "name: n1") {
		t.Errorf("internal node id n1 leaked into output:\n%s", s)
	}
}

// TestCompileAdvanced: a populated per-node Advanced block layers pod/template
// knobs (resources, nodeSelector, env/envFrom, retryStrategy, activeDeadline,
// timeout, imagePullPolicy, podSpecPatch) onto the node's Argo template, and the
// template name is content-hashed (distinct from the bare run-container name).
// Golden-file backed and round-tripped through Argo's own type.
func TestCompileAdvanced(t *testing.T) {
	raw, err := os.ReadFile("testdata/advanced.ir.json")
	if err != nil {
		t.Fatal(err)
	}

	got, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	const golden = "testdata/advanced.golden.yaml"
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("output does not match golden.\n--- got ---\n%s", got)
	}

	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(got, &wft); err != nil {
		t.Fatalf("output not parseable as an Argo WorkflowTemplate: %v", err)
	}

	// Find the run-container template (not the main DAG).
	var tmpl *wfv1.Template
	for i := range wft.Spec.Templates {
		if wft.Spec.Templates[i].Container != nil {
			tmpl = &wft.Spec.Templates[i]
		}
	}
	if tmpl == nil {
		t.Fatalf("no run-container template emitted:\n%s", got)
	}
	// Container-level knobs.
	if tmpl.Container == nil {
		t.Fatalf("expected a container on the template")
	}
	if got := tmpl.Container.Resources.Requests.Cpu().String(); got != "250m" {
		t.Errorf("cpu request = %q, want 250m", got)
	}
	if got := tmpl.Container.Resources.Limits.Memory().String(); got != "256Mi" {
		t.Errorf("memory limit = %q, want 256Mi", got)
	}
	if len(tmpl.Container.Env) == 0 || tmpl.Container.Env[len(tmpl.Container.Env)-1].Name != "LOG_LEVEL" {
		t.Errorf("expected LOG_LEVEL env var: %+v", tmpl.Container.Env)
	}
	if len(tmpl.Container.EnvFrom) != 1 || tmpl.Container.EnvFrom[0].ConfigMapRef == nil {
		t.Errorf("expected configMap envFrom: %+v", tmpl.Container.EnvFrom)
	}
	if tmpl.Container.ImagePullPolicy != "IfNotPresent" {
		t.Errorf("imagePullPolicy = %q, want IfNotPresent", tmpl.Container.ImagePullPolicy)
	}
	// Template-level knobs.
	if tmpl.NodeSelector["disktype"] != "ssd" {
		t.Errorf("nodeSelector not applied: %+v", tmpl.NodeSelector)
	}
	if tmpl.RetryStrategy == nil || tmpl.RetryStrategy.Limit == nil ||
		tmpl.RetryStrategy.Limit.IntValue() != 3 || tmpl.RetryStrategy.Backoff == nil {
		t.Errorf("retryStrategy not applied as expected: %+v", tmpl.RetryStrategy)
	}
	if tmpl.ActiveDeadlineSeconds == nil || tmpl.ActiveDeadlineSeconds.IntValue() != 600 {
		t.Errorf("activeDeadlineSeconds not 600: %+v", tmpl.ActiveDeadlineSeconds)
	}
	if tmpl.Timeout != "30m" {
		t.Errorf("timeout = %q, want 30m", tmpl.Timeout)
	}
	if tmpl.PodSpecPatch == "" {
		t.Errorf("podSpecPatch not applied")
	}
}

// A malformed Advanced resource quantity must return a validation error, not
// panic. Compile runs inside HTTP handlers with no recover, so a resource.MustParse
// panic would 500 the whole preview/save/run request.
func TestCompileInvalidResourceQuantityErrors(t *testing.T) {
	raw := []byte(`{
	  "workflowId": "w", "name": "bad-res",
	  "nodes": [{
	    "id": "run", "typeId": "run-container",
	    "config": { "image": "busybox:1.36" },
	    "advanced": { "resources": { "memoryLimit": "512MB" } },
	    "position": { "x": 0, "y": 0 }
	  }],
	  "edges": []
	}`)
	_, err := Compile(raw)
	if err == nil {
		t.Fatal("expected an error for the invalid memory quantity 512MB, got nil")
	}
	if !strings.Contains(err.Error(), "memoryLimit") || !strings.Contains(err.Error(), "512MB") {
		t.Errorf("error should name the offending field + value, got: %v", err)
	}
}

// TestAdvancedDistinctTemplates: two same-type nodes with different Advanced
// blocks must emit two distinct templates (Advanced is template-scoped in Argo),
// while an identical Advanced block dedups to one.
func TestAdvancedDistinctTemplates(t *testing.T) {
	ir := `{"workflowId":"w","name":"adv","nodes":[
		{"id":"a","typeId":"run-container","config":{"image":"busybox:1.36"},"advanced":{"resources":{"cpuLimit":"500m"}},"position":{"x":0,"y":0}},
		{"id":"b","typeId":"run-container","config":{"image":"busybox:1.36"},"advanced":{"resources":{"cpuLimit":"1"}},"position":{"x":0,"y":0}},
		{"id":"c","typeId":"run-container","config":{"image":"busybox:1.36"},"advanced":{"resources":{"cpuLimit":"500m"}},"position":{"x":0,"y":0}}
	],"edges":[]}`
	out, err := Compile([]byte(ir))
	if err != nil {
		t.Fatal(err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, tmpl := range wft.Spec.Templates {
		if tmpl.Container != nil {
			seen[tmpl.Name] = true
		}
	}
	// a and c share an Advanced block (dedup to one); b differs (distinct) => 2.
	if len(seen) != 2 {
		t.Errorf("expected 2 distinct run-container templates, got %d: %v", len(seen), seen)
	}
}

// TestPublicCheckoutOmitsSecret: a git-checkout with no gitSecret compiles to the
// public variant with no secret references (public repos need no credentials).
func TestPublicCheckoutOmitsSecret(t *testing.T) {
	ir := `{"workflowId":"w","name":"pub","nodes":[
		{"id":"c","typeId":"git-checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}}
	],"edges":[]}`
	out, err := Compile([]byte(ir))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "Secret") || strings.Contains(s, "git-secret") {
		t.Errorf("public checkout must have no secret refs:\n%s", s)
	}
}

// TestCompileBundleMonolithMatchesCompile: the decomposed emitter and the monolith
// emitter share a build; the monolith Bundle path must be byte-identical to the
// legacy Compile so back-compat is verified in code, not just goldens.
func TestCompileBundleMonolithMatchesCompile(t *testing.T) {
	raw, err := os.ReadFile("testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CompileBundle(raw, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if string(bundle.Root) != string(legacy) {
		t.Errorf("monolith Bundle.Root diverged from Compile:\n--- root ---\n%s", bundle.Root)
	}
	if string(bundle.Combined) != string(legacy) {
		t.Errorf("monolith Bundle.Combined should equal the single doc")
	}
	if len(bundle.Children) != 0 {
		t.Errorf("monolith bundle should carry no children, got %d", len(bundle.Children))
	}
}

// TestCompileBundleDecompose: a 2-node workflow (git-checkout -> run-container)
// compiled with Decompose:true yields one root manifest whose DAG tasks reference
// children via templateRef (not template), plus one standalone WorkflowTemplate
// per distinct leaf. Each child re-parses through Argo's own type and carries the
// leaf body.
func TestCompileBundleDecompose(t *testing.T) {
	ir := `{"workflowId":"w","name":"two-node","nodes":[
		{"id":"co","typeId":"git-checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36"},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"co","port":"out"},"to":{"nodeId":"run","port":"in"}}
	]}`
	bundle, err := CompileBundle([]byte(ir), Options{Decompose: true})
	if err != nil {
		t.Fatal(err)
	}

	// Two distinct leaves => two child WorkflowTemplates.
	if len(bundle.Children) != 2 {
		t.Fatalf("expected 2 child WFTs, got %d:\n%s", len(bundle.Children), bundle.Combined)
	}

	// Root: DAG tasks must use templateRef, not a local template.
	var root wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(bundle.Root, &root); err != nil {
		t.Fatalf("root not parseable as WorkflowTemplate: %v", err)
	}
	if len(root.Spec.Templates) != 1 || root.Spec.Templates[0].DAG == nil {
		t.Fatalf("root should hold a single wrapper DAG template, got %+v", root.Spec.Templates)
	}
	for _, task := range root.Spec.Templates[0].DAG.Tasks {
		if task.Template != "" {
			t.Errorf("task %q still carries a local template %q; want templateRef", task.Name, task.Template)
		}
		if task.TemplateRef == nil {
			t.Fatalf("task %q missing templateRef", task.Name)
		}
		// The referenced child must exist among the emitted children.
		found := false
		for _, c := range bundle.Children {
			if c.Name == task.TemplateRef.Name {
				found = true
			}
		}
		if !found {
			t.Errorf("task %q references unknown child WFT %q", task.Name, task.TemplateRef.Name)
		}
		// Child entrypoint == the referenced template name (leaf is its own entrypoint).
		if task.TemplateRef.Template != task.TemplateRef.Name {
			t.Errorf("task %q templateRef.template=%q, want %q", task.Name, task.TemplateRef.Template, task.TemplateRef.Name)
		}
	}

	// Each child re-parses as a standalone WorkflowTemplate carrying its leaf body,
	// with entrypoint == its own name and exactly that one template.
	for _, c := range bundle.Children {
		var child wfv1.WorkflowTemplate
		if err := yaml.Unmarshal(c.YAML, &child); err != nil {
			t.Fatalf("child %q not parseable: %v", c.Name, err)
		}
		if child.Kind != "WorkflowTemplate" {
			t.Errorf("child %q kind = %q", c.Name, child.Kind)
		}
		if child.Name != c.Name {
			t.Errorf("child metadata.name = %q, want %q", child.Name, c.Name)
		}
		if child.Spec.Entrypoint != c.Name {
			t.Errorf("child %q entrypoint = %q, want %q", c.Name, child.Spec.Entrypoint, c.Name)
		}
		if len(child.Spec.Templates) != 1 || child.Spec.Templates[0].Name != c.Name {
			t.Errorf("child %q should hold exactly its one leaf template, got %+v", c.Name, child.Spec.Templates)
		}
		// The leaf must be a real body (container/script), not an empty stub.
		lt := child.Spec.Templates[0]
		if lt.Container == nil && lt.Script == nil {
			t.Errorf("child %q leaf carries no container/script body: %+v", c.Name, lt)
		}
	}

	// Combined is a valid multi-doc: children first, then root, split on ---.
	docs := strings.Split(string(bundle.Combined), "\n---\n")
	if len(docs) != len(bundle.Children)+1 {
		t.Errorf("combined doc count = %d, want %d", len(docs), len(bundle.Children)+1)
	}
}

// TestDecomposeDedupsIdenticalNodes: two identical nodes collapse to ONE child
// WorkflowTemplate (dedup is inherited from build's byName), and both tasks
// templateRef the same child.
func TestDecomposeDedupsIdenticalNodes(t *testing.T) {
	ir := `{"workflowId":"w","name":"dedup","nodes":[
		{"id":"a","typeId":"run-container","config":{"image":"busybox:1.36"},"position":{"x":0,"y":0}},
		{"id":"b","typeId":"run-container","config":{"image":"busybox:1.36"},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"a","port":"out"},"to":{"nodeId":"b","port":"in"}}
	]}`
	bundle, err := CompileBundle([]byte(ir), Options{Decompose: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Children) != 1 {
		t.Fatalf("identical nodes should share ONE child WFT, got %d:\n%s", len(bundle.Children), bundle.Combined)
	}
	var root wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(bundle.Root, &root); err != nil {
		t.Fatal(err)
	}
	tasks := root.Spec.Templates[0].DAG.Tasks
	if len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(tasks))
	}
	if tasks[0].TemplateRef == nil || tasks[1].TemplateRef == nil ||
		tasks[0].TemplateRef.Name != tasks[1].TemplateRef.Name {
		t.Errorf("both tasks should templateRef the same child; got %+v and %+v", tasks[0].TemplateRef, tasks[1].TemplateRef)
	}
}
