package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// A template share is stored under the template row's id. Versions before that
// stored it under the template's name, which every team may use, so the pass here
// moves each of those to the template of the team it was made in. It goes through
// authz.Checker because the shares may live in OpenFGA, out of a migration's reach.
//
// There is no done marker: an older server still running during an upgrade can
// write another share by name, and the next start moves it.

// templateShareMoveLimit bounds the whole pass, so a store that hangs cannot hold
// up the start. The chart's startupProbe allows five minutes.
const templateShareMoveLimit = 2 * time.Minute

// templateShareAuditPage is the most rows one ListAudit call returns.
const templateShareAuditPage = 500

// reasonTemplateShareTeam is on the audit row of a share the pass removed.
const reasonTemplateShareTeam = "template_share_team_unknown"

type templateShareMove struct {
	s     *Server
	trail store.AuditStore
	teams auth.TeamStore
	// events caches one template name's share rows, oldest first.
	events map[string][]store.AuditEvent

	moved, removed, left, unread int
}

// MoveTemplateShares moves the shares stored under a template's name to the row of
// the team each was made in. main calls it before anything is served. A failure is
// logged, keeps the share where it is and never stops the server. trail may be nil.
func (s *Server) MoveTemplateShares(ctx context.Context, trail store.AuditStore) {
	if s.Authz == nil || s.Templates == nil {
		return
	}
	teams, ok := s.teamStore()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, templateShareMoveLimit)
	defer cancel()
	done := make(chan struct{})
	// On its own goroutine because the audit store takes no context: a read of it that hangs must not hold the start.
	go func() {
		defer close(done)
		m := &templateShareMove{s: s, trail: trail, teams: teams, events: map[string][]store.AuditEvent{}}
		if err := s.Templates.WithTemplateShareLock(ctx, func() { m.run(ctx) }); err != nil {
			log.Printf("template shares: not checked, trying again at the next start: %v", err)
		}
	}()
	select {
	case <-done:
	case <-ctx.Done():
		log.Print("template shares: out of time, going on with the start; what is left is moved at the next one")
	}
}

func (m *templateShareMove) run(ctx context.Context) {
	refs, err := m.s.Templates.ListTemplateRefs(ctx)
	if err != nil {
		log.Printf("template shares: not checked, trying again at the next start: list templates: %v", err)
		return
	}
	byName := map[string][]store.TemplateRef{}
	for _, ref := range refs {
		rows := byName[ref.Name]
		// The global catalog belongs to no team.
		if ref.OwnerID != store.GlobalOwner {
			rows = append(rows, ref)
		}
		byName[ref.Name] = rows
	}
	// Map order is random, so a pass that runs out of time does not reach the same names at every start.
	for name, rows := range byName {
		if ctx.Err() != nil {
			break
		}
		shares, err := m.s.Authz.GrantsFor(ctx, sharedByName(name))
		if err != nil {
			m.unread++
			log.Printf("template shares: could not read those of %q, trying again at the next start: %v", name, err)
			continue
		}
		for _, share := range shares {
			m.move(ctx, name, rows, share)
		}
	}
	if m.moved+m.removed+m.left+m.unread > 0 {
		log.Printf("template shares: %d moved to their team's template, %d removed, %d left for the next start, %d template names unread",
			m.moved, m.removed, m.left, m.unread)
	}
}

// sharedByName is the object an earlier version stored a template's shares under.
func sharedByName(name string) authz.Object { return authz.Object{Type: "template", ID: name} }

func sharedByID(row store.TemplateRef) authz.Object {
	return authz.Object{Type: "template", ID: row.ID, Name: row.Name}
}

// move settles one share. The new one is written before the old one goes, so a pass
// that stops between the two is finished by the next.
func (m *templateShareMove) move(ctx context.Context, name string, rows []store.TemplateRef, share authz.Grantee) {
	to, err := m.home(ctx, name, rows, share)
	for _, row := range to {
		err = errors.Join(err, m.grant(ctx, row, share))
	}
	if err == nil {
		err = m.s.Authz.Revoke(ctx, sharedByName(name), share.Relation, share.Subject())
	}
	switch {
	case err != nil:
		m.left++
		log.Printf("template shares: left the %s share of %q with %s for the next start: %v", share.Relation, name, granteeText(share), err)
	case len(to) > 0:
		m.moved++
	default:
		m.removed++
		log.Printf("template shares: removed the %s share of %q with %s, as nothing says which team made it; share the template again to restore it",
			share.Relation, name, granteeText(share))
		m.record(ctx, name, rows, share)
	}
}

func granteeText(g authz.Grantee) string {
	if g.GroupID != "" {
		return fmt.Sprintf("group %q", g.GroupID)
	}
	return fmt.Sprintf("person %q", g.UserID)
}

// home is the templates a share belongs to. None, with no error, means that cannot
// be told. An error means something could not be read, which decides nothing.
func (m *templateShareMove) home(ctx context.Context, name string, rows []store.TemplateRef, share authz.Grantee) ([]store.TemplateRef, error) {
	if len(rows) == 1 {
		return rows, nil
	}
	if share.GroupID != "" {
		groups, ok := m.s.groupStore()
		if !ok {
			return nil, errors.New("this server has no group store")
		}
		group, err := groups.GetGroup(ctx, share.GroupID)
		if errors.Is(err, auth.ErrGroupNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the group: %w", err)
		}
		return rowsWhere(rows, func(team string) bool { return team == group.TeamID }), nil
	}
	made, err := m.madeIn(name, rows, share)
	if err != nil {
		return nil, fmt.Errorf("read the audit trail: %w", err)
	}
	if len(made) > 0 {
		return rowsWhere(rows, func(team string) bool { return made[team] }), nil
	}
	member := map[string]bool{}
	for _, row := range rows {
		// A personal team's id is its owner's, and may have no membership row.
		if row.OwnerID == share.UserID {
			member[row.OwnerID] = true
			continue
		}
		_, err := m.teams.GetMembership(ctx, row.OwnerID, share.UserID)
		if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
			return nil, fmt.Errorf("read the team's members: %w", err)
		}
		if err == nil {
			member[row.OwnerID] = true
		}
	}
	if len(member) != 1 {
		return nil, nil
	}
	return rowsWhere(rows, func(team string) bool { return member[team] }), nil
}

func rowsWhere(rows []store.TemplateRef, keep func(team string) bool) []store.TemplateRef {
	var out []store.TemplateRef
	for _, row := range rows {
		if keep(row.OwnerID) {
			out = append(out, row)
		}
	}
	return out
}

// madeIn is the teams whose trail shows the share made and not revoked since. The
// same-named templates had one stored share between them, so a revoke in any of the
// teams ended it for all.
func (m *templateShareMove) madeIn(name string, rows []store.TemplateRef, share authz.Grantee) (map[string]bool, error) {
	events, ok := m.events[name]
	if !ok {
		var err error
		if events, err = m.shareEvents(name, rows); err != nil {
			return nil, err
		}
		m.events[name] = events
	}
	made := map[string]bool{}
	for _, e := range events {
		d, err := shareDetails(e.Details)
		if err != nil {
			return nil, fmt.Errorf("row %s: %w", e.ID, err)
		}
		if d.GranteeUserID != share.UserID || d.Relation != share.Relation {
			continue
		}
		if e.Action == auditActionGrantCreate {
			made[e.OwnerID] = true
		} else {
			clear(made)
		}
	}
	return made, nil
}

type shareEventDetails struct {
	GranteeUserID string          `json:"granteeUserId"`
	Relation      string          `json:"relation"`
	Details       json.RawMessage `json:"details"`
}

// shareDetails reads who a row's share is for. forwardedDetails and
// impersonatedDetails each wrap what the row would otherwise hold in "details".
func shareDetails(raw json.RawMessage) (d shareEventDetails, err error) {
	for len(raw) > 0 {
		d = shareEventDetails{}
		if err := json.Unmarshal(raw, &d); err != nil {
			return d, err
		}
		raw = d.Details
	}
	return d, nil
}

// shareEvents is every share made or revoked on the teams' templates of that name, oldest first.
func (m *templateShareMove) shareEvents(name string, rows []store.TemplateRef) ([]store.AuditEvent, error) {
	if m.trail == nil {
		return nil, errors.New("this server has no audit store")
	}
	out := []store.AuditEvent{}
	for _, row := range rows {
		for _, action := range []string{auditActionGrantCreate, auditActionGrantRevoke} {
			f := store.AuditFilter{OwnerID: row.OwnerID, Action: action, Outcome: store.AuditOutcomeSuccess,
				ObjectType: "template", ObjectID: name, Limit: templateShareAuditPage}
			seen := map[string]bool{}
			for {
				page, err := m.trail.ListAudit(f)
				if err != nil {
					return nil, err
				}
				before := len(seen)
				for _, e := range page {
					if !seen[e.ID] {
						seen[e.ID] = true
						out = append(out, e)
					}
				}
				if len(page) < f.Limit {
					break
				}
				if len(seen) == before {
					return nil, fmt.Errorf("more than %d rows at one instant", f.Limit)
				}
				// Before is strictly earlier, so the last row's instant is read again for the rows that share it.
				f.Before = page[len(page)-1].OccurredAt.Add(time.Microsecond)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].OccurredAt.Equal(out[j].OccurredAt) {
			return out[i].OccurredAt.Before(out[j].OccurredAt)
		}
		return out[i].Action == auditActionGrantCreate && out[j].Action != auditActionGrantCreate
	})
	return out, nil
}

// grant writes the share on one team's template. It reads first because OpenFGA
// refuses a tuple it already holds, and an unfinished pass leaves one.
func (m *templateShareMove) grant(ctx context.Context, row store.TemplateRef, share authz.Grantee) error {
	held, err := m.s.holdsShare(ctx, sharedByID(row), share)
	if err != nil || held {
		return err
	}
	return m.s.Authz.Grant(ctx, sharedByID(row), share.Relation, share.Subject())
}

func (s *Server) holdsShare(ctx context.Context, obj authz.Object, share authz.Grantee) (bool, error) {
	held, err := s.Authz.GrantsFor(ctx, obj)
	if err != nil {
		return false, err
	}
	for _, g := range held {
		if g == share {
			return true, nil
		}
	}
	return false, nil
}

// record puts a removed share in the trail of every team with a template of that
// name. It appends directly because there is no request and nobody acted.
func (m *templateShareMove) record(ctx context.Context, name string, rows []store.TemplateRef, share authz.Grantee) {
	if m.s.Audit == nil {
		return
	}
	d := grantAuditDetails(share.Subject(), share.Relation, reasonTemplateShareTeam)
	m.s.granteeName(ctx, d, share.Subject())
	d["objectName"] = name
	details, err := json.Marshal(d)
	if err != nil {
		log.Printf("template shares: audit details: %v", err)
		return
	}
	for _, row := range rows {
		if _, err := m.s.Audit.AppendAudit(store.AuditEvent{
			OwnerID: row.OwnerID, Action: auditActionGrantRevoke, Outcome: store.AuditOutcomeSuccess,
			ObjectType: "template", ObjectID: name, Details: details,
		}); err != nil {
			log.Printf("audit: record %s %s: %v", auditActionGrantRevoke, store.AuditOutcomeSuccess, err)
		}
	}
}

// revokeShare removes a share, and with it what the pass left stored under the
// template's name, or the next start would bring that back.
func (s *Server) revokeShare(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	if obj.Type != "template" {
		return s.Authz.Revoke(ctx, obj, relation, sub)
	}
	share := authz.Grantee{UserID: sub.UserID, GroupID: sub.GroupID, Relation: relation}
	old := sharedByName(obj.Label())
	unmoved, err := s.holdsShare(ctx, old, share)
	if err != nil {
		return err
	}
	if unmoved {
		// OpenFGA refuses to delete a tuple it does not hold, and an unmoved share may have none under the id.
		moved, err := s.holdsShare(ctx, obj, share)
		if err != nil {
			return err
		}
		if err := s.Authz.Revoke(ctx, old, relation, sub); err != nil || !moved {
			return err
		}
	}
	return s.Authz.Revoke(ctx, obj, relation, sub)
}
