package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The whole export path for a steps workflow, which is what Publish runs:
// resolveRegistry mints each child under a vN name, RenameChildren rewrites the
// bundle, and the root's templateRefs have to follow. If they do not, the bundle
// names templates nobody wrote and kubectl apply fails with
// "workflowtemplate ... not found". The unit half lives in
// compiler.TestRenameRootRefsRebindsSteps; this is the integration a user
// actually takes. It runs on an in-memory registry, so it writes nothing anywhere.
func TestRegistryExportOfStepsHasNoDanglingRefs(t *testing.T) {
	ir := []byte(stepsIR)
	s, as, _, editor := compileRegistryServer(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/compile?mode=registry", strings.NewReader(string(ir)))
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sessionFor(t, s, as, editor.ID)})
	s.requireAuth(s.compile)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("compile?mode=registry = %d: %s", w.Code, w.Body.String())
	}
	var env struct {
		YAML string `json:"yaml"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("envelope: %v", err)
	}

	kids := map[string]bool{}
	nameRe := regexp.MustCompile(`metadata:\s*\n\s+name:\s*(\S+)`)
	for _, doc := range strings.Split(env.YAML, "\n---\n") {
		if strings.Contains(doc, "kind: WorkflowTemplate") {
			if m := nameRe.FindStringSubmatch(doc); m != nil {
				kids[m[1]] = true
			}
		}
	}
	var dangling []string
	inRef := false
	for _, line := range strings.Split(env.YAML, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "templateRef:") {
			inRef = true
			continue
		}
		if inRef && strings.HasPrefix(s, "name:") {
			ref := strings.TrimSpace(strings.TrimPrefix(s, "name:"))
			if !kids[ref] {
				dangling = append(dangling, ref)
			}
			inRef = false
		}
	}
	sort.Strings(dangling)
	if len(dangling) > 0 {
		t.Errorf("root references %v, but the bundle only writes %v", dangling, keysSorted(kids))
	}
	if len(kids) == 0 {
		t.Fatal("no child WorkflowTemplates emitted; the case proves nothing")
	}
}

func keysSorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// stepsIR is coinflip decompiled: a steps graph, the shape that needs the rename.
const stepsIR = `{"workflowId":"coinflip","name":"","generateName":"coinflip-","settings":{"annotations":{"workflows.argoproj.io/description":"This is an example of coin flip defined as a sequence of conditional steps.\\\n"}},"nodes":[{"id":"flip-coin","typeId":"script","config":{"image":"python:alpine3.6","command":["python"],"source":"import random\nresult = \"heads\" if random.randint(0,1) == 0 else \"tails\"\nprint(result)\n","script":{"name":"","image":"python:alpine3.6","command":["python"],"resources":{},"source":"import random\nresult = \"heads\" if random.randint(0,1) == 0 else \"tails\"\nprint(result)\n"}},"sourceTemplate":"flip-coin","position":{"x":160,"y":0}},{"id":"heads","typeId":"container","config":{"image":"alpine:3.6","command":["sh","-c"],"args":["echo \"it was heads\""],"container":{"name":"","image":"alpine:3.6","command":["sh","-c"],"args":["echo \"it was heads\""],"resources":{}}},"sourceTemplate":"heads","when":"{{tasks.flip-coin.outputs.result}} == heads","position":{"x":0,"y":180}},{"id":"tails","typeId":"container","config":{"image":"alpine:3.6","command":["sh","-c"],"args":["echo \"it was tails\""],"container":{"name":"","image":"alpine:3.6","command":["sh","-c"],"args":["echo \"it was tails\""],"resources":{}}},"sourceTemplate":"tails","when":"{{tasks.flip-coin.outputs.result}} == tails","position":{"x":320,"y":180}}],"edges":[{"id":"e1","kind":"control","from":{"nodeId":"flip-coin","port":"run-after"},"to":{"nodeId":"heads","port":"run-after"}},{"id":"e2","kind":"control","from":{"nodeId":"flip-coin","port":"run-after"},"to":{"nodeId":"tails","port":"run-after"}}],"kind":"Workflow","entrypoint":"coinflip","entrypointShape":"steps"}`
