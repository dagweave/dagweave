// The run-identity builder: a form over the operator's permission menu, not a
// YAML editor with a nicer font. Somebody picks a template the operator wrote
// into their own Helm values, fills in its parameters, and says who it binds to.
// dagweave stores the answers and never the rules, so it cannot express a
// permission the operator did not already bless.
//
// Nothing here touches a cluster. An approved spec is a reviewed intention; the
// connector applies it.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// saSpecObjectType is the authz object type and the audit object type for a spec.
const saSpecObjectType = "saspec"

var (
	errSASpecName     = errors.New("a name is required")
	errSASpecSubject  = errors.New("exactly one of userId, groupId or team is required")
	errSASpecTemplate = errors.New("a permission template is required")
	errSASpecScope    = errors.New("Pick only clusters and namespaces this team can run on.")
)

// saSpecView is a spec on the wire. Params is passed through untouched: it is the
// operator's own parameter schema and dagweave has no opinion about its shape.
type saSpecView struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Version      int             `json:"version"`
	State        string          `json:"state"`
	TemplateID   string          `json:"templateId"`
	Params       json.RawMessage `json:"params"`
	SubjectType  string          `json:"subjectType,omitempty"`
	SubjectID    string          `json:"subjectId,omitempty"`
	ScopeIDs     []string        `json:"scopeIds"`
	CreatedBy    string          `json:"createdBy,omitempty"`
	DecidedBy    string          `json:"decidedBy,omitempty"`
	DecidedAt    *time.Time      `json:"decidedAt,omitempty"`
	DecisionNote string          `json:"decisionNote,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
}

func saSpecViewOf(sp store.SASpec) saSpecView {
	v := saSpecView{
		ID: sp.ID, Name: sp.Name, Version: sp.Version, State: sp.State,
		TemplateID: sp.TemplateID, Params: sp.Params,
		SubjectType: sp.SubjectType, SubjectID: sp.SubjectID,
		ScopeIDs:  sp.ScopeIDs,
		CreatedBy: sp.CreatedBy, DecidedBy: sp.DecidedBy, DecidedAt: sp.DecidedAt,
		DecisionNote: sp.DecisionNote, CreatedAt: sp.CreatedAt,
	}
	if v.ScopeIDs == nil {
		v.ScopeIDs = []string{}
	}
	if v.Params == nil {
		v.Params = json.RawMessage("{}")
	}
	return v
}

// saSpecBody is the create/update form: name, the chosen template and its answers,
// who it binds to, and the dispatch scopes it may be used on.
type saSpecBody struct {
	Name       string          `json:"name"`
	TemplateID string          `json:"templateId"`
	Params     json.RawMessage `json:"params"`
	UserID     string          `json:"userId"`
	GroupID    string          `json:"groupId"`
	Team       bool            `json:"team"`
	ScopeIDs   []string        `json:"scopeIds"`
}

// --- gates ---

// saSpecs reports the seam, or writes the 404 that means it is not wired.
func (s *Server) saSpecs(w http.ResponseWriter) (store.SASpecStore, bool) {
	if s.SASpecs == nil || s.Authz == nil {
		writeError(w, http.StatusNotFound, errors.New("run identity is not enabled"))
		return nil, false
	}
	return s.SASpecs, true
}

// saSpecFor loads the spec named in the path and authorizes act against it.
func (s *Server) saSpecFor(w http.ResponseWriter, r *http.Request, act authz.Action) (store.SASpec, bool) {
	specs, ok := s.saSpecs(w)
	if !ok {
		return store.SASpec{}, false
	}
	owner := s.ownerID(r)
	sp, obj, err := store.OwnedSASpec(specs, r.PathValue("specId"), owner)
	if err != nil {
		s.refuseUnread(r, act, saSpecObjectType, r.PathValue("specId"), err)
		// Another team's spec reads as absent, so an id cannot be probed.
		writeError(w, http.StatusNotFound, errors.New("run identity spec not found"))
		return store.SASpec{}, false
	}
	if err := s.authorize(r, act, obj); err != nil {
		writeAuthzErr(w, err)
		return store.SASpec{}, false
	}
	return sp, true
}

// --- REST surface ---

func (s *Server) listSASpecs(w http.ResponseWriter, r *http.Request) {
	specs, ok := s.saSpecs(w)
	if !ok {
		return
	}
	owner := s.ownerID(r)
	if err := s.authorize(r, authz.ActionSASpecRead, authz.Object{Type: saSpecObjectType}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	rows, err := specs.ListSASpecs(owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]saSpecView, 0, len(rows))
	for _, sp := range rows {
		out = append(out, saSpecViewOf(sp))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getSASpec(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecRead)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, saSpecViewOf(sp))
}

// createSASpec opens a draft. Everything but the name may be filled in later.
func (s *Server) createSASpec(w http.ResponseWriter, r *http.Request) {
	specs, ok := s.saSpecs(w)
	if !ok {
		return
	}
	owner := s.ownerID(r)
	if err := s.authorize(r, authz.ActionSASpecCreate, authz.Object{Type: saSpecObjectType}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	body, ok := decodeSASpecBody(w, r)
	if !ok {
		return
	}
	sp, ok := s.saSpecFromBody(w, r, owner, store.SASpec{OwnerID: owner, CreatedBy: s.actorID(r)}, body)
	if !ok {
		return
	}
	created, err := specs.CreateSASpec(sp)
	if err != nil {
		writeSASpecErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionSASpecCreate, store.AuditOutcomeSuccess, saSpecObjectType, created.ID,
		s.saSpecAuditDetails(r, created, ""))
	writeJSON(w, http.StatusOK, saSpecViewOf(created))
}

// updateSASpec rewrites a draft. A frozen spec is 409: fork it instead.
func (s *Server) updateSASpec(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecWrite)
	if !ok {
		return
	}
	body, ok := decodeSASpecBody(w, r)
	if !ok {
		return
	}
	next, ok := s.saSpecFromBody(w, r, sp.OwnerID, sp, body)
	if !ok {
		return
	}
	if err := s.SASpecs.UpdateSASpecDraft(next); err != nil {
		s.refuseSASpec(r, sp, auditActionSASpecUpdate, err)
		writeSASpecErr(w, err)
		return
	}
	s.recordAudit(r, sp.OwnerID, auditActionSASpecUpdate, store.AuditOutcomeSuccess, saSpecObjectType, sp.ID,
		s.saSpecAuditDetails(r, next, ""))
	writeJSON(w, http.StatusOK, saSpecViewOf(next))
}

func (s *Server) deleteSASpec(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecDelete)
	if !ok {
		return
	}
	// Only a draft is deletable; a decided spec is the evidence that the decision happened.
	if sp.State != store.SASpecDraft {
		s.refuseSASpec(r, sp, auditActionSASpecDelete, store.ErrSASpecState)
		writeSASpecErr(w, store.ErrSASpecState)
		return
	}
	if err := s.SASpecs.DeleteSASpec(sp.ID, sp.OwnerID); err != nil {
		writeSASpecErr(w, err)
		return
	}
	s.recordAudit(r, sp.OwnerID, auditActionSASpecDelete, store.AuditOutcomeSuccess, saSpecObjectType, sp.ID,
		s.saSpecAuditDetails(r, sp, ""))
	w.WriteHeader(http.StatusNoContent)
}

// submitSASpec freezes a draft. A team that auto-approves, and a submitter who
// could have approved it anyway, land on approved in one step, recorded as a
// self-approval and not hidden.
func (s *Server) submitSASpec(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecWrite)
	if !ok {
		return
	}
	if !s.saSpecComplete(w, r, sp) {
		return
	}
	moved, err := s.SASpecs.TransitionSASpec(sp.ID, sp.OwnerID, store.SASpecDraft, store.SASpecPending, s.actorID(r), "")
	if err != nil {
		s.refuseSASpec(r, sp, auditActionSASpecSubmit, err)
		writeSASpecErr(w, err)
		return
	}
	s.recordAudit(r, sp.OwnerID, auditActionSASpecSubmit, store.AuditOutcomeSuccess, saSpecObjectType, sp.ID,
		s.saSpecAuditDetails(r, moved, ""))

	if !s.saSpecAutoApproves(r, sp.OwnerID) || !s.canApproveSASpec(r, sp.ID) {
		writeJSON(w, http.StatusOK, saSpecViewOf(moved))
		return
	}
	approved, err := s.SASpecs.TransitionSASpec(sp.ID, sp.OwnerID, store.SASpecPending, store.SASpecApproved, s.actorID(r), "")
	if err != nil {
		writeSASpecErr(w, err)
		return
	}
	details := s.saSpecAuditDetails(r, approved, "")
	details["selfApproved"] = "true"
	s.recordAudit(r, sp.OwnerID, auditActionSASpecApprove, store.AuditOutcomeSuccess, saSpecObjectType, sp.ID, details)
	writeJSON(w, http.StatusOK, saSpecViewOf(approved))
}

func (s *Server) approveSASpec(w http.ResponseWriter, r *http.Request) {
	s.decideSASpec(w, r, store.SASpecPending, store.SASpecApproved, auditActionSASpecApprove)
}

func (s *Server) rejectSASpec(w http.ResponseWriter, r *http.Request) {
	s.decideSASpec(w, r, store.SASpecPending, store.SASpecRejected, auditActionSASpecReject)
}

// revokeSASpec withdraws an approved spec. Running workloads keep the identity they already have; this stops the next dispatch.
func (s *Server) revokeSASpec(w http.ResponseWriter, r *http.Request) {
	s.decideSASpec(w, r, store.SASpecApproved, store.SASpecRevoked, auditActionSASpecRevoke)
}

// decideSASpec is the shared body of the three approver actions: body {note}.
func (s *Server) decideSASpec(w http.ResponseWriter, r *http.Request, from, to, action string) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecApprove)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	// A note is optional, so an empty body is fine.
	_ = json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body)

	if to == store.SASpecApproved && !s.saSpecComplete(w, r, sp) {
		return
	}
	moved, err := s.SASpecs.TransitionSASpec(sp.ID, sp.OwnerID, from, to, s.actorID(r), strings.TrimSpace(body.Note))
	if err != nil {
		s.refuseSASpec(r, sp, action, err)
		writeSASpecErr(w, err)
		return
	}
	details := s.saSpecAuditDetails(r, moved, "")
	if moved.DecidedBy != "" && moved.DecidedBy == moved.CreatedBy {
		details["selfApproved"] = "true"
	}
	s.recordAudit(r, sp.OwnerID, action, store.AuditOutcomeSuccess, saSpecObjectType, sp.ID, details)
	writeJSON(w, http.StatusOK, saSpecViewOf(moved))
}

// forkSASpec copies a frozen spec into a fresh draft at version+1. Editing an
// approved spec is impossible by construction, and this is the way round it.
func (s *Server) forkSASpec(w http.ResponseWriter, r *http.Request) {
	sp, ok := s.saSpecFor(w, r, authz.ActionSASpecRead)
	if !ok {
		return
	}
	if err := s.authorize(r, authz.ActionSASpecCreate, authz.Object{Type: saSpecObjectType}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if sp.State == store.SASpecDraft {
		writeSASpecErr(w, store.ErrSASpecState)
		return
	}
	forked, err := s.SASpecs.CreateSASpec(store.SASpec{
		OwnerID: sp.OwnerID, Name: sp.Name, State: store.SASpecDraft,
		TemplateID: sp.TemplateID, Params: sp.Params,
		SubjectType: sp.SubjectType, SubjectID: sp.SubjectID,
		CreatedBy: s.actorID(r), ScopeIDs: sp.ScopeIDs,
	})
	if err != nil {
		writeSASpecErr(w, err)
		return
	}
	details := s.saSpecAuditDetails(r, forked, "")
	details["forkedFrom"] = sp.ID
	s.recordAudit(r, sp.OwnerID, auditActionSASpecCreate, store.AuditOutcomeSuccess, saSpecObjectType, forked.ID, details)
	writeJSON(w, http.StatusOK, saSpecViewOf(forked))
}

// connectorMenuView is one connector's permission menu, the only thing the builder may offer.
type connectorMenuView struct {
	ConnectorID string                      `json:"connectorId"`
	Templates   []store.RunIdentityTemplate `json:"templates"`
}

// listRunIdentityTemplates reports what each of the team's connectors says its
// operator turned on. An empty list everywhere is a stock install and means the
// builder has nothing to offer, which is the intended default.
func (s *Server) listRunIdentityTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.saSpecs(w); !ok {
		return
	}
	owner := s.ownerID(r)
	if err := s.authorize(r, authz.ActionSASpecRead, authz.Object{Type: saSpecObjectType}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	out := []connectorMenuView{}
	if s.Connectors == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	conns, err := s.Connectors.ListConnectors(owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, c := range conns {
		templates := c.RunIdentityTemplates
		if templates == nil {
			templates = []store.RunIdentityTemplate{}
		}
		out = append(out, connectorMenuView{ConnectorID: c.ID, Templates: templates})
	}
	writeJSON(w, http.StatusOK, out)
}

// --- the team switch ---

func (s *Server) getSAApproval(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.saApprovalAdmin(w, r)
	if !ok {
		return
	}
	ts, _ := s.teamStore()
	t, err := ts.GetTeam(r.Context(), owner)
	if failedToAsk(err, auth.ErrTeamNotFound) {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("run identity: reading the team", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"autoApprove": t.SAAutoApprove})
}

// setSAApproval flips whether a submitted spec still needs a second person: body {autoApprove}.
func (s *Server) setSAApproval(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.saApprovalAdmin(w, r)
	if !ok {
		return
	}
	var body struct {
		AutoApprove bool `json:"autoApprove"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	ts, _ := s.teamStore()
	// Same sentinel the GET above answers 404 for, on the caller's own team.
	if err := ts.SetSAAutoApprove(r.Context(), owner, body.AutoApprove); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionSASpecMode, store.AuditOutcomeSuccess, "team", owner,
		map[string]string{"autoApprove": boolWord(body.AutoApprove)})
	writeJSON(w, http.StatusOK, map[string]bool{"autoApprove": body.AutoApprove})
}

// saApprovalAdmin gates the switch on member:manage, the same population that decides on a spec.
func (s *Server) saApprovalAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	if _, ok := s.saSpecs(w); !ok {
		return "", false
	}
	if _, ok := s.teamStore(); !ok {
		writeError(w, http.StatusNotFound, errors.New("run identity is not enabled"))
		return "", false
	}
	owner := s.ownerID(r)
	// No id: the team here is the caller's own, resolveOwner already said which, and
	// the checker answers every non-repo type with that same team anyway. Passing it
	// back in the object only ever restated the question.
	if err := s.authorize(r, authz.ActionMemberManage, authz.Object{Type: "team"}); err != nil {
		writeAuthzErr(w, err)
		return "", false
	}
	return owner, true
}

// --- validation ---

func decodeSASpecBody(w http.ResponseWriter, r *http.Request) (saSpecBody, bool) {
	var body saSpecBody
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return saSpecBody{}, false
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, errSASpecName)
		return saSpecBody{}, false
	}
	return body, true
}

// saSpecFromBody folds the form onto a spec, refusing a subject or a scope this team cannot name.
func (s *Server) saSpecFromBody(w http.ResponseWriter, r *http.Request, owner string, base store.SASpec, body saSpecBody) (store.SASpec, bool) {
	base.Name = body.Name
	base.TemplateID = strings.TrimSpace(body.TemplateID)
	base.Params = body.Params
	base.ScopeIDs = body.ScopeIDs

	sub := authz.Subject{UserID: strings.TrimSpace(body.UserID), GroupID: strings.TrimSpace(body.GroupID)}
	switch {
	case body.Team && sub.UserID == "" && sub.GroupID == "":
		base.SubjectType, base.SubjectID = store.SASubjectTeam, owner
	case !body.Team && oneSubject(sub):
		if !s.granteeInOwningTeam(r, sub) {
			writeError(w, http.StatusNotFound, errors.New("that user or group is not part of this team"))
			return store.SASpec{}, false
		}
		if sub.IsGroup() {
			base.SubjectType, base.SubjectID = store.SASubjectGroup, sub.GroupID
		} else {
			base.SubjectType, base.SubjectID = store.SASubjectUser, sub.UserID
		}
	case !body.Team && sub.UserID == "" && sub.GroupID == "":
		base.SubjectType, base.SubjectID = "", ""
	default:
		writeError(w, http.StatusBadRequest, errSASpecSubject)
		return store.SASpec{}, false
	}

	for _, id := range base.ScopeIDs {
		if s.DispatchScopes == nil {
			break
		}
		if _, err := s.DispatchScopes.GetDispatchScope(id, owner); err != nil {
			writeError(w, http.StatusBadRequest, errSASpecScope)
			return store.SASpec{}, false
		}
	}
	return base, true
}

// saSpecComplete refuses to freeze a half-filled spec, and refuses a template id
// no connector serving its scopes has on its own menu. That second check is the
// control-plane half of escalation prevention: the cluster would refuse it later,
// and a refusal here explains itself while nothing has been applied.
func (s *Server) saSpecComplete(w http.ResponseWriter, r *http.Request, sp store.SASpec) bool {
	if sp.TemplateID == "" {
		writeError(w, http.StatusBadRequest, errSASpecTemplate)
		return false
	}
	if sp.SubjectType == "" {
		writeError(w, http.StatusBadRequest, errSASpecSubject)
		return false
	}
	if len(sp.ScopeIDs) == 0 {
		writeError(w, http.StatusBadRequest, errSASpecScope)
		return false
	}
	known, offered := s.templateOffered(sp)
	if known && !offered {
		s.recordAudit(r, sp.OwnerID, auditActionSASpecSubmit, store.AuditOutcomeDenied, saSpecObjectType, sp.ID,
			s.saSpecAuditDetails(r, sp, "template_not_on_menu"))
		writeError(w, http.StatusBadRequest, errTemplateNotOnMenu(sp.TemplateID))
		return false
	}
	return true
}

func errTemplateNotOnMenu(id string) error {
	return errors.New("Your cluster doesn't offer a permission template called " + id +
		". Ask whoever runs the cluster to add it to the connector's Helm values.")
}

// templateOffered reports whether any connector behind the spec's scopes lists
// the template. known is false when none of them has reported a menu at all, in
// which case there is nothing to check the id against yet.
func (s *Server) templateOffered(sp store.SASpec) (known, offered bool) {
	if s.DispatchScopes == nil || s.Connectors == nil {
		return false, false
	}
	seen := map[string]bool{}
	for _, scopeID := range sp.ScopeIDs {
		sc, err := s.DispatchScopes.GetDispatchScope(scopeID, sp.OwnerID)
		if err != nil || seen[sc.ConnectorID] {
			continue
		}
		seen[sc.ConnectorID] = true
		c, err := s.Connectors.GetConnector(sc.ConnectorID, sp.OwnerID)
		if err != nil || len(c.RunIdentityTemplates) == 0 {
			continue
		}
		known = true
		for _, t := range c.RunIdentityTemplates {
			if t.ID == sp.TemplateID {
				return true, true
			}
		}
	}
	return known, false
}

// --- helpers ---

// saSpecAutoApproves reports whether the team lets a submitter decide on their own spec.
func (s *Server) saSpecAutoApproves(r *http.Request, owner string) bool {
	ts, ok := s.teamStore()
	if !ok {
		return false
	}
	t, err := ts.GetTeam(r.Context(), owner)
	return err == nil && t.SAAutoApprove
}

// canApproveSASpec asks the same question the approve route asks, without writing a refusal for a path nobody took.
func (s *Server) canApproveSASpec(r *http.Request, specID string) bool {
	if s.Authz == nil {
		return false
	}
	sub := authz.Subject{}
	if u, ok := userFromContext(r.Context()); ok {
		sub.UserID = u.ID
	}
	ok, err := s.Authz.Can(r.Context(), sub, authz.ActionSASpecApprove, authz.Object{Type: saSpecObjectType, ID: specID})
	return err == nil && ok
}

// refuseSASpec records a rejected transition, so the trail shows the attempt as well as the decisions that stuck.
func (s *Server) refuseSASpec(r *http.Request, sp store.SASpec, action string, err error) {
	reason := "store_error"
	if errors.Is(err, store.ErrSASpecState) {
		reason = "wrong_state"
	}
	s.recordAudit(r, sp.OwnerID, action, store.AuditOutcomeDenied, saSpecObjectType, sp.ID,
		s.saSpecAuditDetails(r, sp, reason))
}

// saSpecAuditDetails names the template, the subject and the state, so a reviewer can read the decision without the row.
func (s *Server) saSpecAuditDetails(r *http.Request, sp store.SASpec, reason string) map[string]string {
	d := map[string]string{
		"name":        sp.Name,
		"version":     strconv.Itoa(sp.Version),
		"state":       sp.State,
		"templateId":  sp.TemplateID,
		"subjectType": sp.SubjectType,
		"subjectId":   sp.SubjectID,
		"scopes":      strings.Join(sp.ScopeIDs, ","),
	}
	if sp.SubjectType == store.SASubjectUser {
		d["subjectEmail"] = s.actorEmail(r.Context(), sp.SubjectID)
	}
	if reason != "" {
		d["reason"] = reason
	}
	return d
}

func writeSASpecErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrSASpecState):
		writeError(w, http.StatusConflict, err)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, errors.New("run identity spec not found"))
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

func boolWord(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
