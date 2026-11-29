package registry

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
)

func init() { register(k8sResource{}) }

//go:embed schemas/k8s-resource.config.json
var k8sResourceSchema []byte

//go:embed changelogs/k8s-resource.md
var k8sResourceChangelog []byte

// k8sResource performs a kubectl-style action (get/apply/create/delete/patch/
// replace) against a user-supplied manifest using Argo's native resource
// template. There is no container to manage, Argo runs kubectl for us.
type k8sResource struct{}

type k8sResourceConfig struct {
	// Action is one of get/apply/create/delete/patch/replace. Defaults to apply.
	Action string `json:"action"`
	// Manifest is the Kubernetes resource YAML to act on.
	Manifest string `json:"manifest"`
	// SuccessCondition is an optional label selector expression that must hold
	// for the step to be considered successful.
	SuccessCondition string `json:"successCondition,omitempty"`
	// FailureCondition is an optional label selector expression that, once true,
	// marks the step failed.
	FailureCondition string `json:"failureCondition,omitempty"`
	// MergeStrategy selects how a patch is merged (strategic/merge/json). Only
	// meaningful for action=patch; Argo defaults it to strategic.
	MergeStrategy string `json:"mergeStrategy,omitempty"`
	// SetOwnerReference stamps the workflow as the owner of the generated
	// resource so it is garbage-collected with the workflow.
	SetOwnerReference bool `json:"setOwnerReference,omitempty"`
	// Flags are extra options passed to kubectl before the resource, e.g.
	// ["--validate=false"].
	Flags []string `json:"flags,omitempty"`
}

// k8sResourceActions is the set of accepted actions. It is the CRD's enum, and
// there is no seventh value dagweave could add.
var k8sResourceActions = map[string]bool{
	"get":     true,
	"apply":   true,
	"create":  true,
	"delete":  true,
	"patch":   true,
	"replace": true,
}

// k8sResourceMergeStrategies is the CRD's other enum on this template.
var k8sResourceMergeStrategies = map[string]bool{
	"strategic": true,
	"merge":     true,
	"json":      true,
}

// action supplies the default the CRD requires. resource.action is a required
// enumerated field, so a body without one is refused at admission.
func (c k8sResourceConfig) action() string {
	if c.Action == "" {
		return "apply"
	}
	return c.Action
}

func (k8sResource) TypeID() string { return "k8s-resource" }

func (k8sResource) Label() string { return "Resource" }

func (k8sResource) Version() string { return "1.0.0" }

func (k8sResource) Description() string {
	return "Get, apply, create, delete, patch or replace a Kubernetes manifest."
}

func (k8sResource) Changelog() []byte { return k8sResourceChangelog }

func (k8sResource) ConfigSchema() []byte { return k8sResourceSchema }

func (k8sResource) Ports() Ports { return Ports{} }

// templateName encodes the parts of the config that get baked into the template
// body, so that two instances only share an emitted template when those match.
// setOwnerReference (a bool) and flags (a []string) cannot ride a scalar input
// parameter; action and mergeStrategy could, but the CRD refuses a
// placeholder there. All four are materialized into the body, which the name reflects
// via a content hash (the same mechanism run-container uses). The default
// instance (apply, no merge strategy, owner-ref off, no flags) keeps the bare
// "k8s-resource" name and stays DRY.
func (c k8sResourceConfig) templateName() string {
	if c.action() == "apply" && c.MergeStrategy == "" && !c.SetOwnerReference && len(c.Flags) == 0 {
		return "k8s-resource"
	}
	key, _ := json.Marshal(struct {
		Action            string   `json:"action"`
		MergeStrategy     string   `json:"mergeStrategy"`
		SetOwnerReference bool     `json:"setOwnerReference"`
		Flags             []string `json:"flags"`
	}{c.action(), c.MergeStrategy, c.SetOwnerReference, c.Flags})
	sum := sha256.Sum256(key)
	return "k8s-resource-" + hex.EncodeToString(sum[:])[:12]
}

// Template bakes the two enumerated fields into the body. A placeholder in either
// is refused by the API server before Argo runs.
func (k8sResource) Template(config json.RawMessage) wfv1.Template {
	// Lenient parse, ConfigArguments validates strictly.
	var c k8sResourceConfig
	_ = json.Unmarshal(config, &c)

	res := &wfv1.ResourceTemplate{
		Action:            c.action(),
		MergeStrategy:     c.MergeStrategy,
		Manifest:          "{{inputs.parameters.manifest}}",
		SuccessCondition:  "{{inputs.parameters.success-condition}}",
		FailureCondition:  "{{inputs.parameters.failure-condition}}",
		SetOwnerReference: c.SetOwnerReference,
	}
	if len(c.Flags) > 0 {
		res.Flags = append([]string(nil), c.Flags...)
	}

	return wfv1.Template{
		Name: c.templateName(),
		Inputs: wfv1.Inputs{
			Parameters: []wfv1.Parameter{
				inputParam("manifest"),
				inputParam("success-condition"),
				inputParam("failure-condition"),
			},
		},
		Resource: res,
	}
}

func (k8sResource) ConfigArguments(config json.RawMessage) (wfv1.Arguments, error) {
	var c k8sResourceConfig
	if err := decodeConfig(config, &c); err != nil {
		return wfv1.Arguments{}, fmt.Errorf("k8s-resource config: %w", err)
	}
	// Both enums are the CRD's, so an off-list value fails here rather than at submit.
	if !k8sResourceActions[c.action()] {
		return wfv1.Arguments{}, fmt.Errorf("k8s-resource: action %q is not one Kubernetes accepts. The CRD enumerates this field, so it takes only get, create, apply, delete, replace or patch, and cannot be filled from a workflow parameter", c.Action)
	}
	if c.MergeStrategy != "" && !k8sResourceMergeStrategies[c.MergeStrategy] {
		return wfv1.Arguments{}, fmt.Errorf("k8s-resource: merge strategy %q is not one Kubernetes accepts. The CRD enumerates this field, so it takes only strategic, merge or json, and cannot be filled from a workflow parameter", c.MergeStrategy)
	}
	// Manifest stays required. (manifestFrom, sourcing the manifest from an input
	// artifact, is deferred: it needs an input artifact + edge/port wiring, out of
	// scope here.)
	if c.Manifest == "" {
		return wfv1.Arguments{}, fmt.Errorf("k8s-resource: manifest is required")
	}
	return wfv1.Arguments{Parameters: []wfv1.Parameter{
		param("manifest", c.Manifest),
		param("success-condition", c.SuccessCondition),
		param("failure-condition", c.FailureCondition),
	}}, nil
}

func (k8sResource) TemplateNames() []string { return []string{"k8s-resource"} }

// Matches recognizes any native Argo resource template. It is unambiguous: no
// other blueprint uses tmpl.Resource.
func (k8sResource) Matches(tmpl wfv1.Template) (int, bool) {
	if tmpl.Resource == nil {
		return 0, false
	}
	return scoreNativeSubtype, true
}

func (k8sResource) ConfigFromArguments(tmpl wfv1.Template, args wfv1.Arguments) (json.RawMessage, error) {
	// action is a literal in the body on both sides now; the argument fallback is
	// what still reads a workflow saved before that.
	action, ok := bodyResource(tmpl, func(r *wfv1.ResourceTemplate) string { return r.Action })
	if !ok {
		if action, ok = paramValue(args, "action"); !ok {
			return nil, fmt.Errorf("k8s-resource: missing action parameter")
		}
	}
	manifest, ok := bodyResource(tmpl, func(r *wfv1.ResourceTemplate) string { return r.Manifest })
	if !ok {
		if manifest, ok = paramValue(args, "manifest"); !ok {
			return nil, fmt.Errorf("k8s-resource: missing manifest parameter")
		}
	}
	successCondition, ok := bodyResource(tmpl, func(r *wfv1.ResourceTemplate) string { return r.SuccessCondition })
	if !ok {
		successCondition, _ = paramValue(args, "success-condition")
	}
	failureCondition, ok := bodyResource(tmpl, func(r *wfv1.ResourceTemplate) string { return r.FailureCondition })
	if !ok {
		failureCondition, _ = paramValue(args, "failure-condition")
	}
	mergeStrategy, ok := bodyResource(tmpl, func(r *wfv1.ResourceTemplate) string { return r.MergeStrategy })
	if !ok {
		mergeStrategy, _ = paramValue(args, "merge-strategy")
	}

	c := k8sResourceConfig{
		Action:           action,
		Manifest:         manifest,
		SuccessCondition: successCondition,
		FailureCondition: failureCondition,
		MergeStrategy:    mergeStrategy,
	}
	// setOwnerReference and flags are baked into the body (never args), so read
	// them straight off the Resource, this also recovers them from foreign
	// imports for free.
	if tmpl.Resource != nil {
		c.SetOwnerReference = tmpl.Resource.SetOwnerReference
		if len(tmpl.Resource.Flags) > 0 {
			c.Flags = append([]string(nil), tmpl.Resource.Flags...)
		}
	}
	return json.Marshal(c)
}

// bodyResource reads a literal field off the template's Resource body, returning
// false when there is no Resource body or the field is empty/a placeholder.
func bodyResource(tmpl wfv1.Template, get func(*wfv1.ResourceTemplate) string) (string, bool) {
	if tmpl.Resource == nil {
		return "", false
	}
	return bodyLiteral(get(tmpl.Resource))
}
