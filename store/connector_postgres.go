package store

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// connectorColumns is the fixed SELECT list, kept in one place so every read
// scans through scanConnector in the same order.
const connectorColumns = `id, owner_id, kind, owner_user_id, name, enrollment_token_hash, enrolled,
	public_key, connector_version, cluster_id, served_instances, run_identity_templates, status,
	created_at, last_seen_at, enrolled_at, enrollment_expires_at, local_grace_from`

// scannable is the subset of pgx.Row / pgx.Rows that scanConnector needs.
type scannable interface {
	Scan(dest ...any) error
}

// scanConnector reads one connector row in connectorColumns order.
func scanConnector(row scannable) (Connector, error) {
	var c Connector
	var served, menu []byte
	if err := row.Scan(
		&c.ID, &c.OwnerID, &c.Kind, &c.OwnerUserID, &c.Name, &c.EnrollmentTokenHash, &c.Enrolled,
		&c.PublicKey, &c.ConnectorVersion, &c.ClusterID, &served, &menu, &c.Status,
		&c.CreatedAt, &c.LastSeenAt, &c.EnrolledAt, &c.EnrollmentExpiresAt, &c.LocalGraceFrom,
	); err != nil {
		return Connector{}, err
	}
	if len(served) > 0 {
		if err := json.Unmarshal(served, &c.ServedInstances); err != nil {
			return Connector{}, err
		}
	}
	if len(menu) > 0 {
		if err := json.Unmarshal(menu, &c.RunIdentityTemplates); err != nil {
			return Connector{}, err
		}
	}
	return c, nil
}

func (p *Postgres) CreateConnector(ownerID, name string) (string, string, error) {
	return p.createConnector(ownerID, "", ConnectorKindCluster, name)
}

func (p *Postgres) CreateMachine(ownerID, userID, name string) (string, string, error) {
	return p.createConnector(ownerID, userID, ConnectorKindLocal, name)
}

func (p *Postgres) RevokeMachines(ownerID, userID string) ([]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`DELETE FROM connectors WHERE kind = $1 AND owner_id = $2 AND owner_user_id = $3 RETURNING id`,
		ConnectorKindLocal, ownerID, userID)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	sort.Strings(ids)
	return ids, nil
}

func (p *Postgres) RenewMachine(id string) (string, error) {
	token, err := newEnrollmentToken()
	if err != nil {
		return "", err
	}
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE connectors SET enrollment_token_hash = $2, enrollment_expires_at = $3, enrolled = false,
		 public_key = NULL, status = $4, heartbeat_sessions = '{}'
		 WHERE id = $1 AND kind = $5`,
		id, HashToken(token), enrollmentExpiry(p.EnrollmentTokenTTL), ConnectorStatusPending, ConnectorKindLocal)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", ErrNotFound
	}
	return token, nil
}

func (p *Postgres) createConnector(ownerID, userID, kind, name string) (string, string, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return "", "", err
	}
	id, err := newID()
	if err != nil {
		return "", "", err
	}
	token, err := newEnrollmentToken()
	if err != nil {
		return "", "", err
	}
	_, err = p.pool.Exec(context.Background(),
		`INSERT INTO connectors (id, owner_id, kind, owner_user_id, name, enrollment_token_hash, status, enrollment_expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, ownerID, kind, userID, name, HashToken(token), ConnectorStatusPending, enrollmentExpiry(p.EnrollmentTokenTTL))
	if err != nil {
		return "", "", err
	}
	return id, token, nil
}

func (p *Postgres) SeedConnector(ownerID, name, token string) (string, string, bool, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return "", "", false, err
	}
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", "", false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Every replica runs this at boot, and nothing unique stops two rows, so the lock makes the second find the first's.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('dagweave.seed_connector'))`); err != nil {
		return "", "", false, err
	}
	var id, owner string
	err = tx.QueryRow(ctx,
		`SELECT id, owner_id FROM connectors WHERE kind = $1 AND name = $2 ORDER BY created_at LIMIT 1`,
		ConnectorKindCluster, name).Scan(&id, &owner)
	if err == nil {
		return id, owner, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, err
	}
	if id, err = newID(); err != nil {
		return "", "", false, err
	}
	// No expiry: the operator's token sits in a Secret until the connector's first boot spends it.
	if _, err := tx.Exec(ctx,
		`INSERT INTO connectors (id, owner_id, kind, owner_user_id, name, enrollment_token_hash, status)
		 VALUES ($1, $2, $3, '', $4, $5, $6)`,
		id, ownerID, ConnectorKindCluster, name, HashToken(token), ConnectorStatusPending); err != nil {
		return "", "", false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", false, err
	}
	return id, ownerID, true, nil
}

func (p *Postgres) GetConnector(id, ownerID string) (Connector, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+connectorColumns+` FROM connectors WHERE id = $1 AND owner_id = $2`, id, ownerID)
	c, err := scanConnector(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	return c, err
}

func (p *Postgres) ListConnectors(ownerID string) ([]Connector, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+connectorColumns+` FROM connectors WHERE owner_id = $1 ORDER BY created_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Connector{}
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteConnector(id, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM connectors WHERE id = $1 AND owner_id = $2`, id, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetConnectorByTokenHash(hash string) (Connector, error) {
	// A spent token is stored as the empty hash, which no real token hashes to.
	if hash == "" {
		return Connector{}, ErrNotFound
	}
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+connectorColumns+` FROM connectors WHERE enrollment_token_hash = $1`, hash)
	c, err := scanConnector(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	return c, err
}

func (p *Postgres) GetConnectorByID(id string) (Connector, error) {
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+connectorColumns+` FROM connectors WHERE id = $1`, id)
	c, err := scanConnector(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	return c, err
}

func (p *Postgres) StartLocalGrace(id string, at time.Time) (time.Time, error) {
	var from time.Time
	err := p.pool.QueryRow(context.Background(),
		`UPDATE connectors SET local_grace_from = COALESCE(local_grace_from, $2) WHERE id = $1 RETURNING local_grace_from`,
		id, at).Scan(&from)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, ErrNotFound
	}
	return from, err
}

func (p *Postgres) GetConnectorByPublicKey(publicKey []byte) (Connector, error) {
	// A pending connector's key is NULL, which an empty argument must not match.
	if len(publicKey) == 0 {
		return Connector{}, ErrNotFound
	}
	row := p.pool.QueryRow(context.Background(),
		`SELECT `+connectorColumns+` FROM connectors WHERE public_key = $1`, publicKey)
	c, err := scanConnector(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	return c, err
}

func (p *Postgres) BindEnrollment(id string, publicKey []byte, clusterID, version string) error {
	// enrolled = false is the guard: a second caller racing the first finds no row, and the time predicate does the same for a token that sat unredeemed too long.
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE connectors SET public_key = $2, cluster_id = $3, connector_version = $4,
		 enrolled = true, status = $5, enrolled_at = now(), last_seen_at = now(),
		 enrollment_token_hash = ''
		 WHERE id = $1 AND enrolled = false
		   AND (enrollment_expires_at IS NULL OR enrollment_expires_at > now())`,
		id, publicKey, clusterID, version, ConnectorStatusOnline)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkOfflineConnectors flips stale-heartbeat connectors from "online" to
// "offline" in a single atomic UPDATE ... RETURNING, so even with concurrent
// sweeps each online->offline transition is claimed by exactly one caller (the
// WHERE status = 'online' predicate is the guard). See the ConnectorStore doc.
func (p *Postgres) MarkOfflineConnectors(before time.Time) ([]Connector, error) {
	// The email covers every run that went quiet, so none of them is left to keep a later goodbye online.
	rows, err := p.pool.Query(context.Background(),
		`UPDATE connectors SET status = $2, heartbeat_sessions = '{}'
		 WHERE enrolled = true AND status = $3
		   AND last_seen_at IS NOT NULL AND last_seen_at < $1
		 RETURNING `+connectorColumns,
		before, ConnectorStatusOffline, ConnectorStatusOnline)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Connector{}
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (p *Postgres) TouchHeartbeat(id, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error {
	return p.TouchHeartbeatInSession(id, "", version, served, menu, status)
}

func (p *Postgres) TouchHeartbeatInSession(id, session, version string, served []ServedInstance, menu []RunIdentityTemplate, status string) error {
	servedJSON, err := json.Marshal(served)
	if err != nil {
		return err
	}
	menuJSON, err := json.Marshal(menu)
	if err != nil {
		return err
	}
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Locked for the read, so two racing beats cannot both decide from the same sessions.
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT heartbeat_sessions FROM connectors WHERE id = $1 FOR UPDATE`, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var sessions map[string]beatSession
	if err := json.Unmarshal(raw, &sessions); err != nil {
		return err
	}
	status, next, apply := applyHeartbeat(sessions, session, status, time.Now())
	if !apply {
		return nil
	}
	nextJSON, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE connectors SET
		 connector_version = CASE WHEN $2 = '' THEN connector_version ELSE $2 END,
		 served_instances = $3,
		 run_identity_templates = $5,
		 status = CASE WHEN $4 = '' THEN status ELSE $4 END,
		 heartbeat_sessions = $6,
		 last_seen_at = now()
		 WHERE id = $1`,
		id, version, servedJSON, status, menuJSON, nextJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ConsumeAssertionJTI wins or loses on the primary key, so two replicas racing the
// same replayed assertion cannot both accept it.
func (p *Postgres) ConsumeAssertionJTI(jti, connectorID string, notAfter time.Time) error {
	tag, err := p.pool.Exec(context.Background(),
		`INSERT INTO connector_assertion_jtis (jti, connector_id, not_after)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (jti) DO UPDATE SET connector_id = EXCLUDED.connector_id, not_after = EXCLUDED.not_after
		  WHERE connector_assertion_jtis.not_after <= now()`,
		jti, connectorID, notAfter)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrReplayedAssertion
	}
	return nil
}

func (p *Postgres) PruneAssertionJTIs() error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM connector_assertion_jtis WHERE not_after <= now()`)
	return err
}
