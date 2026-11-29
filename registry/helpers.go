package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	apiv1 "k8s.io/api/core/v1"
)

// inputParamToken matches a template body value that is exactly one of dagweave's
// own input-parameter placeholders (e.g. "{{inputs.parameters.action}}"). The
// structural importers use it to tell dagweave's own emitted templates, whose
// config lives in task arguments, not the body, apart from foreign templates
// that carry their config as literals in the body. An embedded runtime token
// like "{{pod.name}}" inside a larger string is not a whole-value placeholder,
// so it still reads as a literal.
var inputParamToken = regexp.MustCompile(`^\{\{\s*inputs\.parameters\.[^}]+\}\}$`)

// bodyLiteral returns s and true when s is a usable literal config value read
// from a template body: non-empty and not a dagweave input-parameter placeholder.
// It returns false for placeholders so the caller falls back to the argument-based
// path, preserving dagweave's own round-trip.
func bodyLiteral(s string) (string, bool) {
	if s == "" || inputParamToken.MatchString(s) {
		return "", false
	}
	return s, true
}

// ItemRead matches a read of a loop's item, {{item}} or {{item.key}}, and
// captures the read without its braces. A key holding a quote, a backslash or
// a space is left out, since it cannot travel as a parameter name.
var ItemRead = regexp.MustCompile(`\{\{\s*(item(?:\.[^{}"\\\s]+)?)\s*\}\}`)

var notParamNameChar = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// ItemInputName is the template input a looping node's item read moves into:
// item for the whole item, item-os for {{item.os}}.
func ItemInputName(read string) string {
	return notParamNameChar.ReplaceAllString(strings.Replace(read, ".", "-", 1), "-")
}

// param is an argument parameter with a literal value.
func param(name, value string) wfv1.Parameter {
	return wfv1.Parameter{Name: name, Value: wfv1.AnyStringPtr(value)}
}

// inputParam is a declared template input parameter (no value).
func inputParam(name string) wfv1.Parameter {
	return wfv1.Parameter{Name: name}
}

// declaredInputParams turns the names a node says it takes from upstream into
// template inputs, which is what puts {{inputs.parameters.<name>}} in the body's
// scope. Each defaults to empty, so a name nothing is wired into still admits
// rather than failing the whole submission the way an unsupplied input does.
func declaredInputParams(names []string) []wfv1.Parameter {
	if len(names) == 0 {
		return nil
	}
	out := make([]wfv1.Parameter, 0, len(names))
	for _, n := range names {
		out = append(out, wfv1.Parameter{Name: n, Default: wfv1.AnyStringPtr("")})
	}
	return out
}

// checkDeclaredParams refuses a params list that cannot become template inputs:
// an empty name, a repeat, or one of the names the node type already spends on
// its own config, which would shadow that value rather than fail.
func checkDeclaredParams(typeID string, names []string, reserved ...string) error {
	taken := map[string]bool{}
	for _, r := range reserved {
		taken[r] = true
	}
	seen := map[string]bool{}
	for _, n := range names {
		switch {
		case n == "":
			return fmt.Errorf("%s: a params entry is empty; name the value the upstream node feeds it", typeID)
		case seen[n]:
			return fmt.Errorf("%s: params names %q twice", typeID, n)
		case taken[n]:
			return fmt.Errorf("%s: params entry %q is a name this node type already spends on its own config, so pick another", typeID, n)
		}
		seen[n] = true
	}
	return nil
}

// secretSel references key in a k8s Secret named name.
func secretSel(name, key string) *apiv1.SecretKeySelector {
	return &apiv1.SecretKeySelector{
		LocalObjectReference: apiv1.LocalObjectReference{Name: name},
		Key:                  key,
	}
}

// secretEnv sources an env var from a Secret key.
func secretEnv(name, key string) *apiv1.EnvVarSource {
	return &apiv1.EnvVarSource{SecretKeyRef: secretSel(name, key)}
}

// paramValue returns the string value of the named argument parameter, or false
// if it is absent or has no literal value.
func paramValue(args wfv1.Arguments, name string) (string, bool) {
	for _, p := range args.Parameters {
		if p.Name == name {
			if p.Value == nil {
				return "", false
			}
			return p.Value.String(), true
		}
	}
	return "", false
}

// decodeConfig strictly decodes a node's raw config, rejecting unknown fields so
// typos in the IR surface as errors instead of silent drops.
func decodeConfig(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
