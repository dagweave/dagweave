// A string the run view writes may not name a plan or a tier: the ceiling in the wait line is
// QuotaConcurrentRuns, which only a superadmin moves. This reads the view's own copy, not the messages the server sends it to render,
// and strips comments first, since code that explains where a number comes from reaches nobody. It
// lives in api/ because api/ owns the wait and refusal tokens the view words, and
// client_routes_test.go already reads web/src.
package api

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The files that word a run's wait, keyed to the table that must still be in each.
var runViewCopyFiles = map[string]string{
	"../web/src/RunViewer.tsx":        "QUEUE_CLUSTER_REASON",
	"../web/src/ClusterRankModal.tsx": "UNAVAILABLE_REASON",
}

var runViewPriceWord = regexp.MustCompile(`(?i)\b(plans?|tiers?|quotas?|allowances?)\b`)

var (
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`(?m)(^|[ \t])//[^\n]*`)
)

// The strings that may say it, each because the reader can act on what it says. None do today.
var runViewCopyWaivers = map[string]string{}

func TestRunViewWordsNoPlanOrTier(t *testing.T) {
	paths := make([]string, 0, len(runViewCopyFiles))
	for path := range runViewCopyFiles {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	used := map[string]bool{}
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if anchor := runViewCopyFiles[path]; !strings.Contains(string(body), anchor) {
			t.Fatalf("%s no longer holds %s, so this guard is watching a file the copy has left", path, anchor)
		}
		for n, line := range strings.Split(stripComments(string(body)), "\n") {
			word := runViewPriceWord.FindString(line)
			if word == "" || waived(line, used) {
				continue
			}
			t.Errorf("%s:%d says %q, but the ceiling it words is an admin setting, not a plan: %s",
				path, n+1, word, strings.TrimSpace(line))
		}
	}

	for text, why := range runViewCopyWaivers {
		if !used[text] {
			t.Errorf("nothing in the run view says %q any more, so the waiver for it (%s) has stopped describing the app", text, why)
		}
	}
}

// stripComments blanks what only a reader of the source sees, line numbers intact.
func stripComments(src string) string {
	src = blockComment.ReplaceAllStringFunc(src, func(m string) string {
		return strings.Repeat("\n", strings.Count(m, "\n"))
	})
	return lineComment.ReplaceAllString(src, "")
}

func waived(line string, used map[string]bool) bool {
	hit := false
	for text := range runViewCopyWaivers {
		if strings.Contains(line, text) {
			used[text] = true
			hit = true
		}
	}
	return hit
}
