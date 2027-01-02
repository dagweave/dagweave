//go:build pg_integration

// What a person asked of a run: the columns and their updates only exist in SQL. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunControls -v
package store

import "testing"

func TestPostgresRunControls(t *testing.T) {
	p := startPostgres(t)
	const owner = "00000000-0000-0000-0000-000000000001"
	id, err := p.CreateRun(Run{OwnerID: owner, Phase: "RUNNING", Suspended: true})
	if err != nil {
		t.Fatal(err)
	}
	read := func() Run {
		t.Helper()
		r, err := p.GetRun(id, owner)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if !read().IsSuspended() {
		t.Fatal("the created run is not suspended")
	}
	if err := p.SetRunSuspended(id, owner, false); err != nil || read().Suspended {
		t.Fatalf("resume left it suspended (%v)", err)
	}
	if err := p.MarkRunStopRequested(id, owner, "dana@example.com"); err != nil {
		t.Fatal(err)
	}
	if r := read(); !r.StopRequested || r.StoppedBy != "dana@example.com" {
		t.Fatalf("stop = %t by %q", r.StopRequested, r.StoppedBy)
	}
	if err := p.ClearRunStop(id, owner); err != nil || read().StopRequested || read().StoppedBy != "" {
		t.Fatalf("clear left the stop (%v)", err)
	}
}

// Every start reported for a node is kept, also past a report that has dropped it.
func TestPostgresRunControlsKeepNodeStarts(t *testing.T) {
	p := startPostgres(t)
	const owner = "00000000-0000-0000-0000-000000000001"
	id, err := p.CreateRun(Run{OwnerID: owner, Phase: "RUNNING", CommandID: "cmd-1", ConnectorID: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, nodes := range []string{`[{"id":"n1","startedAt":"2026-01-01T07:00:00Z"}]`, `[]`, `[{"id":"n1","startedAt":"2026-01-01T07:01:00Z"}]`} {
		if _, err := p.UpdateRunStatus(RunStatusUpdate{OwnerID: owner, ConnectorID: "c1", CommandID: "cmd-1", Nodes: []byte(nodes)}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := p.GetRun(id, owner)
	if err != nil || len(r.Starts()["n1"]) != 2 {
		t.Fatalf("starts = %v (%v), want two", r.Starts(), err)
	}
}
