// Argo v3.5 and earlier wrote synchronization as a singular `mutex:`/`semaphore:`
// object; v3.6 replaced both with the `mutexes:`/`semaphores:` lists and the
// vendored v4 types no longer have the singular fields, so a plain decode drops
// them without a word. Both spellings still run on a cluster, and losing one
// silently removes the lock a workflow serializes on. These tests pin the four
// legacy corpus examples through a full round-trip.

package decompiler

import (
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
)

func TestLegacySynchronizationSurvivesRoundTrip(t *testing.T) {
	cases := []struct {
		file string
		want []string
	}{
		{"synchronization-mutex-wf-level-legacy.yaml", []string{"mutexes:", "name: test"}},
		{"synchronization-mutex-tmpl-level-legacy.yaml", []string{"mutexes:", "name: welcome", "name: test"}},
		{"synchronization-wf-level-legacy.yaml", []string{"semaphores:", "name: my-config", "key: workflow"}},
		{"synchronization-tmpl-level-legacy.yaml", []string{"semaphores:", "name: my-config", "key: template"}},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			src, err := os.ReadFile("../corpus/upstream/" + tc.file)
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
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("round-trip lost %q:\n%s", want, out)
				}
			}
		})
	}
}
