// Postgres RunEventBus: LISTEN/NOTIFY. Broadcast to every current listener is
// exactly NOTIFY's semantics and exactly what an SSE frame needs, which is why
// this path takes the tool the reply hand-off could not (a reply must be consumed
// once, so it needs a table). LISTEN is session state, so the listening connection
// is opened outside the pool and held for the subscription's life: a pooled
// connection handed back between statements would lose the registration. For the
// same reason this does not survive a transaction-pooling proxy in front of
// Postgres (pgbouncer pool_mode=transaction); the api connects direct.
package store

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// runEventChannel is the NOTIFY channel run-status changes broadcast on.
const runEventChannel = "dagweave_run_events"

// runEventRetry paces reconnection after the listening connection drops.
const runEventRetry = time.Second

// NotifyRunEvent broadcasts through the pool; the notice is tiny, so no batching.
func (p *Postgres) NotifyRunEvent(n RunEventNotice) error {
	payload, err := json.Marshal(n)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(context.Background(),
		`SELECT pg_notify($1, $2)`, runEventChannel, string(payload))
	return err
}

// ListenRunEvents LISTENs before returning, so a boot-time failure is reported.
func (p *Postgres) ListenRunEvents(ctx context.Context) (<-chan RunEventNotice, error) {
	conn, err := p.listenConn(ctx)
	if err != nil {
		return nil, err
	}
	ch := make(chan RunEventNotice, runNoticeBuffer)
	go func() {
		for {
			err := forwardRunEvents(ctx, conn, ch)
			_ = conn.Close(context.Background())
			if ctx.Err() != nil {
				return
			}
			log.Printf("store: run-event listener dropped: %v", err)
			if conn, err = p.relistenConn(ctx); err != nil {
				return
			}
		}
	}()
	return ch, nil
}

// dial opens a connection outside the pool.
//
// Through pgxpool.ParseConfig, not pgx's: the URL carries pool_max_conns, which
// only the pool parser knows. pgx.Connect hands an unknown key straight to the
// server, which answers FATAL: unrecognized configuration parameter. A
// DATABASE_URL carrying pool_max_conns is that case.
func (p *Postgres) dial(ctx context.Context) (*pgx.Conn, error) {
	cfg, err := pgxpool.ParseConfig(p.databaseURL)
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, cfg.ConnConfig)
}

// listenConn opens a connection outside the pool and registers it for the channel.
func (p *Postgres) listenConn(ctx context.Context) (*pgx.Conn, error) {
	conn, err := p.dial(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+runEventChannel); err != nil {
		_ = conn.Close(context.Background())
		return nil, err
	}
	return conn, nil
}

// relistenConn retries the listening connection until it takes or ctx ends.
func (p *Postgres) relistenConn(ctx context.Context) (*pgx.Conn, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(runEventRetry):
		}
		conn, err := p.listenConn(ctx)
		if err == nil {
			return conn, nil
		}
		log.Printf("store: run-event listener reconnect: %v", err)
	}
}

// forwardRunEvents pumps one connection's notifications until it or ctx dies.
func forwardRunEvents(ctx context.Context, conn *pgx.Conn, ch chan RunEventNotice) error {
	for {
		note, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var n RunEventNotice
		if err := json.Unmarshal([]byte(note.Payload), &n); err != nil {
			log.Printf("store: undecodable run-event notice: %v", err)
			continue
		}
		// Dropped rather than queued, like the hub's send to a slow subscriber.
		select {
		case ch <- n:
		default:
		}
	}
}
