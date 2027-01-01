package store

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
)

// deletedWorkflowNames holds both stores to keeping the name of a deleted workflow that ran.
func deletedWorkflowNames(t *testing.T, s interface {
	Store
	RunStore
}) {
	t.Helper()
	owner, _ := newID()
	other, _ := newID()
	create := func(ir, name string, ran bool) string {
		t.Helper()
		id, err := s.Create(json.RawMessage(ir), name, "", owner)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if ran {
			if _, err := s.CreateRun(Run{OwnerID: owner, WorkflowID: id, Phase: "SUCCEEDED"}); err != nil {
				t.Fatalf("CreateRun: %v", err)
			}
		}
		return id
	}
	named := create(`{}`, "nightly-etl", true)
	generated := create(`{"generateName":"coinflip-"}`, "", true)
	unrun := create(`{}`, "draft", false)

	if err := s.Delete(named, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete by another owner = %v, want ErrNotFound", err)
	}
	if got, err := s.DeletedWorkflowNames(context.Background(), owner); err != nil || len(got) != 0 {
		t.Fatalf("names before any delete = %v (%v), want none", got, err)
	}
	for _, id := range []string{named, generated, unrun} {
		if err := s.Delete(id, owner); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := s.Get(id, owner); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
		}
		if err := s.Delete(id, owner); !errors.Is(err, ErrNotFound) {
			t.Fatalf("second Delete = %v, want ErrNotFound", err)
		}
	}
	got, err := s.DeletedWorkflowNames(context.Background(), owner)
	want := map[string]string{named: "nightly-etl", generated: "coinflip"}
	if err != nil || !maps.Equal(got, want) {
		t.Fatalf("DeletedWorkflowNames = %v (%v), want %v", got, err, want)
	}
	if got, err := s.DeletedWorkflowNames(context.Background(), other); err != nil || len(got) != 0 {
		t.Fatalf("another owner reads %v (%v), want none", got, err)
	}
}

func TestDeletedWorkflowNames(t *testing.T) {
	deletedWorkflowNames(t, NewMemory())
}
