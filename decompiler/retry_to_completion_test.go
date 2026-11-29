// An empty `retryStrategy: {}` means retry forever, not "no retries". Dropping
// it as marshal noise turns an infinitely-retried template into a one-shot one,
// so it has to survive the compile pass that strips zero-value maps.

package decompiler

import (
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
)

func TestEmptyRetryStrategySurvivesRoundTrip(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/retry-container-to-completion.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !strings.Contains(string(out), "retryStrategy:") {
		t.Errorf("round-trip dropped retryStrategy: {}:\n%s", out)
	}
}
