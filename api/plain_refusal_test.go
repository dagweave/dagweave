package api

import (
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
)

func TestSchemaRefusalsNameTheStepAndTheField(t *testing.T) {
	cases := []struct {
		doc  string
		want string
	}{
		{
			`{"name":"w","params":[{"name":"env","value":"prod"},{"name":""}],"nodes":[],"edges":[]}`,
			"Parameter 2 needs a name.",
		},
		{
			`{"name":"w","nodes":[{"id":"n1","typeId":"run-script","name":"fetch","config":{},"withItems":[],"retries":2}],"edges":[]}`,
			"Step 'fetch' has a setting Dagweave does not recognise (retries).",
		},
		{
			`{"name":"w","nodes":[{"id":"n1","typeId":"run-script","label":"Script","config":{},"advanced":{"hooks":[{"event":""}]}}],"edges":[]}`,
			"Step 'Script'",
		},
	}
	for _, c := range cases {
		err := ir.Validate([]byte(c.doc))
		if err == nil {
			t.Fatalf("%s validated, so it tests nothing", c.doc)
		}
		refusal := schemaRefusal(err, []byte(c.doc))
		if !strings.Contains(refusal.Error(), c.want) {
			t.Errorf("refusal %q, want it to contain %q", refusal.Error(), c.want)
		}
		for _, raw := range []string{"schema", "minLength", "/nodes/", "/params/"} {
			if strings.Contains(refusal.Error(), raw) {
				t.Errorf("refusal %q shows the validator's own words (%q)", refusal.Error(), raw)
			}
		}
		if d, ok := refusal.(interface{ Detail() string }); !ok || !strings.Contains(d.Detail(), "match the schema") {
			t.Errorf("the raw report is gone, so nobody can debug %q", c.doc)
		}
	}
}
