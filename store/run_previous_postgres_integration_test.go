//go:build pg_integration

package store

import (
	"testing"
	"time"
)

// An archived run is written back after a newer live one, so its created_at is the latest although
// it ran first. PreviousSuccess must order by when a run started, as the Memory store does.
func TestPostgresPreviousRunOrdersByWhenARunRan(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()
	wf, _ := newID()
	now := time.Now().UTC().Truncate(time.Second)
	ranFirst := now.Add(-3 * time.Hour)
	ranSecond := now.Add(-2 * time.Hour)
	mk := func(created time.Time, started *time.Time) string {
		id, err := p.CreateRun(Run{OwnerID: owner, ConnectorID: conn, WorkflowID: wf, Phase: "SUCCEEDED", CreatedAt: created, StartedAt: started})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	archived := mk(now.Add(-time.Hour), &ranFirst)
	live := mk(now.Add(-2*time.Hour), &ranSecond)
	noStart := mk(now.Add(-30*time.Minute), nil)

	prev, err := p.PreviousSuccess(owner, wf, now)
	if err != nil || prev.ID != noStart {
		t.Fatalf("PreviousSuccess before now = %s, %v; want the run with no start time, %s", prev.ID, err, noStart)
	}
	prev, err = p.PreviousSuccess(owner, wf, now.Add(-30*time.Minute))
	if err != nil || prev.ID != live {
		t.Fatalf("PreviousSuccess = %s, %v; want the live run %s, not the archived one written back later", prev.ID, err, live)
	}
	prev, err = p.PreviousSuccess(owner, wf, ranSecond)
	if err != nil || prev.ID != archived {
		t.Fatalf("PreviousSuccess before the second run = %s, %v; want the archived run %s", prev.ID, err, archived)
	}
}
