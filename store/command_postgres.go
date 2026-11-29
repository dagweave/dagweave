// Postgres CommandStore: the durable half of the connector command queue and the
// hand-off between API replicas. seq is a BIGSERIAL the database assigns, so
// enqueue order survives concurrent dispatches from different replicas. Claiming
// is SELECT ... FOR UPDATE SKIP LOCKED plus a lease column, so two replicas racing
// one connector cannot both take a command, and a lease left behind by a replica
// that died mid-delivery becomes claimable again once it expires rather than
// stranding the work. Replies park in their own table because the connector
// answers on the stream-holding replica, not the one whose request is blocked.
package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

func (p *Postgres) EnqueueCommand(c PendingCommand) error {
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO connector_commands (command_id, connector_id, payload, ephemeral)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (command_id) DO NOTHING`,
		c.CommandID, c.ConnectorID, c.Payload, c.Ephemeral)
	return err
}

func (p *Postgres) PendingCommands() ([]PendingCommand, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT seq, command_id, connector_id, payload, ephemeral, created_at
		 FROM connector_commands ORDER BY seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPendingCommands(rows)
}

func (p *Postgres) DeleteCommand(commandID string) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM connector_commands WHERE command_id = $1`, commandID)
	return err
}

// AckCommand needs no lease check: the row is keyed by command id alone, so a
// receipt that lands on the replica without the stream retires it just the same.
func (p *Postgres) AckCommand(commandID, connectorID string) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM connector_commands WHERE command_id = $1 AND connector_id = $2`,
		commandID, connectorID)
	return err
}

// ClaimCommands takes the lease in one statement, so the claim is the visibility.
// A connector's queue is claimable only up to its first live lease: skipping one
// and taking the next could deliver a run before the WorkflowTemplate it
// references, so a command waits until the lease in front of it is released or
// lapses.
func (p *Postgres) ClaimCommands(connectorIDs []string, holder string, leaseFor time.Duration) ([]PendingCommand, error) {
	if len(connectorIDs) == 0 {
		return []PendingCommand{}, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`WITH claimable AS (
		     SELECT command_id FROM connector_commands c
		      WHERE c.connector_id = ANY($1)
		        AND (c.lease_expires_at IS NULL OR c.lease_expires_at <= now())
		        AND NOT EXISTS (
		              SELECT 1 FROM connector_commands ahead
		               WHERE ahead.connector_id = c.connector_id
		                 AND ahead.seq < c.seq
		                 AND ahead.lease_expires_at > now()
		            )
		      ORDER BY c.seq
		        FOR UPDATE SKIP LOCKED
		 )
		 UPDATE connector_commands c
		    SET lease_holder = $2, lease_expires_at = now() + make_interval(secs => $3)
		   FROM claimable
		  WHERE c.command_id = claimable.command_id
		 RETURNING c.seq, c.command_id, c.connector_id, c.payload, c.ephemeral, c.created_at`,
		connectorIDs, holder, leaseFor.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// RETURNING has no ordering guarantee, so enqueue order is restored here.
	return scanPendingCommands(rows)
}

func (p *Postgres) ReleaseCommand(commandID string) error {
	_, err := p.pool.Exec(context.Background(),
		`UPDATE connector_commands SET lease_holder = '', lease_expires_at = NULL
		  WHERE command_id = $1`, commandID)
	return err
}

// PutCommandReply keeps the first reply, so a redelivered answer cannot overwrite it.
func (p *Postgres) PutCommandReply(commandID, connectorID string, payload []byte) error {
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO connector_command_replies (command_id, connector_id, payload)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (command_id) DO NOTHING`,
		commandID, connectorID, payload)
	return err
}

// TakeCommandReplies deletes as it reads, so exactly one replica gets each reply.
func (p *Postgres) TakeCommandReplies(commandIDs []string) (map[string]CommandReply, error) {
	out := map[string]CommandReply{}
	if len(commandIDs) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`DELETE FROM connector_command_replies WHERE command_id = ANY($1)
		 RETURNING command_id, connector_id, payload`, commandIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r CommandReply
		if err := rows.Scan(&id, &r.ConnectorID, &r.Payload); err != nil {
			return nil, err
		}
		out[id] = r
	}
	return out, rows.Err()
}

// HoldConnectorStream takes the lease unconditionally: the connector holds one
// stream, so the replica it just attached to is the holder by definition and an
// older replica's row is stale rather than in competition with it.
func (p *Postgres) HoldConnectorStream(connectorID, holder string, leaseFor time.Duration) error {
	_, err := p.pool.Exec(context.Background(),
		`UPDATE connectors
		    SET stream_holder = $2, stream_expires_at = now() + make_interval(secs => $3)
		  WHERE id = $1`, connectorID, holder, leaseFor.Seconds())
	return err
}

// DropConnectorStream is guarded on the holder so a stream that ended after the
// connector moved to another replica cannot clear the new replica's lease.
func (p *Postgres) DropConnectorStream(connectorID, holder string) error {
	_, err := p.pool.Exec(context.Background(),
		`UPDATE connectors SET stream_holder = NULL, stream_expires_at = NULL
		  WHERE id = $1 AND stream_holder = $2`, connectorID, holder)
	return err
}

// ConnectorStreamHeld reads a lapsed lease as absent, so a replica that died
// mid-stream stops answering for the connector without anything sweeping it.
func (p *Postgres) ConnectorStreamHeld(connectorID string) (bool, error) {
	var held bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT stream_holder IS NOT NULL AND stream_expires_at > now()
		   FROM connectors WHERE id = $1`, connectorID).Scan(&held)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	return held, err
}

// NoteOversizedReport keeps only the latest refusal, because a reader only ever
// asks whether one happened while it was waiting.
func (p *Postgres) NoteOversizedReport(connectorID string) error {
	_, err := p.pool.Exec(context.Background(),
		`UPDATE connectors SET oversized_report_at = now() WHERE id = $1`, connectorID)
	return err
}

// OversizedReportWithin measures the window on the database's clock, since the
// replica that refused the report is usually not the one asking and replica
// clocks can differ.
func (p *Postgres) OversizedReportWithin(connectorID string, within time.Duration) (bool, error) {
	var seen bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT coalesce(oversized_report_at > now() - make_interval(secs => $2), false)
		   FROM connectors WHERE id = $1`, connectorID, within.Seconds()).Scan(&seen)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	return seen, err
}

// PutConnectorRevocation keeps one row per connector however many deletes race.
func (p *Postgres) PutConnectorRevocation(connectorID string) error {
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO connector_revocations (connector_id) VALUES ($1)
		 ON CONFLICT (connector_id) DO NOTHING`, connectorID)
	return err
}

// TakeConnectorRevocations deletes as it reads, like the reply hand-off it mirrors.
func (p *Postgres) TakeConnectorRevocations(connectorIDs []string) ([]string, error) {
	out := []string{}
	if len(connectorIDs) == 0 {
		return out, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`DELETE FROM connector_revocations WHERE connector_id = ANY($1)
		 RETURNING connector_id`, connectorIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (p *Postgres) ReapStaleCommands(olderThan time.Duration) error {
	ctx := context.Background()
	secs := olderThan.Seconds()
	if _, err := p.pool.Exec(ctx,
		`DELETE FROM connector_commands
		  WHERE ephemeral AND created_at < now() - make_interval(secs => $1)`, secs); err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx,
		`DELETE FROM connector_command_replies
		  WHERE created_at < now() - make_interval(secs => $1)`, secs); err != nil {
		return err
	}
	// A revocation nobody collected means no replica held that stream.
	_, err := p.pool.Exec(ctx,
		`DELETE FROM connector_revocations
		  WHERE created_at < now() - make_interval(secs => $1)`, secs)
	return err
}

// scanPendingCommands reads a command result set back in enqueue order.
func scanPendingCommands(rows pgx.Rows) ([]PendingCommand, error) {
	out := []PendingCommand{}
	for rows.Next() {
		var c PendingCommand
		if err := rows.Scan(&c.Seq, &c.CommandID, &c.ConnectorID, &c.Payload, &c.Ephemeral, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortBySeq(out)
	return out, nil
}
