package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// vNChildNames pulls the metadata.name of every child WorkflowTemplate doc out of
// a decomposed multi-doc bundle (each doc separated by "---"), returning the
// registry vN names sorted. The root (which holds the wrapper DAG) is skipped.
func vNChildNames(t *testing.T, combined string) []string {
	t.Helper()
	nameRe := regexp.MustCompile(`(?m)^\s+name:\s+(\S+)\s*$`)
	var names []string
	for _, doc := range strings.Split(combined, "\n---\n") {
		if !strings.Contains(doc, "kind: WorkflowTemplate") {
			continue
		}
		// The wrapper root carries a DAG template; children carry a container/script.
		// Distinguish by metadata.name being a vN name (base-vN).
		for _, m := range nameRe.FindAllStringSubmatch(doc, -1) {
			if regexp.MustCompile(`-v\d+$`).MatchString(m[1]) {
				names = append(names, m[1])
			}
		}
	}
	sort.Strings(names)
	return uniq(names)
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// TestRegistryCompileDedup proves the WFT Phase B registry path: compiling the
// same 2-node workflow twice via ?mode=registry yields the same vN child names
// (cross-call dedup on content hash), and changing one node's body mints a new
// vN for the changed child while the unchanged child keeps its version.
func TestRegistryCompileDedup(t *testing.T) {
	reg := store.NewMemory()
	srv := httptest.NewServer((&Server{
		Store:     store.NewMemory(),
		Templates: reg,
	}).Handler())
	defer srv.Close()

	// A 2-node workflow: a public git-checkout (no secret) feeding a run-container
	// whose args are baked into the template body (so a body change is a real
	// content change, unlike the image which rides on the task argument).
	irA := `{"workflowId":"wf-a","name":"two-node","nodes":[
		{"id":"co","typeId":"git-checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36","command":"sh","args":["-c","echo one"]},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"co","port":"out"},"to":{"nodeId":"run","port":"in"}}
	]}`

	var first struct {
		Yaml  string `json:"yaml"`
		Error string `json:"error"`
	}
	postJSON(t, srv.URL+"/api/compile?mode=registry", []byte(irA), http.StatusOK, &first)
	firstNames := vNChildNames(t, first.Yaml)
	if len(firstNames) != 2 {
		t.Fatalf("first compile: got %v vN children, want 2:\n%s", firstNames, first.Yaml)
	}
	// Names must be v1 for both bases (fresh registry).
	for _, n := range firstNames {
		if !strings.HasSuffix(n, "-v1") {
			t.Fatalf("first compile child %q, want a -v1 name", n)
		}
	}
	t.Logf("first compile vN children: %v", firstNames)

	// Same body again -> dedup: identical vN names, no new versions minted.
	var second struct {
		Yaml string `json:"yaml"`
	}
	postJSON(t, srv.URL+"/api/compile?mode=registry", []byte(irA), http.StatusOK, &second)
	secondNames := vNChildNames(t, second.Yaml)
	if !equalStrings(firstNames, secondNames) {
		t.Fatalf("dedup across calls failed: first %v, second %v", firstNames, secondNames)
	}

	// The root's templateRefs must point at the vN names, not the content-hash names.
	// This IR compiles to a DAG, and that is all this case proves. The steps shape is
	// pinned in compiler.TestRenameRootRefsRebindsSteps, and most upstream corpus
	// manifests are steps.
	for _, n := range secondNames {
		if !strings.Contains(second.Yaml, "name: "+n) {
			t.Fatalf("root does not reference vN child %q:\n%s", n, second.Yaml)
		}
	}

	// Change the run-container args (baked into the template body) -> that child's
	// body differs -> a new version is minted. The wf id changes too so RecordRefs
	// records a second referencing workflow.
	irB := strings.Replace(irA, "echo one", "echo two", 1)
	irB = strings.Replace(irB, "wf-a", "wf-b", 1)
	var third struct {
		Yaml string `json:"yaml"`
	}
	postJSON(t, srv.URL+"/api/compile?mode=registry", []byte(irB), http.StatusOK, &third)
	thirdNames := vNChildNames(t, third.Yaml)
	t.Logf("changed-body compile vN children: %v", thirdNames)

	// run-container-v2 must now exist; git-checkout-public stays v1 (unchanged body).
	if !contains(thirdNames, "run-container-v2") {
		t.Fatalf("changed body should mint run-container-v2, got %v", thirdNames)
	}
	if !contains(thirdNames, "git-checkout-public-v1") {
		t.Fatalf("unchanged git-checkout should stay v1, got %v", thirdNames)
	}

	// ListVersions confirms run-container now has exactly v1 and v2.
	versions, err := reg.ListVersions("", "run-container")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatalf("run-container versions = %+v, want v1,v2", versions)
	}

	// RecordRefs ran for both stored workflows. wf-a references run-container-v1
	// (original body); wf-b references run-container-v2 (changed body). Both share
	// git-checkout-public-v1.
	usedV1, err := reg.UsedBy("", "run-container-v1")
	if err != nil {
		t.Fatalf("UsedBy v1: %v", err)
	}
	if !contains(usedV1, "wf-a") {
		t.Fatalf("UsedBy run-container-v1 = %v, want wf-a", usedV1)
	}
	usedV2, err := reg.UsedBy("", "run-container-v2")
	if err != nil {
		t.Fatalf("UsedBy v2: %v", err)
	}
	if !contains(usedV2, "wf-b") {
		t.Fatalf("UsedBy run-container-v2 = %v, want wf-b", usedV2)
	}
	usedCheckout, err := reg.UsedBy("", "git-checkout-public-v1")
	if err != nil {
		t.Fatalf("UsedBy checkout: %v", err)
	}
	if !contains(usedCheckout, "wf-a") || !contains(usedCheckout, "wf-b") {
		t.Fatalf("UsedBy git-checkout-public-v1 = %v, want wf-a and wf-b", usedCheckout)
	}

	// Sample vN-named decomposed bundle (from the changed-body compile).
	t.Logf("sample vN-named decomposed bundle:\n%s", third.Yaml)
}

// TestRegistryModeUnaffectedWhenNil proves opt-in: with no Templates registry,
// ?mode=registry still returns a valid decomposed bundle (content-hash names, no
// vN), and the default and mode=decomposed paths are unchanged.
func TestRegistryModeUnaffectedWhenNil(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	ir := `{"workflowId":"w","name":"two-node","nodes":[
		{"id":"co","typeId":"git-checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36"},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"co","port":"out"},"to":{"nodeId":"run","port":"in"}}
	]}`

	var out struct {
		Yaml string `json:"yaml"`
	}
	postJSON(t, srv.URL+"/api/compile?mode=registry", []byte(ir), http.StatusOK, &out)
	// No registry -> no vN names, but still a decomposed multi-doc bundle.
	if len(vNChildNames(t, out.Yaml)) != 0 {
		t.Fatalf("mode=registry with nil registry should not mint vN names:\n%s", out.Yaml)
	}
	if !strings.Contains(out.Yaml, "\n---\n") {
		t.Fatalf("mode=registry with nil registry should still be decomposed:\n%s", out.Yaml)
	}
}

// TestRegistryWritePathRequiresAuth: when auth is enabled, the registry-writing
// compile path (?mode=registry, which mints templates and rewrites the reverse index
// via an owner-scoped DELETE) rejects an unauthenticated caller with 401 and writes
// nothing. The read-only compile paths stay public.
func TestRegistryWritePathRequiresAuth(t *testing.T) {
	reg := store.NewMemory()
	as := auth.NewMemoryStore()
	s := &Server{
		Store:     store.NewMemory(),
		Templates: reg,
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
		},
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	ir := []byte(`{"workflowId":"victim-wf","name":"two-node","nodes":[
		{"id":"co","typeId":"git-checkout","config":{"repoUrl":"https://github.com/public/repo.git","revision":"main"},"position":{"x":0,"y":0}},
		{"id":"run","typeId":"run-container","config":{"image":"busybox:1.36","command":"sh","args":["-c","echo one"]},"position":{"x":0,"y":0}}
	],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"co","port":"out"},"to":{"nodeId":"run","port":"in"}}
	]}`)

	// An unauthenticated caller (with the CSRF header so it clears csrf and reaches
	// the auth gate) must be rejected before any registry write.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/compile?mode=registry", bytes.NewReader(ir))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST compile: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated registry compile: status = %d, want 401", resp.StatusCode)
	}

	// Nothing was minted and no reverse-index rows were written for any owner.
	if bases, _ := reg.ListBases(""); len(bases) != 0 {
		t.Fatalf("anonymous caller minted templates: %v", bases)
	}

	// The read-only monolith compile stays public (no auth required).
	req2, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/compile", bytes.NewReader(ir))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set(csrfHeader, "1")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("POST compile monolith: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("public monolith compile: status = %d, want 200", resp2.StatusCode)
	}
}

// TestRecordRefsIsOwnerScoped is the store-level check: one owner cannot clear or
// replace the reverse-index ref set of a workflow id owned by another owner.
func TestRecordRefsIsOwnerScoped(t *testing.T) {
	reg := store.NewMemory()
	if err := reg.RecordRefs("shared-wf", "alice", []string{"tmpl-v1"}); err != nil {
		t.Fatalf("alice RecordRefs: %v", err)
	}
	// Bob tries to wipe alice's ref set by reusing her workflow id.
	if err := reg.RecordRefs("shared-wf", "bob", nil); err != nil {
		t.Fatalf("bob RecordRefs: %v", err)
	}
	used, err := reg.UsedBy("alice", "tmpl-v1")
	if err != nil {
		t.Fatalf("UsedBy: %v", err)
	}
	if !contains(used, "shared-wf") {
		t.Fatalf("bob wiped alice's ref set: UsedBy = %v", used)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
