package expression

import (
	"strings"
	"testing"
	"time"

	"github.com/argoproj/argo-workflows/v4/util/variables"
	_ "github.com/argoproj/argo-workflows/v4/util/variables/keys"
)

var scope = Scope{
	Params: []string{"env", "config"},
	Steps: []Step{
		{Name: "fetch", Parameters: []string{"count"}, Artifacts: []string{"report"}},
		{Name: "build-image"},
	},
	Later: []string{"publish"},
	Wired: []string{"fetch", "build-image"},
}

func TestCheckAcceptsWhatArgoAccepts(t *testing.T) {
	cases := []struct {
		kind Kind
		text string
	}{
		{When, ""},
		{When, "{{tasks.fetch.outputs.result}} == heads"},
		{When, `{{workflow.parameters.env}} == "prod"`},
		{When, "{{tasks.fetch.outputs.parameters.count}} > 3"},
		{When, "{{=asInt(tasks.fetch.outputs.parameters.count) > 3}}"},
		{When, "{{=jsonpath(workflow.parameters.config, '$.region') == 'eu'}}"},
		{When, "{{=sprig.default('dev', workflow.parameters.env) == 'prod'}}"},
		{When, "{{=tasks['build-image'].status == 'Succeeded'}}"},
		{When, "{{workflow.name}} != x && {{workflow.labels.team}} == data"},
		{When, "{{=let n = asInt(tasks.fetch.outputs.result); n > 2}}"},
		{List, `["dev", "prod"]`},
		{List, "{{tasks.fetch.outputs.result}}"},
		{List, "{{=toJson(jsonpath(tasks.fetch.outputs.result, '$.items'))}}"},
		{Depends, ""},
		{Depends, "fetch && build-image"},
		{Depends, "(fetch.Succeeded || fetch.Skipped) && build-image.Failed"},
		{Depends, "!fetch.Failed && build-image.AnySucceeded"},
		{Value, "plain text, even with == in it"},
		{Value, "{{workflow.parameters.env}}-eu"},
		{Value, "{{tasks.fetch.outputs.parameters.count}}"},
	}
	for _, c := range cases {
		if p := Check(c.kind, c.text, scope); p != nil {
			t.Errorf("%s %q: %s", c.kind, c.text, p.Message)
		}
	}
}

func TestCheckWordsEachProblem(t *testing.T) {
	cases := []struct {
		kind Kind
		text string
		want string
	}{
		{When, `{{workflow.parameters.env}} == "prod`, "Missing closing quote."},
		{When, `{{=workflow.parameters.env == "prod}}`, "Missing closing quote."},
		{When, "{{tasks.fetch.outputs.result == heads", "Missing closing braces"},
		{When, "({{tasks.fetch.outputs.result}} == heads", "The brackets don't balance"},
		{When, "{{tasks.fetch.outputs.parameters.rows}} > 0", "The step 'fetch' has no output called 'rows'. Its outputs are: count."},
		{When, "{{=tasks.fetch.outputs.parameters.rows > 0}}", "The step 'fetch' has no output called 'rows'."},
		{When, "{{tasks.publish.outputs.result}} == x", "The step 'publish' doesn't finish before this one"},
		{When, "{{tasks.nope.outputs.result}} == x", "There's no step called 'nope'."},
		{When, "{{=tasks.build-image.status == 'x'}}", "Write tasks['build-image']"},
		{When, "{{workflow.parameters.region}} == eu", "There's no workflow parameter called 'region'. Parameters: env, config."},
		{When, "{{item}} == a", "'item' only exists on a step that repeats"},
		{When, "{{steps.fetch.outputs.result}} == a", "Write tasks.fetch here"},
		{When, "{{workflow.bogus}} == a", "Argo has no workflow value called 'workflow.bogus'."},
		{When, "{{=sprig.nope('a') == 'a'}}", "Argo has no function called sprig.nope."},
		{When, "{{=asInt(1, 2) > 0}}", "too many values"},
		{When, `{{="prod" > 1}}`, "different kinds of value"},
		{When, "{{workflow.parameters.env}} == hello world", "Two words sit next to each other"},
		{When, "{{}} == a", "These braces are empty"},
		{List, "dev, prod", "This isn't a list Argo can read"},
		{Value, "{{tasks.publish.outputs.result}}", "The step 'publish' doesn't finish before this one"},
		{Depends, "fetch.Finished && build-image", "'Finished' isn't a result a step can have"},
		{Depends, "fetch.succeeded && build-image", "starts with a capital letter"},
		{Depends, "fetch", "connected to 'build-image', but the condition doesn't mention it"},
		{Depends, "fetch && build-image && publish", "The step 'publish' isn't connected to this one"},
		{Depends, "(fetch && build-image", "Missing closing bracket"},
		{Depends, "fetch && && build-image", "didn't expect"},
	}
	for _, c := range cases {
		p := Check(c.kind, c.text, scope)
		if p == nil {
			t.Errorf("%s %q: no problem, want %q", c.kind, c.text, c.want)
			continue
		}
		if !strings.Contains(p.Message, c.want) {
			t.Errorf("%s %q: %q, want it to say %q", c.kind, c.text, p.Message, c.want)
		}
		if strings.Contains(p.Message, "(1:") || strings.Contains(p.Message, "unexpected token") || strings.Contains(p.Message, "—") {
			t.Errorf("%s %q: %q reads like a parser dump", c.kind, c.text, p.Message)
		}
	}
}

// The span is what the editor underlines, in UTF-16 units.
func TestProblemSpanUnderlinesTheName(t *testing.T) {
	text := "é {{tasks.fetch.outputs.parameters.rows}} > 0"
	p := Check(When, text, scope)
	if p == nil {
		t.Fatal("want a problem")
	}
	got := string([]rune(text)[p.From:p.To])
	if got != "tasks.fetch.outputs.parameters.rows" {
		t.Errorf("span = %q", got)
	}
	text = "{{=tasks.fetch.outputs.parameters.rows > 0}}"
	p = Check(When, text, scope)
	if got := text[p.From:p.To]; got != "tasks.fetch.outputs.parameters.rows" {
		t.Errorf("expression span = %q", got)
	}
}

// Inside a subflow a step can read that subflow's inputs, and only those.
func TestSubflowInputsResolveInsideTheSubflow(t *testing.T) {
	if p := Check(List, "{{inputs.parameters.targets}}", scope); p == nil || !strings.Contains(p.Message, "only exist inside its own template") {
		t.Errorf("top level: %v", p)
	}
	inner := scope
	inner.Inputs = []string{"targets"}
	for _, c := range []struct {
		kind Kind
		text string
	}{
		{List, "{{inputs.parameters.targets}}"},
		{When, "{{inputs.parameters.targets}} != '[]'"},
		{Value, "{{inputs.parameters.targets}}"},
		{List, "{{=toJson(jsonpath(inputs.parameters.targets, '$.items'))}}"},
	} {
		if p := Check(c.kind, c.text, inner); p != nil {
			t.Errorf("%s %q: %s", c.kind, c.text, p.Message)
		}
	}
	if p := Check(List, "{{inputs.parameters.regions}}", inner); p == nil || !strings.Contains(p.Message, "no input called 'regions'. Inputs: targets.") {
		t.Errorf("unknown input: %v", p)
	}
	// An empty list still means inside a subflow, one that takes nothing.
	inner.Inputs = []string{}
	if p := Check(List, "{{inputs.parameters.targets}}", inner); p == nil || !strings.Contains(p.Message, "no input called 'targets'") {
		t.Errorf("subflow with no inputs: %v", p)
	}
}

func TestItemFieldsFollowTheLoop(t *testing.T) {
	loop := scope
	loop.Loop = true
	loop.ItemKeys = []string{"name"}
	if p := Check(When, "{{item.name}} == a", loop); p != nil {
		t.Errorf("item.name: %s", p.Message)
	}
	if p := Check(When, "{{item.size}} == a", loop); p == nil || !strings.Contains(p.Message, "no field called 'size'") {
		t.Errorf("item.size: %v", p)
	}
	loop.ItemKeys = nil
	if p := Check(When, "{{=item.anything == 'a'}}", loop); p != nil {
		t.Errorf("unknown item shape: %s", p.Message)
	}
	// Try it takes one JSON item and reads its fields, as Argo does.
	item := map[string]string{"item": `{"name":"api","port":8080}`}
	for _, text := range []string{"{{item.name}} == api", "{{=item.name == 'api' && asInt(item.port) > 80}}"} {
		if r, p := Evaluate(When, text, loop, item); p != nil || r.Value != "true" {
			t.Errorf("%q: %+v %+v", text, r, p)
		}
	}
}

func TestEvaluate(t *testing.T) {
	cases := []struct {
		kind           Kind
		text           string
		sample         map[string]string
		value, typ, rs string
	}{
		{When, "{{tasks.fetch.outputs.parameters.count}} > 3", map[string]string{"tasks.fetch.outputs.parameters.count": "5"}, "true", "true or false", "5 > 3"},
		{When, "{{tasks.fetch.outputs.result}} == heads", map[string]string{"tasks.fetch.outputs.result": "tails"}, "false", "true or false", "tails == heads"},
		{When, "{{=asInt(tasks.fetch.outputs.result) + 1 == 4}}", map[string]string{"tasks.fetch.outputs.result": "3"}, "true", "true or false", "true"},
		{When, "{{=jsonpath(workflow.parameters.config, '$.region')}} == eu", map[string]string{"workflow.parameters.config": `{"region":"eu"}`}, "true", "true or false", "eu == eu"},
		{List, "{{=toJson(sprig.splitList(',', workflow.parameters.env))}}", map[string]string{"workflow.parameters.env": "a,b,c"}, `["a","b","c"]`, "list of 3", ""},
		{Depends, "fetch && build-image.Failed", map[string]string{"fetch": "Skipped", "build-image": "Failed"}, "true", "true or false", ""},
		{Depends, "fetch && build-image", map[string]string{"fetch": "Failed", "build-image": "Succeeded"}, "false", "true or false", ""},
		{Value, "{{workflow.parameters.env}}-eu", map[string]string{"workflow.parameters.env": "prod"}, "prod-eu", "text", "prod-eu"},
	}
	for _, c := range cases {
		r, p := Evaluate(c.kind, c.text, scope, c.sample)
		if p != nil {
			t.Errorf("%q: %s", c.text, p.Message)
			continue
		}
		if r.Value != c.value || r.Type != c.typ || (c.rs != "" && r.Resolved != c.rs) {
			t.Errorf("%q = %+v, want %s (%s) from %q", c.text, r, c.value, c.typ, c.rs)
		}
	}
}

func TestEvaluateWordsWhatArgoWouldRefuse(t *testing.T) {
	cases := []struct {
		text   string
		sample map[string]string
		want   string
	}{
		{"{{workflow.parameters.env}} == prod", nil, "Give workflow.parameters.env a sample value"},
		{"{{workflow.parameters.env}} == prod", map[string]string{"workflow.parameters.env": "big prod"}, "two words sit next to each other"},
		{"{{workflow.parameters.env}} > 3", map[string]string{"workflow.parameters.env": "prod"}, "isn't a number"},
		{"{{workflow.parameters.env}}", map[string]string{"workflow.parameters.env": "prod"}, "not true or false"},
		{"{{=asInt(workflow.parameters.env) > 1}}", map[string]string{"workflow.parameters.env": "prod"}, "Argo would stop here"},
	}
	for _, c := range cases {
		_, p := Evaluate(When, c.text, scope, c.sample)
		if p == nil || !strings.Contains(p.Message, c.want) {
			t.Errorf("%q: %v, want %q", c.text, p, c.want)
		}
	}
}

// A user can type anything into the expression box and the server evaluates it, so
// evaluation has to stay small, fast and off the network whatever they type.
func TestHostileInput(t *testing.T) {
	long := strings.Repeat("a", MaxText+1)
	if p := Check(When, long, scope); p == nil || !strings.Contains(p.Message, "too long") {
		t.Errorf("long text: %v", p)
	}
	if p := Check(When, "\xff\xfe", scope); p == nil {
		t.Error("invalid UTF-8 passed")
	}
	deep := "{{=" + strings.Repeat("(", 600) + "1" + strings.Repeat(")", 600) + " > 0}}"
	if p := Check(When, deep, scope); p != nil && strings.Contains(p.Message, "(1:") {
		t.Errorf("deep nesting: %s", p.Message)
	}

	sample := map[string]string{"workflow.parameters.env": strings.Repeat("x", MaxSampleValue)}
	for text, want := range map[string]string{
		"{{=repeat(workflow.parameters.env, 1000000) == ''}}":            "bigger than Try it",
		"{{=sprig.repeat(100000000, workflow.parameters.env) == ''}}":    "bigger than Try it",
		"{{=len(sprig.until(100000000)) > 0}}":                           "bigger than Try it",
		"{{=len(sprig.untilStep(0, 9223372036854775807, 1)) > 0}}":       "bigger than Try it",
		"{{=sprig.seq(-9223372036854775807) == ''}}":                     "bigger than Try it",
		"{{=sprig.nindent(100000000, workflow.parameters.env) == ''}}":   "bigger than Try it",
		"{{=sprig.randAlpha(100000000) == ''}}":                          "bigger than Try it",
		"{{=len(map(1..4, sprig.until(900000))) > 0}}":                   "bigger than Try it",
		"{{=len(map(1..5, sprig.bcrypt(workflow.parameters.env))) > 0}}": "at most 4",
	} {
		_, p := Evaluate(When, text, scope, sample)
		if p == nil || !strings.Contains(p.Message, want) {
			t.Errorf("%q: want %q, got %v", text, want, p)
		}
	}
	start := time.Now()
	_, p := Evaluate(When, "{{=len(map(1..100000000, # * 2)) > 0}}", scope, nil)
	if p == nil {
		t.Error("a hundred million element map ran to the end")
	}
	if time.Since(start) > 2*previewTimeout {
		t.Errorf("took %s", time.Since(start))
	}

	big := map[string]string{"workflow.parameters.env": strings.Repeat("x", MaxSampleValue+1)}
	if _, p := Evaluate(When, "{{workflow.parameters.env}} == x", scope, big); p == nil || !strings.Contains(p.Message, "too long") {
		t.Errorf("big sample: %v", p)
	}
	many := map[string]string{}
	for i := range MaxSampleValues + 1 {
		many[strings.Repeat("k", i+1)] = ""
	}
	if _, p := Evaluate(When, "", scope, many); p == nil {
		t.Error("too many samples passed")
	}
	r, p := Evaluate(List, "{{=toJson(sprig.splitList(',', workflow.parameters.env))}}", scope,
		map[string]string{"workflow.parameters.env": strings.Repeat("abcdefgh,", 1800)})
	if p != nil || len(r.Value) > maxResultBytes+4 {
		t.Errorf("result not clipped: %v %d", p, len(r.Value))
	}
}

func TestGlobalsAreArgos(t *testing.T) {
	known := map[string]bool{}
	for _, k := range variables.All() {
		known[k.Template()] = true
	}
	for _, g := range globals {
		if !known[g.Name] {
			t.Errorf("%s is not in Argo's variable catalogue", g.Name)
		}
	}
	w := Words()
	has := func(name string) bool {
		for _, f := range w.Functions {
			if f.Name == name {
				return true
			}
		}
		return false
	}
	for _, name := range []string{"asInt", "asFloat", "string", "jsonpath", "toJson", "sprig.upper", "len"} {
		if !has(name) {
			t.Errorf("functions miss %s", name)
		}
	}
	if has("sprig.env") || has("sprig.expandenv") {
		t.Error("offers sprig.env, which Argo removes")
	}
}

// The functions Try it meters still give Argo's answer at sizes people use.
func TestTryItRunsMeteredFunctions(t *testing.T) {
	for _, check := range []string{
		"repeat('ab', 3) == 'ababab'",
		"sprig.repeat(3, 'ab') == 'ababab'",
		"sprig.seq(3) == '1 2 3'",
		"sprig.seq(5, -2, 1) == '5 3 1'",
		"toJson(sprig.until(3)) == '[0,1,2]'",
		"toJson(sprig.untilStep(0, 10, 4)) == '[0,4,8]'",
		"sprig.nindent(2, 'a: 1') == '\\n  a: 1'",
		"len(sprig.randAlpha(8)) == 8",
		"sprig.bcrypt('pw') != ''",
		"sprig.genPrivateKey('ecdsa') != ''",
		"sprig.genCA('ci', 1).Cert != ''",
		"len(sprig.htpasswd('ann', 'pw')) > 4",
	} {
		r, p := Evaluate(When, "{{="+check+"}}", scope, nil)
		if p != nil || r.Value != "true" {
			t.Errorf("%s: got %+v %v", check, r, p)
		}
	}
}

// A step that runs too late is named, so the editor can offer to run after it.
func TestALateStepIsNamedSoItCanRunFirst(t *testing.T) {
	for _, text := range []string{"{{tasks.publish.outputs.result}} == x", "{{=tasks.publish.outputs.result == 'x'}}"} {
		if p := Check(When, text, scope); p == nil || p.After != "publish" {
			t.Errorf("%q: %+v, want After publish", text, p)
		}
	}
	if p := Check(When, "{{tasks.nope.outputs.result}} == x", scope); p == nil || p.After != "" {
		t.Errorf("unknown step: %+v, want no After", p)
	}
}

// A depends field names an unwired step that is on the canvas, so the editor can offer to connect it.
func TestAnUnwiredDependsStepIsNamedSoItCanBeConnected(t *testing.T) {
	if p := Check(Depends, "fetch && build-image && publish", scope); p == nil || p.After != "publish" {
		t.Errorf("on the canvas: %+v, want After publish", p)
	}
	if p := Check(Depends, "fetch && build-image && nope", scope); p == nil || p.After != "" {
		t.Errorf("not on the canvas: %+v, want no After", p)
	}
}

// A step can't read its own inputs in when or withParam, so a wired port points at the output feeding it.
func TestAWiredPortPointsAtItsSource(t *testing.T) {
	wired := scope
	wired.Ports = map[string]string{"rows": "tasks.fetch.outputs.parameters.count"}
	p := Check(When, "{{inputs.parameters.rows}} > 3", wired)
	if p == nil || !strings.Contains(p.Message, "The value wired into 'rows' is {{tasks.fetch.outputs.parameters.count}}") {
		t.Errorf("wired port: %v", p)
	}
	if p := Check(When, "{{tasks.fetch.outputs.parameters.count}} > 3", wired); p != nil {
		t.Errorf("wired source: %s", p.Message)
	}
}
