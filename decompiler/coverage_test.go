// Round-trip coverage, measured against the raw manifest tree on both sides.
//
// Parsing the original AND the round-trip through the same vendored wfv1 types
// made this harness blind to every key those types cannot model: the key was
// missing from the "original" side too, so both sides agreed and nothing
// registered. That is the class that keeps biting us (the legacy singular
// mutex/semaphore, then the Argo 4.1 extras). Both sides are now generic trees,
// so a key that vanishes is visible whether or not Argo's Go types can hold it.

package decompiler

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/compiler"
)

func TestCoverageRoundTripLoss(t *testing.T) {
	docs := corpusDocs(t)

	matched := map[string]bool{}
	for file, paths := range coverageBaseline {
		for _, p := range paths {
			prefix, issue := issuePrefixFor(p)
			if issue == "" {
				t.Errorf("%s: baselined loss %q has no issue in coverageIssues; every known loss must be tracked", file, p)
				continue
			}
			matched[prefix] = true
		}
	}
	for prefix, issue := range coverageIssues {
		if !matched[prefix] {
			t.Errorf("coverageIssues prefix %q (%s) matches nothing in coverageBaseline.\n"+
				"Nothing is lost under it any more, so move it to retiredCoverageIssues. A prefix "+
				"sitting in the active map says the issue is still open on this path when it is not.", prefix, issue)
		}
	}
	for prefix, issue := range retiredCoverageIssues {
		if matched[prefix] {
			t.Errorf("retiredCoverageIssues prefix %q (%s) is being lost again.\n"+
				"Move it back to coverageIssues, and decide whether %s regressed or the new loss needs "+
				"its own issue.", prefix, issue, issue)
		}
	}

	var (
		total      int
		clean      int
		lossy      int
		freq       = map[string]int{}
		perExample []exampleLoss
		report     strings.Builder
		seenFiles  = map[string]bool{}
	)

	for _, d := range docs {
		seenFiles[d.file] = true

		lost, err := roundTripLoss(d.data)
		if err != nil {
			t.Fatalf("%s: %v", d.label, err)
		}

		total++
		if len(lost) == 0 {
			clean++
		} else {
			lossy++
			perExample = append(perExample, exampleLoss{label: d.label, lost: lost})
			for _, p := range lost {
				freq[p]++
			}
		}

		want := coverageBaseline[d.label]
		if fresh := notIn(lost, want); len(fresh) > 0 {
			t.Errorf("%s: NEW round-trip loss not in baseline: %v.%s\n"+
				"The round-trip dropped a manifest key it used to keep, or a new example exposed a gap. "+
				"Fix it, or add the paths to coverageBaseline with an issue covering them.", d.label, fresh, retiredNote(fresh))
		}
		if gone := notIn(want, lost); len(gone) > 0 {
			t.Errorf("%s: STALE baseline entries, no longer lost: %v.\n"+
				"The loss is fixed, so delete these from coverageBaseline. A baseline that keeps "+
				"describing losses that stopped happening is the same false comfort the old harness gave.", d.label, gone)
		}
	}

	sort.Slice(perExample, func(i, j int) bool { return perExample[i].label < perExample[j].label })

	writeReport(&report, len(seenFiles), total, clean, lossy, freq, perExample)
	t.Log("\n" + report.String())

	reportPath := "testdata/coverage_report.md"
	if err := os.WriteFile(reportPath, []byte(report.String()), 0o644); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("coverage report written to decompiler/%s", reportPath)
	t.Logf("SUMMARY: files=%d total=%d clean=%d lossy=%d", len(seenFiles), total, clean, lossy)
}

// roundTripLoss returns the manifest paths one document loses on its way through
// decompile -> compile, sorted. It takes a single manifest: a `---` stream would
// be read as its first document and the rest would go unmeasured.
func roundTripLoss(doc []byte) ([]string, error) {
	wf, err := Decompile(doc)
	if err != nil {
		return nil, fmt.Errorf("decompile failed: %w", err)
	}
	raw, err := json.Marshal(wf)
	if err != nil {
		return nil, fmt.Errorf("marshal IR failed: %w", err)
	}
	out, err := compiler.Compile(raw)
	if err != nil {
		return nil, fmt.Errorf("compile failed: %w", err)
	}
	return LostPaths(doc, out)
}

// TestCoverageReadsEveryDocument checks that both halves of the harness read every
// document in a stream. Decompile and ManifestPaths each read only one manifest, so a
// file's later manifests would be scored without being round-tripped. Here the loss
// is in the second manifest, so a gate reading only the first calls the stream clean.
func TestCoverageReadsEveryDocument(t *testing.T) {
	// metadata.finalizers is a key the round trip drops today. If that is ever
	// fixed this test goes green-blind, so it fails loudly below; pick another.
	const src = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: first-manifest
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
---
apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: second-manifest
  finalizers:
  - workflows.argoproj.io/workflow-finalizer
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo]
`
	const lossInSecond = "metadata.finalizers[]"

	docs := splitManifests([]byte(src))
	if len(docs) == 0 {
		t.Fatal("the split returned no documents at all")
	}
	first, err := roundTripLoss(docs[0])
	if err != nil {
		t.Fatalf("first document: %v", err)
	}
	if len(first) > 0 {
		t.Fatalf("the first manifest must round-trip clean for this to prove anything, it lost %v", first)
	}

	var lost []string
	for i, doc := range docs {
		l, err := roundTripLoss(doc)
		if err != nil {
			t.Fatalf("document %d: %v", i+1, err)
		}
		lost = append(lost, l...)
	}

	found := false
	for _, p := range lost {
		if p == lossInSecond {
			found = true
		}
	}
	if !found {
		t.Errorf("the gate scored this two-manifest stream as losing %v.\n"+
			"Its second manifest drops %s, so a gate that read every document would report that. "+
			"Either the gate is back to reading only the first manifest, or %s now survives the "+
			"round trip and this test needs a different key.", lost, lossInSecond, lossInSecond)
	}
}

// TestCoverageSeesUnmodelledKeys pins the fix: drop the extras rescue and the
// harness must notice. It used pod-resources.yaml until the IR grew fields for
// spec.podResources, which the compiler now emits with or without the rescue;
// spec.executorPlugins is still carried by nothing else.
func TestCoverageSeesUnmodelledKeys(t *testing.T) {
	src, err := os.ReadFile("../corpus/upstream/workflow-level-executor-plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	wf, err := Decompile(src)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	// spec.executorPlugins decodes fine; it is the IR that has nowhere to put it.
	wf.SpecExtras, wf.TemplateExtras = nil, nil
	out, err := compiler.Compile(mustJSON(t, wf))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}

	orig, err := ManifestPaths(src)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := ManifestPaths(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"spec.executorPlugins[].metadata.name",
		"spec.executorPlugins[].spec.sidecar.container.image",
	} {
		if !orig[p] {
			t.Fatalf("fixture no longer carries %s", p)
		}
		if rt[p] {
			t.Fatalf("%s survived without the extras rescue, so it proves nothing here", p)
		}
	}
}

// exampleLoss is one manifest's sorted set of paths the round-trip dropped.
type exampleLoss struct {
	label string
	lost  []string
}

// notIn returns the elements of a not present in b.
func notIn(a, b []string) []string {
	set := make(map[string]bool, len(b))
	for _, x := range b {
		set[x] = true
	}
	var out []string
	for _, x := range a {
		if !set[x] {
			out = append(out, x)
		}
	}
	return out
}

// issueFor returns the issue tracking a lost path, by longest matching prefix.
func issueFor(path string) string {
	_, issue := issuePrefixFor(path)
	return issue
}

// retiredNote names the retired issues a set of fresh losses falls under. A path that
// regresses is by definition absent from the baseline, so it lands here and never in
// the retiredCoverageIssues loop above, which only ever sees prefixes the baseline
// already matched. Without this the ten retired entries route nothing.
func retiredNote(paths []string) string {
	var notes []string
	seen := map[string]bool{}
	for _, p := range paths {
		best, issue := "", ""
		for prefix, id := range retiredCoverageIssues {
			if strings.HasPrefix(p, prefix) && len(prefix) > len(best) {
				best, issue = prefix, id
			}
		}
		if issue == "" || seen[best] {
			continue
		}
		seen[best] = true
		notes = append(notes, fmt.Sprintf("%s was fixed under %s", best, issue))
	}
	if len(notes) == 0 {
		return ""
	}
	sort.Strings(notes)
	return fmt.Sprintf(" This is a regression, not a new gap: %s.", strings.Join(notes, "; "))
}

// issuePrefixFor returns the longest prefix matching path, active or retired, and its issue.
func issuePrefixFor(path string) (string, string) {
	best, issue := "", ""
	for _, m := range []map[string]string{coverageIssues, retiredCoverageIssues} {
		for prefix, id := range m {
			if strings.HasPrefix(path, prefix) && len(prefix) > len(best) {
				best, issue = prefix, id
			}
		}
	}
	return best, issue
}

func writeReport(w *strings.Builder, files, total, clean, lossy int, freq map[string]int, perExample []exampleLoss) {
	fmt.Fprintf(w, "# Round-trip manifest coverage\n\n")
	fmt.Fprintf(w, "Generated by TestCoverageRoundTripLoss (decompiler/coverage_test.go).\n")
	fmt.Fprintf(w, "Do not edit by hand, re-run the test.\n\n")
	fmt.Fprintf(w, "- Total manifests: **%d**, across %d example files\n", total, files)
	fmt.Fprintf(w, "- Fully clean (no key dropped): **%d**\n", clean)
	fmt.Fprintf(w, "- Lossy (>=1 key dropped): **%d**\n\n", lossy)

	fmt.Fprintf(w, "## How this is measured\n\n")
	for _, line := range coverageMethod {
		fmt.Fprintf(w, "%s\n", line)
	}

	fmt.Fprintf(w, "\n## Lost manifest paths (by number of examples)\n\n")
	if len(freq) == 0 {
		fmt.Fprintln(w, "(none)")
	}
	keys := make([]string, 0, len(freq))
	for k := range freq {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if freq[keys[i]] != freq[keys[j]] {
			return freq[keys[i]] > freq[keys[j]]
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		fmt.Fprintf(w, "- `%s`: %d example(s), tracked by %s\n", k, freq[k], issueFor(k))
	}

	fmt.Fprintf(w, "\n## Per-manifest losses\n\n")
	for _, e := range perExample {
		fmt.Fprintf(w, "- `%s`: %s\n", e.label, strings.Join(e.lost, ", "))
	}
}

// coverageMethod is the prose the report carries, so the rules travel with the numbers.
var coverageMethod = []string{
	"Both the original example and its decompile->compile round-trip are parsed",
	"into generic trees and diffed as sets of dotted paths. Nothing is filtered",
	"through the vendored `wfv1` structs on either side, so a key those structs",
	"cannot model is still visible. A path present in the original and absent",
	"from the round-trip is a loss.",
	"",
	"The unit is one manifest, not one file. A file holding several manifests",
	"separated by `---` is split first, the way the importer splits it, and each",
	"is measured on its own; the counts above say how many files those manifests",
	"came from. Handing such a file over whole scored only its first manifest —",
	"both `Decompile` and the parse here read one document and stop, so they",
	"agreed with each other and the rest of the file was never round-tripped.",
	"",
	"Deliberately not counted as loss:",
	"",
	"- **Keys the round-trip adds.** The diff is directional, so Argo defaulting",
	"  and the scaffolding a typed node injects cannot register.",
	"- **Key order.** Paths are compared as a set.",
	"- **Zero values** (`null`, `\"\"`, `{}`, `[]`, `false`, `0`) in the original,",
	"  using the same `isZero` rule `extras.go` applies. After an omitempty",
	"  round-trip a zero is indistinguishable from unset, and re-emitting the Argo",
	"  default is not a loss: `sidecar-dind.yaml` writes `value: \"\"` on a sidecar",
	"  env var and gets back `value:`, and `cron-workflow.yaml` writes",
	"  `suspend: false`, which is already the default. There are two exceptions.",
	"  A key whose Argo default is NOT its zero, where the written zero is the",
	"  author overriding that default: `meaningfulZeroKeys` in `extras.go` names",
	"  those, which is what surfaces `dag-disable-failFast.yaml` keeping",
	"  `dag.failFast: false` and `artifact-disable-archive.yaml` keeping",
	"  `tar.compressionLevel: 0`. The rescue in `extras.go` reads the same set, so",
	"  the two halves cannot disagree about which zeros matter; when the walk kept",
	"  its own one-entry copy, every other such key was invisible on both sides at",
	"  once. And a key where `{}` is itself the signal: `meaningfulEmptyMaps` names",
	"  those, and the path is recorded even though there is nothing under it to walk.",
	"- **The v3.5 singular `mutex`/`semaphore` spelling.** The original is put",
	"  through the same `upgradeLegacySynchronization` rewrite the importer runs,",
	"  so the lock is compared in the v3.6 list spelling it comes back out in.",
	"- **`dag.tasks[].dependencies`.** Argo defines it as the deprecated spelling",
	"  of `depends`, and the round-trip emits the equivalent expression.",
	"- **List positions.** Indices collapse to `[]`, so paths are compared as a",
	"  union across every element. Leaf templates are renamed to",
	"  `container-<hash>`, identical ones are deduplicated and a steps entrypoint",
	"  may be reshaped, so aligning lists by index would report those transforms",
	"  as losses. The cost is real: a knob dropped from one of several templates",
	"  that still carries it elsewhere does not show up here.",
	"",
	"A key earns a place in `meaningfulEmptyMaps` one of two ways. Either its Argo",
	"type has no fields at all, so `{}` is the only thing anyone can write and the",
	"key's presence carries the whole meaning (`archive.none`, `archive.zip`,",
	"`valueFrom.supplied`, `retryStrategy.affinity.nodeAntiAffinity`), or the",
	"corpus shows authors writing `{}` there on purpose and the manifest means",
	"something different without it (`suspend`, `retryStrategy`, `emptyDir`).",
	"`plugin` is the odd one: its single key is the plugin's own name, so no list",
	"can name it and `meaningfulEmptyMapParents` covers the children instead.",
	"Keys where `{}` and absent produce the same workflow stay out, which is most",
	"of them: `archive: {}`, `podGC: {}`, `synchronization: {}`, `continueOn: {}`,",
	"`resources: {}` and the rest of Argo's all-optional structs get Argo's",
	"defaults either way, and counting them would bury the report in noise.",
	"",
	"`decompiler/extras.go` diffs a raw tree against a typed decode for the same",
	"reason, but it aligns lists by index and gives up when the lengths differ,",
	"which is exactly what template renaming and dedup do. That is why the walk",
	"here is its own rather than a call into `missingKeys`.",
	"",
	"The baseline in `coverage_test.go` lists what is lost today, and today it is",
	"empty: every manifest in the corpus round-trips whole. So the live half of",
	"this gate is the one rule that any loss at all fails the run. The paired",
	"rule, that a listed path which stopped being lost has to be deleted, has",
	"nothing to hold while the baseline is empty and comes back the moment a",
	"path is added to it.",
	"",
	"The issues sit in two maps. `coverageIssues` holds the prefixes something is",
	"lost under today, so reading it tells you what is still broken, and the",
	"test fails if one of them matches nothing in the baseline.",
	"`retiredCoverageIssues` holds prefixes that were fixed, and its job is to",
	"route a regression back to the issue that dealt with it. A regressing path",
	"is absent from the baseline by definition, so it is the new-loss failure",
	"that names the retired issue, not a check of its own.",
}

// coverageIssues maps a lost-path prefix to the issue tracking it; every baselined path needs one.
var coverageIssues = map[string]string{}

// retiredCoverageIssues are prefixes nothing is lost under any more, kept to route a regression.
var retiredCoverageIssues = map[string]string{
	"metadata.annotations":       "manifest metadata round-trip",
	"metadata.labels":            "manifest metadata round-trip",
	"spec.templates[].inputs":    "template inputs and outputs round-trip",
	"spec.templates[].outputs":   "template inputs and outputs round-trip",
	"spec.templates[].container": "unreferenced template pruning",
	"spec.templates[].script":    "unreferenced template pruning",
	"spec.templates[].http":      "unreferenced template pruning",
	"spec.templates[].steps":     "steps to tasks round-trip",
	"spec.templates[].dag":       "dag knobs round-trip",
	"spec.templates[].plugin":    "plugin block round-trip",
}

// coverageBaseline lists what the round-trip loses today, per example; see the report.
var coverageBaseline = map[string][]string{}
