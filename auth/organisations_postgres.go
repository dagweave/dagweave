package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (p *PostgresStore) CreateOrganisation(ctx context.Context, org Organisation, teamID, adminID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO organisations (id, name, created_at) VALUES ($1, $2, $3)`,
		org.ID, org.Name, org.CreatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO organisation_admins (organisation_id, user_id) VALUES ($1, $2)`,
		org.ID, adminID); err != nil {
		return err
	}
	if err := joinOrganisation(ctx, tx, org.ID, teamID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// joinOrganisation puts a team that is in no organisation into orgID.
func joinOrganisation(ctx context.Context, tx pgx.Tx, orgID, teamID string) error {
	tag, err := tx.Exec(ctx, `UPDATE teams SET organisation_id = $1 WHERE id = $2 AND organisation_id IS NULL`, orgID, teamID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM teams WHERE id = $1)`, teamID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrTeamNotFound
	}
	return ErrTeamInOrganisation
}

func (p *PostgresStore) GetOrganisation(ctx context.Context, id string) (Organisation, error) {
	var o Organisation
	err := p.pool.QueryRow(ctx, `SELECT id, name, created_at FROM organisations WHERE id = $1`, id).
		Scan(&o.ID, &o.Name, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organisation{}, ErrOrganisationNotFound
	}
	return o, err
}

func (p *PostgresStore) queryTeams(ctx context.Context, where string, args ...any) ([]Team, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+teamColumns+` FROM teams WHERE `+where+` ORDER BY name, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Team{}
	for rows.Next() {
		t, err := scanTeam(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (p *PostgresStore) OrganisationTeams(ctx context.Context, orgID string) ([]Team, error) {
	return p.queryTeams(ctx, `organisation_id = $1`, orgID)
}

func (p *PostgresStore) IsOrganisationAdmin(ctx context.Context, orgID, userID string) (bool, error) {
	var ok bool
	err := p.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM organisation_admins WHERE organisation_id = $1 AND user_id = $2)`,
		orgID, userID).Scan(&ok)
	return ok, err
}

func (p *PostgresStore) InviteTeam(ctx context.Context, orgID, teamID string) error {
	var inOrg *string
	err := p.pool.QueryRow(ctx, `SELECT organisation_id FROM teams WHERE id = $1`, teamID).Scan(&inOrg)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTeamNotFound
	}
	if err != nil {
		return err
	}
	if inOrg != nil {
		return ErrTeamInOrganisation
	}
	_, err = p.pool.Exec(ctx,
		`INSERT INTO organisation_invites (organisation_id, team_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		orgID, teamID)
	return err
}

func (p *PostgresStore) InvitedTeams(ctx context.Context, orgID string) ([]Team, error) {
	return p.queryTeams(ctx, `id IN (SELECT team_id FROM organisation_invites WHERE organisation_id = $1)`, orgID)
}

func (p *PostgresStore) TeamInvitations(ctx context.Context, teamID string) ([]Organisation, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT o.id, o.name, o.created_at FROM organisations o
		 JOIN organisation_invites i ON i.organisation_id = o.id
		 WHERE i.team_id = $1 ORDER BY o.name, o.id`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Organisation{}
	for rows.Next() {
		var o Organisation
		if err := rows.Scan(&o.ID, &o.Name, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (p *PostgresStore) AcceptOrganisationInvite(ctx context.Context, orgID, teamID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// An unknown team has no invite, which is the answer below.
	if _, err := lockTeamAndOrganisation(ctx, tx, teamID); err != nil && !errors.Is(err, ErrTeamNotFound) {
		return err
	}
	if err := lockOrganisation(ctx, tx, orgID); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `DELETE FROM organisation_invites WHERE organisation_id = $1 AND team_id = $2`, orgID, teamID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrOrganisationInviteNotFound
	}
	if err := joinOrganisation(ctx, tx, orgID, teamID); err != nil {
		return err
	}
	org, err := readOrganisationSSOState(ctx, tx, orgID, teamID)
	if err != nil {
		return err
	}
	if org.required {
		if err := restartTeamClocks(ctx, tx, teamID); err != nil {
			return err
		}
	} else if org.teamRequires && org.siblingRequires {
		return ErrSSOSetForOrganisation
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organisation_invites WHERE team_id = $1`, teamID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) LeaveOrganisation(ctx context.Context, teamID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	orgID, err := lockTeamAndOrganisation(ctx, tx, teamID)
	if err != nil {
		return err
	}
	org, err := readOrganisationSSOState(ctx, tx, orgID, teamID)
	if err != nil {
		return err
	}
	if org.required && org.teamRequires {
		if err := restartTeamClocks(ctx, tx, teamID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE teams SET organisation_id = NULL WHERE id = $1`, teamID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) OrganisationTeamIDs(ctx context.Context, teamIDs []string) ([]string, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT DISTINCT o.id FROM teams t JOIN teams o ON o.organisation_id = t.organisation_id
		 WHERE t.id = ANY($1) ORDER BY o.id`, teamIDs)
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
