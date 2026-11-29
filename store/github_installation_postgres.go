package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

const githubInstallationColumns = `installation_id, owner_id, account_login, claimed_by, claimed_at`

func scanGitHubInstallation(row scannable) (GitHubInstallation, error) {
	var inst GitHubInstallation
	if err := row.Scan(&inst.ID, &inst.OwnerID, &inst.AccountLogin, &inst.ClaimedBy, &inst.ClaimedAt); err != nil {
		return GitHubInstallation{}, err
	}
	return inst, nil
}

// ClaimGitHubInstallation binds the installation to a team, or refreshes the row
// when the same team re-claims it after a reinstall. The WHERE on the DO UPDATE
// is what makes first-claim-win: a second team's insert conflicts, updates
// nothing, returns no row, and comes back as ErrAlreadyClaimed.
func (p *Postgres) ClaimGitHubInstallation(inst GitHubInstallation) error {
	if err := p.requireOwner(inst.OwnerID); err != nil {
		return err
	}
	row := p.pool.QueryRow(context.Background(),
		`INSERT INTO github_installations (installation_id, owner_id, account_login, claimed_by)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (installation_id) DO UPDATE
		   SET account_login = EXCLUDED.account_login,
		       claimed_by    = EXCLUDED.claimed_by,
		       claimed_at    = now()
		   WHERE github_installations.owner_id = EXCLUDED.owner_id
		 RETURNING `+githubInstallationColumns,
		inst.ID, inst.OwnerID, inst.AccountLogin, inst.ClaimedBy)
	_, err := scanGitHubInstallation(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAlreadyClaimed
	}
	return err
}

func (p *Postgres) GitHubInstallationOwner(installationID int64) (string, error) {
	var owner string
	err := p.pool.QueryRow(context.Background(),
		`SELECT owner_id FROM github_installations WHERE installation_id = $1`, installationID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

func (p *Postgres) GitHubInstallationsForOwner(ownerID string) ([]GitHubInstallation, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT `+githubInstallationColumns+` FROM github_installations
		 WHERE owner_id = $1 ORDER BY claimed_at DESC`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitHubInstallation{}
	for rows.Next() {
		inst, err := scanGitHubInstallation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

// GitHubAccountOwner resolves the account a repo's owner segment names back to
// the team that claimed its installation, matched the way GitHub treats logins.
// Newest first, because an account that uninstalled and reinstalled leaves the
// row for the dead installation behind.
func (p *Postgres) GitHubAccountOwner(accountLogin string) (string, error) {
	if accountLogin == "" {
		return "", ErrNotFound
	}
	var owner string
	err := p.pool.QueryRow(context.Background(),
		`SELECT owner_id FROM github_installations
		 WHERE lower(account_login) = lower($1) ORDER BY claimed_at DESC LIMIT 1`, accountLogin).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

func (p *Postgres) ReleaseGitHubInstallation(installationID int64, ownerID string) error {
	tag, err := p.pool.Exec(context.Background(),
		`DELETE FROM github_installations WHERE installation_id = $1 AND owner_id = $2`, installationID, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
