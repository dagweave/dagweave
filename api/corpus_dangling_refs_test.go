package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/decompiler"
)

// Every upstream manifest through the registry export, asserting the bundle only
// names generated templates it also writes. Running it over the corpus rather than
// one file catches the case nobody thought of. It decompiles in process and uses an in-memory
// registry, so it needs no network and writes nothing.
//
// Two shapes count as generated and must be satisfied: a minted base-vN, and the
// content-hash name a typed leaf wears before the registry renames it. A ref still
// wearing the hash after export is the steps bug. Everything else is a human-named
// external template the user applies separately, which several of Argo's own
// examples do, and passing those through untouched is correct.
func TestCorpusRegistryExportNamesOnlyWhatItWrites(t *testing.T) {
	dir := "../corpus/upstream"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("corpus: %v", err)
	}
	metaName := regexp.MustCompile(`(?m)^metadata:\n(?:\s+\S.*\n)*?\s+name:\s*(\S+)`)
	generated := regexp.MustCompile(`(-v\d+|-[0-9a-f]{12})$`)
	checked, dangling := 0, 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		wf, err := decompiler.Decompile(raw)
		if err != nil {
			continue // a manifest the editor does not model is a different question
		}
		ir, err := json.Marshal(wf)
		if err != nil {
			continue
		}
		s, as, _, editor := compileRegistryServer(t)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/compile?mode=registry", strings.NewReader(string(ir)))
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sessionFor(t, s, as, editor.ID)})
		s.requireAuth(s.compile)(w, r)
		if w.Code != http.StatusOK {
			continue
		}
		var env struct {
			YAML string `json:"yaml"`
		}
		if json.Unmarshal(w.Body.Bytes(), &env) != nil {
			continue
		}
		checked++
		kids := map[string]bool{}
		for _, doc := range strings.Split(env.YAML, "\n---\n") {
			if strings.Contains(doc, "kind: WorkflowTemplate") {
				if m := metaName.FindStringSubmatch(doc); m != nil {
					kids[m[1]] = true
				}
			}
		}
		// Templates defined inside a document satisfy an onExit, which names a
		// template rather than a document. Collect those too.
		local := map[string]bool{}
		for _, m := range regexp.MustCompile(`(?m)^\s+-?\s*name:\s*(\S+)`).FindAllStringSubmatch(env.YAML, -1) {
			local[m[1]] = true
		}
		inRef := false
		for _, line := range strings.Split(env.YAML, "\n") {
			ln := strings.TrimSpace(line)
			if strings.HasPrefix(ln, "templateRef:") {
				inRef = true
				continue
			}
			if inRef && strings.HasPrefix(ln, "name:") {
				ref := strings.TrimSpace(strings.TrimPrefix(ln, "name:"))
				if generated.MatchString(ref) && !kids[ref] {
					t.Errorf("%s: root references generated %q, which the bundle does not write", e.Name(), ref)
					dangling++
				}
				inRef = false
				continue
			}
			// onExit names a template, and it broke the same way templateRefs did.
			if strings.HasPrefix(ln, "onExit:") {
				ref := strings.TrimSpace(strings.TrimPrefix(ln, "onExit:"))
				if local[ref] || kids[ref] {
					continue
				}
				// An unrebound onExit keeps the SOURCE name, so it looks exactly like a
				// legitimate external template. What gives it away is the bundle having
				// minted that very name: if a child is called ref-vN, the ref should have
				// followed it there and did not.
				for k := range kids {
					if minted := regexp.MustCompile(`^` + regexp.QuoteMeta(ref) + `-v\d+$`); minted.MatchString(k) {
						t.Errorf("%s: onExit names %q while the bundle writes %q", e.Name(), ref, k)
						dangling++
						break
					}
				}
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d manifests exported; the sweep proves nothing at that size", checked)
	}
	t.Logf("exported %d manifests, %d dangling references", checked, dangling)
}
