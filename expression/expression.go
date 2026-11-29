// Package expression checks and tries the Argo expressions a step carries: its
// `when` guard, its withParam list and its `depends` condition. It parses with
// the libraries the Argo controller uses (expr-lang for {{=...}} and depends,
// govaluate for the resolved `when`), so what passes here is what the
// controller accepts. Every problem comes back as one plain sentence with the
// span of the text it is about, never as a parser dump.
package expression

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is the field an expression sits in, which decides how Argo reads it.
type Kind string

const (
	// When is a task's `when`: tags are substituted, then govaluate reads the rest.
	When Kind = "when"
	// List is withParam: tags are substituted and the result must be a JSON list.
	List Kind = "withParam"
	// Depends is a task's `depends`: step names and results, read by expr-lang.
	Depends Kind = "depends"
	// Value is an argument a step passes: tags are substituted and the rest is plain text.
	Value Kind = "value"
)

// MaxText is the longest expression either call will read.
const MaxText = 2000

// Step is another step as seen from the one being edited.
type Step struct {
	Name       string   `json:"name"`
	Parameters []string `json:"parameters,omitempty"`
	Artifacts  []string `json:"artifacts,omitempty"`
}

// Scope is everything an expression on one step may refer to.
type Scope struct {
	Params []string `json:"params,omitempty"`
	// Steps finish before this one, so their outputs are ready.
	Steps []Step `json:"steps,omitempty"`
	// Later are the other steps on the canvas, which are not ready yet.
	Later []string `json:"later,omitempty"`
	// Wired are the steps drawn straight into this one; depends must name exactly these.
	Wired []string `json:"wired,omitempty"`
	Loop  bool     `json:"loop,omitempty"`
	// ItemKeys are the fields every loop item has. Nil means the shape is unknown.
	ItemKeys []string `json:"itemKeys,omitempty"`
	// Ports maps each of this step's input ports a wire feeds to the value on it,
	// like tasks.fetch.outputs.parameters.rows, which is what this field can read.
	Ports map[string]string `json:"ports,omitempty"`
	// Inputs are the parameters of the subflow the step sits in. Nil means it sits at the top.
	Inputs []string `json:"inputs,omitempty"`
}

// Problem is one thing wrong, with From and To in UTF-16 units so a browser can underline it.
// After names a step that would fix it by running first.
type Problem struct {
	Message string `json:"message"`
	From    int    `json:"from"`
	To      int    `json:"to"`
	After   string `json:"after,omitempty"`
}

// problem is a Problem while its offsets are still bytes.
type problem struct {
	msg      string
	from, to int
	after    string
}

func (p *problem) in(text string) *Problem {
	if p == nil {
		return nil
	}
	from, to := min(max(p.from, 0), len(text)), min(max(p.to, 0), len(text))
	if to < from {
		to = from
	}
	return &Problem{Message: p.msg, From: utf16Len(text[:from]), To: utf16Len(text[:to]), After: p.after}
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += len(utf16.Encode([]rune{r}))
	}
	return n
}

// runeToByte turns expr-lang's rune offset into a byte offset within s.
func runeToByte(s string, r int) int {
	for i := range s {
		if r == 0 {
			return i
		}
		r--
	}
	return len(s)
}

// Check reports the first problem with text in kind, or nil when Argo would accept it.
func Check(kind Kind, text string, scope Scope) *Problem {
	p, _ := check(kind, text, scope)
	return p.in(text)
}

// check also returns the tags it read, which Evaluate substitutes.
func check(kind Kind, text string, scope Scope) (*problem, []tag) {
	if len(text) > MaxText {
		return &problem{msg: fmt.Sprintf("This is too long to check. Keep it under %d characters.", MaxText), from: 0, to: len(text)}, nil
	}
	if !utf8.ValidString(text) {
		return &problem{msg: "This has characters that aren't valid text.", from: 0, to: len(text)}, nil
	}
	switch kind {
	case When, List, Value:
		return checkTemplate(kind, text, scope)
	case Depends:
		return checkDepends(text, scope), nil
	}
	return &problem{msg: fmt.Sprintf("Dagweave doesn't check %q fields.", kind)}, nil
}

// tag is one {{...}} in a template field. start and end cover the braces.
type tag struct {
	start, end int
	body       string
	bodyAt     int
	expr       bool
	refs       []ref
	// resultType is the placeholder kind an expression tag resolves to when checked.
	resultType string
}

// scanTags finds each {{...}}. Argo ends a tag at the first }}, and so does this.
func scanTags(text string) ([]tag, *problem) {
	var out []tag
	for i := 0; ; {
		open := strings.Index(text[i:], "{{")
		if open < 0 {
			return out, nil
		}
		open += i
		shut := strings.Index(text[open+2:], "}}")
		if shut < 0 {
			return nil, &problem{msg: "Missing closing braces. Add }} to end the value.", from: open, to: len(text)}
		}
		shut += open + 2
		t := tag{start: open, end: shut + 2, body: text[open+2 : shut], bodyAt: open + 2}
		if strings.HasPrefix(t.body, "=") {
			t.expr = true
			t.body = t.body[1:]
			t.bodyAt++
		}
		out = append(out, t)
		i = t.end
	}
}

func checkTemplate(kind Kind, text string, scope Scope) (*problem, []tag) {
	tags, p := scanTags(text)
	if p != nil {
		return p, nil
	}
	for i := range tags {
		t := &tags[i]
		if t.expr {
			if p := checkExpr(t, scope); p != nil {
				return p, nil
			}
			continue
		}
		name := strings.TrimSpace(t.body)
		lead := strings.Index(t.body, name)
		if name == "" {
			return &problem{msg: "These braces are empty. Put a name inside, like {{workflow.parameters.env}}.", from: t.start, to: t.end}, nil
		}
		if msg := scope.why(name); msg != "" {
			return &problem{msg: msg, from: t.bodyAt + lead, to: t.bodyAt + lead + len(name), after: scope.later(name)}, nil
		}
		t.refs = []ref{{path: name}}
	}
	switch kind {
	case When:
		if p := parseWhen(placeholders(text, tags)); p != nil {
			p.from, p.to = 0, len(text)
			return p, nil
		}
	case List:
		if len(tags) == 0 && strings.TrimSpace(text) != "" {
			if _, err := jsonList(text); err != nil {
				return &problem{msg: `This isn't a list Argo can read. Write it as JSON, like ["dev", "prod"], or pick a list from another step.`, from: 0, to: len(text)}, nil
			}
		}
	}
	return nil, tags
}

// placeholders stands a harmless value in for each tag, so the `when` around
// them can be parsed before any real value exists.
func placeholders(text string, tags []tag) string {
	var b strings.Builder
	at := 0
	for _, t := range tags {
		b.WriteString(text[at:t.start])
		switch t.resultType {
		case "bool":
			b.WriteString("true")
		case "number":
			b.WriteString("1")
		default:
			b.WriteString("value")
		}
		at = t.end
	}
	b.WriteString(text[at:])
	return b.String()
}

// later is the step a reference to name needs to run first, when it is one on the canvas that doesn't.
func (s Scope) later(name string) string {
	parts := strings.Split(name, ".")
	if len(parts) < 2 || parts[0] != "tasks" || slices.ContainsFunc(s.Steps, func(st Step) bool { return st.Name == parts[1] }) {
		return ""
	}
	if slices.Contains(s.Later, parts[1]) {
		return parts[1]
	}
	return ""
}

// why says what is wrong with a reference to name, or "" when it resolves on this step.
func (s Scope) why(name string) string {
	parts := strings.Split(name, ".")
	switch parts[0] {
	case "workflow":
		if len(parts) >= 3 && parts[1] == "parameters" {
			p := strings.Join(parts[2:], ".")
			if slices.Contains(s.Params, p) || p == "json" {
				return ""
			}
			return fmt.Sprintf("There's no workflow parameter called '%s'.%s", p, oneOf(" Parameters: ", s.Params))
		}
		if isGlobal(name) {
			return ""
		}
		return fmt.Sprintf("Argo has no workflow value called '%s'.", name)
	case "tasks":
		return s.whyStep(parts)
	case "steps":
		if len(parts) > 1 {
			return fmt.Sprintf("Write tasks.%s here. Dagweave turns it into steps.%s when it compiles to steps.", parts[1], parts[1])
		}
	case "item":
		if !s.Loop {
			return "'item' only exists on a step that repeats. Turn on Repeat for this step first."
		}
		if len(parts) > 1 && s.ItemKeys != nil && !slices.Contains(s.ItemKeys, parts[1]) {
			return fmt.Sprintf("The items in this loop have no field called '%s'.%s", parts[1], oneOf(" Fields: ", s.ItemKeys))
		}
		return ""
	case "inputs":
		p := ""
		if len(parts) >= 3 && parts[1] == "parameters" {
			p = strings.Join(parts[2:], ".")
		}
		if p != "" && slices.Contains(s.Inputs, p) {
			return ""
		}
		// Argo resolves this field before the step starts, so its own inputs don't exist yet.
		if src, ok := s.Ports[p]; ok && p != "" {
			return fmt.Sprintf("A step can't read its own inputs here. The value wired into '%s' is {{%s}}, so use that.", p, src)
		}
		if s.Inputs == nil {
			return "A step's inputs only exist inside its own template. Use workflow.parameters here."
		}
		if p != "" {
			return fmt.Sprintf("This subflow has no input called '%s'.%s", p, oneOf(" Inputs: ", s.Inputs))
		}
		eg := "name"
		if len(s.Inputs) > 0 {
			eg = s.Inputs[0]
		}
		return fmt.Sprintf("Name one of this subflow's inputs, like inputs.parameters.%s.", eg)
	}
	return fmt.Sprintf("Argo doesn't know '%s'. Start with workflow., tasks. or item.", name)
}

func (s Scope) whyStep(parts []string) string {
	if len(parts) < 2 || parts[1] == "" {
		return "Name a step after tasks., like tasks.fetch.outputs.result."
	}
	name := parts[1]
	i := slices.IndexFunc(s.Steps, func(st Step) bool { return st.Name == name })
	if i < 0 {
		if slices.Contains(s.Later, name) {
			return fmt.Sprintf("The step '%s' doesn't finish before this one, so its outputs aren't ready. Connect it to this step first.", name)
		}
		for _, st := range s.Steps {
			if strings.HasPrefix(st.Name, name+"-") {
				return fmt.Sprintf("A step name with a dash needs brackets in an expression. Write tasks['%s'].", st.Name)
			}
		}
		return fmt.Sprintf("There's no step called '%s'.", name)
	}
	st := s.Steps[i]
	rest := parts[2:]
	if len(rest) == 0 {
		return fmt.Sprintf("Say what you want from '%s', like tasks.%s.outputs.result.", name, name)
	}
	switch rest[0] {
	case "id", "status", "exitCode", "startedAt", "finishedAt", "ip", "hostNodeName":
		if len(rest) == 1 {
			return ""
		}
	case "outputs":
		if len(rest) == 1 {
			return fmt.Sprintf("Say which output of '%s' you want, like tasks.%s.outputs.result.", name, name)
		}
		switch rest[1] {
		case "result":
			if len(rest) == 2 {
				return ""
			}
		case "parameters":
			if len(rest) == 2 {
				return ""
			}
			if slices.Contains(st.Parameters, rest[2]) && len(rest) == 3 {
				return ""
			}
			return fmt.Sprintf("The step '%s' has no output called '%s'.%s", name, strings.Join(rest[2:], "."), oneOf(" Its outputs are: ", st.Parameters))
		case "artifacts":
			if len(rest) == 3 && slices.Contains(st.Artifacts, rest[2]) {
				return ""
			}
			if len(rest) >= 3 {
				return fmt.Sprintf("The step '%s' has no file output called '%s'.%s", name, rest[2], oneOf(" Its files are: ", st.Artifacts))
			}
		}
	}
	return fmt.Sprintf("A step has no '%s'. Try tasks.%s.outputs.result or tasks.%s.status.", strings.Join(rest, "."), name, name)
}

// oneOf lists names after a lead, or says nothing when there are none.
func oneOf(lead string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	return lead + strings.Join(names, ", ") + "."
}
