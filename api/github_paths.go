// Path filtering for a push github trigger: the "don't run this if the push only
// touched docs/" that a GitHub Actions workflow spells in three lines.
//
// Two rules carry the design: the include and exclude lists compose per file and
// not per list, and a payload that cannot prove what a push touched runs the
// workflow instead of skipping it.

package api

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/dagweave/dagweave/store"
)

// githubPushCommitCap is where GitHub stops filling commits[] in a push payload.
// At or above it the file lists describe some of the push and nothing says which
// part, so the evidence is not good enough to skip on.
const githubPushCommitCap = 20

// maxPathGlobs bounds one trigger's filter, which is compiled again on every delivery.
const maxPathGlobs = 32

// maxPathGlobLen bounds one glob, for the same reason.
const maxPathGlobLen = 256

var errTooManyPathGlobs = fmt.Errorf("a trigger can have at most %d path patterns, counting both paths and ignored paths", maxPathGlobs)

var errBlankPathGlob = errors.New("a path pattern can't be blank")

var errPathGlobTooLong = fmt.Errorf("a path pattern can be at most %d characters", maxPathGlobLen)

// githubPushCommit is the per-commit file list a push payload carries. Before
// this existed json.Unmarshal read the ref and threw these three away, which is
// the first of the four layers this needed.
type githubPushCommit struct {
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
}

// githubPushFiles is what one delivery proved about the files a push touched.
// Complete is false when the payload cannot answer the question, and every caller
// reads that as "run it".
type githubPushFiles struct {
	Paths    []string
	Complete bool
}

// pushFiles reads the file evidence out of a decoded push payload. It is
// incomplete when GitHub truncated commits[], and equally when the payload names
// no file at all. A branch creation arrives that way, and so does a merge in some
// payloads, and neither is evidence that nothing changed.
func pushFiles(commits []githubPushCommit) githubPushFiles {
	seen := map[string]bool{}
	paths := []string{}
	for _, c := range commits {
		for _, list := range [][]string{c.Added, c.Modified, c.Removed} {
			for _, p := range list {
				if p == "" || seen[p] {
					continue
				}
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	return githubPushFiles{
		Paths:    paths,
		Complete: len(commits) < githubPushCommitCap && len(paths) > 0,
	}
}

// newPathFilter cleans and checks a filter posted by a client. Every glob is
// trimmed and a blank one is refused and not dropped: a list that loses an entry
// silently would make a filter match differently than the user wrote it.
func newPathFilter(include, exclude []string) (store.GitPathFilter, error) {
	var f store.GitPathFilter
	var err error
	if f.Include, err = cleanGlobs(include); err != nil {
		return store.GitPathFilter{}, err
	}
	if f.Exclude, err = cleanGlobs(exclude); err != nil {
		return store.GitPathFilter{}, err
	}
	if len(f.Include)+len(f.Exclude) > maxPathGlobs {
		return store.GitPathFilter{}, errTooManyPathGlobs
	}
	if _, err := compilePathFilter(f); err != nil {
		return store.GitPathFilter{}, err
	}
	return f, nil
}

func cleanGlobs(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	for _, g := range in {
		g = strings.TrimSpace(g)
		if g == "" {
			return nil, errBlankPathGlob
		}
		if len(g) > maxPathGlobLen {
			return nil, errPathGlobTooLong
		}
		out = append(out, g)
	}
	return out, nil
}

// pathMatcher is a compiled GitPathFilter.
type pathMatcher struct{ include, exclude []*regexp.Regexp }

func compilePathFilter(f store.GitPathFilter) (pathMatcher, error) {
	var m pathMatcher
	var err error
	if m.include, err = compileGlobs(f.Include); err != nil {
		return pathMatcher{}, err
	}
	if m.exclude, err = compileGlobs(f.Exclude); err != nil {
		return pathMatcher{}, err
	}
	return m, nil
}

func compileGlobs(globs []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(globs))
	for _, g := range globs {
		re, err := compilePathGlob(g)
		if err != nil {
			return nil, fmt.Errorf("path glob %q: %w", g, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// compilePathGlob translates one glob into an anchored regexp: "**" matches any
// run of characters including "/", "*" and "?" stop at a "/", everything else is
// literal. That is the syntax Actions' own paths filter uses, so a list copied off
// a workflow file means here what it meant there. It is a regexp and not a
// hand-rolled matcher because RE2 cannot backtrack, and the string being matched
// is a file name somebody else chose.
func compilePathGlob(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	rs := []rune(glob)
	for i := 0; i < len(rs); {
		switch {
		case rs[i] == '*' && i+1 < len(rs) && rs[i+1] == '*':
			b.WriteString(".*")
			i += 2
		case rs[i] == '*':
			b.WriteString("[^/]*")
			i++
		case rs[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			b.WriteString(regexp.QuoteMeta(string(rs[i])))
			i++
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// counts reports whether one changed file passes the filter. The two lists meet
// here, per file: include empty or matching, and exclude not matching. Actions
// refuses a workflow that sets both; one rule at this level lets both stand and
// leaves nothing to guess about the interaction.
func (m pathMatcher) counts(file string) bool {
	if len(m.include) > 0 && !matchesAny(m.include, file) {
		return false
	}
	return !matchesAny(m.exclude, file)
}

func matchesAny(res []*regexp.Regexp, file string) bool {
	for _, re := range res {
		if re.MatchString(file) {
			return true
		}
	}
	return false
}

// pathFilterSkips reports whether t's filter says this push touched nothing it
// cares about. Every uncertainty answers false, which means run: a skip on
// evidence that never arrived is a gate reported as passed when it did not run,
// which is the thing the filter must not become.
func pathFilterSkips(t store.Trigger, files githubPushFiles) bool {
	if t.GitPaths.Empty() || !files.Complete {
		return false
	}
	m, err := compilePathFilter(t.GitPaths)
	if err != nil {
		return false
	}
	for _, p := range files.Paths {
		if m.counts(p) {
			return false
		}
	}
	return true
}
