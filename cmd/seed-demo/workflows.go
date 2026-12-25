package main

import (
	"fmt"
	"strings"
)

// A log-heavy step: n INFO lines with ERROR lines on the listed line numbers,
// as a step that skips bad rows and carries on would print.
func noisy(n int, errAt ...int) string {
	cases := make([]string, len(errAt))
	for i, e := range errAt {
		cases[i] = fmt.Sprintf("%d) echo \"ERROR [worker-$((i%%4))] row $((i*7)) failed validation: value out of range, skipped\";;", e)
	}
	return fmt.Sprintf("i=0; while [ $i -lt %d ]; do i=$((i+1)); case $i in %s *) echo \"INFO  [worker-$((i%%4))] processed batch $i rows=$((i*37%%900)) elapsed=$((i/3))ms\";; esac; done", n, strings.Join(cases, " "))
}

// What makes a run fail: a real error on stderr and a non-zero exit, chosen by a
// parameter every demo workflow takes.
func fault(msg string) string {
	return fmt.Sprintf("if [ \"{{workflow.parameters.inject-fault}}\" = fail ]; then echo \"ERROR %s\"; echo \"ERROR step aborted\"; exit 1; fi", msg)
}

type step struct {
	name   string
	script string
	deps   []string
}

// suspendStep as a step's script makes it a Suspend template: the run stops there until someone approves it.
const suspendStep = "<suspend>"

func workflowYAML(name string, params [][2]string, steps []step) string {
	var b strings.Builder
	fmt.Fprintf(&b, "apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: %s-\nspec:\n  entrypoint: main\n  arguments:\n    parameters:\n", name)
	for _, p := range params {
		fmt.Fprintf(&b, "      - name: %s\n        value: %q\n", p[0], p[1])
	}
	b.WriteString("  templates:\n    - name: main\n      dag:\n        tasks:\n")
	for _, s := range steps {
		fmt.Fprintf(&b, "          - name: %s\n            template: %s\n", s.name, s.name)
		if len(s.deps) > 0 {
			fmt.Fprintf(&b, "            dependencies: [%s]\n", strings.Join(s.deps, ", "))
		}
	}
	for _, s := range steps {
		if s.script == suspendStep {
			fmt.Fprintf(&b, "    - name: %s\n      suspend: {}\n", s.name)
			continue
		}
		fmt.Fprintf(&b, "    - name: %s\n      container:\n        image: busybox:1.37\n        command: [sh, -c]\n        args:\n          - %q\n", s.name, s.script)
	}
	return b.String()
}

type demoWorkflow struct {
	name string
	yaml string
}

var faultParam = [2]string{"inject-fault", "none"}

// approvalWorkflow pauses at approve-prod until someone approves it, then deploys. It is kept
// out of demoWorkflows, whose runs are all waited on until they finish.
func approvalWorkflow() demoWorkflow {
	return demoWorkflow{"release-with-approval", workflowYAML("release-with-approval", [][2]string{faultParam}, []step{
		{"build", noisy(60), nil},
		{"approve-prod", suspendStep, []string{"build"}},
		{"deploy", noisy(40) + "; " + fault("deploy: rollout did not become ready"), []string{"approve-prod"}},
	})}
}

func demoWorkflows() []demoWorkflow {
	return []demoWorkflow{
		{"nightly-etl", workflowYAML("nightly-etl", [][2]string{faultParam}, []step{
			{"extract", noisy(300), nil},
			{"transform", noisy(1200, 400, 811, 1130) + "; " + fault("transform: schema mismatch in column amount, 14 rows rejected"), []string{"extract"}},
			{"load", noisy(120), []string{"transform"}},
		})},
		{"image-resize-fanout", workflowYAML("image-resize-fanout", [][2]string{faultParam}, []step{
			{"prepare", noisy(80), nil},
			{"resize-small", noisy(150), []string{"prepare"}},
			{"resize-medium", noisy(150), []string{"prepare"}},
			{"resize-large", noisy(1100, 600) + "; " + fault("resize-large: out of memory while decoding 48MP source"), []string{"prepare"}},
			{"resize-thumb", noisy(150), []string{"prepare"}},
			{"merge", noisy(60), []string{"resize-small", "resize-medium", "resize-large", "resize-thumb"}},
		})},
		{"weekly-report", workflowYAML("weekly-report", [][2]string{{"region", "eu-west"}, {"days", "7"}, {"format", "csv"}, faultParam}, []step{
			{"fetch", "echo \"INFO fetching {{workflow.parameters.days}} days for {{workflow.parameters.region}}\"; " + noisy(200), nil},
			{"render", "echo \"INFO rendering {{workflow.parameters.format}}\"; " + noisy(250) + "; " + fault("render: template weekly.{{workflow.parameters.format}} not found"), []string{"fetch"}},
		})},
		{"ci-pipeline", workflowYAML("ci-pipeline", [][2]string{faultParam}, []step{
			{"lint", noisy(220), nil},
			{"unit-tests", noisy(1500, 312, 977) + "; " + fault("FAIL ledger TestSettlementRounding: want 1042.55, got 1042.54"), nil},
			{"build", noisy(400), []string{"lint", "unit-tests"}},
			{"package", noisy(90), []string{"build"}},
		})},
		{"data-quality-check", workflowYAML("data-quality-check", [][2]string{faultParam}, []step{
			{"validate", noisy(2000, 150, 151, 1400) + "; " + fault("validate: 3 constraint violations in orders.customer_id"), nil},
		})},
		{"cache-warmer", workflowYAML("cache-warmer", [][2]string{faultParam}, []step{
			{"warm", noisy(60) + "; " + fault("warm: upstream returned 503 after 3 retries") + "; if [ \"{{workflow.parameters.inject-fault}}\" = hang ]; then echo \"INFO waiting for the upstream\"; sleep 86400; fi", nil},
		})},
	}
}
