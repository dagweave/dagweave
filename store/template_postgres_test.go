//go:build pg_integration

package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

// TestPostgresResolveOrMint mirrors TestMemoryResolveOrMint against a live
// database. A fresh random owner per run keeps it independent of leftover rows.
func TestPostgresResolveOrMint(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	other, _ := newID()

	name, ver, err := p.ResolveOrMint(owner, "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	if name != "run-container-v1" || ver != 1 {
		t.Fatalf("first mint: got %s v%d", name, ver)
	}

	name2, ver2, err := p.ResolveOrMint(owner, "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (dup): %v", err)
	}
	if name2 != "run-container-v1" || ver2 != 1 {
		t.Fatalf("dedup: got %s v%d", name2, ver2)
	}

	name3, ver3, err := p.ResolveOrMint(owner, "run-container", "hashB", json.RawMessage(`{"a":2}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (new hash): %v", err)
	}
	if name3 != "run-container-v2" || ver3 != 2 {
		t.Fatalf("second body: got %s v%d", name3, ver3)
	}

	// A different owner is a separate version namespace.
	oName, oVer, err := p.ResolveOrMint(other, "run-container", "hashA", json.RawMessage(`{"a":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint (other owner): %v", err)
	}
	if oName != "run-container-v1" || oVer != 1 {
		t.Fatalf("owner scope: got %s v%d", oName, oVer)
	}

	body, err := p.GetTemplate(owner, "run-container-v2")
	if err != nil {
		t.Fatalf("GetTemplate: %v", err)
	}
	if string(body) != `{"a": 2}` && string(body) != `{"a":2}` {
		t.Fatalf("GetTemplate body: got %s", body)
	}
	if _, err := p.GetTemplate(other, "run-container-v2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTemplate cross-owner: want ErrNotFound, got %v", err)
	}

	versions, err := p.ListVersions(owner, "run-container")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 1 || versions[1].Version != 2 {
		t.Fatalf("ListVersions: got %+v", versions)
	}
}

// TestPostgresListVersionsForBasesIsExactOwner runs the Memory test of the same
// name on a live database, since the palette reads from whichever store is wired.
// The caller gets neither GlobalOwner's rows nor another owner's.
func TestPostgresListVersionsForBasesIsExactOwner(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	other, _ := newID()

	mint := func(o, base, hash string) {
		t.Helper()
		if _, _, err := p.ResolveOrMint(o, base, hash, json.RawMessage(`{"b":1}`), nil); err != nil {
			t.Fatalf("ResolveOrMint %s for %q: %v", base, o, err)
		}
	}
	mint(owner, "run-container", "ownerA")
	mint(owner, "run-script", "ownerB")
	mint(GlobalOwner, "run-script", "globalB")
	mint(GlobalOwner, "gitcheckout", "globalC")
	mint(other, "gitcheckout", "otherC")

	got, err := p.ListVersionsForBases(owner, []string{"run-container", "run-script", "gitcheckout"})
	if err != nil {
		t.Fatalf("ListVersionsForBases: %v", err)
	}
	var hashes []string
	for _, row := range got {
		hashes = append(hashes, row.ContentHash)
	}
	if !reflect.DeepEqual(hashes, []string{"ownerA", "ownerB"}) {
		t.Fatalf("the owner was answered %v, want [ownerA ownerB]", hashes)
	}

	// Auth off asks as GlobalOwner and must be answered its own rows, nobody else's.
	off, err := p.ListVersionsForBases(GlobalOwner, []string{"run-container", "run-script", "gitcheckout"})
	if err != nil {
		t.Fatalf("ListVersionsForBases as GlobalOwner: %v", err)
	}
	var offHashes []string
	for _, row := range off {
		offHashes = append(offHashes, row.ContentHash)
	}
	if !reflect.DeepEqual(offHashes, []string{"globalC", "globalB"}) {
		t.Fatalf("the auth-off caller was answered %v, want [globalC globalB]", offHashes)
	}
}

// TestPostgresRefsRoundTrip mirrors TestMemoryRefsRoundTrip.
func TestPostgresRefsRoundTrip(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	wf1, _ := newID()
	wf2, _ := newID()

	if err := p.RecordRefs(wf1, owner, []string{"run-container-v1", "run-script-v1"}); err != nil {
		t.Fatalf("RecordRefs: %v", err)
	}
	if err := p.RecordRefs(wf2, owner, []string{"run-container-v1"}); err != nil {
		t.Fatalf("RecordRefs wf2: %v", err)
	}

	used, err := p.UsedBy(owner, "run-container-v1")
	if err != nil {
		t.Fatalf("UsedBy: %v", err)
	}
	want := []string{wf1, wf2}
	if wf1 > wf2 {
		want = []string{wf2, wf1} // UsedBy sorts by id
	}
	if !reflect.DeepEqual(used, want) {
		t.Fatalf("UsedBy: got %v, want %v", used, want)
	}

	// Re-record wf1 without run-script-v1: the replace drops that ref.
	if err := p.RecordRefs(wf1, owner, []string{"run-container-v1"}); err != nil {
		t.Fatalf("RecordRefs replace: %v", err)
	}
	used, err = p.UsedBy(owner, "run-script-v1")
	if err != nil {
		t.Fatalf("UsedBy after replace: %v", err)
	}
	if len(used) != 0 {
		t.Fatalf("UsedBy run-script-v1 after replace: got %v", used)
	}
}

// TestPostgresInstalledTemplates mirrors TestMemoryInstalledTemplates against a
// live database: record-then-check idempotency plus per-field key scoping.
func TestPostgresInstalledTemplates(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()

	installed, err := p.TemplateInstalled(owner, "inst-1", "argo", "run-container-v1", "hashA", false)
	if err != nil {
		t.Fatalf("TemplateInstalled: %v", err)
	}
	if installed {
		t.Fatal("unrecorded template reported installed")
	}

	if err := p.RecordTemplateInstall(owner, "inst-1", "argo", "run-container-v1", "hashA", false); err != nil {
		t.Fatalf("RecordTemplateInstall: %v", err)
	}
	// ON CONFLICT DO NOTHING: re-recording the same key must not error.
	if err := p.RecordTemplateInstall(owner, "inst-1", "argo", "run-container-v1", "hashA", false); err != nil {
		t.Fatalf("RecordTemplateInstall (repeat): %v", err)
	}

	installed, err = p.TemplateInstalled(owner, "inst-1", "argo", "run-container-v1", "hashA", false)
	if err != nil {
		t.Fatalf("TemplateInstalled after record: %v", err)
	}
	if !installed {
		t.Fatal("recorded template reported not installed")
	}

	// A different content hash under the same name is a distinct target.
	other, err := p.TemplateInstalled(owner, "inst-1", "argo", "run-container-v1", "hashB", false)
	if err != nil {
		t.Fatalf("TemplateInstalled (other hash): %v", err)
	}
	if other {
		t.Fatal("differing content hash must be a distinct target")
	}
}

// TestPostgresTemplateVisibility mirrors TestMemoryTemplateVisibility against a
// live database: SetVisibility flips the scope, ListTeamTemplates/GetTeamTemplate
// expose a team-visible row to a member team but never a private row or a
// non-member team.
func TestPostgresTemplateVisibility(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()    // stands in for the "acme" team
	member, _ := newID()   // a member's personal team
	outsider, _ := newID() // a non-member team

	shared, _, err := p.ResolveOrMint(owner, "greeter", "hS", json.RawMessage(`{"g":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint shared: %v", err)
	}
	priv, _, err := p.ResolveOrMint(owner, "secret", "hP", json.RawMessage(`{"p":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint private: %v", err)
	}
	if err := p.SetVisibility(owner, shared, VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility team: %v", err)
	}
	if err := p.SetVisibility(owner, "does-not-exist", VisibilityTeam); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetVisibility missing: want ErrNotFound, got %v", err)
	}

	teamIDs := []string{member, owner}
	list, err := p.ListTeamTemplates(teamIDs)
	if err != nil {
		t.Fatalf("ListTeamTemplates: %v", err)
	}
	if len(list) != 1 || list[0].Name != shared || list[0].Owner != owner {
		t.Fatalf("ListTeamTemplates = %+v, want one shared %q owned by %q", list, shared, owner)
	}

	if _, err := p.GetTeamTemplate(shared, teamIDs); err != nil {
		t.Fatalf("GetTeamTemplate(shared): %v", err)
	}
	if _, err := p.GetTeamTemplate(priv, teamIDs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTeamTemplate(private): want ErrNotFound, got %v", err)
	}

	if out, _ := p.ListTeamTemplates([]string{outsider}); len(out) != 0 {
		t.Fatalf("non-member ListTeamTemplates = %+v, want empty", out)
	}
	if _, err := p.GetTeamTemplate(shared, []string{outsider}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member GetTeamTemplate: want ErrNotFound, got %v", err)
	}
	if out, _ := p.ListTeamTemplates(nil); len(out) != 0 {
		t.Fatalf("nil teamIDs ListTeamTemplates = %+v, want empty", out)
	}
}

// The SQL half of the shared table in base_page_test.go. This is the side where a
// window the clamp let through is a LIMIT/OFFSET the server has to accept, and the
// only test of Postgres ListBasesPaged there is.
func TestPostgresBasePageWindow(t *testing.T) {
	runBasePageWindow(t, startPostgres(t))
}
