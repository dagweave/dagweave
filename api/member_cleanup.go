package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// A group sync takes somebody off a team with no admin there to say who gets their run
// permission, and people left before a removal cleaned up after them. Both delete what
// was shared with them by name, except a run permission that is all an enabled trigger
// has. That one stays, and waits for an admin to hand it over.
//
// Nothing marks it as waiting: it is a run permission held by name by somebody who is not
// on the team, so it stops waiting by itself when they come back.

const (
	// reasonNotAMember is on the audit row of a share deleted because its holder had left already.
	reasonNotAMember = "not_a_member"
	// reasonNeededByTrigger is on the audit row of a run permission that was kept.
	reasonNeededByTrigger = "needed_by_trigger"
	// reasonWaitingHandedOver is on both audit rows of a waiting run permission handed over.
	reasonWaitingHandedOver = "waiting_permission_handed_over"
)

const (
	// shareLockWait is how long a request waits for another clean-up to finish.
	shareLockWait = 10 * time.Second
	// teamCleanUpLimit bounds one team at start-up, so one that hangs doesn't hold up the rest.
	teamCleanUpLimit = 5 * time.Minute
)

// heldShare is something shared with userID by name.
type heldShare struct {
	memberShare
	userID string
}

func (h heldShare) grantee() authz.Grantee {
	return authz.Grantee{UserID: h.userID, Relation: h.Relation}
}

// sharesOf picks the shares held by name by whoever is asked for, in the order of
// objects. That puts whole clusters before namespaces, so the narrowest is settled last.
func sharesOf(objects []sharedObject, who func(userID string) bool) []heldShare {
	var out []heldShare
	for _, o := range objects {
		for _, g := range o.grants {
			if g.UserID != "" && who(g.UserID) {
				out = append(out, heldShare{memberShare: o.share(g.Relation), userID: g.UserID})
			}
		}
	}
	return out
}

// withShareLock runs fn while nothing else decides which run permission to keep. Two at
// once could each count on the one the other deletes. wait bounds only the waiting.
func (s *Server) withShareLock(ctx context.Context, wait time.Duration, fn func() error) error {
	if s.Templates == nil {
		return fn()
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var err error
	if lockErr := s.Templates.WithTemplateShareLock(ctx, func() { err = fn() }); lockErr != nil {
		return fmt.Errorf("waiting for another share clean-up: %w", lockErr)
	}
	return err
}

// cleanUpShares deletes the shares one at a time, each decided against what is stored by
// then, and returns the run permissions it kept. gone is asked right before each one is
// settled. The caller holds the share lock.
func (s *Server) cleanUpShares(ctx context.Context, teamID string, shares []heldShare,
	gone func(userID string) (bool, error), deleted func(heldShare)) ([]heldShare, error) {
	var kept []heldShare
	for _, h := range shares {
		// Another server may have deleted it since it was listed.
		held, err := s.holdsShare(ctx, h.obj, h.grantee())
		if err != nil {
			return kept, err
		}
		if !held {
			continue
		}
		var needs []blockedTrigger
		if h.Relation == authz.RelationDispatcher {
			if needs, err = s.soleDependents(ctx, teamID, h.obj, h.userID); err != nil {
				return kept, err
			}
		}
		left, err := gone(h.userID)
		if err != nil {
			return kept, err
		}
		if !left {
			continue
		}
		if len(needs) > 0 {
			kept = append(kept, h)
			continue
		}
		if err := s.revokeShare(ctx, h.obj, h.Relation, authz.Subject{UserID: h.userID}); err != nil {
			return kept, err
		}
		deleted(h)
	}
	return kept, nil
}

// soleDependents is the enabled triggers that only userID's run permission on obj still
// lets run. There are none while the team doesn't restrict who runs where.
func (s *Server) soleDependents(ctx context.Context, teamID string, obj authz.Object, userID string) ([]blockedTrigger, error) {
	if s.Triggers == nil || s.DispatchScopes == nil {
		return nil, nil
	}
	if enforced, err := s.dispatchScopingEnforced(ctx, teamID); err != nil || !enforced {
		return nil, err
	}
	scopes, err := s.DispatchScopes.ListDispatchScopes(teamID)
	if err != nil {
		return nil, err
	}
	triggers, err := s.Triggers.ListTriggers(teamID)
	if err != nil {
		return nil, err
	}
	var out []blockedTrigger
	for _, sc := range scopes {
		if obj != (authz.Object{Type: "namespace", ID: sc.ID}) && obj != (authz.Object{Type: "connector", ID: sc.ConnectorID}) {
			continue
		}
		needs := enabledOn(triggers, sc)
		if len(needs) == 0 {
			continue
		}
		_, other, err := s.standingDispatcher(ctx, sc, userID, obj)
		if err != nil {
			return nil, err
		}
		if !other {
			out = append(out, needs...)
		}
	}
	return out, nil
}

// shareDetailsFor is the audit details of a share that was deleted, kept or handed over.
func (s *Server) shareDetailsFor(ctx context.Context, m memberShare, holder authz.Subject, reason string) map[string]string {
	d := s.removalDetails(ctx, m, holder)
	d["reason"] = reason
	return d
}

// releaseSynced cleans up after somebody a group sync is about to take off the team. It
// never waits for a hand-over: a run permission still needed is kept and returned.
func (s *Server) releaseSynced(r *http.Request, teamID, userID string) ([]heldShare, error) {
	ctx := r.Context()
	objects, err := s.teamObjects(ctx, teamID)
	if err != nil {
		return nil, err
	}
	shares := sharesOf(objects, func(id string) bool { return id == userID })
	if len(shares) == 0 {
		return nil, nil
	}
	var kept []heldShare
	err = s.withShareLock(ctx, shareLockWait, func() error {
		kept, err = s.cleanUpShares(ctx, teamID, shares, func(string) (bool, error) { return true, nil }, func(h heldShare) {
			s.auditSynced(r, teamID, shareAction(h.Relation, auditActionScopeRevoke, auditActionGrantRevoke), h, reasonMemberRemoved)
		})
		return err
	})
	return kept, err
}

func (s *Server) auditSynced(r *http.Request, teamID, action string, h heldShare, reason string) {
	d := s.shareDetailsFor(r.Context(), h.memberShare, authz.Subject{UserID: h.userID}, reason)
	d["source"] = "group_sync"
	s.auditEvent(r, teamID, "", "", action, store.AuditOutcomeSuccess, h.ObjectType, h.ObjectID, d)
}

// CleanUpShares applies the same rule to every share still held by name by somebody who
// left the team it is in. main runs it in the background at each start. It goes through
// authz.Checker because the shares may live in OpenFGA, out of a migration's reach.
//
// There is no done marker: an older server still running during an upgrade can leave
// more, and the next start finds those along with whatever this one failed on.
func (s *Server) CleanUpShares(ctx context.Context) {
	if s.Authz == nil || !s.TeamsEnabled {
		return
	}
	ts, ok := s.teamStore()
	if !ok {
		return
	}
	all, ok := s.Auth.Store.(interface {
		ListTeamBriefs(context.Context) ([]auth.TeamBrief, error)
	})
	if !ok {
		return
	}
	teams, err := all.ListTeamBriefs(ctx)
	if err != nil {
		log.Printf("share clean-up: not run, trying again at the next start: list teams: %v", err)
		return
	}
	var deleted, kept, failed int
	var first string
	for _, t := range teams {
		d, k, err := s.cleanUpTeam(ctx, ts, t.ID)
		deleted, kept = deleted+d, kept+k
		if err != nil {
			failed++
			first = cmp.Or(first, fmt.Sprintf("; the first was team %s: %v", t.ID, err))
		}
	}
	log.Printf("share clean-up: teams %d, shares deleted %d, run permissions waiting to be handed over %d, teams to try again at the next start %d%s",
		len(teams), deleted, kept, failed, first)
}

func (s *Server) cleanUpTeam(ctx context.Context, ts auth.TeamStore, teamID string) (deleted, kept int, err error) {
	ctx, cancel := context.WithTimeout(ctx, teamCleanUpLimit)
	defer cancel()
	members, err := ts.ListMembers(ctx, teamID)
	// A team with nobody on it says nothing about who left.
	if err != nil || len(members) == 0 {
		return 0, 0, err
	}
	objects, err := s.teamObjects(ctx, teamID)
	if err != nil {
		return 0, 0, err
	}
	shares := sharesOf(objects, func(id string) bool {
		return !slices.ContainsFunc(members, func(m auth.TeamMember) bool { return m.UserID == id })
	})
	if len(shares) == 0 {
		return 0, 0, nil
	}
	err = s.withShareLock(ctx, teamCleanUpLimit, func() error {
		waiting, err := s.cleanUpShares(ctx, teamID, shares, func(userID string) (bool, error) {
			on, err := onTeam(ctx, ts, teamID, userID)
			return !on, err
		}, func(h heldShare) {
			deleted++
			s.auditEvent(nil, teamID, "", "", shareAction(h.Relation, auditActionScopeRevoke, auditActionGrantRevoke), store.AuditOutcomeSuccess,
				h.ObjectType, h.ObjectID, s.shareDetailsFor(ctx, h.memberShare, authz.Subject{UserID: h.userID}, reasonNotAMember))
		})
		kept = len(waiting)
		if err != nil {
			return err
		}
		for _, h := range waiting {
			// Every start finds it again, so only the first writes it down.
			if known, err := s.keptBefore(teamID, h); err != nil {
				return err
			} else if known {
				continue
			}
			s.auditEvent(nil, teamID, "", "", auditActionScopeKeep, store.AuditOutcomeSuccess,
				h.ObjectType, h.ObjectID, s.shareDetailsFor(ctx, h.memberShare, authz.Subject{UserID: h.userID}, reasonNeededByTrigger))
		}
		return nil
	})
	return deleted, kept, err
}

// keptBefore reports whether the trail says already that this run permission was kept.
func (s *Server) keptBefore(teamID string, h heldShare) (bool, error) {
	if s.Audit == nil {
		return true, nil
	}
	rows, err := s.Audit.ListAudit(store.AuditFilter{OwnerID: teamID, Action: auditActionScopeKeep,
		ObjectType: h.ObjectType, ObjectID: h.ObjectID, Limit: templateShareAuditPage})
	if err != nil {
		return false, err
	}
	for _, e := range rows {
		d, err := shareDetails(e.Details)
		if err != nil {
			return false, err
		}
		if d.GranteeUserID == h.userID {
			return true, nil
		}
	}
	return false, nil
}

func onTeam(ctx context.Context, ts auth.TeamStore, teamID, userID string) (bool, error) {
	_, err := ts.GetMembership(ctx, teamID, userID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return false, nil
	}
	return err == nil, err
}

// waitingPermission is a run permission waiting to be handed over.
type waitingPermission struct {
	ScopeID        string `json:"scopeId"`
	UserID         string `json:"userId"`
	Email          string `json:"email"`
	ClusterName    string `json:"clusterName"`
	ArgoInstanceID string `json:"argoInstanceId"`
	// Empty for the whole cluster.
	Namespace string `json:"namespace"`
	// Triggers would stop if it were deleted.
	Triggers []blockedTrigger `json:"triggers"`
}

// waitingHandOver says whose waiting run permission goes to whom.
type waitingHandOver struct {
	ScopeID    string `json:"scopeId"`
	FromUserID string `json:"fromUserId"`
	UserID     string `json:"userId"`
	GroupID    string `json:"groupId"`
}

// scopeShare is the run permission on sc, named the way the trail names it.
func (s *Server) scopeShare(teamID string, sc store.DispatchScope) (memberShare, error) {
	cluster := sc.ConnectorID
	if s.Connectors != nil {
		c, err := s.Connectors.GetConnector(sc.ConnectorID, teamID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return memberShare{}, err
		}
		cluster = cmp.Or(c.Name, cluster)
	}
	return sharedObject{obj: dispatchGrantObject(sc), name: cmp.Or(sc.Namespace, cluster), cluster: cluster, namespace: sc.Namespace, argoInstanceID: sc.ArgoInstanceID}.
		share(authz.RelationDispatcher), nil
}

func (s *Server) waitingPermissions(ctx context.Context, ts auth.TeamStore, teamID string) ([]waitingPermission, error) {
	out := []waitingPermission{}
	if s.Authz == nil || s.DispatchScopes == nil {
		return out, nil
	}
	scopes, err := s.DispatchScopes.ListDispatchScopes(teamID)
	if err != nil {
		return nil, err
	}
	for _, sc := range scopes {
		obj := dispatchGrantObject(sc)
		grants, err := s.Authz.GrantsFor(ctx, obj)
		if err != nil {
			return nil, err
		}
		for _, g := range grants {
			if g.UserID == "" || g.Relation != authz.RelationDispatcher {
				continue
			}
			if on, err := onTeam(ctx, ts, teamID, g.UserID); err != nil {
				return nil, err
			} else if on {
				continue
			}
			share, err := s.scopeShare(teamID, sc)
			if err != nil {
				return nil, err
			}
			needs, err := s.soleDependents(ctx, teamID, obj, g.UserID)
			if err != nil {
				return nil, err
			}
			out = append(out, waitingPermission{ScopeID: sc.ID, UserID: g.UserID, Email: s.actorEmail(ctx, g.UserID),
				ClusterName: share.ClusterName, ArgoInstanceID: sc.ArgoInstanceID, Namespace: sc.Namespace, Triggers: append([]blockedTrigger{}, needs...)})
		}
	}
	if len(out) == 0 || s.Store == nil {
		return out, nil
	}
	names, err := s.Store.WorkflowNames(ctx, teamID)
	if err != nil {
		return nil, err
	}
	for _, p := range out {
		for i, t := range p.Triggers {
			p.Triggers[i].WorkflowName = cmp.Or(names[t.WorkflowID], t.WorkflowName)
		}
	}
	return out, nil
}

// listWaitingPermissions is GET /api/teams/{id}/waiting-permissions.
func (s *Server) listWaitingPermissions(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	out, err := s.waitingPermissions(r.Context(), ts, teamID)
	if err != nil {
		writeRemovalErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handOverWaitingPermission is POST /api/teams/{id}/waiting-permissions/hand-over.
func (s *Server) handOverWaitingPermission(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req waitingHandOver
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	if err := s.withShareLock(r.Context(), shareLockWait, func() error { return s.handOverWaiting(r, ts, teamID, req) }); err != nil {
		writeRemovalErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handOverWaiting gives the new holder the permission before it deletes the old one, so
// stopping between the two leaves every trigger permitted and the same call finishes it.
func (s *Server) handOverWaiting(r *http.Request, ts auth.TeamStore, teamID string, req waitingHandOver) error {
	ctx := r.Context()
	refuse := func(status int, msg string) error { return &httpError{status: status, err: errors.New(msg)} }
	to, from := authz.Subject{UserID: req.UserID, GroupID: req.GroupID}, authz.Subject{UserID: req.FromUserID}
	if !oneSubject(to) {
		return &httpError{status: http.StatusBadRequest, err: errGrantSubject}
	}
	if req.ScopeID == "" || req.FromUserID == "" {
		return refuse(http.StatusBadRequest, "scopeId and fromUserId are required")
	}
	if s.Authz == nil || s.DispatchScopes == nil {
		return refuse(http.StatusNotFound, "dispatch scoping isn't turned on for this server")
	}
	sc, err := s.DispatchScopes.GetDispatchScope(req.ScopeID, teamID)
	if errors.Is(err, store.ErrNotFound) {
		return refuse(http.StatusNotFound, "dispatch scope not found")
	}
	if err != nil {
		return err
	}
	if back, err := onTeam(ctx, ts, teamID, req.FromUserID); err != nil {
		return err
	} else if back {
		return refuse(http.StatusConflict, "that person is on the team, so their permission isn't waiting to be handed over")
	}
	var ours bool
	if to.IsGroup() {
		ours, err = s.groupOnTeam(ctx, teamID, to.GroupID)
	} else {
		ours, err = onTeam(ctx, ts, teamID, to.UserID)
	}
	if err != nil {
		return err
	}
	if !ours {
		return refuse(http.StatusNotFound, "that user or group is not part of this team")
	}

	obj := dispatchGrantObject(sc)
	waiting, err := s.holdsShare(ctx, obj, authz.Grantee{UserID: from.UserID, Relation: authz.RelationDispatcher})
	if err != nil {
		return err
	}
	given, err := s.holdsShare(ctx, obj, authz.Grantee{UserID: to.UserID, GroupID: to.GroupID, Relation: authz.RelationDispatcher})
	if err != nil {
		return err
	}
	if !waiting {
		// An earlier try got all the way and its answer was lost.
		if given {
			return nil
		}
		return refuse(http.StatusNotFound, "that person has no run permission waiting there")
	}
	share, err := s.scopeShare(teamID, sc)
	if err != nil {
		return err
	}
	record := func(action string, holder authz.Subject) {
		d := s.shareDetailsFor(ctx, share, holder, reasonWaitingHandedOver)
		if holder == to {
			d["fromUserId"], d["fromEmail"] = from.UserID, s.actorEmail(ctx, from.UserID)
		}
		s.recordAudit(r, teamID, action, store.AuditOutcomeSuccess, obj.Type, obj.ID, d)
	}
	if !given {
		if err := s.Authz.Grant(ctx, obj, authz.RelationDispatcher, to); err != nil {
			return err
		}
		record(auditActionScopeGrant, to)
	}
	if err := s.Authz.Revoke(ctx, obj, authz.RelationDispatcher, from); err != nil {
		return err
	}
	record(auditActionScopeRevoke, from)
	return nil
}
