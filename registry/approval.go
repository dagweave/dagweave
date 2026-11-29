package registry

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(approval{}) }

//go:embed schemas/approval.config.json
var approvalSchema []byte

//go:embed changelogs/approval.md
var approvalChangelog []byte

// approval is a control-flow gate that pauses the workflow at this point. With
// no duration it is a manual gate (Argo suspends until someone resumes it);
// with a duration it auto-resumes after that time elapses. It carries no data
// ports, it is wired via run-after/control edges only.
type approval struct{}

type approvalConfig struct {
	// Duration, when set, auto-resumes after this long (e.g. "1h", "30m").
	// Empty means a manual gate that waits for an explicit resume.
	Duration string `json:"duration"`
	// The source template's declared I/O, verbatim, as the faithful leaf blueprints keep it: a gate with no declared parameter has nothing to prompt for.
	Inputs  json.RawMessage `json:"inputs,omitempty"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

func (approval) TypeID() string { return "approval" }

func (approval) Label() string { return "Suspend" }

func (approval) Version() string { return "1.0.0" }

func (approval) Description() string {
	return "Pause the workflow for manual approval or a fixed duration."
}

func (approval) Changelog() []byte { return approvalChangelog }

func (approval) ConfigSchema() []byte { return approvalSchema }

// Ports declares no inputs or outputs: this is a control-flow gate, connected
// through control edges rather than data lanes.
func (approval) Ports() Ports { return Ports{} }

func (approval) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly. We only need to know
	// whether this instance has a duration, which decides the template variant.
	var c approvalConfig
	_ = json.Unmarshal(config, &c)

	base := approvalBase(c.Duration)
	tmpl := base
	if len(c.Inputs) > 0 {
		tmpl.Inputs = wfv1.Inputs{}
		_ = json.Unmarshal(c.Inputs, &tmpl.Inputs)
	}
	if len(c.Outputs) > 0 {
		tmpl.Outputs = wfv1.Outputs{}
		_ = json.Unmarshal(c.Outputs, &tmpl.Outputs)
	}
	// Two gates that differ only in what they declare must not dedupe onto one template, so a body that has left the plain variant takes a content-hash name.
	if !approvalSameBody(tmpl, base) {
		tmpl.Name = base.Name + "-" + approvalBodyHash(tmpl)
	}
	return tmpl
}

// approvalBase is the gate this node builds on its own: manual with no duration, timed with one.
func approvalBase(duration string) wfv1.Template {
	if duration == "" {
		return wfv1.Template{
			Name:    "approval",
			Suspend: &wfv1.SuspendTemplate{},
		}
	}
	return wfv1.Template{
		Name: "approval-timed",
		Inputs: wfv1.Inputs{
			Parameters: []wfv1.Parameter{inputParam("duration")},
		},
		Suspend: &wfv1.SuspendTemplate{Duration: "{{inputs.parameters.duration}}"},
	}
}

// approvalSameBody compares two templates ignoring their names.
func approvalSameBody(a, b wfv1.Template) bool {
	a.Name, b.Name = "", ""
	ab, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ab, bb)
}

// sameJSON reports whether raw is the marshaled form of v.
func sameJSON(raw json.RawMessage, v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return bytes.Equal(raw, b)
}

// approvalBodyHash content-hashes a template body with its name blanked.
func approvalBodyHash(tmpl wfv1.Template) string {
	tmpl.Name = ""
	b, _ := json.Marshal(tmpl)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

func (approval) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c approvalConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("approval config: %w", err)
	}
	if c.Duration == "" {
		return wfv1.Arguments{}, nil
	}
	return wfv1.Arguments{Parameters: []wfv1.Parameter{param("duration", c.Duration)}}, nil
}

func (approval) TemplateNames() []string {
	return []string{"approval", "approval-timed"}
}

// Matches recognizes any native Argo suspend template. It is unambiguous: no
// other blueprint uses tmpl.Suspend.
func (approval) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Suspend == nil {
		return 0, false
	}
	return scoreNativeSubtype, true
}

func (approval) ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	var c approvalConfig
	// A foreign suspend template carries its duration as a literal in the body; a
	// bare `suspend: {}` is a manual gate with none. dagweave's own timed variant
	// holds a placeholder in the body and the real value in an argument.
	if tmpl.Suspend != nil {
		if d, ok := bodyLiteral(tmpl.Suspend.Duration); ok {
			c.Duration = d
		}
	}
	// A placeholder body is dagweave's own timed variant, whatever the template ended up named.
	if c.Duration == "" && tmpl.Suspend != nil && tmpl.Suspend.Duration != "" {
		duration, ok := paramValue(args, "duration")
		if !ok {
			return nil, fmt.Errorf("approval: missing duration parameter")
		}
		c.Duration = duration
	}
	// Keep what the source declared beyond the gate's own shape, so it still names the parameter someone has to supply.
	base := approvalBase(c.Duration)
	if in, err := json.Marshal(tmpl.Inputs); err == nil && !sameJSON(in, base.Inputs) {
		c.Inputs = in
	}
	if out, err := json.Marshal(tmpl.Outputs); err == nil && !sameJSON(out, base.Outputs) {
		c.Outputs = out
	}
	return json.Marshal(c)
}
