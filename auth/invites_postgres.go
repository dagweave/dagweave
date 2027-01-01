package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dagweave/dagweave/authz"
)

const inviteColumns = `id, team_id, email, role, token_hash, COALESCE(mail_token_hash, ''), created_at, expires_at, accepted_at`

func scanInvite(row interface{ Scan(...any) error }) (TeamInvite, error) {
	var inv TeamInvite
	var role string
	if err := row.Scan(&inv.ID, &inv.TeamID, &inv.Email, &role, &inv.TokenHash, &inv.MailTokenHash,
		&inv.CreatedAt, &inv.ExpiresAt, &inv.AcceptedAt); err != nil {
		return TeamInvite{}, err
	}
	parsed, ok := authz.ParseRole(role)
	if !ok {
		return TeamInvite{}, fmt.Errorf("%w: invite %s holds %q", authz.ErrUndefinedRole, inv.ID, role)
	}
	inv.Role = parsed
	return inv, nil
}

func (p *PostgresStore) CreateInvite(ctx context.Context, inv TeamInvite) (string, error) {
	if inv.AcceptedAt != nil {
		return "", ErrInviteAcceptedAtCreation
	}
	if inv.ID == "" {
		id, err := NewUserID()
		if err != nil {
			return "", err
		}
		inv.ID = id
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx,
		`INSERT INTO team_invites (id, team_id, email, role, token_hash, mail_token_hash, created_at, expires_at)
		 VALUES ($1,$2,$3,$4,$5,NULLIF($6, ''),$7,$8)`,
		inv.ID, inv.TeamID, inv.Email, inv.Role.String(), inv.TokenHash, inv.MailTokenHash, inv.CreatedAt, inv.ExpiresAt)
	if err != nil {
		return "", err
	}
	return inv.ID, nil
}

func (p *PostgresStore) InviteByHash(ctx context.Context, hash string) (TeamInvite, error) {
	inv, err := scanInvite(p.pool.QueryRow(ctx,
		`SELECT `+inviteColumns+` FROM team_invites
		 WHERE (token_hash = $1 OR mail_token_hash = $1) AND accepted_at IS NULL AND expires_at > now()`, hash))
	if errors.Is(err, pgx.ErrNoRows) {
		return TeamInvite{}, ErrInviteNotFound
	}
	return inv, err
}

func (p *PostgresStore) ListInvites(ctx context.Context, teamID string) ([]TeamInvite, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+inviteColumns+` FROM team_invites
		 WHERE team_id = $1 AND accepted_at IS NULL AND expires_at > now()
		 ORDER BY created_at DESC`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamInvite{}
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (p *PostgresStore) AcceptInvite(ctx context.Context, hash, userID string, at time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, teamID, role string
	err = tx.QueryRow(ctx,
		`UPDATE team_invites SET accepted_at = $2
		 WHERE (token_hash = $1 OR mail_token_hash = $1) AND accepted_at IS NULL AND expires_at > now()
		 RETURNING id, team_id, role`, hash, at).Scan(&id, &teamID, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInviteNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO team_members (team_id, user_id, role, created_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (team_id, user_id) DO NOTHING`, teamID, userID, role, at); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM removal_notices WHERE id = $1`, removalNoticeID(teamID, userID)); err != nil {
		return err
	}
	// A mapped group's membership is the directory's, so an invite never lands in one.
	if _, err := tx.Exec(ctx,
		`INSERT INTO group_members (group_id, user_id, created_at)
		 SELECT tig.group_id, $2, $3 FROM team_invite_groups tig JOIN groups g ON g.id = tig.group_id
		 WHERE tig.invite_id = $1 AND g.team_id = $4 AND g.source = 'manual'
		 ON CONFLICT DO NOTHING`, id, userID, at, teamID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) RenewInvite(ctx context.Context, id, teamID, tokenHash, mailTokenHash string, expiresAt time.Time) (TeamInvite, error) {
	inv, err := scanInvite(p.pool.QueryRow(ctx,
		`UPDATE team_invites SET token_hash = $3, mail_token_hash = NULLIF($4, ''), expires_at = $5
		 WHERE id = $1 AND team_id = $2 AND accepted_at IS NULL
		 RETURNING `+inviteColumns, id, teamID, tokenHash, mailTokenHash, expiresAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return TeamInvite{}, ErrInviteNotFound
	}
	return inv, err
}

func (p *PostgresStore) DeleteInvite(ctx context.Context, id, teamID string) error {
	ct, err := p.pool.Exec(ctx,
		`DELETE FROM team_invites WHERE id = $1 AND team_id = $2`, id, teamID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrInviteNotFound
	}
	return nil
}

func (p *PostgresStore) AddInviteToGroup(ctx context.Context, inviteID, groupID string, at time.Time) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO team_invite_groups (invite_id, group_id, created_at) VALUES ($1, $2, $3)
		 ON CONFLICT DO NOTHING`, inviteID, groupID, at)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
		if strings.Contains(pgErr.ConstraintName, "group_id") {
			return ErrGroupNotFound
		}
		return ErrInviteNotFound
	}
	return err
}

func (p *PostgresStore) RemoveInviteFromGroup(ctx context.Context, inviteID, groupID string) error {
	_, err := p.pool.Exec(ctx,
		`DELETE FROM team_invite_groups WHERE invite_id = $1 AND group_id = $2`, inviteID, groupID)
	return err
}

func (p *PostgresStore) ListGroupInvites(ctx context.Context, groupID string) ([]TeamInvite, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+inviteColumns+` FROM team_invites
		 WHERE id IN (SELECT invite_id FROM team_invite_groups WHERE group_id = $1)
		   AND accepted_at IS NULL AND expires_at > now()
		 ORDER BY created_at`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamInvite{}
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// Both stores satisfy InviteStore.
var (
	_ InviteStore = (*MemoryStore)(nil)
	_ InviteStore = (*PostgresStore)(nil)
)
