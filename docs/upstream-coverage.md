# Upstream Argo Workflows coverage

The goal is that every upstream Argo Workflows example round-trips through the
decompiler and compiler. This page is hand-maintained and carries no counts. It
covers what the corpus is and what the two round-trip tests prove. The numbers
live in the generated report.

- **Results:** `decompiler/testdata/coverage_report.md`, written by
  `TestCoverageRoundTripLoss` and marked do-not-edit. Regenerate it with
  `go test ./decompiler/ -run TestCoverageRoundTripLoss`, which rewrites the
  file every run.
- **Provenance:** `corpus/upstream/ATTRIBUTION.md` has the upstream tag and
  commit, the licence, which upstream files were left out and why, why the
  subdirectory files were renamed on the way in, and why some examples come
  from a later tag than the rest.

`TestProseQuotesTheCorpusCount` (`corpus/prose_test.go`) reads the count off the
vendored files and the report, then walks every `.md`, `.mdx` and `.astro` file in the repo.
It fails on any figure that sits beside the word corpus, upstream or round-trip and
matches neither the file count nor the manifest count. Files that keep an old figure
are listed in the test with a reason each. If you write a corpus
count in prose, expect the test to check it, or leave the number out.

## Where the corpus lives

`corpus/upstream/`, one flat directory of `*.yaml` alongside `ATTRIBUTION.md`.
The round-trip test and the API's `GET /api/examples` both read that single
copy through `corpus/corpus.go`, so the two readers cannot disagree about what
the corpus contains. The UI does not browse the corpus; the endpoint is there so the Playwright
suite can load each manifest through the real app.

Both readers glob `*.yaml` flat, so files vendored out of upstream
subdirectories were flattened and renamed: `workflow-template/dag.yaml` is here
as `workflow-template-dag.yaml`. Corpus filenames therefore do not match
upstream paths, and anything tracing a result back to its upstream file has to
undo the prefix.

## The two tests prove different things

They are different gates, and "all N pass" from either one alone claims more
than it shows.

`TestUpstreamCorpusRoundTrips` in `decompiler/upstream_corpus_test.go` asserts
status only: every example decompiles to IR and compiles back without an error.
It says nothing about what survived the trip. A template the decompiler has no
node type for passes through as a raw-template node and still counts as a pass.
The test checks that nothing errors. It does not check fidelity.

`TestCoverageRoundTripLoss` in `decompiler/coverage_test.go` is the fidelity
gate. It parses the original and its round-trip into generic trees, reduces both
to sets of dotted paths, and reports any path present in the original and
missing from the round-trip. Neither side goes through the vendored `wfv1`
structs, so a key those structs cannot model is still visible.

The diff runs in one direction. It ignores keys the round-trip adds,
key order, list positions and most zero values. The generated
report states each exemption and the reasoning behind it, so read it to see what a clean
result does and does not cover.

`coverageBaseline` in `coverage_test.go` is the set of losses accepted today. An empty map means
any loss at all fails. A baselined path that stops being lost fails too, so the set can only shrink.
