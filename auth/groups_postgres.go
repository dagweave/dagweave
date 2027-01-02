// Postgres groups/group_members implementation of GroupStore, twinning the
// Memory one in groups.go. NewPostgresStore applies the schema.
package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dagweave/dagweave/authz"
)

// groupColumns is the fixed SELECT list, so every read scans in the same order.
const groupColumns = `id, team_id, name, source, idp_group_id, sso_role, created_at, COALESCE(organisation_id, '')`

func scanGroup(row pgx.Row) (Group, error) {
	var g Group
	var ssoRole string
	err := row.Scan(&g.ID, &g.TeamID, &g.Name, &g.Source, &g.IDPGroupID, &ssoRole, &g.CreatedAt, &g.OrganisationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Group{}, ErrGroupNotFound
	}
	if err != nil {
		return Group{}, err
	}
	// sso_role is '' on every group nobody has mapped, which is the column's default and not a role that failed to parse.
	g.SSORole, _ = authz.ParseRole(ssoRole)
	return g, nil
}

func (p *PostgresStore) CreateGroup(ctx context.Context, g Group) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO groups (id, team_id, name, source, idp_group_id, sso_role, created_at, organisation_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`,
		g.ID, g.TeamID, g.Name, g.Source, g.IDPGroupID, g.SSORole.String(), g.CreatedAt, g.OrganisationID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrGroupExists
	}
	return err
}

func (p *PostgresStore) GetGroup(ctx context.Context, id string) (Group, error) {
	return scanGroup(p.pool.QueryRow(ctx, `SELECT `+groupColumns+` FROM groups WHERE id = $1`, id))
}

func (p *PostgresStore) ListGroups(ctx context.Context, teamID string) ([]Group, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT `+groupColumns+` FROM groups WHERE team_id = $1 ORDER BY name`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (p *PostgresStore) RenameGroup(ctx context.Context, id, name string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE groups SET name = $2 WHERE id = $1`, id, name)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrGroupExists
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrGroupNotFound
	}
	return nil
}

func (p *PostgresStore) DeleteGroup(ctx context.Context, id string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM groups WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrGroupNotFound
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM relation_tuples WHERE subject_type = $1 AND subject_id = $2`, subjectTypeGroup, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) AddGroupMember(ctx context.Context, m GroupMember) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO group_members (group_id, user_id, created_at)
		 VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		m.GroupID, m.UserID, m.CreatedAt)
	var pgErr *pgconn.PgError
	// A missing group arrives as a foreign-key violation, not a server error.
	if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
		return ErrGroupNotFound
	}
	return err
}

func (p *PostgresStore) RemoveGroupMember(ctx context.Context, groupID, userID string) error {
	_, err := p.pool.Exec(ctx,
		`DELETE FROM group_members WHERE group_id = $1 AND user_id = $2`, groupID, userID)
	return err
}

func (p *PostgresStore) ListGroupMembers(ctx context.Context, groupID string) ([]GroupMember, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT group_id, user_id, created_at FROM group_members
		 WHERE group_id = $1 ORDER BY created_at`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupMember{}
	for rows.Next() {
		var m GroupMember
		if err := rows.Scan(&m.GroupID, &m.UserID, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *PostgresStore) GroupIDsForUser(ctx context.Context, teamID, userID string) ([]string, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT gm.group_id FROM group_members gm
		 JOIN groups g ON g.id = gm.group_id
		 WHERE gm.user_id = $1 AND g.team_id = $2
		 ORDER BY gm.group_id`, userID, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Both stores satisfy GroupStore.
var (
	_ GroupStore = (*MemoryStore)(nil)
	_ GroupStore = (*PostgresStore)(nil)
)
