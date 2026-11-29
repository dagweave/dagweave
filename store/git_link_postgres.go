package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const gitLinkColumns = `workflow_id, owner_id, repo, ref, path, commit_sha, content_hash, name, kind, state, error, synced_at, pr_url, pr_content_hash`

func scanGitLink(row scannable) (GitLink, error) {
	var l GitLink
	err := row.Scan(&l.WorkflowID, &l.OwnerID, &l.Repo, &l.Ref, &l.Path, &l.CommitSHA,
		&l.ContentHash, &l.Name, &l.Kind, &l.State, &l.Error, &l.SyncedAt, &l.PullRequest, &l.PullRequestHash)
	return l, err
}

func (p *Postgres) PutGitLink(l GitLink) error {
	if err := p.requireOwner(l.OwnerID); err != nil {
		return err
	}
	// The insert only lands on a workflow the owner holds, so a link can't claim someone else's row.
	tag, err := p.pool.Exec(context.Background(),
		`INSERT INTO git_links (`+gitLinkColumns+`)
		 SELECT id, owner_id, $3, $4, $5, $6, $7, $8, $9, $10, $11, now(), $12, $13
		   FROM workflows WHERE id = $1 AND owner_id = $2
		 ON CONFLICT (workflow_id) DO UPDATE SET
		   repo = EXCLUDED.repo, ref = EXCLUDED.ref, path = EXCLUDED.path,
		   commit_sha = EXCLUDED.commit_sha, content_hash = EXCLUDED.content_hash,
		   name = EXCLUDED.name, kind = EXCLUDED.kind, state = EXCLUDED.state,
		   error = EXCLUDED.error, synced_at = now(),
		   pr_url = EXCLUDED.pr_url, pr_content_hash = EXCLUDED.pr_content_hash`,
		l.WorkflowID, l.OwnerID, l.Repo, l.Ref, l.Path, l.CommitSHA, l.ContentHash,
		l.Name, l.Kind, l.State, l.Error, l.PullRequest, l.PullRequestHash)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return ErrAlreadyLinked
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) GetGitLink(workflowID, ownerID string) (GitLink, error) {
	l, err := scanGitLink(p.pool.QueryRow(context.Background(),
		`SELECT `+gitLinkColumns+` FROM git_links WHERE workflow_id = $1 AND owner_id = $2`,
		workflowID, ownerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return GitLink{}, ErrNotFound
	}
	return l, err
}

func (p *Postgres) GitLinksFor(ownerID, repo, ref string) ([]GitLink, error) {
	return p.queryGitLinks(`SELECT `+gitLinkColumns+` FROM git_links
		 WHERE owner_id = $1 AND lower(repo) = lower($2) AND ref = $3 ORDER BY path`, ownerID, repo, ref)
}

func (p *Postgres) GitLinksForOwner(ownerID string) ([]GitLink, error) {
	return p.queryGitLinks(`SELECT `+gitLinkColumns+` FROM git_links WHERE owner_id = $1 ORDER BY path`, ownerID)
}

func (p *Postgres) queryGitLinks(sql string, args ...any) ([]GitLink, error) {
	rows, err := p.pool.Query(context.Background(), sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitLink{}
	for rows.Next() {
		l, err := scanGitLink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (p *Postgres) DeleteGitLink(workflowID, ownerID string) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM git_links WHERE workflow_id = $1 AND owner_id = $2`, workflowID, ownerID)
	return err
}
