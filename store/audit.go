package store

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"
)

// Audit outcomes. An event records whether the audited action succeeded or was
// denied/failed, so a login-failure or an authz-denied is as visible as a
// success.
const (
	AuditOutcomeSuccess = "success"
	AuditOutcomeFailure = "failure"
	// AuditOutcomeDenied is a refusal by policy, kept apart from Failure so a reviewer reading refusals is not sifting them out of 500s.
	AuditOutcomeDenied = "denied"
	// AuditOutcomeSkipped is an event a trigger's own filter excluded: nothing ran, nothing broke, and nobody was refused.
	AuditOutcomeSkipped = "skipped"
)

// auditPageDefault and auditPageMax bound a single ListAudit page.
const (
	auditPageDefault = 50
	auditPageMax     = 500
)

// How the actor reached us. Empty on a row raised by no credential at all (a
// cluster enrolling, a cron tick, a login that resolved nobody, a group sync
// removing a member with their machines and shares, the server cleaning up
// shares as it starts) and on every row
// written before the trail recorded this, which is why it is never inferred at
// read time: a row that did not say is not a row that said "browser".
const (
	AuditCredentialSession = "session"
	AuditCredentialToken   = "token"
)

// AuditEvent is one entry in the append-only audit trail: who did what to which
// object, when, from where, and whether it succeeded. It is owner-scoped to the
// team that owns the affected resources, so an audit query returns only that
// team's events. Details is a small free-form JSON blob for action-specific
// context, never secrets. The trail is immutable: there is no update or delete.
type AuditEvent struct {
	ID         string
	OccurredAt time.Time
	// OwnerID is the team/owner the event is scoped to (the same owner_id the
	// store scopes the affected resource by), so audit queries reuse owner scoping.
	OwnerID string
	// ActorUserID is the authenticated user who acted; empty for an unauthenticated
	// actor (e.g. a failed login before the user resolves). ActorEmail/ActorIP
	// capture the same actor for a human-readable trail.
	ActorUserID string
	ActorEmail  string
	ActorIP     string
	// ActorCredential is AuditCredentialSession, AuditCredentialToken or empty.
	ActorCredential string
	// ActorTokenID names the API token the call arrived on, empty behind a session.
	ActorTokenID string
	// A snapshot, so renaming a token later does not rewrite what it was called when it acted.
	ActorTokenName string
	// Action is the verb, e.g. "auth.login", "workflow.publish", "team.member.add".
	Action string
	// ObjectType/ObjectID identify the affected resource, e.g. ("workflow", id).
	// Empty when the action is not resource-scoped (e.g. a login).
	ObjectType string
	ObjectID   string
	// Outcome is AuditOutcomeSuccess, AuditOutcomeDenied or AuditOutcomeFailure.
	Outcome string
	// Details is optional action-specific JSON context (never secrets).
	Details json.RawMessage
	// Read marks a successful read, the one kind of row the sweep may take once it is past AuditReadRetention.
	Read bool
}

// AuditReadRetention is how long a read row is kept. 0089 enforces the same 90
// days in the database, so a sweep with a shorter window is refused, not obeyed.
const AuditReadRetention = 90 * 24 * time.Hour

// Values for AuditFilter.Reads. Empty returns reads and everything else alike.
const (
	AuditReadsHide = "hide"
	AuditReadsOnly = "only"
)

// AuditFilter narrows a ListAudit query. OwnerID is required: the trail is
// always team-scoped. Action, Actor (matched against the actor's user id, email,
// token id or token name), Outcome, ObjectType and ObjectID, if set, each match exactly. From/To bound
// the occurrence window, From inclusive and To exclusive, mirroring the Before cursor's
// strictly-earlier semantics. Before, if set, returns only events strictly
// earlier, which doubles as the pagination cursor.
type AuditFilter struct {
	OwnerID string
	// AlsoOwnerID is a second owner the read may reach, for the caller's own user
	// id when the resolved owner is a team. Login has no session yet and so no
	// active team, so an auth event is always written against the user; this is the
	// read side meeting it. Never a request parameter: see api/audit_query.go.
	AlsoOwnerID string
	Action      string
	Actor       string
	Outcome     string
	ObjectType  string
	ObjectID    string
	From        time.Time
	To          time.Time
	Before      time.Time
	Limit       int
	// Object matches any part, in any case, of the object's id or of a name the row recorded;
	// ObjectIDs are the objects whose present name matches it, which only the caller can tell.
	Object    string
	ObjectIDs []string
	// OwnerAuthRowsHidden drops OwnerID's auth.* rows, because a personal team's id is also its account's id.
	OwnerAuthRowsHidden bool
	// Reads is AuditReadsHide, AuditReadsOnly or empty.
	Reads string
}

// alsoOwner is the second owner, or empty when there is none to add. Both stores
// go through it because GlobalOwner is the empty string: an unset AlsoOwnerID read
// as an owner hands every team the rows that belong to no team, and those are
// the failed logins against addresses matching no account.
func (f AuditFilter) alsoOwner() string {
	if f.AlsoOwnerID == "" || f.AlsoOwnerID == f.OwnerID {
		return ""
	}
	return f.AlsoOwnerID
}

// actorMatches reports whether s names this event's actor: an exact user or token
// id, or any part of an email or token name in any case.
func (e AuditEvent) actorMatches(s string) bool {
	part := strings.ToLower(s)
	return e.ActorUserID == s || e.ActorTokenID == s ||
		strings.Contains(strings.ToLower(e.ActorEmail), part) || strings.Contains(strings.ToLower(e.ActorTokenName), part)
}

// objectMatches reports whether this event acted on what f.Object names.
func (e AuditEvent) objectMatches(f AuditFilter) bool {
	part := strings.ToLower(f.Object)
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), part) }
	if e.ObjectID != "" && (slices.Contains(f.ObjectIDs, e.ObjectID) || has(e.ObjectID)) {
		return true
	}
	var d map[string]any
	_ = json.Unmarshal(e.Details, &d)
	// A forwarded or impersonated call puts the event's own details one or two levels down.
	for depth := 0; d != nil && depth < 3; depth++ {
		keys := []string{"name", "objectName"}
		if e.ObjectType == "user" {
			keys = append(keys, "email")
		}
		for _, k := range keys {
			if v, ok := d[k].(string); ok && has(v) {
				return true
			}
		}
		d, _ = d["details"].(map[string]any)
	}
	return false
}

// authActionPrefix marks rows about an account rather than a team: sign-ins, signups, second factors and resets.
const authActionPrefix = "auth."

// ownerMatches reports whether an event's owner is one this filter may read.
func (f AuditFilter) ownerMatches(e AuditEvent) bool {
	if also := f.alsoOwner(); also != "" && e.OwnerID == also {
		return true
	}
	return e.OwnerID == f.OwnerID && !(f.OwnerAuthRowsHidden && strings.HasPrefix(e.Action, authActionPrefix))
}

// Both backends implement the audit trail. Asserted here so a signature drift is a
// compile error rather than a wiring-time surprise.
var (
	_ AuditStore = (*Memory)(nil)
	_ AuditStore = (*Postgres)(nil)
)

// AuditStore is the append-only audit trail. AppendAudit records an event;
// ListAudit returns a team's events newest-first for the query/export surface.
// There is no update or delete: the trail is immutable.
type AuditStore interface {
	// AppendAudit inserts an event and returns its id. A blank e.ID is allocated;
	// a zero OccurredAt is set to now.
	AppendAudit(e AuditEvent) (string, error)
	// ListAudit returns the owner's events matching the filter, newest first,
	// bounded by the filter's clamped page size.
	ListAudit(f AuditFilter) ([]AuditEvent, error)
	// ListAuditActions returns the owner's distinct action names, sorted. It is
	// the action filter's option list: a hand-kept copy of the Go constants drifts
	// and, worse, cannot contain the refusal names, which are derived from authz
	// capabilities rather than declared (see auditActionForRefusal). Only f's owner
	// fields are read, so the dropdown offers every action the list can return.
	ListAuditActions(f AuditFilter) ([]string, error)
	// ListAuditObjects returns the ids the owner's trail points at, by object type.
	ListAuditObjects(owner string) (map[string]map[string]bool, error)
	// ListAuditNames returns, by object type then id, the name the newest successful row of owner's trail
	// recorded for each of ids that has one. A user is not named here.
	ListAuditNames(owner string, ids []string) (map[string]map[string]string, error)
	// PruneAuditReads deletes read rows older than AuditReadRetention and returns
	// how many went. Nothing else in the trail can be deleted.
	PruneAuditReads(ctx context.Context) (int64, error)
}

// --- Memory implementation ---

func (m *Memory) AppendAudit(e AuditEvent) (string, error) {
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
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audit = append(m.audit, e)
	return e.ID, nil
}

func (m *Memory) ListAudit(f AuditFilter) ([]AuditEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []AuditEvent{}
	for _, e := range m.audit {
		if !f.ownerMatches(e) {
			continue
		}
		if f.Action != "" && e.Action != f.Action {
			continue
		}
		if f.Actor != "" && !e.actorMatches(f.Actor) {
			continue
		}
		if f.Outcome != "" && e.Outcome != f.Outcome {
			continue
		}
		if (f.ObjectType != "" && e.ObjectType != f.ObjectType) || (f.ObjectID != "" && e.ObjectID != f.ObjectID) {
			continue
		}
		if f.Object != "" && !e.objectMatches(f) {
			continue
		}
		if (f.Reads == AuditReadsHide && e.Read) || (f.Reads == AuditReadsOnly && !e.Read) {
			continue
		}
		if !f.From.IsZero() && e.OccurredAt.Before(f.From) {
			continue
		}
		if !f.To.IsZero() && !e.OccurredAt.Before(f.To) {
			continue
		}
		if !f.Before.IsZero() && !e.OccurredAt.Before(f.Before) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OccurredAt.After(out[j].OccurredAt) })
	if lim := clampAuditLimit(f.Limit); len(out) > lim {
		out = out[:lim]
	}
	return out, nil
}

func (m *Memory) ListAuditActions(f AuditFilter) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := map[string]bool{}
	out := []string{}
	for _, e := range m.audit {
		if !f.ownerMatches(e) || e.Action == "" || seen[e.Action] {
			continue
		}
		seen[e.Action] = true
		out = append(out, e.Action)
	}
	sort.Strings(out)
	return out, nil
}

func (m *Memory) ListAuditObjects(owner string) (map[string]map[string]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]map[string]bool{}
	for _, e := range m.audit {
		if e.OwnerID != owner || e.ObjectID == "" {
			continue
		}
		if out[e.ObjectType] == nil {
			out[e.ObjectType] = map[string]bool{}
		}
		out[e.ObjectType][e.ObjectID] = true
	}
	return out, nil
}

func (m *Memory) ListAuditNames(owner string, ids []string) (map[string]map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := map[string]map[string]string{}
	at := map[string]time.Time{}
	for _, e := range m.audit {
		if e.OwnerID != owner || e.Outcome != AuditOutcomeSuccess || e.ObjectType == "user" || !slices.Contains(ids, e.ObjectID) {
			continue
		}
		var name string
		var d map[string]any
		_ = json.Unmarshal(e.Details, &d)
		// As deep as objectMatches looks.
		for depth := 0; name == "" && d != nil && depth < 3; depth++ {
			if name, _ = d["name"].(string); name == "" {
				name, _ = d["objectName"].(string)
			}
			d, _ = d["details"].(map[string]any)
		}
		key := e.ObjectType + "/" + e.ObjectID
		if name == "" || e.OccurredAt.Before(at[key]) {
			continue
		}
		if out[e.ObjectType] == nil {
			out[e.ObjectType] = map[string]string{}
		}
		out[e.ObjectType][e.ObjectID], at[key] = name, e.OccurredAt
	}
	return out, nil
}

func (m *Memory) PruneAuditReads(_ context.Context) (int64, error) {
	cutoff := time.Now().Add(-AuditReadRetention)
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.audit[:0]
	var n int64
	for _, e := range m.audit {
		if e.Read && e.OccurredAt.Before(cutoff) {
			n++
			continue
		}
		kept = append(kept, e)
	}
	m.audit = kept
	return n, nil
}

// clampAuditLimit bounds a requested page size into [1, auditPageMax], defaulting
// a non-positive request to auditPageDefault.
func clampAuditLimit(n int) int {
	switch {
	case n <= 0:
		return auditPageDefault
	case n > auditPageMax:
		return auditPageMax
	default:
		return n
	}
}
