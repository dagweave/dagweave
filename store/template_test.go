package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// TestMemoryListBases covers the workspace query: distinct base names per owner,
// sorted, one entry per base regardless of how many versions it has.
func TestMemoryListBases(t *testing.T) {
	m := NewMemory()
	// alice: two bases, one with two versions.
	m.ResolveOrMint("alice", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	m.ResolveOrMint("alice", "run-container", "h2", json.RawMessage(`{"a":2}`), nil)
	m.ResolveOrMint("alice", "gitcheckout", "h3", json.RawMessage(`{"g":1}`), nil)
	// bob: a separate namespace.
	m.ResolveOrMint("bob", "http-request", "h4", json.RawMessage(`{"h":1}`), nil)

	bases, err := m.ListBases("alice")
	if err != nil {
		t.Fatalf("ListBases: %v", err)
	}
	if !reflect.DeepEqual(bases, []string{"gitcheckout", "run-container"}) {
		t.Fatalf("alice bases: got %v, want [gitcheckout run-container]", bases)
	}
	bob, err := m.ListBases("bob")
	if err != nil {
		t.Fatalf("ListBases bob: %v", err)
	}
	if !reflect.DeepEqual(bob, []string{"http-request"}) {
		t.Fatalf("bob bases: got %v, want [http-request]", bob)
	}
	if empty, _ := m.ListBases("carol"); len(empty) != 0 {
		t.Fatalf("carol bases: got %v, want empty", empty)
	}
}

// TestMemoryUsedByBase covers the per-base usage union: it returns every workflow
// referencing ANY version of a base (sorted, deduped), only counts refs to an
// existing version of that base, and stays owner-scoped.
func TestMemoryUsedByBase(t *testing.T) {
	m := NewMemory()
	a1, _, _ := m.ResolveOrMint("alice", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	m.ResolveOrMint("alice", "run-container", "h2", json.RawMessage(`{"a":2}`), nil)
	a3, _, _ := m.ResolveOrMint("alice", "run-container", "h3", json.RawMessage(`{"a":3}`), nil)
	b1, _, _ := m.ResolveOrMint("alice", "gitcheckout", "h4", json.RawMessage(`{"g":1}`), nil)

	// wf-latest uses the newest version, wf-old an older one, wf-both both. The base
	// union must fold wf-both to a single id. wf-git references the other base only.
	m.RecordRefs("wf-latest", "alice", []string{a3})
	m.RecordRefs("wf-old", "alice", []string{a1})
	m.RecordRefs("wf-both", "alice", []string{a1, a3})
	m.RecordRefs("wf-git", "alice", []string{b1})

	used, err := m.UsedByBase("alice", "run-container")
	if err != nil {
		t.Fatalf("UsedByBase: %v", err)
	}
	if !reflect.DeepEqual(used, []string{"wf-both", "wf-latest", "wf-old"}) {
		t.Fatalf("run-container usedByBase: got %v, want [wf-both wf-latest wf-old]", used)
	}

	// A ref to a name that is not an existing version of the base is not counted.
	m.RecordRefs("wf-ghost", "alice", []string{"run-container-v99"})
	used, _ = m.UsedByBase("alice", "run-container")
	if !reflect.DeepEqual(used, []string{"wf-both", "wf-latest", "wf-old"}) {
		t.Fatalf("phantom version leaked into usedByBase: %v", used)
	}

	// Owner scope: bob shares no refs; empty result is non-nil.
	if bob, _ := m.UsedByBase("bob", "run-container"); bob == nil || len(bob) != 0 {
		t.Fatalf("cross-owner usedByBase: want empty non-nil, got %v", bob)
	}
}

// TestMemoryListBasesPaged covers the bounded workspace listing: a window over the
// sorted base names, and an empty (non-nil) page past the end.
func TestMemoryListBasesPaged(t *testing.T) {
	m := NewMemory()
	for _, b := range []string{"delta", "bravo", "alpha", "charlie"} {
		m.ResolveOrMint("alice", b, "h-"+b, json.RawMessage(`{}`), nil)
	}
	page1, err := m.ListBasesPaged("alice", 2, 0)
	if err != nil {
		t.Fatalf("ListBasesPaged: %v", err)
	}
	if !reflect.DeepEqual(page1, []string{"alpha", "bravo"}) {
		t.Fatalf("page1: got %v, want [alpha bravo]", page1)
	}
	page2, _ := m.ListBasesPaged("alice", 2, 2)
	if !reflect.DeepEqual(page2, []string{"charlie", "delta"}) {
		t.Fatalf("page2: got %v, want [charlie delta]", page2)
	}
	if past, _ := m.ListBasesPaged("alice", 2, 99); past == nil || len(past) != 0 {
		t.Fatalf("offset past end: want empty non-nil, got %v", past)
	}
}

// TestMemoryResolveOrMint covers the dedup + version-minting choke point: the
// same (base, hash) returns the same vN, a different hash mints the next version,
// and versions are owner-scoped.
func TestMemoryResolveOrMint(t *testing.T) {
	m := NewMemory()

	// First mint of a base starts at v1.
	name, ver, err := m.ResolveOrMint("alice", "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if name != "run-container-v1" || ver != 1 {
		t.Fatalf("first mint: got %s v%d, want run-container-v1 v1", name, ver)
	}

	// Same (base, hash) dedups: same name+version, no new row.
	name2, ver2, err := m.ResolveOrMint("alice", "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (dup): %v", err)
	}
	if name2 != "run-container-v1" || ver2 != 1 {
		t.Fatalf("dedup: got %s v%d, want run-container-v1 v1", name2, ver2)
	}

	// Different hash under the same base mints v2.
	name3, ver3, err := m.ResolveOrMint("alice", "run-container", "hashB", json.RawMessage(`{"a":2}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (new hash): %v", err)
	}
	if name3 != "run-container-v2" || ver3 != 2 {
		t.Fatalf("second body: got %s v%d, want run-container-v2 v2", name3, ver3)
	}

	// A different owner is a separate version namespace: same base+hash starts at v1.
	bobName, bobVer, err := m.ResolveOrMint("bob", "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (bob): %v", err)
	}
	if bobName != "run-container-v1" || bobVer != 1 {
		t.Fatalf("owner scope: got %s v%d, want run-container-v1 v1", bobName, bobVer)
	}

	// GetTemplate returns the stored body by minted name, owner-scoped.
	body, err := m.GetTemplate("alice", "run-container-v2")
	if err != nil {
		t.Fatalf("GetTemplate: %v", err)
	}
	if string(body) != `{"a":2}` {
		t.Fatalf("GetTemplate body: got %s", body)
	}
	if _, err := m.GetTemplate("bob", "run-container-v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTemplate cross-owner: want ErrNotFound, got %v", err)
	}

	// ListVersions returns alice's two versions in order.
	versions, err := m.ListVersions("alice", "run-container")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatalf("ListVersions: got %+v", versions)
	}
	if versions[0].Name != "run-container-v1" || versions[1].Name != "run-container-v2" {
		t.Fatalf("ListVersions names: got %+v", versions)
	}
}

// TestMemoryListVersionsForBases holds the batched read to the per-base one
// replaced: the same rows for every base asked about, in the same order, and the
// same owner scope. An owner clause is the thing a batched query loses, so bob's
// identically named versions must not arrive in alice's answer, and a base nobody
// asked about must not arrive at all.
func TestMemoryListVersionsForBases(t *testing.T) {
	m := NewMemory()
	m.ResolveOrMint("alice", "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	m.ResolveOrMint("alice", "run-container", "hashB", json.RawMessage(`{"a":2}`), nil)
	m.ResolveOrMint("alice", "run-script", "hashC", json.RawMessage(`{"s":1}`), nil)
	m.ResolveOrMint("alice", "http-request", "hashD", json.RawMessage(`{"h":1}`), nil)
	m.ResolveOrMint("bob", "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)

	asked := []string{"run-container", "run-script", "absent-from-the-store"}
	got, err := m.ListVersionsForBases("alice", asked)
	if err != nil {
		t.Fatalf("ListVersionsForBases: %v", err)
	}

	var want []TemplateSummary
	for _, base := range asked {
		versions, err := m.ListVersions("alice", base)
		if err != nil {
			t.Fatalf("ListVersions %s: %v", base, err)
		}
		want = append(want, versions...)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the batched read answered %+v, the per-base read answered %+v", got, want)
	}
	for _, row := range got {
		if row.Base == "http-request" {
			t.Fatalf("a base nobody asked about came back: %+v", row)
		}
	}
	if len(got) != 3 {
		t.Fatalf("got %d rows, want 3 (two run-container, one run-script): bob's run-container is a different owner", len(got))
	}
	if none, err := m.ListVersionsForBases("alice", nil); err != nil || none != nil {
		t.Fatalf("no bases asked about: got %+v, %v, want nil, nil", none, err)
	}
}

// TestMemoryListVersionsForBasesIsExactOwner: GlobalOwner's rows are auth-off
// rows, not shared ones, so alice gets neither them nor bob's.
func TestMemoryListVersionsForBasesIsExactOwner(t *testing.T) {
	m := NewMemory()
	m.ResolveOrMint("alice", "run-container", "aliceA", json.RawMessage(`{"a":1}`), nil)
	m.ResolveOrMint("alice", "run-script", "aliceB", json.RawMessage(`{"s":1}`), nil)
	m.ResolveOrMint(GlobalOwner, "run-script", "globalB", json.RawMessage(`{"s":9}`), nil)
	m.ResolveOrMint(GlobalOwner, "gitcheckout", "globalC", json.RawMessage(`{"g":1}`), nil)
	m.ResolveOrMint("bob", "gitcheckout", "bobC", json.RawMessage(`{"g":2}`), nil)

	got, err := m.ListVersionsForBases("alice", []string{"run-container", "run-script", "gitcheckout"})
	if err != nil {
		t.Fatalf("ListVersionsForBases: %v", err)
	}
	var hashes []string
	for _, row := range got {
		hashes = append(hashes, row.ContentHash)
	}
	want := []string{"aliceA", "aliceB"}
	if !reflect.DeepEqual(hashes, want) {
		t.Fatalf("alice was answered %v, want %v: only her own rows, never GlobalOwner's or bob's", hashes, want)
	}

	// Auth off asks as GlobalOwner, and must still be answered GlobalOwner's own rows.
	off, err := m.ListVersionsForBases(GlobalOwner, []string{"run-script", "gitcheckout"})
	if err != nil {
		t.Fatalf("ListVersionsForBases as GlobalOwner: %v", err)
	}
	var offHashes []string
	for _, row := range off {
		offHashes = append(offHashes, row.ContentHash)
	}
	if !reflect.DeepEqual(offHashes, []string{"globalC", "globalB"}) {
		t.Fatalf("the auth-off caller was answered %v, want [globalC globalB]: this is the empty picker every quickstart would get", offHashes)
	}
}

// TestMemoryRefsRoundTrip covers the reverse index: RecordRefs sets a workflow's
// referenced templates, UsedBy reports back the referencing workflows, replacing
// on re-record and staying owner-scoped.
func TestMemoryRefsRoundTrip(t *testing.T) {
	m := NewMemory()

	if err := m.RecordRefs("wf-1", "alice", []string{"run-container-v1", "run-script-v1"}); err != nil {
		t.Fatalf("RecordRefs: %v", err)
	}
	if err := m.RecordRefs("wf-2", "alice", []string{"run-container-v1"}); err != nil {
		t.Fatalf("RecordRefs wf-2: %v", err)
	}

	used, err := m.UsedBy("alice", "run-container-v1")
	if err != nil {
		t.Fatalf("UsedBy: %v", err)
	}
	if !reflect.DeepEqual(used, []string{"wf-1", "wf-2"}) {
		t.Fatalf("UsedBy run-container-v1: got %v, want [wf-1 wf-2]", used)
	}

	used, err = m.UsedBy("alice", "run-script-v1")
	if err != nil {
		t.Fatalf("UsedBy run-script: %v", err)
	}
	if !reflect.DeepEqual(used, []string{"wf-1"}) {
		t.Fatalf("UsedBy run-script-v1: got %v, want [wf-1]", used)
	}

	// Re-recording wf-1 with a smaller set replaces (not merges): it no longer
	// references run-script-v1.
	if err := m.RecordRefs("wf-1", "alice", []string{"run-container-v1"}); err != nil {
		t.Fatalf("RecordRefs replace: %v", err)
	}
	used, err = m.UsedBy("alice", "run-script-v1")
	if err != nil {
		t.Fatalf("UsedBy after replace: %v", err)
	}
	if len(used) != 0 {
		t.Fatalf("UsedBy run-script-v1 after replace: got %v, want empty", used)
	}

	// Owner scope: bob sees none of alice's refs.
	used, err = m.UsedBy("bob", "run-container-v1")
	if err != nil {
		t.Fatalf("UsedBy bob: %v", err)
	}
	if len(used) != 0 {
		t.Fatalf("UsedBy cross-owner: got %v, want empty", used)
	}
}

// TestMemoryInstalledTemplates covers the deploy-path idempotency tracking: an
// unrecorded WFT reads not-installed, recording it flips the check true, recording
// again is a no-op, and every field of the key (owner, argo instance, namespace,
// name, content hash) scopes the record independently.
func TestMemoryInstalledTemplates(t *testing.T) {
	m := NewMemory()

	installed, err := m.TemplateInstalled("alice", "inst-1", "argo", "run-container-v1", "hashA", false)
	if err != nil {
		t.Fatalf("TemplateInstalled: %v", err)
	}
	if installed {
		t.Fatal("unrecorded template reported installed")
	}

	if err := m.RecordTemplateInstall("alice", "inst-1", "argo", "run-container-v1", "hashA", false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	// Re-recording the same key is a no-op, not an error.
	if err := m.RecordTemplateInstall("alice", "inst-1", "argo", "run-container-v1", "hashA", false); err != nil {
		t.Fatalf("RecordTemplateInstall (repeat): %v", err)
	}

	installed, err = m.TemplateInstalled("alice", "inst-1", "argo", "run-container-v1", "hashA", false)
	if err != nil {
		t.Fatalf("TemplateInstalled after record: %v", err)
	}
	if !installed {
		t.Fatal("recorded template reported not installed")
	}

	// Each key field scopes independently: changing any one is a distinct target.
	for _, tc := range []struct {
		name                                             string
		owner, instance, namespace, wftName, contentHash string
	}{
		{"owner", "bob", "inst-1", "argo", "run-container-v1", "hashA"},
		{"instance", "alice", "inst-2", "argo", "run-container-v1", "hashA"},
		{"namespace", "alice", "inst-1", "other", "run-container-v1", "hashA"},
		{"name", "alice", "inst-1", "argo", "run-container-v2", "hashA"},
		{"content-hash", "alice", "inst-1", "argo", "run-container-v1", "hashB"},
	} {
		got, err := m.TemplateInstalled(tc.owner, tc.instance, tc.namespace, tc.wftName, tc.contentHash, false)
		if err != nil {
			t.Fatalf("TemplateInstalled (%s): %v", tc.name, err)
		}
		if got {
			t.Fatalf("differing %s must be a distinct target, but reported installed", tc.name)
		}
	}
}

// A ClusterWorkflowTemplate and a WorkflowTemplate can carry the same name on the
// same cluster: one is in no namespace, the other is in one, and Argo resolves
// them from different places. The install record has to hold them apart, because
// mistaking either for the other makes the deploy path skip an apply that never
// happened and the run then fails at template resolution with nothing to show why.
//
// Both installs here sit at the empty namespace: that is what a cluster-scoped object has, and it
// is also the namespace column's default, so scope is the only thing left between them. Drop
// clusterScope from installedKey and these two collapse into one record.
func TestMemoryInstalledTemplatesSeparateClusterScope(t *testing.T) {
	const (
		owner    = "alice"
		instance = "inst-1"
		name     = "shared-lib-v1"
		hash     = "hashA"
	)

	m := NewMemory()
	if err := m.RecordTemplateInstall(owner, instance, "", name, hash, true); err != nil {
		t.Fatalf("RecordTemplateInstall cluster-scoped: %v", err)
	}
	got, err := m.TemplateInstalled(owner, instance, "", name, hash, false)
	if err != nil {
		t.Fatalf("TemplateInstalled namespaced: %v", err)
	}
	if got {
		t.Fatal("a cluster-scoped install answered the namespaced lookup; the deploy path would skip applying the namespaced WorkflowTemplate")
	}

	m = NewMemory()
	if err := m.RecordTemplateInstall(owner, instance, "", name, hash, false); err != nil {
		t.Fatalf("RecordTemplateInstall namespaced: %v", err)
	}
	got, err = m.TemplateInstalled(owner, instance, "", name, hash, true)
	if err != nil {
		t.Fatalf("TemplateInstalled cluster-scoped: %v", err)
	}
	if got {
		t.Fatal("a namespaced install answered the cluster-scoped lookup; the deploy path would skip applying the ClusterWorkflowTemplate")
	}

	// Recorded together they are two rows, and the listing says which is which.
	if err := m.RecordTemplateInstall(owner, instance, "", name, hash, true); err != nil {
		t.Fatalf("RecordTemplateInstall both: %v", err)
	}
	list, err := m.ListInstalledTemplates(owner)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("ListInstalledTemplates = %+v, want 2 distinct records", list)
	}
	var cluster, namespaced int
	for _, it := range list {
		if it.ClusterScope {
			cluster++
		} else {
			namespaced++
		}
	}
	if cluster != 1 || namespaced != 1 {
		t.Fatalf("ListInstalledTemplates = %+v, want one of each scope", list)
	}
}
