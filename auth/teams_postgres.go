package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dagweave/dagweave/authz"
)

// teamColumns is the fixed SELECT list, kept in one place so every read scans
// through scanTeam in the same order.
const teamColumns = `id, name, slug, personal, created_at,
	notify_on_failure, notify_email, slack_webhook_url, mute_connector_offline,
	dispatch_scoping, sa_auto_approve, organisation_id`

func scanTeam(row pgx.Row) (Team, error) {
	var t Team
	err := row.Scan(&t.ID, &t.Name, &t.Slug, &t.Personal, &t.CreatedAt,
		&t.NotifyOnFailure, &t.NotifyEmail, &t.SlackWebhookURL, &t.MuteConnectorOffline,
		&t.DispatchScoping, &t.SAAutoApprove, &t.OrganisationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Team{}, ErrTeamNotFound
	}
	if err != nil {
		return Team{}, err
	}
	return t, nil
}

func (p *PostgresStore) CreateTeam(ctx context.Context, t Team) error {
	_, err := p.pool.Exec(ctx,
		`INSERT INTO teams (id, name, slug, personal, created_at, mute_connector_offline, notify_on_failure)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		t.ID, t.Name, t.Slug, t.Personal, t.CreatedAt, t.MuteConnectorOffline, t.NotifyOnFailure)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
		return ErrTeamExists
	}
	return err
}

func (p *PostgresStore) GetTeam(ctx context.Context, id string) (Team, error) {
	return scanTeam(p.pool.QueryRow(ctx,
		`SELECT `+teamColumns+` FROM teams WHERE id = $1`, id))
}

func (p *PostgresStore) RenameTeam(ctx context.Context, teamID, name string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE teams SET name = $2 WHERE id = $1`, teamID, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTeamNotFound
	}
	return nil
}

func (p *PostgresStore) GetNotificationSettings(ctx context.Context, teamID string) (NotificationSettings, error) {
	var (
		on, approval, muted bool
		email, slack        *string
	)
	err := p.pool.QueryRow(ctx,
		`SELECT notify_on_failure, notify_email, slack_webhook_url, mute_connector_offline, notify_on_approval FROM teams WHERE id = $1`, teamID).
		Scan(&on, &email, &slack, &muted, &approval)
	if errors.Is(err, pgx.ErrNoRows) {
		return NotificationSettings{}, ErrTeamNotFound
	}
	if err != nil {
		return NotificationSettings{}, err
	}
	s := NotificationSettings{NotifyOnFailure: on, NotifyOnApproval: approval, MuteConnectorOffline: muted}
	if email != nil {
		s.NotifyEmail = *email
	}
	if slack != nil {
		s.SlackWebhookURL = *slack
	}
	return s, nil
}

func (p *PostgresStore) SetNotificationSettings(ctx context.Context, teamID string, s NotificationSettings) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE teams SET notify_on_failure = $2, notify_email = $3, slack_webhook_url = $4,
		        mute_connector_offline = $5, notify_on_approval = $6 WHERE id = $1`,
		teamID, s.NotifyOnFailure, strPtrOrNil(s.NotifyEmail), strPtrOrNil(s.SlackWebhookURL),
		s.MuteConnectorOffline, s.NotifyOnApproval)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTeamNotFound
	}
	return nil
}

func (p *PostgresStore) SetDispatchScoping(ctx context.Context, teamID, mode string) error {
	tag, err := p.pool.Exec(ctx, `UPDATE teams SET dispatch_scoping = $2 WHERE id = $1`, teamID, mode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTeamNotFound
	}
	return nil
}

func (p *PostgresStore) SetSAAutoApprove(ctx context.Context, teamID string, on bool) error {
	tag, err := p.pool.Exec(ctx, `UPDATE teams SET sa_auto_approve = $2 WHERE id = $1`, teamID, on)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTeamNotFound
	}
	return nil
}

func (p *PostgresStore) AddMember(ctx context.Context, m TeamMember) error {
	_, err := p.pool.Exec(ctx,
		`WITH back AS (DELETE FROM removal_notices WHERE id = $5)
		 INSERT INTO team_members (team_id, user_id, role, created_at)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (team_id, user_id) DO NOTHING`,
		m.TeamID, m.UserID, m.Role.String(), m.CreatedAt, removalNoticeID(m.TeamID, m.UserID))
	return err
}

func (p *PostgresStore) GetMembership(ctx context.Context, teamID, userID string) (TeamMember, error) {
	var m TeamMember
	var role string
	err := p.pool.QueryRow(ctx,
		`SELECT team_id, user_id, role, created_at, mute_alerts, sso_signed_in_at
		 FROM team_members WHERE team_id = $1 AND user_id = $2`, teamID, userID).
		Scan(&m.TeamID, &m.UserID, &role, &m.CreatedAt, &m.MuteAlerts, &m.SSOSignedInAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return TeamMember{}, ErrMemberNotFound
	}
	if err != nil {
		return TeamMember{}, err
	}
	parsed, ok := authz.ParseRole(role)
	if !ok {
		return TeamMember{}, fmt.Errorf("%w: team %s user %s holds %q", authz.ErrUndefinedRole, teamID, userID, role)
	}
	m.Role = parsed
	return m, nil
}

func (p *PostgresStore) ListMembers(ctx context.Context, teamID string) ([]TeamMember, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT team_id, user_id, role, created_at, mute_alerts, sso_signed_in_at
		 FROM team_members WHERE team_id = $1 ORDER BY created_at`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TeamMember{}
	for rows.Next() {
		var m TeamMember
		var role string
		if err := rows.Scan(&m.TeamID, &m.UserID, &role, &m.CreatedAt, &m.MuteAlerts, &m.SSOSignedInAt); err != nil {
			return nil, err
		}
		parsed, ok := authz.ParseRole(role)
		if !ok {
			return nil, fmt.Errorf("%w: team %s user %s holds %q", authz.ErrUndefinedRole, m.TeamID, m.UserID, role)
		}
		m.Role = parsed
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *PostgresStore) UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE team_members SET role = $3 WHERE team_id = $1 AND user_id = $2`, teamID, userID, role.String())
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	return nil
}

func (p *PostgresStore) SetAlertMute(ctx context.Context, teamID, userID string, muted bool) error {
	ct, err := p.pool.Exec(ctx,
		`UPDATE team_members SET mute_alerts = $3 WHERE team_id = $1 AND user_id = $2`, teamID, userID, muted)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	return nil
}

func (p *PostgresStore) RemoveMember(ctx context.Context, teamID, userID string) error {
	return p.removeMember(ctx, teamID, userID, false)
}

func (p *PostgresStore) RemoveMemberByOther(ctx context.Context, teamID, userID string) error {
	return p.removeMember(ctx, teamID, userID, true)
}

func (p *PostgresStore) removeMember(ctx context.Context, teamID, userID string, notice bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	ct, err := tx.Exec(ctx,
		`DELETE FROM team_members WHERE team_id = $1 AND user_id = $2`, teamID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrMemberNotFound
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM group_members WHERE user_id = $2
		 AND group_id IN (SELECT id FROM groups WHERE team_id = $1)`, teamID, userID); err != nil {
		return err
	}
	if notice {
		if _, err := tx.Exec(ctx,
			`INSERT INTO removal_notices (id, user_id, team_name)
			 SELECT $3, $2, name FROM teams WHERE id = $1
			 ON CONFLICT (id) DO UPDATE SET team_name = excluded.team_name`,
			teamID, userID, removalNoticeID(teamID, userID)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (p *PostgresStore) RemovalNotices(ctx context.Context, userID string) ([]RemovalNotice, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, user_id, team_name FROM removal_notices WHERE user_id = $1 ORDER BY team_name, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemovalNotice{}
	for rows.Next() {
		var n RemovalNotice
		if err := rows.Scan(&n.ID, &n.UserID, &n.TeamName); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (p *PostgresStore) DismissRemovalNotice(ctx context.Context, userID, id string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM removal_notices WHERE id = $1 AND user_id = $2`, id, userID)
	return err
}

func (p *PostgresStore) ListTeamsForUser(ctx context.Context, userID string) ([]Team, error) {
	// A join needs every column qualified, and the copy that forced drifted off scanTeam; membership as a subquery keeps one list.
	rows, err := p.pool.Query(ctx,
		`SELECT `+teamColumns+`
		 FROM teams
		 WHERE id IN (SELECT team_id FROM team_members WHERE user_id = $1)
		 ORDER BY created_at DESC`, userID)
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

func (p *PostgresStore) SetActiveTeam(ctx context.Context, tokenHash, teamID string) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE sessions SET active_team_id = $2 WHERE token_hash = $1`, tokenHash, teamID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrSessionNotFound
	}
	return nil
}

func (p *PostgresStore) SetDefaultTeam(ctx context.Context, userID, teamID string) error {
	tag, err := p.pool.Exec(ctx,
		`UPDATE users SET default_team_id = $2 WHERE id = $1`, userID, teamID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	return nil
}

// personalTeamNameSQL is PersonalTeamName over users.email, for the rows the backfill mints.
const personalTeamNameSQL = `COALESCE(
	upper(left(substring(split_part(email, '@', 1) from '^[._+-]*([^._+-]+)'), 1))
	|| substr(substring(split_part(email, '@', 1) from '^[._+-]*([^._+-]+)'), 2)
	|| '''s team', email)`

// BackfillPersonalTeams creates, in one transaction, a personal team (id =
// user.id) plus an owner membership for every user that lacks one, and points
// default_team_id at it. All three statements are idempotent (ON CONFLICT DO
// NOTHING / IS NULL guard), so re-running is safe. Because teams.id = users.id,
// every existing owner_id row is owned by that user's personal team with no row
// rewrite.
func (p *PostgresStore) BackfillPersonalTeams(ctx context.Context) (int, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`INSERT INTO teams (id, name, personal)
		 SELECT id, `+personalTeamNameSQL+`, true FROM users
		 ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		return 0, err
	}
	created := int(tag.RowsAffected())

	if _, err := tx.Exec(ctx,
		`INSERT INTO team_members (team_id, user_id, role)
		 SELECT id, id, $1 FROM users
		 ON CONFLICT (team_id, user_id) DO NOTHING`, RoleOwner.String()); err != nil {
		return 0, err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE users SET default_team_id = id WHERE default_team_id IS NULL`); err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return created, nil
}

// Both stores satisfy TeamStore. Nothing unmounts without it: granteeInOwningTeam
// answers true with no team store, and ssoEnforcedFor lets a password past on a team
// that requires SSO.
var (
	_ TeamStore = (*MemoryStore)(nil)
	_ TeamStore = (*PostgresStore)(nil)
)
