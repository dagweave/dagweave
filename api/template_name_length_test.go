package api

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/store"
)

// publishAttemptT posts a publish and returns the status and body without failing
// the test, for the cases where a refusal is the thing being asserted.
func publishAttemptT(t *testing.T, srvURL, name string) (int, string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": name, "ir": json.RawMessage(publishCanvasIR)})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(srvURL+"/api/templates/publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/templates/publish: %v", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(out)
}

// publishBaseT publishes and returns the status, the minted name, and the base
// the server settled on. It never fails the test, so a caller can compare what a
// refusal and an acceptance each produced.
func publishBaseT(t *testing.T, srvURL, name string) (int, string, string) {
	t.Helper()
	code, body := publishAttemptT(t, srvURL, name)
	if code != http.StatusOK {
		return code, "", ""
	}
	var out struct {
		Name string `json:"name"`
		Base string `json:"base"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode publish of %q: %v: %s", name, err, body)
	}
	return code, out.Name, out.Base
}

// TestPublishRefusesANameThatCannotCarryItsVersionInALabel is the cap itself.
// Argo 4.1 stamps the referenced template's name into a Kubernetes label on a
// run's first reconcile; over 63 characters the API server refuses every status
// write and the run never leaves PENDING while its pod runs to completion.
// The published name is base-vN, so the base's budget is 63 less
// the widest suffix an INT version column can produce. This pins that arithmetic
// as well as the refusal: a base accepted here fits inside a label at every
// version the store can mint, not only at v1.
func TestPublishRefusesANameThatCannotCarryItsVersionInALabel(t *testing.T) {
	// The reserve covers the whole column range, so the widest version is the widest name.
	widest := strings.Repeat("a", maxTemplateBase) + "-v" + strconv.Itoa(math.MaxInt32)
	if len(widest) != maxLabelValue {
		t.Fatalf("a %d-character base at the highest version is %d characters (%q), want exactly %d: "+
			"the version reserve does not match what ResolveOrMint appends",
			maxTemplateBase, len(widest), widest, maxLabelValue)
	}

	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	tooLong := strings.Repeat("b", maxTemplateBase+1)
	code, body := publishAttemptT(t, srv.URL, tooLong)
	if code != http.StatusBadRequest {
		t.Fatalf("publishing a %d-character name returned %d, want 400: a name that cannot fit in a label must "+
			"not be publishable, or the run it backs stalls at PENDING with no status on Argo 4.1: %s",
			len(tooLong), code, body)
	}
	// The author has to be told the number, or the refusal is a guessing game.
	if !strings.Contains(body, strconv.Itoa(maxTemplateBase)) {
		t.Errorf("the refusal for a %d-character name does not tell the author the %d-character limit: %s",
			len(tooLong), maxTemplateBase, body)
	}
	// Refused means nothing written: no half-minted family to trip over later.
	if vs, err := mem.ListVersions(store.GlobalOwner, tooLong); err != nil || len(vs) != 0 {
		t.Errorf("a refused publish left %d version(s) of %q in the registry (err %v), want none",
			len(vs), tooLong, err)
	}

	// Exactly at the limit still publishes: the cap refuses what cannot fit, nothing else.
	atLimit := strings.Repeat("c", maxTemplateBase)
	name, version := publishTemplateT(t, srv.URL, atLimit, publishCanvasIR)
	if name != atLimit+"-v1" || version != 1 {
		t.Fatalf("publishing a %d-character name minted %q v%d, want %q v1",
			len(atLimit), name, version, atLimit+"-v1")
	}
	if len(name) > maxLabelValue {
		t.Fatalf("the minted name %q is %d characters, over the %d a label takes", name, len(name), maxLabelValue)
	}
}

// TestAnOverLengthTemplatePublishedBeforeTheCapIsLeftWhereItIs is the migration
// half. Templates minted before the cap are already installed on clusters and
// named by saved workflow IR, so the cap renames nothing: an over-length name
// goes on resolving and deploying as before. What it loses is the ability to grow.
func TestAnOverLengthTemplatePublishedBeforeTheCapIsLeftWhereItIs(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	// A 76-character name, minted the way publishing worked before the cap.
	legacy := strings.Repeat("d", 76)
	name, _, err := mem.ResolveOrMint(store.GlobalOwner, legacy, "h1", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.SetPublished(store.GlobalOwner, name, true); err != nil {
		t.Fatal(err)
	}

	// ensureTemplatesInstalled resolves a referenced name through exactly this call.
	if _, err := mem.GetTemplate(store.GlobalOwner, name); err != nil {
		t.Fatalf("the deploy path cannot resolve %q (%v): capping new names must not strand a template "+
			"already installed on a user's cluster", name, err)
	}

	// Still listed and still published, so the picker and the author's workspace are unchanged.
	var found bool
	for _, e := range listTemplatesT(t, srv.URL) {
		for _, v := range e.Versions {
			if v.Name == name && v.Published {
				found = true
			}
		}
	}
	if !found {
		t.Errorf("%q vanished from the template listing: the cap must leave an existing template referenceable", name)
	}

	// It cannot grow: a new version would mint a second name over the limit.
	code, body := publishAttemptT(t, srv.URL, legacy)
	if code != http.StatusBadRequest {
		t.Errorf("republishing the over-length base %q returned %d, want 400: a template already over the limit "+
			"must not be able to mint another version over it", legacy, code)
	}
	if vs, _ := mem.ListVersions(store.GlobalOwner, legacy); len(vs) != 1 {
		t.Errorf("the over-length base has %d versions after a refused republish, want the 1 it started with: %s",
			len(vs), body)
	}
}

// TestAnOverLengthListingCannotBeInstalled is the other half of leaving a legacy
// name alone: quarantined, not merely tolerated. An install re-mints under the
// listing's own base, so without this an over-length name published before the cap
// would keep spreading to new clusters, one install at a time.
func TestAnOverLengthListingCannotBeInstalled(t *testing.T) {
	s, mem := marketplaceServer()

	legacy := strings.Repeat("e", 76)
	name, _, err := mem.ResolveOrMint("tbiz", legacy, "h1", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mem.SetVisibility("tbiz", name, store.VisibilityMarketplace); err != nil {
		t.Fatal(err)
	}
	joinTeams(t, s, "u2", authz.RoleEditor, "tbiz", "tother")
	// Minted by hand because the cap refuses this name at publish; a listing is published.
	if err := mem.SetPublished("tbiz", name, true); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"name": name})
	s.marketplaceInstall(w, reqAsTeam(http.MethodPost, string(body), "u2", "tother"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("installing the over-length listing %q returned %d, want 400: an install copies the base onto "+
			"another tenant's cluster, where its runs would stall the same way: %s",
			name, w.Code, w.Body.String())
	}
	if vs, _ := mem.ListVersions("tother", legacy); len(vs) != 0 {
		t.Errorf("the refused install still minted %d version(s) of %q for tother, want none", len(vs), legacy)
	}
}

// TestNoTwoTemplateNamesPublishAsOne is the collision proof. Truncating an
// over-length name is the obvious cap and it is the one that can hurt: two names
// agreeing up to the cut collapse onto one template, and then one team's runs
// correlate to another team's work. Refusing has no such case, because the
// published base is the sanitized input byte for byte: the cap never rewrites a
// name, so it cannot map two of them onto one. This asserts that invariant over a
// corpus including the pair a truncating cap would have folded.
func TestNoTwoTemplateNamesPublishAsOne(t *testing.T) {
	// Identical across the whole budget, different only past it: indistinguishable to any prefix cap.
	prefix := strings.Repeat("f", maxTemplateBase)
	twinA, twinB := prefix+"-north", prefix+"-south"

	corpus := []string{
		"greeter",
		"Greeter",                              // folds onto "greeter": case and punctuation folding is old behaviour, not a new collision
		"greeter two",                          // a genuinely different base
		"greeter-two",                          // which folds onto the previous one
		strings.Repeat("g", maxTemplateBase),   // exactly at the limit
		strings.Repeat("h", maxTemplateBase-1), // just under it
		twinA, twinB,
	}

	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	mintedBy := make(map[string]string, len(corpus))
	for _, in := range corpus {
		want := sanitizeTemplateName(in)
		code, gotName, gotBase := publishBaseT(t, srv.URL, in)
		if code != http.StatusOK {
			// Refusing is allowed, and only for the one reason.
			if len(want) <= maxTemplateBase {
				t.Errorf("publishing %q (%d characters, within the %d limit) returned %d, want 200",
					in, len(want), maxTemplateBase, code)
			}
			continue
		}
		// The published base being the input verbatim is what makes two of them impossible to merge.
		if gotBase != want {
			t.Errorf("publishing %q produced the base %q, want %q: the cap must never rewrite a name, or two "+
				"names could be rewritten onto one", in, gotBase, want)
		}
		if prev, dup := mintedBy[gotName]; dup && prev != want {
			t.Errorf("the distinct bases %q and %q both published as %q: two distinct template names must "+
				"never mint one name", prev, want, gotName)
		}
		mintedBy[gotName] = want
	}

	// Neither twin reaches the registry, so neither can be mistaken for the other.
	for _, twin := range []string{twinA, twinB} {
		if vs, _ := mem.ListVersions(store.GlobalOwner, sanitizeTemplateName(twin)); len(vs) != 0 {
			t.Errorf("the over-length name %q minted %d version(s): two names differing only past the cap must "+
				"both be refused, never merged into one template", twin, len(vs))
		}
	}

	// Guards against the loop passing because it published almost nothing.
	if len(mintedBy) < 4 {
		t.Fatalf("only %d distinct names were minted from the corpus, want at least 4: the collision check is vacuous",
			len(mintedBy))
	}
}

// TestCatalogItemIDsFitTheTemplateCap guards the one mint path no request-time
// check can reach. resolveCatalogRefs mints under a vendored catalog item's id
// rather than a name anyone typed, so a long id added to the bundle would put an
// unpublishable name on a cluster through a path that never asks.
func TestCatalogItemIDsFitTheTemplateCap(t *testing.T) {
	items := catalog.List()
	if len(items) == 0 {
		t.Fatal("no catalog items loaded, so this guard would pass vacuously")
	}
	for _, it := range items {
		if len(it.ID) > maxTemplateBase {
			t.Errorf("catalog item id %q is %d characters, over the %d a template base gets: every workflow "+
				"referencing it would mint a name too long for the label Argo puts on its runs",
				it.ID, len(it.ID), maxTemplateBase)
		}
	}
}
