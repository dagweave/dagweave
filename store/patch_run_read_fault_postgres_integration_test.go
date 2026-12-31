//go:build pg_integration

package store

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// dropsPriorRead kills the connection under patchRun's read of the prior phase, which is how a Postgres blip lands on that one query.
type dropsPriorRead struct{ dropped atomic.Int32 }

func (d *dropsPriorRead) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "SELECT phase, argo_uid, nodes, finished_at, decisions FROM runs") {
		d.dropped.Add(1)
		_ = conn.PgConn().Conn().Close()
	}
	return ctx
}

func (d *dropsPriorRead) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// A report written without its prior phase cannot tell a first FAILED from a redelivered one, so it must not be written at all.
func TestPostgresPatchRunRefusesWhenThePriorReadFails(t *testing.T) {
	p := startPostgres(t)
	id, err := p.CreateRun(Run{OwnerID: "team-a", ConnectorID: "conn-1", WorkflowID: "wf", CommandID: "cmd-1", Phase: "RUNNING"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(p.databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	tr := &dropsPriorRead{}
	cfg.ConnConfig.Tracer = tr
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	faulty := &Postgres{pool: pool, databaseURL: p.databaseURL}

	_, err = faulty.UpdateRunStatus(RunStatusUpdate{OwnerID: "team-a", ConnectorID: "conn-1", CommandID: "cmd-1", Phase: "FAILED"})
	if tr.dropped.Load() == 0 {
		t.Fatal("the fault never fired, so this tested nothing")
	}
	if err == nil {
		t.Fatal("UpdateRunStatus succeeded without its prior-phase read")
	}
	got, err := p.GetRun(id, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != "RUNNING" {
		t.Fatalf("phase = %q, want RUNNING: the report was written anyway", got.Phase)
	}
}
