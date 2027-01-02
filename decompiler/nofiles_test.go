package decompiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
)

// Two scripts that pass no files declare none, a wired pair keeps just that file,
// a step saved without noFiles keeps both, and an import compiles back the same.
func TestNoFilesStepsDeclareOnlyWiredArtifacts(t *testing.T) {
	step := func(id, source, extra string) string {
		return `{"id":"` + id + `","typeId":"run-script","config":{"language":"sh","source":"` + source + `"` + extra + `}}`
	}
	compile := func(nodes []string, edge string) string {
		out, err := compiler.Compile(json.RawMessage(`{"workflowId":"w","name":"w","nodes":[` + strings.Join(nodes, ",") + `],"edges":[` + edge + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	roundTrip := func(yaml string) {
		wf, err := Decompile([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		out, err := compiler.Compile(mustJSON(t, wf))
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != yaml {
			t.Fatalf("import changed the YAML:\n%s\nwant\n%s", out, yaml)
		}
	}
	two := []string{step("one", "echo 1", `,"noFiles":true`), step("two", "echo 2", `,"noFiles":true`)}
	ends := `"from":{"nodeId":"one","port":"%"},"to":{"nodeId":"two","port":"%"}`

	ordered := compile(two, `{"id":"e","kind":"control",`+strings.ReplaceAll(ends, "%", "_control")+`}`)
	if strings.Contains(ordered, "artifacts") || strings.Contains(ordered, "/work") {
		t.Fatalf("steps that pass no files declare some:\n%s", ordered)
	}
	roundTrip(ordered)

	wired := compile(two, `{"id":"e","kind":"data",`+strings.ReplaceAll(ends, "%", "repo")+`}`)
	if n := strings.Count(wired, "path: /work"); n != 2 {
		t.Fatalf("a wired pair declares %d artifacts, want one out and one in:\n%s", n, wired)
	}
	roundTrip(wired)

	saved := compile([]string{step("one", "echo 1", "")}, "")
	if n := strings.Count(saved, "path: /work"); n != 2 {
		t.Fatalf("a saved step lost its artifacts (%d):\n%s", n, saved)
	}

	// The same script saved before and after: the two bodies differ, so neither may stand in for the other.
	mixed := compile([]string{step("one", "echo 1", `,"noFiles":true`), step("two", "echo 1", "")}, "")
	if n := strings.Count(mixed, "path: /work"); n != 2 {
		t.Fatalf("a saved step beside a new one of the same script declares %d artifacts, want 2:\n%s", n, mixed)
	}
	roundTrip(mixed)
}
