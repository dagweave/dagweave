package corpus

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The corpus size is copied by hand into prose and drifts. This walks that prose and
// fails on a figure that no longer matches the vendored files. A figure that is meant
// to stay old goes in proseHistory.
var proseRepos = map[string]string{
	"dagweave": "..",
}

// Passages whose figures stay old, keyed by path and giving the reason.
var proseHistory = map[string]string{}

var (
	corpusWord  = regexp.MustCompile(`(?i)corpus|upstream|round[- ]?trip`)
	countFigure = regexp.MustCompile(`\b\d{3}\b`)
	// A file:line reference counts nothing, and prose quoting a test failure
	// carries plenty of them.
	srcRef = regexp.MustCompile(`\.[a-z]+:\d+`)
	// Nor does a line spelled out in words: a doc once said "line 417" next to nginx's
	// meaning of upstream and was read as a corpus figure.
	lineRef = regexp.MustCompile(`(?i)\blines?\s+\d+`)
	// The same line decompiler/coverage_test.go writes and cmd/gen-docs-corpus reads.
	reportTotals = regexp.MustCompile(`- Total manifests: \*\*(\d+)\*\*, across (\d+) example files`)
)

// The corpus has two current figures and prose quotes either one: the file count,
// and the manifest count, which is larger because several examples hold more than
// one document. Both are read from the report. A figure matching neither is stale.
func currentFigures(files int) ([]int, error) {
	body, err := os.ReadFile(filepath.Join("..", "decompiler", "testdata", "coverage_report.md"))
	if err != nil {
		return nil, err
	}
	m := reportTotals.FindSubmatch(body)
	if m == nil {
		return nil, errNoTotals
	}
	manifests, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return nil, err
	}
	if got, err := strconv.Atoi(string(m[2])); err != nil || got != files {
		return nil, errStaleReport
	}
	return []int{files, manifests}, nil
}

var (
	errNoTotals    = errors.New("the coverage report states no totals, so this guard has half its answer")
	errStaleReport = errors.New("the coverage report disagrees with the embedded corpus; run the decompiler coverage test")
)

// How far a figure may sit from a corpus word and still be read as its count.
const proseWindow = 40

func TestProseQuotesTheCorpusCount(t *testing.T) {
	entries, err := List()
	if err != nil {
		t.Fatal(err)
	}
	want, err := currentFigures(len(entries))
	if err != nil {
		t.Fatal(err)
	}

	labels := make([]string, 0, len(proseRepos))
	for label := range proseRepos {
		labels = append(labels, label)
	}
	sort.Strings(labels)

	scanned := 0
	for _, label := range labels {
		root := proseRepos[label]
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		scanned++
		if err := walkProse(t, label, root, want); err != nil {
			t.Fatal(err)
		}
	}
	if scanned == 0 {
		t.Fatal("nothing to scan, so this guard is proving nothing")
	}
}

func walkProse(t *testing.T, label, root string, want []int) error {
	return filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// The root is named ".." for this repo, so only its children are judged.
			if path != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		switch filepath.Ext(path) {
		case ".md", ".mdx", ".astro":
		default:
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := label + "/" + filepath.ToSlash(rel)
		if _, old := proseHistory[name]; old {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines := strings.Split(string(body), "\n")
		for _, stale := range staleFigures(lines, want) {
			for _, n := range figureLines(lines, stale) {
				t.Errorf("%s:%d says %d, the corpus holds %d files in %d manifests: %s",
					name, n+1, stale, want[0], want[1], strings.TrimSpace(lines[n]))
			}
		}
		return nil
	})
}

// staleFigures returns the counts this file gets wrong. A number only qualifies
// if it sits beside a corpus word somewhere in the file, which is what keeps a
// port number or an HTTP status out of it.
func staleFigures(lines []string, want []int) []int {
	seen := map[int]bool{}
	var stale []int
	for _, line := range lines {
		words := corpusWord.FindAllStringIndex(line, -1)
		if len(words) == 0 {
			continue
		}
		// "405 nodes: 197 typed, 208 passthrough" counts several things, correctly.
		if statesCount(line, want) {
			continue
		}
		for _, fig := range countFigure.FindAllStringIndex(line, -1) {
			if !nearAny(fig, words) {
				continue
			}
			if inSrcRef(line, fig) {
				continue
			}
			got, err := strconv.Atoi(line[fig[0]:fig[1]])
			if err != nil || current(got, want) || seen[got] {
				continue
			}
			seen[got] = true
			stale = append(stale, got)
		}
	}
	sort.Ints(stale)
	return stale
}

// statesCount reports whether the line already gives the corpus figure correctly.
func statesCount(line string, want []int) bool {
	for _, fig := range countFigure.FindAllStringIndex(line, -1) {
		for _, w := range want {
			if line[fig[0]:fig[1]] == strconv.Itoa(w) {
				return true
			}
		}
	}
	return false
}

// figureLines finds every line repeating a value. Prose names the count once
// beside the word "corpus" and then repeats it in sentences that never do.
func figureLines(lines []string, value int) []int {
	text := strconv.Itoa(value)
	var found []int
	for n, line := range lines {
		for _, fig := range countFigure.FindAllStringIndex(line, -1) {
			if line[fig[0]:fig[1]] == text {
				found = append(found, n)
				break
			}
		}
	}
	return found
}

func current(got int, want []int) bool {
	for _, w := range want {
		if got == w {
			return true
		}
	}
	return false
}

// inSrcRef reports whether a figure is the line number half of a file:line.
func inSrcRef(line string, fig []int) bool {
	for _, re := range []*regexp.Regexp{srcRef, lineRef} {
		for _, r := range re.FindAllStringIndex(line, -1) {
			if fig[0] >= r[0] && fig[1] <= r[1] {
				return true
			}
		}
	}
	return false
}

func nearAny(fig []int, words [][]int) bool {
	for _, w := range words {
		gap := fig[0] - w[1]
		if w[0] > fig[1] {
			gap = w[0] - fig[1]
		}
		if gap >= 0 && gap <= proseWindow {
			return true
		}
	}
	return false
}

// test-results holds Playwright's error-context.md, which quotes the source it
// failed in. Without it, one red e2e run fails the next `make check` on prose
// nobody wrote.
func skipDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "dist" || name == "result" ||
		name == "test-results"
}
