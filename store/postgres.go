package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dagweave/dagweave/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgUniqueViolation is the SQLSTATE Postgres returns for a unique-constraint
// conflict, used to turn a ResolveOrMint mint race into a re-read.
const pgUniqueViolation = "23505"

// textID reports whether id can be sent to a text column at all. A NUL or invalid
// UTF-8 byte in a link makes Postgres refuse the query, which would read as a server
// fault; no row can hold such an id, so the lookup answers "not found" instead.
func textID(id string) bool {
	return utf8.ValidString(id) && !strings.ContainsRune(id, 0)
}

// Postgres is a Store backed by a Postgres database. It is an optional
// implementation selected by Open when a DATABASE_URL is configured; the
// default runtime remains Memory and requires no database.
type Postgres struct {
	pool *pgxpool.Pool
	// Kept for the run-event listener, which needs a connection outside the pool.
	databaseURL string

	// EnrollmentTokenTTL overrides DefaultEnrollmentTokenTTL for tokens this store mints; zero keeps the default.
	EnrollmentTokenTTL time.Duration
	// RequireOwner refuses a row with an empty owner. main sets it when auth is on.
	RequireOwner bool
}

func (p *Postgres) requireOwner(owner string) error { return checkOwner(p.RequireOwner, owner) }

// Open selects a Store implementation from a database URL. An empty url returns
// an in-memory Store (the default, no-database runtime). A non-empty url
// connects to Postgres and migrates it. The context bounds connection
// and migration setup only.
func Open(ctx context.Context, databaseURL string) (Store, error) {
	if databaseURL == "" {
		return NewMemory(), nil
	}
	return NewPostgres(ctx, databaseURL)
}

// NewPostgres connects to Postgres and migrates it to the schema this binary carries, auth tables included: one sequence, one version number.
func NewPostgres(ctx context.Context, databaseURL string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Postgres{pool: pool, databaseURL: databaseURL}, nil
}

// Close releases the underlying connection pool.
func (p *Postgres) Close() { p.pool.Close() }

// Pool is the store's connection pool, for the auth store to share so the process holds one pool's worth of connections, not two.
func (p *Postgres) Pool() *pgxpool.Pool { return p.pool }

func (p *Postgres) List(ownerID string) ([]Summary, error) {
	// Namespace is derived from the IR's settings.namespace at read time (no
	// stored column), matching Memory's namespaceFromIR. labels defaults to '{}'.
	rows, err := p.pool.Query(context.Background(),
		`SELECT id, name, folder, COALESCE(ir->'settings'->>'namespace', ''), labels,
		        COALESCE(ir->>'generateName', ''), updated_at,
		        CASE WHEN jsonb_typeof(ir->'nodes') = 'array' THEN jsonb_array_length(ir->'nodes') ELSE 0 END,
		        COALESCE(ir->>'kind', '')
		 FROM workflows WHERE owner_id = $1 ORDER BY id`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Summary{}
	for rows.Next() {
		var s Summary
		var generateName string
		if err := rows.Scan(&s.ID, &s.Name, &s.Folder, &s.Namespace, &s.Labels, &generateName, &s.UpdatedAt, &s.NodeCount, &s.Kind); err != nil {
			return nil, err
		}
		s.Name = listName(s.Name, generateName)
		if len(s.Labels) == 0 {
			s.Labels = nil // keep the JSON omitempty behaviour identical to Memory.
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// WorkflowNames implements Store.
func (p *Postgres) WorkflowNames(ctx context.Context, ownerID string) (map[string]string, error) {
	rows, err := p.pool.Query(ctx,
		`SELECT id, name, COALESCE(ir->>'generateName', '') FROM workflows WHERE owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var id, name, generateName string
	_, err = pgx.ForEachRow(rows, []any{&id, &name, &generateName}, func() error {
		out[id] = listName(name, generateName)
		return nil
	})
	return out, err
}

// SetLabels implements Store, replacing the workflow's labels wholesale. Exact-
// owner match: globals (examples) are read-only to logged-in users.
func (p *Postgres) SetLabels(id, ownerID string, labels []string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE workflows SET labels = $3, updated_at = now() WHERE id = $1 AND owner_id = $2`,
		id, ownerID, normalizeLabels(labels))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) Get(id, ownerID string) (json.RawMessage, error) {
	if !textID(id) {
		return nil, ErrNotFound
	}
	var ir json.RawMessage
	// Not-found doubles as not-yours so ownership can't be probed by id.
	err := p.pool.QueryRow(context.Background(),
		`SELECT ir FROM workflows WHERE id = $1 AND owner_id = $2`,
		id, ownerID).Scan(&ir)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return ir, nil
}

func (p *Postgres) Create(ir json.RawMessage, name, folder, ownerID string) (string, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return "", err
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	_, err = p.pool.Exec(context.Background(),
		`INSERT INTO workflows (id, name, folder, ir, owner_id, updated_at) VALUES ($1, $2, $3, $4, $5, now())`,
		id, name, folder, ir, ownerID)
	if err != nil {
		return "", err
	}
	return id, nil
}

func (p *Postgres) Update(id, ownerID string, ir json.RawMessage, name, folder string) error {
	// Exact-owner match: globals (examples) are read-only to logged-in users.
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE workflows SET name = $3, folder = $4, ir = $5, updated_at = now() WHERE id = $1 AND owner_id = $2`,
		id, ownerID, name, folder, ir)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (p *Postgres) Delete(id, ownerID string) error {
	ctx := context.Background()
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// Exact-owner match: globals (examples) are read-only to logged-in users.
		var name, generateName string
		err := tx.QueryRow(ctx,
			`DELETE FROM workflows WHERE id = $1 AND owner_id = $2 RETURNING name, COALESCE(ir->>'generateName', '')`,
			id, ownerID).Scan(&name, &generateName)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO deleted_workflows (id, owner_id, name)
			 SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM runs WHERE owner_id = $2 AND workflow_id = $1)
			 ON CONFLICT (id) DO UPDATE SET owner_id = EXCLUDED.owner_id, name = EXCLUDED.name, deleted_at = now()`,
			id, ownerID, listName(name, generateName))
		return err
	})
}

// DeletedWorkflowNames implements Store.
func (p *Postgres) DeletedWorkflowNames(ctx context.Context, ownerID string) (map[string]string, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, name FROM deleted_workflows WHERE owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	var id, name string
	_, err = pgx.ForEachRow(rows, []any{&id, &name}, func() error {
		out[id] = name
		return nil
	})
	return out, err
}

// Seed writes a row owned by GlobalOwner under a fixed id. Only tests use it.
// An existing id is kept.
func (p *Postgres) Seed(id, name string, ir json.RawMessage) error {
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO workflows (id, name, folder, ir, owner_id) VALUES ($1, $2, '', $3, '')
		 ON CONFLICT (id) DO NOTHING`, id, name, ir)
	return err
}

// ResolveOrMint implements TemplateStore. It first tries to dedup on
// (owner_id, base, content_hash); a hit returns the existing name+version with no
// write. A miss mints version = max(version)+1 (first is 1), name = base-vN, and
// inserts. A concurrent minter can win the UNIQUE(owner_id, base, content_hash)
// or UNIQUE(owner_id, name) race between our max() read and INSERT, so on a
// unique-violation we re-read the winning row by content_hash and return it, so
// callers converge on one name.
func (p *Postgres) ResolveOrMint(ownerID, base, contentHash string, body, inputSchema json.RawMessage) (string, int, error) {
	if err := p.requireOwner(ownerID); err != nil {
		return "", 0, err
	}
	ctx := context.Background()

	// Fast path: an identical body already registered under this owner+base.
	name, version, err := p.lookupByHash(ctx, ownerID, base, contentHash)
	if err == nil {
		return name, version, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", 0, err
	}

	// Miss: mint the next version.
	var maxVersion int
	err = p.pool.QueryRow(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM workflow_templates WHERE owner_id = $1 AND base = $2`,
		ownerID, base).Scan(&maxVersion)
	if err != nil {
		return "", 0, err
	}
	version = maxVersion + 1
	name = fmt.Sprintf("%s-v%d", base, version)

	id, err := newID()
	if err != nil {
		return "", 0, err
	}
	// An empty (non-nil) json.RawMessage would bind as "" and Postgres rejects that
	// for the JSONB input_schema column (22P02); nil binds as NULL. Items with no
	// config schema legitimately pass empty here.
	if len(inputSchema) == 0 {
		inputSchema = nil
	}
	_, err = p.pool.Exec(ctx,
		`INSERT INTO workflow_templates (id, base, version, name, content_hash, body, input_schema, owner_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, base, version, name, contentHash, body, inputSchema, ownerID)
	if err == nil {
		return name, version, nil
	}
	// Lost the race: another caller inserted this body (or claimed this name)
	// first. Re-read the winner by content_hash and return its name+version.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return p.lookupByHash(ctx, ownerID, base, contentHash)
	}
	return "", 0, err
}

// lookupByHash returns the name+version of the row matching (owner, base, hash),
// or pgx.ErrNoRows if absent.
func (p *Postgres) lookupByHash(ctx context.Context, ownerID, base, contentHash string) (string, int, error) {
	var name string
	var version int
	err := p.pool.QueryRow(ctx,
		`SELECT name, version FROM workflow_templates
		 WHERE owner_id = $1 AND base = $2 AND content_hash = $3`,
		ownerID, base, contentHash).Scan(&name, &version)
	if err != nil {
		return "", 0, err
	}
	return name, version, nil
}

// GetTemplate implements TemplateStore; not-found doubles as not-yours.
func (p *Postgres) GetTemplate(ownerID, name string) (json.RawMessage, error) {
	_, body, err := p.GetTemplateRef(ownerID, name)
	return body, err
}

// GetTemplateRef implements TemplateStore.
func (p *Postgres) GetTemplateRef(ownerID, name string) (string, json.RawMessage, error) {
	var id string
	var body json.RawMessage
	err := p.pool.QueryRow(context.Background(),
		`SELECT id, body FROM workflow_templates WHERE name = $1 AND owner_id = $2`,
		name, ownerID).Scan(&id, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}
	return id, body, nil
}

// ListTemplateRefs implements TemplateStore.
func (p *Postgres) ListTemplateRefs(ctx context.Context) ([]TemplateRef, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, owner_id, name FROM workflow_templates`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TemplateRef])
}

// ListOwnerTemplateRefs implements TemplateStore.
func (p *Postgres) ListOwnerTemplateRefs(ctx context.Context, ownerID string) ([]TemplateRef, error) {
	rows, err := p.pool.Query(ctx, `SELECT id, owner_id, name FROM workflow_templates WHERE owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[TemplateRef])
}

// Arbitrary, and it must never change, like the migration lock's own id in db/migrate.go.
const templateShareLockID int64 = 9110254

// WithTemplateShareLock implements TemplateStore. The lock is session-scoped and sits on a
// connection outside the pool, because fn needs the pool and a pool may hold only one.
func (p *Postgres) WithTemplateShareLock(ctx context.Context, fn func()) error {
	conn, err := p.dial(ctx)
	if err != nil {
		return err
	}
	// Closing the connection is what gives the lock back.
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, templateShareLockID); err != nil {
		return err
	}
	fn()
	return nil
}

// ListVersions implements TemplateStore, ordered by version ascending.
func (p *Postgres) ListVersions(ownerID, base string) ([]TemplateSummary, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT name, base, version, content_hash, vetted, published FROM workflow_templates
		 WHERE owner_id = $1 AND base = $2 ORDER BY version`, ownerID, base)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TemplateSummary
	for rows.Next() {
		var s TemplateSummary
		if err := rows.Scan(&s.Name, &s.Base, &s.Version, &s.ContentHash, &s.Vetted, &s.Published); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListVersionsForBases implements TemplateStore, ordered by base then version
// ascending. The array predicate rides the same (owner_id, base, version) index
// the per-base read uses, so the whole set costs one probe rather than one each.
func (p *Postgres) ListVersionsForBases(ownerID string, bases []string) ([]TemplateSummary, error) {
	if len(bases) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`SELECT name, base, version, content_hash, vetted, published
		 FROM workflow_templates
		 WHERE owner_id = $1 AND base = ANY($2)
		 ORDER BY base, version`, ownerID, bases)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TemplateSummary
	for rows.Next() {
		var s TemplateSummary
		if err := rows.Scan(&s.Name, &s.Base, &s.Version, &s.ContentHash, &s.Vetted, &s.Published); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListBases implements TemplateStore, returning the owner's distinct base names.
func (p *Postgres) ListBases(ownerID string) ([]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT base FROM workflow_templates WHERE owner_id = $1 ORDER BY base`,
		ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListBasesPaged implements TemplateStore, returning a bounded, sorted window of the
// owner's distinct base names.
func (p *Postgres) ListBasesPaged(ownerID string, limit, offset int) ([]string, error) {
	limit, offset = normBasePage(limit, offset)
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT base FROM workflow_templates WHERE owner_id = $1
		 ORDER BY base LIMIT $2 OFFSET $3`, ownerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SetVetted implements TemplateStore, flipping the vetted flag on one minted
// version. ErrNotFound if the (owner, name) row does not exist.
func (p *Postgres) SetVetted(ownerID, name string, vetted bool) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE workflow_templates SET vetted = $3 WHERE owner_id = $1 AND name = $2`,
		ownerID, name, vetted)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPublished implements TemplateStore, flipping the
// published flag on one minted version. ErrNotFound if the (owner, name) row does
// not exist.
func (p *Postgres) SetPublished(ownerID, name string, published bool) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE workflow_templates SET published = $3 WHERE owner_id = $1 AND name = $2`,
		ownerID, name, published)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetVisibility implements TemplateStore, owner-scoped like SetVetted. ErrNotFound
// if the (owner, name) row does not exist.
func (p *Postgres) SetVisibility(ownerID, name, visibility string) error {
	tag, err := p.pool.Exec(context.Background(),
		`UPDATE workflow_templates SET visibility = $3 WHERE owner_id = $1 AND name = $2`,
		ownerID, name, visibility)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListTeamTemplates implements TemplateStore: every team-visible version owned by
// any team in teamIDs, tagged with its owner and ordered (owner, base, version).
func (p *Postgres) ListTeamTemplates(teamIDs []string) ([]TeamTemplate, error) {
	if len(teamIDs) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(context.Background(),
		`SELECT owner_id, name, base, version, content_hash, vetted, published
		 FROM workflow_templates
		 WHERE visibility = $1 AND owner_id = ANY($2)
		 ORDER BY owner_id, base, version`, VisibilityTeam, teamIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TeamTemplate
	for rows.Next() {
		var t TeamTemplate
		if err := rows.Scan(&t.Owner, &t.Name, &t.Base, &t.Version, &t.ContentHash, &t.Vetted, &t.Published); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTeamTemplate implements TemplateStore: a team-visible body by minted name
// owned by any team in teamIDs. ErrNotFound if no shared row matches.
func (p *Postgres) GetTeamTemplate(name string, teamIDs []string) (json.RawMessage, error) {
	_, body, err := p.GetTeamTemplateRef(name, teamIDs)
	return body, err
}

// GetTeamTemplateRef implements TemplateStore.
func (p *Postgres) GetTeamTemplateRef(name string, teamIDs []string) (string, json.RawMessage, error) {
	if len(teamIDs) == 0 {
		return "", nil, ErrNotFound
	}
	var id string
	var body json.RawMessage
	err := p.pool.QueryRow(context.Background(),
		`SELECT id, body FROM workflow_templates
		 WHERE name = $1 AND visibility = $2 AND owner_id = ANY($3) LIMIT 1`,
		name, VisibilityTeam, teamIDs).Scan(&id, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, err
	}
	return id, body, nil
}

// listingClause is listingVisibleTo in SQL, over $1 marketplace, $2 organisation,
// $3 the viewer's teams and $4 the teams in their organisations.
const listingClause = `published AND (
		     (visibility IN ($1, $2) AND owner_id = ANY($3))
		     OR (visibility = $2 AND owner_id = ANY($4)))`

// ListMarketplaceListings implements TemplateStore: a bounded window of the latest
// published version per (owner, base) that is a listing owned by one of viewerIDs,
// or an organisation listing owned by one of orgTeamIDs. The inner DISTINCT ON collapses each (owner, base) to
// its highest version; the outer query paginates that collapsed, (owner, base)-ordered
// set so the gallery is bounded.
func (p *Postgres) ListMarketplaceListings(viewerIDs, orgTeamIDs []string, limit, offset int) ([]MarketplaceListing, error) {
	limit, offset = normMarketplacePage(limit, offset)
	rows, err := p.pool.Query(context.Background(),
		`SELECT owner_id, visibility, name, base, version, content_hash, vetted, published FROM (
		   SELECT DISTINCT ON (owner_id, base) owner_id, visibility, name, base, version, content_hash, vetted, published
		   FROM workflow_templates
		   WHERE `+listingClause+`
		   ORDER BY owner_id, base, version DESC
		 ) latest
		 ORDER BY owner_id, base LIMIT $5 OFFSET $6`,
		VisibilityMarketplace, VisibilityOrganisation, viewerIDs, orgTeamIDs, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MarketplaceListing
	for rows.Next() {
		var l MarketplaceListing
		if err := rows.Scan(&l.Owner, &l.Visibility, &l.Name, &l.Base, &l.Version, &l.ContentHash, &l.Vetted, &l.Published); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetMarketplaceTemplate implements TemplateStore: the owner, base, and body of a
// listing viewerIDs may see, by minted name, lowest owner id winning a name
// collision. ErrNotFound if no such row carries the name.
func (p *Postgres) GetMarketplaceTemplate(name string, viewerIDs, orgTeamIDs []string) (string, string, json.RawMessage, error) {
	var owner, base string
	var body json.RawMessage
	err := p.pool.QueryRow(context.Background(),
		`SELECT owner_id, base, body FROM workflow_templates
		 WHERE name = $5 AND `+listingClause+`
		 ORDER BY owner_id LIMIT 1`,
		VisibilityMarketplace, VisibilityOrganisation, viewerIDs, orgTeamIDs, name).Scan(&owner, &base, &body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil, ErrNotFound
	}
	if err != nil {
		return "", "", nil, err
	}
	return owner, base, body, nil
}

// TemplateInstalled implements TemplateStore: is this WFT@content-hash already
// applied to the given cluster target? The full primary key is the lookup.
func (p *Postgres) TemplateInstalled(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) (bool, error) {
	var exists bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM installed_templates
		 WHERE owner_id = $1 AND argo_instance_id = $2 AND namespace = $3
		   AND wft_name = $4 AND content_hash = $5 AND cluster_scoped = $6)`,
		ownerID, argoInstanceID, namespace, wftName, contentHash, clusterScope).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists, nil
}

// RecordTemplateInstall implements TemplateStore. Idempotent via ON CONFLICT DO
// NOTHING over the full primary key, so a repeated apply never errors.
func (p *Postgres) RecordTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error {
	if err := p.requireOwner(ownerID); err != nil {
		return err
	}
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO installed_templates (owner_id, argo_instance_id, namespace, wft_name, content_hash, cluster_scoped)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 ON CONFLICT (owner_id, argo_instance_id, namespace, wft_name, content_hash, cluster_scoped) DO NOTHING`,
		ownerID, argoInstanceID, namespace, wftName, contentHash, clusterScope)
	return err
}

// ListInstalledTemplates implements TemplateStore, owner-scoped and ordered so the
// GC sweep is stable.
func (p *Postgres) ListInstalledTemplates(ownerID string) ([]InstalledTemplate, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT argo_instance_id, namespace, wft_name, content_hash, cluster_scoped
		 FROM installed_templates WHERE owner_id = $1
		 ORDER BY argo_instance_id, namespace, wft_name, content_hash, cluster_scoped`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InstalledTemplate
	for rows.Next() {
		var it InstalledTemplate
		if err := rows.Scan(&it.ArgoInstanceID, &it.Namespace, &it.WFTName, &it.ContentHash, &it.ClusterScope); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// DeleteTemplateInstall implements TemplateStore. Idempotent: a DELETE that matches
// no row is a no-op.
func (p *Postgres) DeleteTemplateInstall(ownerID, argoInstanceID, namespace, wftName, contentHash string, clusterScope bool) error {
	_, err := p.pool.Exec(context.Background(),
		`DELETE FROM installed_templates
		 WHERE owner_id = $1 AND argo_instance_id = $2 AND namespace = $3
		   AND wft_name = $4 AND content_hash = $5 AND cluster_scoped = $6`,
		ownerID, argoInstanceID, namespace, wftName, contentHash, clusterScope)
	return err
}

// TemplateVetted implements TemplateStore: a global catalog row of the name (a
// row with an empty owner_id, seen from a non-empty owner) protects it, else the
// owner's own version's vetted flag decides. Absent name -> false.
func (p *Postgres) TemplateVetted(ownerID, name string) (bool, error) {
	var protected bool
	err := p.pool.QueryRow(context.Background(),
		`SELECT COALESCE(bool_or(
		    (owner_id = '' AND $2 <> '')
		    OR ((vetted OR published) AND owner_id = $2)
		 ), false)
		 FROM workflow_templates WHERE name = $1 AND (owner_id = $2 OR owner_id = '')`,
		name, ownerID).Scan(&protected)
	if err != nil {
		return false, err
	}
	return protected, nil
}

// RecordRefs implements TemplateStore, replacing the workflow's ref set in one
// transaction: delete the old rows, insert the deduped new ones.
func (p *Postgres) RecordRefs(workflowID, ownerID string, wftNames []string) error {
	if err := p.requireOwner(ownerID); err != nil {
		return err
	}
	ctx := context.Background()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after a successful Commit

	// Owner-scope the delete so a caller can only replace the ref set for a
	// workflow id it owns; without owner_id here a cross-owner (or anonymous)
	// caller could wipe another owner's reverse index.
	if _, err := tx.Exec(ctx,
		`DELETE FROM workflow_template_refs WHERE workflow_id = $1 AND owner_id = $2`,
		workflowID, ownerID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, n := range wftNames {
		if seen[n] {
			continue
		}
		seen[n] = true
		if _, err := tx.Exec(ctx,
			`INSERT INTO workflow_template_refs (workflow_id, wft_name, owner_id) VALUES ($1, $2, $3)`,
			workflowID, n, ownerID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// UsedBy implements TemplateStore, returning referencing workflow ids sorted.
func (p *Postgres) UsedBy(ownerID, wftName string) ([]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT workflow_id FROM workflow_template_refs
		 WHERE owner_id = $1 AND wft_name = $2 ORDER BY workflow_id`, ownerID, wftName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListReferencedTemplateNames implements TemplateStore, returning the distinct WFT
// names the owner's workflows reference. The GC sweep asks this once instead of
// calling UsedBy per install record, since all it reads is whether the list is
// empty. It does not join workflow_templates the way UsedByBase does: a ref to a
// name with no registry row still means a workflow names it, UsedBy counts it, and
// dropping it here would let the sweep reclaim a template a workflow still submits
// against. Sorted in Go rather than SQL, for the reason sortRunLocations gives.
func (p *Postgres) ListReferencedTemplateNames(ownerID string) ([]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT wft_name FROM workflow_template_refs WHERE owner_id = $1`, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// UsedByBase implements TemplateStore, returning the ids of workflows referencing any
// version of a base, owner-scoped and sorted, in one query. Joining refs to templates
// on the versioned name means only refs to an existing version count, as the per-version UsedBy does. Never nil.
func (p *Postgres) UsedByBase(ownerID, base string) ([]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT r.workflow_id
		 FROM workflow_template_refs r
		 JOIN workflow_templates t
		   ON t.owner_id = r.owner_id AND t.name = r.wft_name
		 WHERE r.owner_id = $1 AND t.base = $2
		 ORDER BY r.workflow_id`, ownerID, base)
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
