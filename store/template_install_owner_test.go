package store

import "testing"

// The owner contract for the installed_templates rows. Memory filters in Go, so
// it cannot vouch for the WHERE clause in either statement: a SELECT that lost
// its owner_id, or a DELETE that matched on the install alone, both pass here and
// fail only against real SQL. The tagged half in
// template_install_owner_postgres_integration_test.go runs the same cases on
// Postgres, which is the side that can tell.
func runTemplateInstallOwnerContract(t *testing.T, s TemplateStore) {
	t.Helper()
	const mine, theirs = "team-mine", "team-theirs"
	const inst, ns, wft, hash = "argo-1", "prod", "build", "sha256:abc"

	for _, owner := range []string{mine, theirs} {
		if err := s.RecordTemplateInstall(owner, inst, ns, wft, hash, false); err != nil {
			t.Fatalf("RecordTemplateInstall(%s): %v", owner, err)
		}
	}

	// Same install identity under two owners: a listing that dropped owner_id
	// would return both rows here and look plausible doing it.
	got, err := s.ListInstalledTemplates(mine)
	if err != nil {
		t.Fatalf("ListInstalledTemplates: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ListInstalledTemplates(%s) = %d rows, want 1", mine, len(got))
	}
	if got[0].WFTName != wft || got[0].ContentHash != hash {
		t.Fatalf("got %+v, want the row this owner recorded", got[0])
	}

	// Deleting one owner's install must leave the other owner's identical row.
	if err := s.DeleteTemplateInstall(mine, inst, ns, wft, hash, false); err != nil {
		t.Fatalf("DeleteTemplateInstall: %v", err)
	}
	if got, err = s.ListInstalledTemplates(mine); err != nil || len(got) != 0 {
		t.Fatalf("after delete, own listing = %v, %v, want empty", got, err)
	}
	if got, err = s.ListInstalledTemplates(theirs); err != nil || len(got) != 1 {
		t.Fatalf("after delete, other owner's listing = %v, %v, want its row intact", got, err)
	}
}

func TestMemoryTemplateInstallOwnerContract(t *testing.T) {
	runTemplateInstallOwnerContract(t, NewMemory())
}
