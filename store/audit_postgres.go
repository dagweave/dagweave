package store

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"
)

// auditColumns is the fixed SELECT list, scanned through scanAudit in order.
const auditColumns = `id, occurred_at, owner_id, actor_user_id, actor_email,
	actor_ip, actor_credential, actor_token_id, actor_token_name,
	action, object_type, object_id, outcome, details, is_read`

func scanAudit(row scannable) (AuditEvent, error) {
	var e AuditEvent
	if err := row.Scan(
		&e.ID, &e.OccurredAt, &e.OwnerID, &e.ActorUserID, &e.ActorEmail,
		&e.ActorIP, &e.ActorCredential, &e.ActorTokenID, &e.ActorTokenName,
		&e.Action, &e.ObjectType, &e.ObjectID, &e.Outcome, &e.Details, &e.Read,
	); err != nil {
		return AuditEvent{}, err
	}
	return e, nil
}

// auditOwnerClause is the owner predicate and the binds it opens with, so the two
// reads cannot spell the second owner differently and every later placeholder is
// numbered off the same args slice.
func auditOwnerClause(f AuditFilter) (string, []any) {
	also := f.alsoOwner()
	if f.OwnerAuthRowsHidden && also != "" {
		return `(owner_id = $2 OR (owner_id = $1 AND action NOT LIKE $3))`, []any{f.OwnerID, also, authActionPrefix + "%"}
	}
	if f.OwnerAuthRowsHidden {
		return `(owner_id = $1 AND action NOT LIKE $2)`, []any{f.OwnerID, authActionPrefix + "%"}
	}
	if also != "" {
		return `owner_id IN ($1, $2)`, []any{f.OwnerID, also}
	}
	return `owner_id = $1`, []any{f.OwnerID}
}

func (p *Postgres) AppendAudit(e AuditEvent) (string, error) {
	if e.ID == "" {
		id, err := newID()
		if err != nil {
			return "", err
		}
		e.ID = id
	}
	if e.OccurredAt.IsZero() {
		e.OccurredAt = time.Now()
	}
	_, err := p.pool.Exec(context.Background(),
		`INSERT INTO audit_events
		 (id, occurred_at, owner_id, actor_user_id, actor_email, actor_ip,
		  actor_credential, actor_token_id, actor_token_name,
		  action, object_type, object_id, outcome, details, is_read)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		e.ID, e.OccurredAt, e.OwnerID, e.ActorUserID, e.ActorEmail, e.ActorIP,
		e.ActorCredential, e.ActorTokenID, e.ActorTokenName,
		e.Action, e.ObjectType, e.ObjectID, e.Outcome, e.Details, e.Read)
	if err != nil {
		return "", err
	}
	return e.ID, nil
}

// ListAuditActions walks idx_audit_owner_action one distinct action at a time.
// A plain DISTINCT reads every row the owner has, and a token polling once a
// second gives an owner millions of them.
func (p *Postgres) ListAuditActions(f AuditFilter) ([]string, error) {
	owners := []struct {
		id       string
		authLess bool
	}{{f.OwnerID, f.OwnerAuthRowsHidden}}
	if also := f.alsoOwner(); also != "" {
		owners = append(owners, struct {
			id       string
			authLess bool
		}{also, false})
	}
	seen := map[string]bool{}
	out := []string{}
	for _, o := range owners {
		extra := ""
		args := []any{o.id}
		if o.authLess {
			extra = ` AND action NOT LIKE $2`
			args = append(args, authActionPrefix+"%")
		}
		rows, err := p.pool.Query(context.Background(),
			`WITH RECURSIVE a AS (
			   (SELECT action FROM audit_events WHERE owner_id = $1`+extra+` ORDER BY action LIMIT 1)
			   UNION ALL
			   SELECT (SELECT e.action FROM audit_events e
			           WHERE e.owner_id = $1`+extra+` AND e.action > a.action ORDER BY e.action LIMIT 1)
			   FROM a WHERE a.action IS NOT NULL
			 ) SELECT action FROM a WHERE action IS NOT NULL`,
			args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a string
			if err := rows.Scan(&a); err != nil {
				rows.Close()
				return nil, err
			}
			if a != "" && !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

// auditPruneBatch bounds one DELETE, so a sweep that is behind never holds a
// lock over millions of rows at once.
// auditRecordedName is the name a row recorded, looked for where AuditEvent.objectMatches looks.
const auditRecordedName = `COALESCE(NULLIF(details #>> '{name}', ''),
	NULLIF(details #>> '{objectName}', ''),
	NULLIF(details #>> '{details,name}', ''),
	NULLIF(details #>> '{details,objectName}', ''),
	NULLIF(details #>> '{details,details,name}', ''),
	NULLIF(details #>> '{details,details,objectName}', ''))`

func (p *Postgres) ListAuditNames(owner string, ids []string) (map[string]map[string]string, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT ON (object_type, object_id) object_type, object_id, `+auditRecordedName+` FROM audit_events
		 WHERE owner_id = $1 AND object_id = ANY($2::text[]) AND object_id <> '' AND outcome = $3 AND object_type <> 'user'
		   AND `+auditRecordedName+` IS NOT NULL
		 ORDER BY object_type, object_id, occurred_at DESC`, owner, ids, AuditOutcomeSuccess)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var kind, id, name string
		if err := rows.Scan(&kind, &id, &name); err != nil {
			return nil, err
		}
		if out[kind] == nil {
			out[kind] = map[string]string{}
		}
		out[kind][id] = name
	}
	return out, rows.Err()
}

const auditPruneBatch = 10000

func (p *Postgres) ListAuditObjects(owner string) (map[string]map[string]bool, error) {
	rows, err := p.pool.Query(context.Background(),
		`SELECT DISTINCT object_type, object_id FROM audit_events WHERE owner_id = $1 AND object_id <> ''`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var kind, id string
		if err := rows.Scan(&kind, &id); err != nil {
			return nil, err
		}
		if out[kind] == nil {
			out[kind] = map[string]bool{}
		}
		out[kind][id] = true
	}
	return out, rows.Err()
}

// PruneAuditReads leaves the window to the database clock, the same clock the
// 0089 trigger checks, so the two cannot disagree about which rows are old.
func (p *Postgres) PruneAuditReads(ctx context.Context) (int64, error) {
	days := int(AuditReadRetention / (24 * time.Hour))
	var total int64
	for {
		tag, err := p.pool.Exec(ctx,
			`DELETE FROM audit_events WHERE id IN (
			   SELECT id FROM audit_events
			   WHERE is_read AND occurred_at < now() - make_interval(days => $1)
			   LIMIT $2)`, days, auditPruneBatch)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < auditPruneBatch {
			return total, nil
		}
	}
}

// likeLiteral makes LIKE read its wildcards and escape character as themselves.
var likeLiteral = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (p *Postgres) ListAudit(f AuditFilter) ([]AuditEvent, error) {
	// Build the WHERE incrementally; owner is always constrained, the rest are
	// optional. Newest-first, bounded by the clamped page size.
	where, args := auditOwnerClause(f)
	q := `SELECT ` + auditColumns + ` FROM audit_events WHERE ` + where
	if f.Action != "" {
		args = append(args, f.Action)
		q += ` AND action = $` + strconv.Itoa(len(args))
	}
	if f.Actor != "" {
		args = append(args, f.Actor, "%"+likeLiteral.Replace(f.Actor)+"%")
		n, like := strconv.Itoa(len(args)-1), strconv.Itoa(len(args))
		q += ` AND (actor_user_id = $` + n + ` OR actor_email ILIKE $` + like +
			` OR actor_token_id = $` + n + ` OR actor_token_name ILIKE $` + like + `)`
	}
	if f.Outcome != "" {
		args = append(args, f.Outcome)
		q += ` AND outcome = $` + strconv.Itoa(len(args))
	}
	if f.ObjectType != "" {
		args = append(args, f.ObjectType)
		q += ` AND object_type = $` + strconv.Itoa(len(args))
	}
	if f.ObjectID != "" {
		args = append(args, f.ObjectID)
		q += ` AND object_id = $` + strconv.Itoa(len(args))
	}
	if f.Object != "" {
		// The same places AuditEvent.objectMatches looks.
		args = append(args, "%"+likeLiteral.Replace(f.Object)+"%", f.ObjectIDs)
		like, ids := "$"+strconv.Itoa(len(args)-1), "$"+strconv.Itoa(len(args))
		q += ` AND ((object_id <> '' AND (object_id ILIKE ` + like + ` OR object_id = ANY(` + ids + `::text[])))`
		for _, at := range []string{"", "details,", "details,details,"} {
			q += ` OR details #>> '{` + at + `name}' ILIKE ` + like +
				` OR details #>> '{` + at + `objectName}' ILIKE ` + like +
				` OR (object_type = 'user' AND details #>> '{` + at + `email}' ILIKE ` + like + `)`
		}
		q += `)`
	}
	switch f.Reads {
	case AuditReadsHide:
		q += ` AND NOT is_read`
	case AuditReadsOnly:
		q += ` AND is_read`
	}
	if !f.From.IsZero() {
		args = append(args, f.From)
		q += ` AND occurred_at >= $` + strconv.Itoa(len(args))
	}
	if !f.To.IsZero() {
		args = append(args, f.To)
		q += ` AND occurred_at < $` + strconv.Itoa(len(args))
	}
	if !f.Before.IsZero() {
		args = append(args, f.Before)
		q += ` AND occurred_at < $` + strconv.Itoa(len(args))
	}
	args = append(args, clampAuditLimit(f.Limit))
	q += ` ORDER BY occurred_at DESC LIMIT $` + strconv.Itoa(len(args))

	rows, err := p.pool.Query(context.Background(), q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEvent{}
	for rows.Next() {
		e, err := scanAudit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
