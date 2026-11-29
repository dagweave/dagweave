package store

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestMemoryTemplateVisibility covers the team-visibility read widening:
// a WFT published team-visible under a team is listed and
// fetched via the shared path by another team the caller belongs to, while a
// private WFT stays owner-only and a non-member team sees nothing.
func TestMemoryTemplateVisibility(t *testing.T) {
	m := NewMemory()

	// acme publishes two WFTs: one team-visible, one private (default).
	shared, _, err := m.ResolveOrMint("acme", "greeter", "hS", json.RawMessage(`{"g":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint shared: %v", err)
	}
	priv, _, err := m.ResolveOrMint("acme", "secret", "hP", json.RawMessage(`{"p":1}`), nil)
	if err != nil {
		t.Fatalf("ResolveOrMint private: %v", err)
	}
	if err := m.SetVisibility("acme", shared, VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility team: %v", err)
	}
	// priv is left at the mint default, which must be private.
	if err := m.SetVisibility("acme", "does-not-exist", VisibilityTeam); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetVisibility missing: want ErrNotFound, got %v", err)
	}

	// A member of acme (active elsewhere) sees the team-visible one but not the private.
	teamIDs := []string{"bob", "acme"}
	list, err := m.ListTeamTemplates(teamIDs)
	if err != nil {
		t.Fatalf("ListTeamTemplates: %v", err)
	}
	if len(list) != 1 || list[0].Name != shared || list[0].Owner != "acme" {
		t.Fatalf("ListTeamTemplates = %+v, want one shared %q owned by acme", list, shared)
	}

	if _, err := m.GetTeamTemplate(shared, teamIDs); err != nil {
		t.Fatalf("GetTeamTemplate(shared): %v", err)
	}
	if _, err := m.GetTeamTemplate(priv, teamIDs); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetTeamTemplate(private): want ErrNotFound, got %v", err)
	}

	// A non-member team sees nothing, even for the team-visible WFT.
	if out, _ := m.ListTeamTemplates([]string{"carol", "other"}); len(out) != 0 {
		t.Fatalf("non-member ListTeamTemplates = %+v, want empty", out)
	}
	if _, err := m.GetTeamTemplate(shared, []string{"carol", "other"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("non-member GetTeamTemplate: want ErrNotFound, got %v", err)
	}

	// Empty teamIDs (teams off / no membership) never widens.
	if out, _ := m.ListTeamTemplates(nil); len(out) != 0 {
		t.Fatalf("nil teamIDs ListTeamTemplates = %+v, want empty", out)
	}
	if _, err := m.GetTeamTemplate(shared, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("nil teamIDs GetTeamTemplate: want ErrNotFound, got %v", err)
	}

	// Owner-exact reads are unchanged: acme still sees both of its own bases.
	if bases, _ := m.ListBases("acme"); len(bases) != 2 {
		t.Fatalf("owner ListBases(acme) = %v, want both bases", bases)
	}
}
