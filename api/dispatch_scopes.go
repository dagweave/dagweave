// Dispatch scoping: being allowed to edit a workflow is not being allowed to send
// it to prod. A scope names one (connector, argo instance, namespace) target, and
// namespace:dispatch on that scope, or on the connector (covering everything it
// serves), is the only way to hold it. No coarse role reaches it by itself. A grant may
// name a role, and it then covers that role and every role above it: see authz.DispatchRoles.
//
// dagweave's answer is advisory. The connector is in the user's cluster and
// dagweave is not, so a refusal here stops the dispatch leaving dagweave while the
// ArgoConnection namespace allowlist independently refuses anything dagweave sends
// that the operator never blessed. Both have to agree.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// errDispatchDenied is the refusal a scoped team gets for a target nobody granted them. Maps to 403.
var errDispatchDenied = errors.New("you can't run workflows in that namespace")

// dispatchScopeView is a scope on the wire.
type dispatchScopeView struct {
	ID             string `json:"id"`
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
	// Nothing else on the wire tells a namespace dagweave created from one it was handed.
	Ephemeral     bool   `json:"ephemeral"`
	EphemeralMode string `json:"ephemeralMode,omitempty"`
}

func dispatchScopeViewOf(sc store.DispatchScope) dispatchScopeView {
	return dispatchScopeView{
		ID: sc.ID, ConnectorID: sc.ConnectorID, ArgoInstanceID: sc.ArgoInstanceID, Namespace: sc.Namespace,
		Ephemeral: sc.Ephemeral, EphemeralMode: sc.EphemeralMode,
	}
}

// authorizeDispatch is the gate every entry point passes through, called from
// dispatchRun. It returns nil unchanged for any team that has not turned scoping
// on.
func (s *Server) authorizeDispatch(owner, connectorID, argoInstanceID, namespace, actorID, triggerID string) error {
	refusal, scopeID, err := s.dispatchDecision(owner, connectorID, argoInstanceID, namespace, actorID, triggerID)
	if err != nil || refusal == "" {
		return err
	}
	return s.refuseDispatch(owner, actorID, scopeID, namespace, refusal)
}

// dispatchDecision is the check without the record of it: an empty refusal means
// the dispatch may go ahead, and anything else is the reason it may not, for
// authorizeDispatch to write down.
//
// It is split out because ranked placement asks the same question of several
// clusters before choosing one (api/placement.go), and every sweep of a waiting
// run asks again. Auditing a denial for each of those would fill the log with
// refusals nobody attempted; the one the run is actually dispatched to still
// goes through authorizeDispatch and still records a real refusal.
func (s *Server) dispatchDecision(owner, connectorID, argoInstanceID, namespace, actorID, triggerID string) (refusal, scopeID string, err error) {
	if s.Authz == nil || s.DispatchScopes == nil {
		return "", "", nil
	}
	ctx := dispatchCheckContext(owner, actorID)
	enforced, err := s.dispatchScopingEnforced(ctx, owner)
	if err != nil || !enforced {
		return "", "", err
	}
	sc, err := s.DispatchScopes.FindDispatchScope(owner, connectorID, argoInstanceID, namespace)
	if errors.Is(err, store.ErrNotFound) {
		// No row names this target, so a grant on the connector is all that can still hold it.
		held, err := s.connectorHoldsDispatch(ctx, connectorID, actorID)
		if err != nil {
			return "", "", err
		}
		if held {
			return "", "", nil
		}
		return "no_dispatch_scope", "", nil
	}
	if err != nil {
		return "", "", err
	}

	// A trigger fires with nobody logged in, so it presents the scope id it was saved with instead.
	if actorID == "" {
		if triggerID == "" || !s.triggerHoldsScope(triggerID, owner, sc.ID) {
			return "trigger_scope_mismatch", sc.ID, nil
		}
		// The id survives a revoke, so holding it is not on its own an authorization.
		live, err := s.scopeHasDispatcher(ctx, sc)
		if err != nil {
			return "", sc.ID, err
		}
		if !live {
			return "trigger_scope_revoked", sc.ID, nil
		}
		return "", sc.ID, nil
	}

	sub := authz.Subject{UserID: actorID}
	for _, obj := range []authz.Object{
		{Type: "namespace", ID: sc.ID},
		// A grant on the connector covers every namespace it serves, without a row per namespace.
		{Type: "connector", ID: connectorID},
	} {
		ok, err := s.Authz.Can(ctx, sub, authz.ActionNamespaceDispatch, obj)
		if err != nil {
			return "", sc.ID, err
		}
		if ok {
			return "", sc.ID, nil
		}
	}
	return "no_dispatch_grant", sc.ID, nil
}

// connectorHoldsDispatch reports whether the actor was granted the connector whole.
// A trigger presents a scope id and not a person, so it holds nothing here.
func (s *Server) connectorHoldsDispatch(ctx context.Context, connectorID, actorID string) (bool, error) {
	if actorID == "" {
		return false, nil
	}
	return s.Authz.Can(ctx, authz.Subject{UserID: actorID}, authz.ActionNamespaceDispatch,
		authz.Object{Type: "connector", ID: connectorID})
}

// dispatchGrantObject is the object a scope's grants are written on. A scope
// naming neither a namespace nor an instance is the connector itself, which is the
// object dispatchDecision and adopted-run visibility both already ask about.
func dispatchGrantObject(sc store.DispatchScope) authz.Object {
	if sc.Namespace == "" && sc.ArgoInstanceID == "" {
		return authz.Object{Type: "connector", ID: sc.ConnectorID}
	}
	return authz.Object{Type: "namespace", ID: sc.ID}
}

// dispatchScopingEnforced reports whether the owning team asked for the check.
// No team store, no such team or the default column value leaves dispatch as it
// was before scoping existed; a read that failed returns its error instead.
func (s *Server) dispatchScopingEnforced(ctx context.Context, owner string) (bool, error) {
	ts, ok := s.teamStore()
	if !ok {
		return false, nil
	}
	t, err := ts.GetTeam(ctx, owner)
	if errors.Is(err, auth.ErrTeamNotFound) {
		return false, nil
	}
	if err != nil {
		return false, storeUnavailable("dispatch scoping: reading the team", err)
	}
	return t.DispatchScoping == auth.DispatchScopingEnforce, nil
}

// triggerHoldsScope reports whether the trigger still carries the scope its current target resolves to.
func (s *Server) triggerHoldsScope(triggerID, owner, scopeID string) bool {
	if s.Triggers == nil || scopeID == "" {
		return false
	}
	t, err := s.Triggers.GetTrigger(triggerID, owner)
	return err == nil && t.DispatchScopeID == scopeID
}

// scopeHasDispatcher reports whether any grant reaching the scope is still standing:
// a dispatcher on the namespace, or on the connector that serves it. It is the same
// pair of objects the actor path asks Can about, minus the actor, because a trigger
// carries the target's standing authorization and not any one person's. Only an
// explicit dispatcher tuple holds namespace:dispatch, so listing them answers it.
func (s *Server) scopeHasDispatcher(ctx context.Context, sc store.DispatchScope) (bool, error) {
	_, held, err := s.standingDispatcher(ctx, sc, "", authz.Object{})
	return held, err
}

// standingDispatcher is the object of the first grant that reaches the scope. Without,
// when set, is a user to look past, as if they had already left the team. Only, when set
// too, is the one object where their own grant is looked past, so one on the other counts.
func (s *Server) standingDispatcher(ctx context.Context, sc store.DispatchScope, without string, only authz.Object) (authz.Object, bool, error) {
	for _, obj := range []authz.Object{
		{Type: "namespace", ID: sc.ID},
		{Type: "connector", ID: sc.ConnectorID},
	} {
		grants, err := s.Authz.GrantsFor(ctx, obj)
		if err != nil {
			return authz.Object{}, false, err
		}
		looksPast := without != "" && (only == authz.Object{} || only == obj)
		for _, g := range grants {
			if g.Relation != authz.RelationDispatcher || (looksPast && g.UserID == without) {
				continue
			}
			if g.TeamID == "" {
				return obj, true, nil
			}
			held, err := s.dispatchRoleHeld(ctx, sc.OwnerID, g, without)
			if err != nil || held {
				return obj, held, err
			}
		}
	}
	return authz.Object{}, false, nil
}

// dispatchRoleHeld reports whether a role grant is the owning team's and somebody on
// that team other than without holds the role or a higher one.
func (s *Server) dispatchRoleHeld(ctx context.Context, owner string, g authz.Grantee, without string) (bool, error) {
	ts, ok := s.teamStore()
	if !ok || g.TeamID != owner {
		return false, nil
	}
	members, err := ts.ListMembers(ctx, owner)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(members, func(m auth.TeamMember) bool {
		return m.UserID != without && m.Role.CoversDispatchGrant(g.Role)
	}), nil
}

var (
	errDispatchSubject = errors.New("exactly one of userId, groupId or role is required")
	errDispatchRole    = errors.New("role must be editor, admin or owner")
)

// dispatchSubject reads who a dispatch grant is about. A role is always the caller's own
// team's: no request names a team, so none can reach another one.
func dispatchSubject(owner, userID, groupID, role string) (authz.Subject, error) {
	if role == "" {
		sub := authz.Subject{UserID: userID, GroupID: groupID}
		if !oneSubject(sub) {
			return authz.Subject{}, errDispatchSubject
		}
		return sub, nil
	}
	if userID != "" || groupID != "" {
		return authz.Subject{}, errDispatchSubject
	}
	r, ok := authz.ParseDispatchRole(role)
	if !ok {
		return authz.Subject{}, errDispatchRole
	}
	return authz.Subject{TeamID: owner, Role: r}, nil
}

// refuseDispatch records the denial and returns it. The trail has to carry refusals,
// not just completions, or the interesting half of it is missing.
func (s *Server) refuseDispatch(owner, actorID, scopeID, namespace, reason string) error {
	s.auditEvent(nil, owner, actorID, "", auditActionForRefusal(authz.ActionNamespaceDispatch),
		store.AuditOutcomeDenied, "namespace", scopeID,
		map[string]any{"authzAction": string(authz.ActionNamespaceDispatch), "reason": reason, "namespace": namespace})
	return errDispatchDenied
}

// dispatchCheckContext puts the actor and the owning team where the checker's
// request-scoped resolvers look for them. dispatchRun has no request: cron and
// webhook fires never had one, and threading it through every entry point would
// buy nothing, since (owner, actor) is all resolveOwner ever reads.
func dispatchCheckContext(owner, actorID string) context.Context {
	ctx := contextWithUser(context.Background(), auth.User{ID: actorID})
	return contextWithActiveTeam(ctx, owner)
}

// stampTriggerDispatchScope records the trigger's own standing authorization: the
// scope whoever saved it held namespace:dispatch on. A team with scoping off keeps
// whatever the row already carried, so saving a trigger is unchanged for them.
func (s *Server) stampTriggerDispatchScope(r *http.Request, t *store.Trigger) error {
	if s.DispatchScopes == nil || s.Authz == nil {
		return nil
	}
	if enforced, err := s.dispatchScopingEnforced(r.Context(), t.OwnerID); err != nil || !enforced {
		return err
	}
	if err := s.authorizeDispatch(t.OwnerID, t.ConnectorID, t.ArgoInstanceID, t.Namespace, s.actorID(r), ""); err != nil {
		return err
	}
	// A connector-wide grant let the save through without any row naming the target, and a fire needs an id to present.
	sc, err := s.DispatchScopes.EnsureDispatchScope(store.DispatchScope{
		OwnerID: t.OwnerID, ConnectorID: t.ConnectorID,
		ArgoInstanceID: t.ArgoInstanceID, Namespace: t.Namespace,
	})
	if err != nil {
		return err
	}
	t.DispatchScopeID = sc.ID
	return nil
}

// --- REST surface ---

// Gated on member:manage, so whoever decides who is on the team decides who may dispatch.
func (s *Server) scopeAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.DispatchScopes == nil || s.Authz == nil {
		writeError(w, http.StatusNotFound, errors.New("dispatch scoping isn't turned on for this server"))
		return "", false
	}
	if _, ok := s.teamStore(); !ok {
		writeError(w, http.StatusNotFound, errors.New("dispatch scoping isn't turned on for this server"))
		return "", false
	}
	owner := s.ownerID(r)
	// No id, for the reason saApprovalAdmin carries none: the team is the caller's own.
	if err := s.authorize(r, authz.ActionMemberManage, authz.Object{Type: "team"}); err != nil {
		writeAuthzErr(w, err)
		return "", false
	}
	return owner, true
}

// listDispatchScopes returns the team's scopes with the grants held on each.
func (s *Server) listDispatchScopes(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	scopes, err := s.DispatchScopes.ListDispatchScopes(owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	type scopeWithGrants struct {
		dispatchScopeView
		Grants []grantView `json:"grants"`
	}
	out := make([]scopeWithGrants, 0, len(scopes))
	for _, sc := range scopes {
		grants, err := s.Authz.GrantsFor(r.Context(), dispatchGrantObject(sc))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		views := make([]grantView, 0, len(grants))
		for _, g := range grants {
			views = append(views, grantViewOf(g.Subject(), g.Relation))
		}
		out = append(out, scopeWithGrants{dispatchScopeView: dispatchScopeViewOf(sc), Grants: views})
	}
	writeJSON(w, http.StatusOK, out)
}

// grantDispatchScope grants a user, group or team role dispatch on one target, creating the
// scope row if this is the first grant on it: body {connectorId, argoInstanceId,
// namespace, userId|groupId|role}.
func (s *Server) grantDispatchScope(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	var body struct {
		ConnectorID    string `json:"connectorId"`
		ArgoInstanceID string `json:"argoInstanceId"`
		Namespace      string `json:"namespace"`
		UserID         string `json:"userId"`
		GroupID        string `json:"groupId"`
		Role           string `json:"role"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	sub, err := dispatchSubject(owner, strings.TrimSpace(body.UserID), strings.TrimSpace(body.GroupID), strings.TrimSpace(body.Role))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	connectorID := strings.TrimSpace(body.ConnectorID)
	if connectorID == "" {
		writeError(w, http.StatusBadRequest, errors.New("a connectorId is required"))
		return
	}
	// The connector object names no instance, so there is nowhere to write a grant this narrow.
	if strings.TrimSpace(body.Namespace) == "" && strings.TrimSpace(body.ArgoInstanceID) != "" {
		writeError(w, http.StatusBadRequest, errors.New("a grant for a whole cluster can't be limited to one Argo instance"))
		return
	}
	// The connector must be the team's own, so a scope cannot name somebody else's cluster.
	if s.Connectors != nil {
		if _, err := s.Connectors.GetConnector(connectorID, owner); err != nil {
			writeError(w, http.StatusNotFound, errors.New("cluster not found"))
			return
		}
	}
	if !sub.IsRole() && !s.granteeInOwningTeam(r, sub) {
		s.recordAudit(r, owner, auditActionScopeGrant, store.AuditOutcomeDenied, "namespace", "",
			grantAuditDetails(sub, authz.RelationDispatcher, "grantee_not_in_owning_team"))
		writeError(w, http.StatusNotFound, errors.New("that user or group is not part of this team"))
		return
	}

	sc, err := s.DispatchScopes.EnsureDispatchScope(store.DispatchScope{
		OwnerID: owner, ConnectorID: connectorID,
		ArgoInstanceID: strings.TrimSpace(body.ArgoInstanceID), Namespace: strings.TrimSpace(body.Namespace),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	obj := dispatchGrantObject(sc)
	if err := s.Authz.Grant(r.Context(), obj, authz.RelationDispatcher, sub); err != nil {
		if errors.Is(err, errFGAModelTooOld) {
			writeError(w, http.StatusConflict, errFGAModelTooOld)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// The row names the object the grant was written on, so a whole-connector grant does not read as one namespace.
	s.recordAudit(r, owner, auditActionScopeGrant, store.AuditOutcomeSuccess, obj.Type, obj.ID,
		s.scopeNames(r, grantAuditDetails(sub, authz.RelationDispatcher, ""), sub, sc))
	writeJSON(w, http.StatusOK, dispatchScopeViewOf(sc))
}

// scopeNames adds the grantee, cluster, Argo instance and namespace, for the same reason grantNames does.
func (s *Server) scopeNames(r *http.Request, d map[string]string, sub authz.Subject, sc store.DispatchScope) map[string]string {
	s.grantNames(r, d, sub, authz.Object{})
	if s.Connectors != nil {
		if c, err := s.Connectors.GetConnector(sc.ConnectorID, s.ownerID(r)); err == nil {
			d["clusterName"] = c.Name
		}
	}
	if sc.ArgoInstanceID != "" {
		d["argoInstanceId"] = sc.ArgoInstanceID
	}
	if sc.Namespace != "" {
		d["namespace"] = sc.Namespace
	}
	return d
}

// revokeDispatchScope drops one grant on a scope: DELETE .../{scopeId}/grants/{userId}
// or .../{scopeId}/grants/groups/{groupId} or .../{scopeId}/grants/roles/{role}. The
// scope row stays, so the target keeps its id.
func (s *Server) revokeDispatchScope(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	sub, err := dispatchSubject(owner, r.PathValue("userId"), r.PathValue("groupId"), r.PathValue("role"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	sc, err := s.DispatchScopes.GetDispatchScope(r.PathValue("scopeId"), owner)
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("dispatch scope not found"))
		return
	}
	obj := dispatchGrantObject(sc)
	if err := s.Authz.Revoke(r.Context(), obj, authz.RelationDispatcher, sub); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, owner, auditActionScopeRevoke, store.AuditOutcomeSuccess, obj.Type, obj.ID,
		s.scopeNames(r, grantAuditDetails(sub, authz.RelationDispatcher, ""), sub, sc))
	w.WriteHeader(http.StatusNoContent)
}

// deleteDispatchScope takes a scope off the list, which is the only way a mistyped
// namespace goes. It refuses one that anybody can still run in, a run identity
// names, or Dagweave manages, so a delete never changes who runs where.
func (s *Server) deleteDispatchScope(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	sc, err := s.DispatchScopes.GetDispatchScope(r.PathValue("scopeId"), owner)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("dispatch scope not found"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if sc.Ephemeral {
		writeError(w, http.StatusConflict, errors.New("Dagweave manages this namespace. Delete the namespace first."))
		return
	}
	grants, err := s.Authz.GrantsFor(r.Context(), dispatchGrantObject(sc))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(grants) > 0 {
		writeError(w, http.StatusConflict, errors.New("Someone can still run here. Revoke every grant on it first."))
		return
	}
	if s.SASpecs != nil {
		specs, err := s.SASpecs.ListSASpecs(owner)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, sp := range specs {
			if slices.Contains(sp.ScopeIDs, sc.ID) {
				writeError(w, http.StatusConflict, fmt.Errorf("The run identity %s uses it.", sp.Name))
				return
			}
		}
	}
	if err := s.DispatchScopes.DeleteDispatchScope(sc.ID, owner); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionScopeDelete, store.AuditOutcomeSuccess, "namespace", sc.ID,
		map[string]string{"connectorId": sc.ConnectorID, "argoInstanceId": sc.ArgoInstanceID, "namespace": sc.Namespace})
	w.WriteHeader(http.StatusNoContent)
}

// setDispatchScoping flips the team's enforcement switch: body {mode: off|enforce}.
func (s *Server) setDispatchScoping(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if mode != auth.DispatchScopingOff && mode != auth.DispatchScopingEnforce {
		writeError(w, http.StatusBadRequest, errors.New("mode must be off or enforce"))
		return
	}
	ts, _ := s.teamStore()
	// Same sentinel the GET below answers 404 for, on the caller's own team.
	if err := ts.SetDispatchScoping(r.Context(), owner, mode); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionScopeMode, store.AuditOutcomeSuccess, "team", owner,
		map[string]string{"mode": mode})
	writeJSON(w, http.StatusOK, map[string]string{"mode": mode})
}

// getDispatchScoping reports the team's current mode, so the UI can show the switch.
func (s *Server) getDispatchScoping(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	ts, _ := s.teamStore()
	t, err := ts.GetTeam(r.Context(), owner)
	if failedToAsk(err, auth.ErrTeamNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("dispatch scoping: reading the team", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	mode := t.DispatchScoping
	if mode != auth.DispatchScopingEnforce {
		mode = auth.DispatchScopingOff
	}
	writeJSON(w, http.StatusOK, map[string]string{"mode": mode})
}
