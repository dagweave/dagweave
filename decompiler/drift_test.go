package decompiler

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/dagweave/dagweave/compiler"
)

// updateDrift regenerates the drift goldens (mirrors compiler/compile_test.go's
// -update flag). Run: go test ./decompiler -run TestCorpusDrift -update.
var updateDrift = flag.Bool("update", false, "update drift golden files")

// driftSubset is a curated, feature-varied slice of the upstream corpus. The full
// corpus test (TestUpstreamCorpusRoundTrips) asserts only STATUS, that every
// example decompiles then compiles without error. That catches breakage but not
// silent OUTPUT drift, so as enrichment lands (more templates modeled as typed
// nodes) a round-trip could start emitting different YAML without any
// test noticing. These goldens pin the compiled output for one representative of
// each feature class, so a change in round-trip output shows up as a reviewable
// diff. Not all 208 examples, a curated subset is stable to review;
// goldening everything would be brittle. Each entry names the feature it covers.
var driftSubset = []string{
	"hello-world.yaml",      // minimal single-leaf container entrypoint
	"dag-diamond.yaml",      // DAG topology with fan-out/fan-in
	"coinflip.yaml",         // steps entrypoint + `when` conditional
	"scripts-bash.yaml",     // script template
	"loops.yaml",            // withItems fan-out
	"loops-sequence.yaml",   // withSequence fan-out
	"map-reduce.yaml",       // withParam fan-out
	"suspend-template.yaml", // suspend gate
	"artifact-passing.yaml", // artifact data edges
	"http-hello-world.yaml", // HTTP template
	"k8s-jobs.yaml",         // resource template
	"cron-workflow.yaml",    // CronWorkflow manifest kind (nested spec)
}

// TestCorpusDrift pins the compiled round-trip output of a representative subset
// of the upstream corpus, so silent output drift surfaces as a golden diff. Run
// with -update to regenerate after an intentional change.
func TestCorpusDrift(t *testing.T) {
	for _, name := range driftSubset {
		name := name
		t.Run(name, func(t *testing.T) {
			src := filepath.Join("..", "corpus", "upstream", name)
			data, err := os.ReadFile(src)
			if err != nil {
				t.Fatalf("read %s: %v", src, err)
			}

			wf, err := Decompile(data)
			if err != nil {
				t.Fatalf("decompile %s: %v", name, err)
			}
			raw, err := json.Marshal(wf)
			if err != nil {
				t.Fatalf("marshal IR %s: %v", name, err)
			}
			got, err := compiler.Compile(raw)
			if err != nil {
				t.Fatalf("compile %s: %v", name, err)
			}

			golden := filepath.Join("testdata", "drift", name)
			if *updateDrift {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read golden (run with -update to create): %v", err)
			}
			if string(got) != string(want) {
				t.Errorf("round-trip output drifted for %s.\n--- got ---\n%s", name, got)
			}
		})
	}
}
