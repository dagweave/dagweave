package store

import (
	"maps"
	"testing"
	"time"
)

// checkTriggerEvent holds both backends to the same rules: a record survives an edit that leaves the
// config alone, and goes with one that changes it.
func checkTriggerEvent(t *testing.T, s TriggerStore) {
	t.Helper()
	id, err := s.CreateTrigger(Trigger{OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "argo", Type: TriggerTypeS3, Config: map[string]string{"bucket": "a", "topicArn": "t"}})
	if err != nil {
		t.Fatal(err)
	}
	get := func() Trigger {
		got, err := s.GetTrigger(id, "acme")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := get(); got.LastEventAt != nil || got.LastEventOutcome != "" {
		t.Fatalf("a new trigger has an event: %+v", got)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := s.RecordTriggerEvent(id, at, EventIgnored, "é why"); err != nil {
		t.Fatal(err)
	}
	tr := get()
	tr.Enabled = true
	if err := s.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.LastEventAt == nil || !got.LastEventAt.Equal(at) || got.LastEventOutcome != EventIgnored || got.LastEventDetail != "é why" {
		t.Fatalf("after an unrelated edit: %+v", got)
	}
	tr.Config = map[string]string{"bucket": "b", "topicArn": "t"}
	if err := s.UpdateTrigger(tr); err != nil {
		t.Fatal(err)
	}
	if got := get(); !maps.Equal(got.Config, tr.Config) || got.LastEventAt != nil || got.LastEventOutcome != "" || got.LastEventDetail != "" {
		t.Fatalf("after a config edit: %+v", got)
	}
	if err := s.RecordTriggerEvent("nope", at, EventIgnored, ""); err != ErrNotFound {
		t.Fatalf("unknown id = %v", err)
	}
}

func TestMemoryTriggerEvent(t *testing.T) { checkTriggerEvent(t, NewMemory()) }
