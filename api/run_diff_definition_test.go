package api

import (
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// A definition change carries both YAML documents, without what each run was sent with.
func TestRunDiffShowsHowTheDefinitionChanged(t *testing.T) {
	manifest := func(name, script, env string) string {
		return "metadata:\n  name: " + name + "\nspec:\n  entrypoint: main\n  serviceAccountName: sa-" + name +
			"\n  arguments:\n    parameters:\n    - name: env\n      value: " + env +
			"\n  templates:\n  - name: main\n    script:\n      image: bash:5.2\n      source: " + script + "\n"
	}
	st := store.NewMemory()
	now := time.Now()
	mk := func(phase, script, hash string, ago time.Duration) string {
		id, _ := st.CreateRun(store.Run{WorkflowID: "wf", Phase: phase, CreatedAt: now.Add(-ago)})
		if err := st.SetRunManifest(id, "", manifest("r-"+hash, script, hash), hash); err != nil {
			t.Fatal(err)
		}
		return id
	}
	good := mk("SUCCEEDED", "echo hello", "a", 3*time.Hour)
	mk("FAILED", "exit 1", "b", 2*time.Hour)
	id := mk("FAILED", "exit 1", "c", time.Hour)
	srv := healthServer(t, st)

	var d runDiff
	getJSON(t, srv.URL+"/api/runs/"+id+"/diff", &d)
	if d.PreviousRunID != good {
		t.Fatalf("previousRunId = %q, want the last success %q", d.PreviousRunID, good)
	}
	c, ok := changeFor(d, "definition", "workflow definition")
	if !ok || !strings.Contains(c.Before, "echo hello") || !strings.Contains(c.After, "exit 1") {
		t.Fatalf("definition change = %+v (ok=%v), want both definitions", c, ok)
	}
	if strings.Contains(c.Before+c.After, "sa-r-") || strings.Contains(c.Before+c.After, "arguments") {
		t.Fatalf("per-run fields left in the definitions: %s", c.After)
	}

	moved := diffRuns(
		store.Run{IRHash: "a", Manifest: manifest("one", "echo", "x")},
		store.Run{IRHash: "b", Manifest: manifest("two", "echo", "y")},
	)
	// An edit the two documents do not show is still reported, as two equal ones.
	if c, ok := changeFor(moved, "definition", "workflow definition"); !ok || c.Before == "" || c.Before != c.After {
		t.Fatalf("definition change = %+v (ok=%v), want two equal definitions", c, ok)
	}
}
