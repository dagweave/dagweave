package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// Removing somebody from a team deletes everything shared with them by name there, so
// adding them again later starts from nothing. Their run permission may be all that lets
// a trigger run. That one has to be handed to somebody else first.
//
// What a group or a role gives stays with the group or role. Everything here goes by the
// team it is told, never the caller's active one, and takes no request, because a
// person also leaves a team without anyone sending one.

// reasonMemberRemoved is on the audit row of every share a removal hands over or deletes.
const reasonMemberRemoved = "member_removed"

// memberShare is one thing shared with a member by name.
type memberShare struct {
	ObjectType string `json:"objectType"`
	// ObjectID is a template's name, as in the sharing routes, and the id of anything else.
	ObjectID string `json:"objectId"`
	Name     string `json:"name"`
	Relation string `json:"relation"`
	// Set on a run permission. No namespace means the whole cluster.
	ClusterName    string `json:"clusterName,omitempty"`
	ArgoInstanceID string `json:"argoInstanceId,omitempty"`
	Namespace      string `json:"namespace,omitempty"`

	obj authz.Object
}

// blockingShare is a run permission that has to be handed over before the member can go.
type blockingShare struct {
	memberShare
	Triggers []blockedTrigger `json:"triggers"`
}

// blockedTrigger is an enabled trigger nobody else's permission covers.
type blockedTrigger struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	WorkflowID   string `json:"workflowId"`
	WorkflowName string `json:"workflowName"`

	scope store.DispatchScope
}

// handOverRequest names one of the leaver's shares and who gets it.
type handOverRequest struct {
	ObjectType string `json:"objectType"`
	ObjectID   string `json:"objectId"`
	Relation   string `json:"relation"`
	UserID     string `json:"userId"`
	GroupID    string `json:"groupId"`
}

type removeMemberRequest struct {
	HandOver []handOverRequest `json:"handOver"`
}

// handOver is a handOverRequest that passed every check.
type handOver struct {
	memberShare
	to authz.Subject
	// held is set when the new holder has it already, as on a second try.
	held bool
}

// sharedObject is one thing in the team that can be shared, with its grants.
type sharedObject struct {
	obj                      authz.Object
	name, cluster, namespace string
	argoInstanceID           string
	grants                   []authz.Grantee
}

func (o sharedObject) share(relation string) memberShare {
	m := memberShare{ObjectType: o.obj.Type, ObjectID: o.obj.Label(), Name: o.name, Relation: relation, obj: o.obj}
	if relation == authz.RelationDispatcher {
		m.ClusterName, m.ArgoInstanceID, m.Namespace = o.cluster, o.argoInstanceID, o.namespace
	}
	return m
}

// removalPlan is what removing userID takes away, read before anything changes.
type removalPlan struct {
	userID   string
	members  []auth.TeamMember
	objects  []sharedObject
	shares   []memberShare
	blocking []blockingShare
}

// removalRefused lists the run permissions somebody has to take over first.
type removalRefused struct {
	who      string
	blocking []blockingShare
}

func (e *removalRefused) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s can't be removed yet.", e.who)
	for _, p := range e.blocking {
		where := fmt.Sprintf("on cluster %q", p.ClusterName)
		if p.Namespace != "" {
			where = fmt.Sprintf("in namespace %q %s", p.Namespace, where)
		}
		if p.ArgoInstanceID != "" {
			where += fmt.Sprintf(" (Argo instance %q)", p.ArgoInstanceID)
		}
		triggers := make([]string, 0, len(p.Triggers))
		for _, t := range p.Triggers {
			triggers = append(triggers, fmt.Sprintf("the %s of %q", triggerWord(t.Type), t.WorkflowName))
		}
		fmt.Fprintf(&b, " Nobody else's permission lets these run %s: %s.", where, strings.Join(triggers, ", "))
	}
	b.WriteString(" Hand the permission over to another member or a group, or pause what depends on it, then try again.")
	return b.String()
}

func triggerWord(typ string) string {
	switch typ {
	case store.TriggerTypeCron:
		return "schedule"
	case store.TriggerTypeWebhook:
		return "webhook"
	}
	return typ + " trigger"
}

// teamObjects is everything in the team that can be shared, with who holds it. A read
// that failed is an error, since a share left out would outlive the member.
func (s *Server) teamObjects(ctx context.Context, teamID string) ([]sharedObject, error) {
	if s.Authz == nil {
		return nil, nil
	}
	var out []sharedObject
	add := func(objs []sharedObject) {
		slices.SortFunc(objs, func(a, b sharedObject) int {
			return cmp.Or(cmp.Compare(a.name, b.name), cmp.Compare(a.argoInstanceID, b.argoInstanceID), cmp.Compare(a.obj.ID, b.obj.ID))
		})
		out = append(out, objs...)
	}
	if s.Store != nil {
		names, err := s.Store.WorkflowNames(ctx, teamID)
		if err != nil {
			return nil, err
		}
		var objs []sharedObject
		for id, name := range names {
			objs = append(objs, sharedObject{obj: authz.Object{Type: "workflow", ID: id}, name: name})
		}
		add(objs)
	}
	if s.Templates != nil {
		refs, err := s.Templates.ListOwnerTemplateRefs(ctx, teamID)
		if err != nil {
			return nil, err
		}
		var objs []sharedObject
		for _, ref := range refs {
			objs = append(objs, sharedObject{obj: sharedByID(ref), name: ref.Name})
		}
		add(objs)
	}
	clusters := map[string]string{}
	if s.Connectors != nil {
		cs, err := s.Connectors.ListConnectors(teamID)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			clusters[c.ID] = c.Name
		}
	}
	var namespaces []sharedObject
	if s.DispatchScopes != nil {
		scopes, err := s.DispatchScopes.ListDispatchScopes(teamID)
		if err != nil {
			return nil, err
		}
		for _, sc := range scopes {
			// A deleted connector leaves its scopes, and the grants on it, behind.
			if _, ok := clusters[sc.ConnectorID]; !ok {
				clusters[sc.ConnectorID] = sc.ConnectorID
			}
			// One naming the connector itself holds its grants there.
			if obj := dispatchGrantObject(sc); obj.Type == "namespace" {
				cluster := clusters[sc.ConnectorID]
				namespaces = append(namespaces, sharedObject{obj: obj, name: cmp.Or(sc.Namespace, cluster), cluster: cluster, namespace: sc.Namespace, argoInstanceID: sc.ArgoInstanceID})
			}
		}
	}
	var connectors []sharedObject
	for id, name := range clusters {
		connectors = append(connectors, sharedObject{obj: authz.Object{Type: "connector", ID: id}, name: name, cluster: name})
	}
	add(connectors)
	add(namespaces)

	for i := range out {
		grants, err := s.Authz.GrantsFor(ctx, out[i].obj)
		if err != nil {
			return nil, err
		}
		slices.SortFunc(grants, func(a, b authz.Grantee) int { return cmp.Compare(a.Relation, b.Relation) })
		out[i].grants = grants
	}
	return out, nil
}

// planRemoval reads what userID holds in the team by name, and which of it something
// still depends on. It answers auth.ErrMemberNotFound for anyone not on the team.
func (s *Server) planRemoval(ctx context.Context, teamID, userID string) (removalPlan, error) {
	plan := removalPlan{userID: userID}
	ts, ok := s.teamStore()
	if !ok {
		return plan, auth.ErrTeamNotFound
	}
	var err error
	if plan.members, err = ts.ListMembers(ctx, teamID); err != nil {
		return plan, err
	}
	if !plan.hasMember(userID) {
		return plan, auth.ErrMemberNotFound
	}
	if plan.objects, err = s.teamObjects(ctx, teamID); err != nil {
		return plan, err
	}
	for _, o := range plan.objects {
		for _, g := range o.grants {
			if g.UserID == userID {
				plan.shares = append(plan.shares, o.share(g.Relation))
			}
		}
	}
	if s.Authz == nil {
		return plan, nil
	}
	enforced, err := s.dispatchScopingEnforced(ctx, teamID)
	if err != nil || !enforced {
		return plan, err
	}
	plan.blocking, err = s.removalBlocks(ctx, teamID, plan)
	return plan, err
}

func (p removalPlan) hasMember(userID string) bool {
	return slices.ContainsFunc(p.members, func(m auth.TeamMember) bool { return m.UserID == userID })
}

// removalBlocks lists the run permissions an enabled trigger has now and would lose with
// the member. One that nobody permits today loses nothing, so it is not here.
func (s *Server) removalBlocks(ctx context.Context, teamID string, plan removalPlan) ([]blockingShare, error) {
	if s.Triggers == nil || s.DispatchScopes == nil {
		return nil, nil
	}
	scopes, err := s.DispatchScopes.ListDispatchScopes(teamID)
	if err != nil {
		return nil, err
	}
	triggers, err := s.Triggers.ListTriggers(teamID)
	if err != nil {
		return nil, err
	}
	var out []blockingShare
	for _, sc := range scopes {
		needs := enabledOn(triggers, sc)
		if len(needs) == 0 {
			continue
		}
		held, ok, err := s.standingDispatcher(ctx, sc, "", authz.Object{})
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if _, ok, err = s.standingDispatcher(ctx, sc, plan.userID, authz.Object{}); err != nil {
			return nil, err
		} else if ok {
			continue
		}
		for i := range needs {
			if j := slices.IndexFunc(plan.objects, func(o sharedObject) bool {
				return o.obj.Type == "workflow" && o.obj.ID == needs[i].WorkflowID
			}); j >= 0 {
				needs[i].WorkflowName = plan.objects[j].name
			}
		}
		if i := slices.IndexFunc(out, func(b blockingShare) bool { return b.obj == held }); i >= 0 {
			out[i].Triggers = append(out[i].Triggers, needs...)
			continue
		}
		share := sharedObject{obj: held}.share(authz.RelationDispatcher)
		if o, ok := plan.object(held.Type, held.ID); ok {
			share = o.share(authz.RelationDispatcher)
		}
		out = append(out, blockingShare{memberShare: share, Triggers: needs})
	}
	return out, nil
}

// enabledOn is the enabled triggers that run in sc.
func enabledOn(triggers []store.Trigger, sc store.DispatchScope) []blockedTrigger {
	var out []blockedTrigger
	for _, t := range triggers {
		if t.Enabled && t.DispatchScopeID == sc.ID {
			out = append(out, blockedTrigger{ID: t.ID, Type: t.Type, WorkflowID: t.WorkflowID, WorkflowName: t.WorkflowID, scope: sc})
		}
	}
	return out
}

func (p removalPlan) object(objType, label string) (sharedObject, bool) {
	i := slices.IndexFunc(p.objects, func(o sharedObject) bool { return o.obj.Type == objType && o.obj.Label() == label })
	if i < 0 {
		return sharedObject{}, false
	}
	return p.objects[i], true
}

// notCovered is what still blocks once the hand-overs are made.
func notCovered(blocking []blockingShare, over []handOver) []blockingShare {
	var out []blockingShare
	for _, b := range blocking {
		b.Triggers = slices.DeleteFunc(slices.Clone(b.Triggers), func(t blockedTrigger) bool {
			return slices.ContainsFunc(over, func(h handOver) bool {
				return h.Relation == authz.RelationDispatcher &&
					(h.obj == authz.Object{Type: "namespace", ID: t.scope.ID} || h.obj == authz.Object{Type: "connector", ID: t.scope.ConnectorID})
			})
		})
		if len(b.Triggers) > 0 {
			out = append(out, b)
		}
	}
	return out
}

// checkHandOver settles every entry before any of them is acted on.
func (s *Server) checkHandOver(ctx context.Context, teamID string, plan removalPlan, reqs []handOverRequest) ([]handOver, error) {
	refuse := func(status int, format string, args ...any) error {
		return &httpError{status: status, err: fmt.Errorf(format, args...)}
	}
	var out []handOver
	for _, req := range reqs {
		to := authz.Subject{UserID: req.UserID, GroupID: req.GroupID}
		if !oneSubject(to) {
			return nil, refuse(http.StatusBadRequest, "handOver: %w", errGrantSubject)
		}
		if to.UserID == plan.userID {
			return nil, refuse(http.StatusBadRequest, "handOver: the person being removed can't take over a share")
		}
		onTeam := plan.hasMember(to.UserID)
		if to.IsGroup() {
			var err error
			if onTeam, err = s.groupOnTeam(ctx, teamID, to.GroupID); err != nil {
				return nil, err
			}
		}
		if !onTeam {
			return nil, refuse(http.StatusNotFound, "handOver: that user or group is not part of this team")
		}
		same := func(m memberShare) bool {
			return m.ObjectType == req.ObjectType && m.ObjectID == req.ObjectID && m.Relation == req.Relation
		}
		o, found := plan.object(req.ObjectType, req.ObjectID)
		held := slices.ContainsFunc(o.grants, func(g authz.Grantee) bool { return g.Relation == req.Relation && g.Subject() == to })
		// What the new holder has already may be gone from the leaver, when an earlier try stopped part way.
		if !found || !held && !slices.ContainsFunc(plan.shares, same) &&
			!slices.ContainsFunc(plan.blocking, func(b blockingShare) bool { return same(b.memberShare) }) {
			return nil, refuse(http.StatusBadRequest, "handOver: the person being removed doesn't hold %s on %s %q",
				req.Relation, req.ObjectType, req.ObjectID)
		}
		if !slices.ContainsFunc(out, func(h handOver) bool { return h.to == to && same(h.memberShare) }) {
			out = append(out, handOver{memberShare: o.share(req.Relation), to: to, held: held})
		}
	}
	return out, nil
}

func (s *Server) groupOnTeam(ctx context.Context, teamID, groupID string) (bool, error) {
	gs, ok := s.groupStore()
	if !ok {
		return false, nil
	}
	g, err := gs.GetGroup(ctx, groupID)
	if errors.Is(err, auth.ErrGroupNotFound) {
		return false, nil
	}
	return err == nil && g.TeamID == teamID, err
}

// releaseMember hands over what is asked and deletes the rest of what userID holds in
// the team by name. It answers *removalRefused, with nothing changed, while an enabled
// trigger would be left without permission. New holders come first and deletions last,
// so stopping anywhere leaves every trigger permitted and the same call finishes it.
// The caller takes them off the team afterwards. record gets each change for the trail.
func (s *Server) releaseMember(ctx context.Context, teamID, userID string, reqs []handOverRequest,
	record func(action, objectType, objectID string, details map[string]string)) error {
	plan, err := s.planRemoval(ctx, teamID, userID)
	if err != nil {
		return err
	}
	over, err := s.checkHandOver(ctx, teamID, plan, reqs)
	if err != nil {
		return err
	}
	email := s.actorEmail(ctx, userID)
	refused := func(blocking []blockingShare) error {
		return &removalRefused{who: cmp.Or(email, "This person"), blocking: blocking}
	}
	if left := notCovered(plan.blocking, over); len(left) > 0 {
		return refused(left)
	}
	for _, h := range over {
		if h.held {
			continue
		}
		if err := s.Authz.Grant(ctx, h.obj, h.Relation, h.to); err != nil {
			return err
		}
		d := s.removalDetails(ctx, h.memberShare, h.to)
		d["fromUserId"], d["fromEmail"] = userID, email
		record(shareAction(h.Relation, auditActionScopeGrant, auditActionGrantCreate), h.ObjectType, h.ObjectID, d)
	}
	// Asked again of what is stored now, before the first deletion.
	if len(plan.blocking) > 0 {
		left, err := s.removalBlocks(ctx, teamID, plan)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return refused(left)
		}
	}
	leaver := authz.Subject{UserID: userID}
	for _, m := range plan.shares {
		if err := s.revokeShare(ctx, m.obj, m.Relation, leaver); err != nil {
			return err
		}
		record(shareAction(m.Relation, auditActionScopeRevoke, auditActionGrantRevoke), m.ObjectType, m.ObjectID,
			s.removalDetails(ctx, m, leaver))
	}
	return nil
}

func shareAction(relation, dispatch, other string) string {
	if relation == authz.RelationDispatcher {
		return dispatch
	}
	return other
}

// removalDetails names the holder and the thing, like the rows sharing writes.
func (s *Server) removalDetails(ctx context.Context, m memberShare, holder authz.Subject) map[string]string {
	d := grantAuditDetails(holder, m.Relation, reasonMemberRemoved)
	s.granteeName(ctx, d, holder)
	if m.Relation != authz.RelationDispatcher {
		d["objectName"] = m.Name
		return d
	}
	d["clusterName"] = m.ClusterName
	if m.ArgoInstanceID != "" {
		d["argoInstanceId"] = m.ArgoInstanceID
	}
	if m.Namespace != "" {
		d["namespace"] = m.Namespace
	}
	return d
}

type tokenName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// liveTokens names the API tokens userID made for this team that still work.
func (s *Server) liveTokens(ctx context.Context, teamID, userID string) ([]tokenName, error) {
	out := []tokenName{}
	ts, ok := s.apiTokenStore()
	if !ok {
		return out, nil
	}
	tokens, err := ts.ListAPITokens(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, t := range tokens {
		if t.TeamID == teamID && t.RevokedAt == nil && (t.ExpiresAt == nil || t.ExpiresAt.After(time.Now())) {
			out = append(out, tokenName{ID: t.ID, Name: t.Name})
		}
	}
	return out, nil
}

// getMemberRemoval is GET /api/teams/{id}/members/{userId}/removal: what removing this
// member deletes, and what has to be handed over first.
func (s *Server) getMemberRemoval(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID, target := r.PathValue("id"), r.PathValue("userId")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	plan, err := s.planRemoval(r.Context(), teamID, target)
	if err != nil {
		writeRemovalErr(w, err)
		return
	}
	tokens, err := s.liveTokens(r.Context(), teamID, target)
	if err != nil {
		writeRemovalErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Shares   []memberShare   `json:"shares"`
		Blocking []blockingShare `json:"blocking"`
		Tokens   []tokenName     `json:"tokens"`
	}{append([]memberShare{}, plan.shares...), append([]blockingShare{}, plan.blocking...), tokens})
}

// readHandOver reads the optional body of a removal.
func readHandOver(r *http.Request) ([]handOverRequest, error) {
	var req removeMemberRequest
	err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.New("invalid request body")
	}
	return req.HandOver, nil
}

func writeRemovalErr(w http.ResponseWriter, err error) {
	var refused *removalRefused
	var he *httpError
	switch {
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, map[string]any{"error": refused.Error(), "blocking": refused.blocking})
	case errors.As(err, &he):
		writeError(w, he.status, he.err)
	case errors.Is(err, errStoreUnavailable):
		writeError(w, http.StatusServiceUnavailable, err)
	default:
		writeSentinelErr(w, err)
	}
}

// getGroupAccess lists what is shared with a group, which deleting the group takes away.
// Same callers as the removal read, since it names the same things.
func (s *Server) getGroupAccess(w http.ResponseWriter, r *http.Request) {
	ts, _ := s.teamStore()
	teamID := r.PathValue("id")
	if _, err := s.requireTeamManager(r, ts, teamID); err != nil {
		writeAuthzErr(w, err)
		return
	}
	gs, _ := s.groupStore()
	g, err := gs.GetGroup(r.Context(), r.PathValue("groupId"))
	if err != nil && !errors.Is(err, auth.ErrGroupNotFound) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err != nil || g.TeamID != teamID {
		writeError(w, http.StatusNotFound, auth.ErrGroupNotFound)
		return
	}
	objects, err := s.teamObjects(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	shares := []memberShare{}
	for _, o := range objects {
		for _, grant := range o.grants {
			if grant.GroupID == g.ID {
				shares = append(shares, o.share(grant.Relation))
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Shares []memberShare `json:"shares"`
	}{shares})
}
