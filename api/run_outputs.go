package api

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// runOutputs is a run's output parameters as stored on the row and returned by
// the run detail: the workflow's own first, then each node's that has any.
type runOutputs struct {
	Parameters []runOutputParam `json:"parameters,omitempty"`
	Nodes      []runNodeOutputs `json:"nodes,omitempty"`
}

type runNodeOutputs struct {
	NodeID     string           `json:"nodeId"`
	NodeName   string           `json:"nodeName,omitempty"`
	Parameters []runOutputParam `json:"parameters"`
}

// runOutputParam is one parameter. Redacted means it looked like a credential
// and its value was never stored; Truncated means the value was cut.
type runOutputParam struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Truncated bool   `json:"truncated,omitempty"`
	Redacted  bool   `json:"redacted,omitempty"`
}

// The connector applies the same limits before anything leaves the cluster.
// They are applied again here because the row is ours, and a connector is not.
const (
	maxOutputValueBytes = 4096
	maxOutputParams     = 50
	maxOutputNodes      = 200
)

// outputsFromStatus maps a report's output parameters onto the stored shape.
// Nil when the report carries none, which is every report from a connector too
// old to send them, so the store keeps what it had.
func outputsFromStatus(msg *connectorv1.StatusUpdate) json.RawMessage {
	if len(msg.GetOutputParameters()) == 0 && len(msg.GetNodeOutputs()) == 0 {
		return nil
	}
	names := make(map[string]string, len(msg.GetNodes()))
	for _, n := range msg.GetNodes() {
		names[n.GetId()] = n.GetName()
	}
	out := runOutputs{Parameters: outputParams(msg.GetOutputParameters())}
	for _, n := range msg.GetNodeOutputs() {
		if len(out.Nodes) == maxOutputNodes {
			break
		}
		if ps := outputParams(n.GetParameters()); len(ps) > 0 {
			out.Nodes = append(out.Nodes, runNodeOutputs{NodeID: n.GetNodeId(), NodeName: names[n.GetNodeId()], Parameters: ps})
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	return raw
}

func outputParams(in []*connectorv1.OutputParameter) []runOutputParam {
	var out []runOutputParam
	for _, p := range in {
		if len(out) == maxOutputParams {
			break
		}
		op := runOutputParam{Name: p.GetName(), Truncated: p.GetTruncated(), Redacted: p.GetRedacted()}
		if !op.Redacted && looksSecret(op.Name, p.GetValue()) {
			op.Redacted = true
		}
		if !op.Redacted {
			var cut bool
			op.Value, cut = capOutputValue(p.GetValue())
			op.Truncated = op.Truncated || cut
		}
		out = append(out, op)
	}
	return out
}

func capOutputValue(v string) (string, bool) {
	if len(v) <= maxOutputValueBytes {
		return v, false
	}
	cut := maxOutputValueBytes
	for cut > 0 && !utf8.RuneStart(v[cut]) {
		cut--
	}
	return v[:cut], true
}

// The connector's secret heuristic, kept in step with internal/status/outputs.go there.
var secretOutputNameParts = []string{
	"password", "passwd", "secret", "token", "apikey", "api_key", "api-key",
	"credential", "private_key", "private-key", "privatekey", "access_key", "access-key",
}

var secretOutputValue = regexp.MustCompile(
	`-----BEGIN [A-Z ]*PRIVATE KEY-----` +
		`|\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*` +
		`|\b(AKIA|ASIA)[0-9A-Z]{16}\b` +
		`|\bgh[pousr]_[A-Za-z0-9]{30,}` +
		`|\bgithub_pat_[A-Za-z0-9_]{20,}` +
		`|\bxox[abposr]-[A-Za-z0-9-]{10,}` +
		`|\bAIza[0-9A-Za-z_-]{35}` +
		`|\bsk-[A-Za-z0-9_-]{20,}` +
		`|://[^/\s:@]+:[^/\s@]+@`)

func looksSecret(name, value string) bool {
	lower := strings.ToLower(name)
	for _, part := range secretOutputNameParts {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return secretOutputValue.MatchString(value)
}

// decodeRunOutputs reads the row's outputs for the run detail; nil when none.
func decodeRunOutputs(raw json.RawMessage) *runOutputs {
	if len(raw) == 0 {
		return nil
	}
	var o runOutputs
	if json.Unmarshal(raw, &o) != nil || (len(o.Parameters) == 0 && len(o.Nodes) == 0) {
		return nil
	}
	return &o
}

// runParamsView is the run's parameters as the detail shows them. A value
// that looks like a credential is left out, the way an output's would be.
func runParamsView(raw json.RawMessage) map[string]string {
	var in map[string]string
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil {
		return nil
	}
	out := map[string]string{}
	for k, v := range in {
		if !looksSecret(k, v) {
			out[k], _ = capOutputValue(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
