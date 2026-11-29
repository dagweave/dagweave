//go:build pg_integration

// Real-Postgres test for connector health shared between replicas: the CTE statements
// that open and end streams, the per-minute upsert, and the single-statement alert
// claim, which Memory can only imitate. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresConnectorHealthIntegration -v
package store

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPostgresConnectorHealthIntegration(t *testing.T) {
	p := startPostgres(t)
	t0 := time.Now().UTC().Truncate(time.Second)
	short := 2 * time.Minute

	rec := func(now time.Time) ConnectorHealthRecord {
		t.Helper()
		all, err := p.ConnectorHealthRecords(now, short)
		if err != nil {
			t.Fatalf("ConnectorHealthRecords: %v", err)
		}
		if len(all) != 1 {
			t.Fatalf("records = %d, want 1", len(all))
		}
		return all[0]
	}

	first, err := p.OpenConnectorStream("c1", "replica-a", t0)
	if err != nil {
		t.Fatalf("OpenConnectorStream: %v", err)
	}
	// Both replicas read one session, and it is the one replica-a opened.
	if r := rec(t0.Add(time.Second)); r.StreamSince.IsZero() || r.Opens1h != 1 || r.OpensTotal != 1 {
		t.Fatalf("after open: %+v", r)
	}

	// replica-a stops stamping: past the live window the stream is no longer open.
	if r := rec(t0.Add(ConnectorStreamLive + time.Minute)); !r.StreamSince.IsZero() {
		t.Fatalf("a stream nobody stamps still reads open: %+v", r)
	}
	if err := p.FlushConnectorHealth("replica-a", nil, t0.Add(time.Minute)); err != nil {
		t.Fatalf("FlushConnectorHealth: %v", err)
	}
	if r := rec(t0.Add(time.Minute + time.Second)); r.StreamSince.IsZero() {
		t.Fatalf("a stamped stream reads closed: %+v", r)
	}

	// A newer stream on the other replica supersedes it; the old handler's own end is a no-op.
	second, err := p.OpenConnectorStream("c1", "replica-b", t0.Add(90*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.EndConnectorStream(first, t0.Add(91*time.Second), "client_gone", short); err != nil {
		t.Fatal(err)
	}
	r := rec(t0.Add(95 * time.Second))
	if r.EndedBy["superseded"] != 1 || r.EndedBy["client_gone"] != 0 || r.OpensTotal != 2 || r.ShortRuns != 0 {
		t.Fatalf("after supersede: %+v", r)
	}

	// A short end counts a short run and an error; a long one resets the run.
	if err := p.EndConnectorStream(second, t0.Add(100*time.Second), "unavailable", short); err != nil {
		t.Fatal(err)
	}
	if r := rec(t0.Add(101 * time.Second)); r.ShortRuns != 1 || r.Errors1h != 1 || r.EndedBy["unavailable"] != 1 {
		t.Fatalf("after short end: %+v", r)
	}
	third, _ := p.OpenConnectorStream("c1", "replica-a", t0.Add(110*time.Second))
	if err := p.EndConnectorStream(third, t0.Add(110*time.Second+10*time.Minute), "client_gone", short); err != nil {
		t.Fatal(err)
	}
	if r := rec(t0.Add(11 * time.Minute)); r.ShortRuns != 0 || r.Errors1h != 1 {
		t.Fatalf("after long end: %+v", r)
	}

	// Two replicas flushing the same minute add up.
	min := t0.Unix() / 60
	for _, holder := range []string{"replica-a", "replica-b"} {
		calls := []ConnectorCallCount{{ConnectorID: "c1", Minute: min, Idle: 2, Status: 1, FirstAt: t0}}
		if err := p.FlushConnectorHealth(holder, calls, t0.Add(11*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if r := rec(t0.Add(11 * time.Minute)); r.Idle[min] != 4 || r.Status[min] != 2 || !r.FirstSeen.Equal(t0) {
		t.Fatalf("calls: %+v", r)
	}

	// Past the hour, calls and ended streams are dropped.
	if err := p.FlushConnectorHealth("replica-a", nil, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if r := rec(t0.Add(2 * time.Hour)); len(r.Idle) != 0 || r.Opens1h != 0 || r.OpensTotal != 3 {
		t.Fatalf("after retention: %+v", r)
	}
}

func TestPostgresConnectorAlertClaimIntegration(t *testing.T) {
	p := startPostgres(t)
	now := time.Now().UTC()
	cooldown := 6 * time.Hour

	// Many replicas racing for one alert: exactly one wins.
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := p.ClaimConnectorAlert("c1", "reconnects", now, cooldown)
			if err != nil {
				t.Errorf("claim: %v", err)
			}
			if ok {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("%d claims won, want 1", won.Load())
	}
	if ok, _ := p.ClaimConnectorAlert("c1", "loop", now, cooldown); !ok {
		t.Fatal("a different problem on the same connector was held back")
	}
	if ok, _ := p.ClaimConnectorAlert("c1", "reconnects", now.Add(cooldown-time.Second), cooldown); ok {
		t.Fatal("claimed again inside the cooldown")
	}
	if ok, _ := p.ClaimConnectorAlert("c1", "reconnects", now.Add(cooldown), cooldown); !ok {
		t.Fatal("not claimable once the cooldown passed")
	}

	// A claim whose mail failed is released and can be taken again at once.
	at := now.Add(cooldown)
	if err := p.ReleaseConnectorAlert("c1", "reconnects", at); err != nil {
		t.Fatal(err)
	}
	if ok, _ := p.ClaimConnectorAlert("c1", "reconnects", at, cooldown); !ok {
		t.Fatal("a released claim could not be taken again")
	}
}
