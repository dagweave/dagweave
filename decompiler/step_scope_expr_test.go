package decompiler

import "testing"

// A steps template flattened into a DAG has no steps scope left, so a {{=...}} expression reading a sibling has to
// read tasks instead. The regex that rescopes {{steps.x}} never saw an expression body.
func TestRewriteStepScopeReachesExpressionTags(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"a plain tag", "{{steps.a.outputs.result}}", "{{tasks.a.outputs.result}}"},
		{"an expression tag", "{{=steps.a.outputs.result}}", "{{=tasks.a.outputs.result}}"},
		{"an indexed expression", `{{=steps["a"].outputs.result + 1}}`, `{{=tasks["a"].outputs.result + 1}}`},
		{"a quoted word is not the identifier", `{{=inputs.parameters.x == "steps.a"}}`, `{{=inputs.parameters.x == "steps.a"}}`},
		{"a declared steps is left alone", "{{=let steps = 1; steps}}", "{{=let steps = 1; steps}}"},
		{"text around two tags", "x {{=steps.a.id}} y {{steps.b.id}}", "x {{=tasks.a.id}} y {{tasks.b.id}}"},
		{"an unterminated tag", "{{=steps.a.id", "{{=steps.a.id"},
	} {
		if got := rewriteStepScope(c.in); got != c.want {
			t.Errorf("%s: rewriteStepScope(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}
