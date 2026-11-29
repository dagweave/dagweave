package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// registryCompileT posts a canvas IR at the versioned-export path and hands back
// the status and body without failing, for the cases where a refusal is the thing
// being asserted.
func registryCompileT(t *testing.T, srvURL, ir string) (int, string) {
	t.Helper()
	resp, err := http.Post(srvURL+"/api/compile?mode=registry", "application/json", strings.NewReader(ir))
	if err != nil {
		t.Fatalf("POST /api/compile?mode=registry: %v", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

// twoRawNodeIR is a two-node canvas of verbatim Argo templates named a and b. A
// raw node's template name becomes its child WorkflowTemplate's name, which is
// the name resolveRegistry takes a base off. The two bodies are the same
// container: ChildContentHash blanks the name, so twins that a cap cuts to one
// base also hash the same and resolve to a single vN name.
func twoRawNodeIR(wfID, a, b string) string {
	node := `{"id":%q,"typeId":"raw-template","raw":{"name":%q,"container":{"image":"busybox:1.36","command":["sh","-c","echo deploy"]}},"position":{"x":0,"y":0}}`
	return fmt.Sprintf(`{"workflowId":%q,"name":"two-clusters","nodes":[`+node+`,`+node+`],"edges":[
		{"id":"e1","kind":"control","from":{"nodeId":"n-a","port":"out"},"to":{"nodeId":"n-b","port":"in"}}
	]}`, wfID, "n-a", a, "n-b", b)
}

// TestVersionedExportRefusesANodeTemplateThatCannotCarryItsVersionInALabel is the
// cap on the second mint. resolveRegistry versions a child under a base taken off
// the node's own template name, which the author controls and nothing measured, so
// a long node name wrote a base-vN over 63 characters into the exported bundle and
// from there into the user's repo. Applied on Argo 4.1, that run reports no status
// at all. The number is publishTemplate's, because both mint into one registry
// under one -vN scheme.
func TestVersionedExportRefusesANodeTemplateThatCannotCarryItsVersionInALabel(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: mem}).Handler())
	defer srv.Close()

	// Neither "z" nor "y" is a hex digit, so ChildBase cannot read either name as a content hash.
	atLimit := strings.Repeat("z", maxTemplateBase)
	overLimit := strings.Repeat("y", maxTemplateBase+1)

	// Exactly at the limit still exports: the cap refuses what cannot fit, nothing else.
	code, body := registryCompileT(t, srv.URL, twoRawNodeIR("wf-at-limit", atLimit, "sibling-that-fits"))
	if code != http.StatusOK {
		t.Fatalf("a %d-character node template returned %d, want 200: the cap must refuse only what cannot fit "+
			"in a label at every version: %s", len(atLimit), code, body)
	}
	vs, err := mem.ListVersions(store.GlobalOwner, atLimit)
	if err != nil || len(vs) != 1 {
		t.Fatalf("a %d-character node template minted %d version(s) (err %v), want 1", len(atLimit), len(vs), err)
	}
	if minted := vs[0].Name; minted != atLimit+"-v1" || len(minted) > maxLabelValue {
		t.Fatalf("a %d-character node template minted %q (%d characters), want %q inside the %d a label takes",
			len(atLimit), minted, len(minted), atLimit+"-v1", maxLabelValue)
	}

	// One character more is refused, and the author is told the number.
	code, body = registryCompileT(t, srv.URL, twoRawNodeIR("wf-over-limit", overLimit, "sibling-of-the-refused"))
	if code != http.StatusBadRequest {
		t.Fatalf("a %d-character node template returned %d, want 400: a name that cannot fit in a label must not "+
			"reach a repo, or the run it backs stalls at PENDING with no status on Argo 4.1: %s",
			len(overLimit), code, body)
	}
	if !strings.Contains(body, strconv.Itoa(maxTemplateBase)) {
		t.Errorf("the refusal for a %d-character node template does not tell the author the %d-character limit: %s",
			len(overLimit), maxTemplateBase, body)
	}
	if !strings.Contains(body, overLimit) {
		t.Errorf("the refusal does not name the template it is refusing, so nobody can tell which node to rename: %s", body)
	}

	// Refused before the first mint, so a retry finds no half-versioned bundle.
	if vs, _ := mem.ListVersions(store.GlobalOwner, overLimit); len(vs) != 0 {
		t.Errorf("the refused export minted %d version(s) of the over-length base, want none", len(vs))
	}
	if vs, _ := mem.ListVersions(store.GlobalOwner, "sibling-of-the-refused"); len(vs) != 0 {
		t.Errorf("the refused export still minted %d version(s) of the sibling node in the same bundle, want none: "+
			"a bundle that cannot be exported whole must mint nothing", len(vs))
	}
}

// TestNoTwoNodeTemplatesResolveToOneTemplate is the collision proof for this path.
// Truncating is the obvious cap and it is the one that can hurt: two node
// templates agreeing up to the cut are the same string to it, they hash the same,
// and they resolve to a single vN name. That is one WorkflowTemplate where the
// canvas had two, in the file the user applies. Refusing has no such case,
// because no base is ever rewritten and so no two of them can meet.
// The short pair goes first, or "the twins did not merge" would also be true of an
// empty bundle.
func TestNoTwoNodeTemplatesResolveToOneTemplate(t *testing.T) {
	// Identical across the whole budget, different only past it.
	prefix := "deploy-to-production-eu-west-primary-cluster-"
	prefix += strings.Repeat("x", maxTemplateBase-len(prefix))
	twinA, twinB := prefix+"-alpha", prefix+"-beta"
	if len(prefix) != maxTemplateBase || twinA[:maxTemplateBase] != twinB[:maxTemplateBase] {
		t.Fatalf("the twins %q and %q do not agree over the first %d characters, so nothing here is a collision",
			twinA, twinB, maxTemplateBase)
	}

	// The same graph under names that fit, so the twins' refusal is not an empty bundle.
	short := store.NewMemory()
	shortSrv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: short}).Handler())
	defer shortSrv.Close()
	code, body := registryCompileT(t, shortSrv.URL, twoRawNodeIR("wf-short", "cluster-alpha", "cluster-beta"))
	if code != http.StatusOK {
		t.Fatalf("the same two-node canvas under short names returned %d, want 200: %s", code, body)
	}
	var out struct {
		Yaml string `json:"yaml"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if names := vNChildNames(t, out.Yaml); len(names) != 2 {
		t.Fatalf("the two-node canvas exported %v, want 2 distinct versioned children: with fewer than two there is "+
			"no pair for a cap to merge and this test proves nothing", names)
	}

	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: mem}).Handler())
	defer srv.Close()
	code, body = registryCompileT(t, srv.URL, twoRawNodeIR("wf-twins", twinA, twinB))
	if code != http.StatusBadRequest {
		merged := ""
		if err := json.Unmarshal([]byte(body), &out); err == nil {
			if names := vNChildNames(t, out.Yaml); len(names) < 2 {
				merged = fmt.Sprintf("; both nodes came back as the one template %v", names)
			}
		}
		t.Fatalf("%q and %q, which differ only past character %d, exported with status %d, want 400%s: a cap that "+
			"rewrites a base can land two of them on one template, and then one cluster's deploy runs the other's body",
			twinA, twinB, maxTemplateBase, code, merged)
	}

	// Neither twin, and nothing under the base they share up to the cut, reached the registry.
	for _, base := range []string{twinA, twinB, prefix} {
		if vs, _ := mem.ListVersions(store.GlobalOwner, base); len(vs) != 0 {
			t.Errorf("%q holds %d version(s) after the refusal, want none: two node templates differing only past "+
				"the cap must both be refused, never folded into one family", base, len(vs))
		}
	}
}

// TestDecomposedPublishRefusesAnOverLengthNodeTemplate covers the mint's other
// caller, the one that does the damage. Its bundle goes into the user's repo,
// and the day they apply it to a 4.1 cluster the run stalls. The refusal lands
// before the push, so the repo never sees the name.
func TestDecomposedPublishRefusesAnOverLengthNodeTemplate(t *testing.T) {
	mem := store.NewMemory()
	pub := &fakePublisher{}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: mem, Publisher: pub}).Handler())
	defer srv.Close()

	overLimit := strings.Repeat("y", maxTemplateBase+1)
	var created struct{ ID string }
	postJSON(t, srv.URL+"/api/workflows", []byte(twoRawNodeIR("", overLimit, "short-sibling")), 200, &created)

	body, err := json.Marshal(map[string]any{
		"repo": "acme/widget", "path": "workflows/hello.yaml", "branch": "main",
		"mode": "pr", "token": "ghp_customer", "decompose": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srv.URL+"/api/workflows/"+created.ID+"/publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("publishing a bundle whose node template is %d characters returned %d, want 400: %s",
			len(overLimit), resp.StatusCode, out)
	}
	if len(pub.gotFiles) != 0 {
		t.Errorf("the refused publish still pushed %d file(s) to %s: a name Argo cannot label a run with must not "+
			"reach a user's repo", len(pub.gotFiles), pub.got.Repo)
	}
	if vs, _ := mem.ListVersions(store.GlobalOwner, overLimit); len(vs) != 0 {
		t.Errorf("the refused publish minted %d version(s) of the over-length base, want none", len(vs))
	}
}
