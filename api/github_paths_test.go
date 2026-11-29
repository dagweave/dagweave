package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The glob syntax is Actions', so a list pasted off a workflow file has to mean
// there what it means here: ** crosses a slash and * does not.
func TestPathGlobSyntaxMatchesActions(t *testing.T) {
	cases := []struct {
		glob, file string
		want       bool
	}{
		{"docs/**", "docs/adr/0233.md", true},
		{"docs/**", "docs/README.md", true},
		{"docs/**", "internal/docs/x.md", false},
		{"**.md", "README.md", true},
		{"**.md", "docs/adr/0233.md", true},
		{"**.md", "docs/adr/0233.markdown", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/README.md", false},
		{".beads/**", ".beads/issues.jsonl", true},
		{"src/**/*.go", "src/api/http/server.go", true},
		{"src/**/*.go", "src/server.go", false},
		{"cmd/?/main.go", "cmd/a/main.go", true},
		{"cmd/?/main.go", "cmd/ab/main.go", false},
		// A dot is a literal, not "any character".
		{"a.go", "axgo", false},
	}
	for _, c := range cases {
		re, err := compilePathGlob(c.glob)
		if err != nil {
			t.Fatalf("compile %q: %v", c.glob, err)
		}
		if got := re.MatchString(c.file); got != c.want {
			t.Errorf("%q matches %q = %v, want %v", c.glob, c.file, got, c.want)
		}
	}
}

// The two lists compose per file: exclude wins on the file, and neither list has to be
// dropped to use the other.
func TestPathFilterComposesPerFile(t *testing.T) {
	cases := []struct {
		name             string
		include, exclude []string
		files            []string
		wantSkip         bool
	}{
		{
			name:     "a docs-only push against an exclude list",
			exclude:  []string{"docs/**", "**.md", ".beads/**"},
			files:    []string{"docs/adr/0233.md", "README.md", ".beads/issues.jsonl"},
			wantSkip: true,
		},
		{
			name:     "one code file in the same push is enough to run",
			exclude:  []string{"docs/**", "**.md"},
			files:    []string{"docs/adr/0233.md", "api/triggers.go"},
			wantSkip: false,
		},
		{
			name:     "a monorepo service names what it cares about",
			include:  []string{"services/api/**"},
			files:    []string{"services/web/page.tsx"},
			wantSkip: true,
		},
		{
			name:     "and runs when its own path moves",
			include:  []string{"services/api/**"},
			files:    []string{"services/api/main.go"},
			wantSkip: false,
		},
		{
			name:     "exclude wins over include on the same file",
			include:  []string{"services/api/**"},
			exclude:  []string{"**.md"},
			files:    []string{"services/api/README.md"},
			wantSkip: true,
		},
		{
			name:     "and the include still admits the rest",
			include:  []string{"services/api/**"},
			exclude:  []string{"**.md"},
			files:    []string{"services/api/README.md", "services/api/main.go"},
			wantSkip: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := store.Trigger{GitPaths: store.GitPathFilter{Include: c.include, Exclude: c.exclude}}
			files := githubPushFiles{Paths: c.files, Complete: true}
			if got := pathFilterSkips(tr, files); got != c.wantSkip {
				t.Fatalf("skip = %v, want %v", got, c.wantSkip)
			}
		})
	}
}

// A trigger with no filter still fires on every push.
func TestNoPathFilterNeverSkips(t *testing.T) {
	files := githubPushFiles{Paths: []string{"docs/adr/0233.md"}, Complete: true}
	if pathFilterSkips(store.Trigger{}, files) {
		t.Fatal("a trigger with no filter must fire on every push it matches")
	}
}

// GitHub stops at 20 commits, and the payload does not say so. Skipping there
// would be a gate reported as passed that never ran, so the answer is to run.
func TestTruncatedPushRunsRatherThanSkips(t *testing.T) {
	docs := func(n int) []githubPushCommit {
		out := make([]githubPushCommit, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, githubPushCommit{Modified: []string{fmt.Sprintf("docs/adr/%04d.md", i)}})
		}
		return out
	}
	tr := store.Trigger{GitPaths: store.GitPathFilter{Exclude: []string{"docs/**"}}}

	nineteen := pushFiles(docs(19))
	if !nineteen.Complete {
		t.Fatal("19 commits is under the cap and is complete evidence")
	}
	if !pathFilterSkips(tr, nineteen) {
		t.Fatal("19 docs-only commits are a docs-only push and must skip")
	}

	twenty := pushFiles(docs(githubPushCommitCap))
	if twenty.Complete {
		t.Fatal("at the cap the payload cannot prove what the push touched")
	}
	if pathFilterSkips(tr, twenty) {
		t.Fatal("a push at the truncation cap must run, not skip on evidence that may be short")
	}
}

// A branch creation and (in some payloads) a merge name no files at all. That is
// not proof nothing changed, so it runs.
func TestPushNamingNoFilesRuns(t *testing.T) {
	tr := store.Trigger{GitPaths: store.GitPathFilter{Exclude: []string{"docs/**"}}}
	for _, commits := range [][]githubPushCommit{nil, {{}}, {{Added: []string{""}}}} {
		files := pushFiles(commits)
		if files.Complete {
			t.Fatalf("%d commits naming no file cannot be complete evidence", len(commits))
		}
		if pathFilterSkips(tr, files) {
			t.Fatal("a push whose payload names no file must run")
		}
	}
}

// added, modified and removed are all changes, and a file in two commits is one path.
func TestPushFilesUnionsTheThreeListsAndDedupes(t *testing.T) {
	files := pushFiles([]githubPushCommit{
		{Added: []string{"a.go"}, Modified: []string{"b.go"}, Removed: []string{"c.go"}},
		{Modified: []string{"a.go"}},
	})
	if len(files.Paths) != 3 {
		t.Fatalf("paths = %v, want a.go b.go c.go once each", files.Paths)
	}
}

// A filter the API would not accept is refused where it is posted, not stored and silently
// ignored.
func TestNewPathFilterRefusesWhatItCannotHonour(t *testing.T) {
	if _, err := newPathFilter([]string{"docs/**", "  "}, nil); err == nil {
		t.Fatal("a blank glob must be refused, not dropped")
	}
	if _, err := newPathFilter(nil, []string{strings.Repeat("x", maxPathGlobLen+1)}); err == nil {
		t.Fatal("an over-long glob must be refused")
	}
	many := make([]string, maxPathGlobs+1)
	for i := range many {
		many[i] = fmt.Sprintf("dir%d/**", i)
	}
	if _, err := newPathFilter(many, nil); err == nil {
		t.Fatal("a filter over the glob cap must be refused")
	}
	f, err := newPathFilter([]string{" docs/** "}, nil)
	if err != nil {
		t.Fatalf("a good filter: %v", err)
	}
	if len(f.Include) != 1 || f.Include[0] != "docs/**" {
		t.Fatalf("include = %v, want the trimmed glob", f.Include)
	}
}
