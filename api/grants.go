package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// Fine-grained resource grants: share a single workflow, connector, or template
// with a specific teammate as a viewer or editor. The whole surface is only mounted
// when the RBAC seam is on (s.Authz != nil); with RBAC off these routes do not
// exist. Every endpoint requires the caller to be able to write the object (only
// someone who can edit a resource may share it), so authz denials surface as 403,
// exactly as s.authorize composes them.

// grantableTypes is the object-type whitelist v1 exposes for sharing. Folders are
// out of scope (a non-addressable string column today).
var grantableTypes = map[string]bool{"workflow": true, "connector": true, "template": true}

// Relations each type defines, mirroring authz/model.fga. Only workflow has runner,
// so run cannot be granted on a template or a connector.
var grantableRelations = map[string]map[string]bool{
	"workflow": {
		"viewer":              true,
		"editor":              true,
		authz.RelationRunner:  true,
		authz.RelationDeleter: true,
	},
	"template": {
		"viewer":              true,
		"editor":              true,
		authz.RelationDeleter: true,
	},
	"connector": {
		"viewer":              true,
		"editor":              true,
		authz.RelationDeleter: true,
	},
}

var errGrantSubject = errors.New("exactly one of userId or groupId is required")

var errGrantRelation = errors.New("that relation is not one this object type defines")

// grantView is one explicit grant in the API: who holds it and their relation.
type grantView struct {
	// Exactly one is set, so a user grant serialises as it did before groups.
	UserID  string `json:"userId,omitempty"`
	GroupID string `json:"groupId,omitempty"`
	// Only a dispatch grant has one. It covers that role and every role above it.
	Role     string `json:"role,omitempty"`
	Relation string `json:"relation"`
}

func grantViewOf(sub authz.Subject, relation string) grantView {
	return grantView{UserID: sub.UserID, GroupID: sub.GroupID, Role: sub.Role.String(), Relation: relation}
}

// A request names a user or a group, never both and never neither.
func oneSubject(sub authz.Subject) bool {
	return (sub.UserID == "") != (sub.GroupID == "")
}

// grantAuditDetails names the grantee by kind, so a reviewer can tell a group or role grant from a personal one.
func grantAuditDetails(sub authz.Subject, relation, reason string) map[string]string {
	d := map[string]string{"relation": relation}
	switch {
	case sub.IsGroup():
		d["granteeGroupId"] = sub.GroupID
	case sub.IsRole():
		d["granteeRole"] = sub.Role.String()
	default:
		d["granteeUserId"] = sub.UserID
	}
	if reason != "" {
		d["reason"] = reason
	}
	return d
}

// grantNames adds what the ids stand for, written now so the row stays readable
// after the workflow is deleted or the person removed. An id that no longer
// resolves is left out and the row keeps the id.
func (s *Server) grantNames(r *http.Request, d map[string]string, sub authz.Subject, obj authz.Object) map[string]string {
	s.granteeName(r.Context(), d, sub)
	owner := s.ownerID(r)
	name := ""
	switch obj.Type {
	case "workflow":
		// The grant is already written, so a failed read costs the row its name and not the request.
		names, err := s.workflowNames(owner)
		if err != nil {
			log.Printf("audit: naming the workflow of a grant: %v", err)
		}
		name = names[obj.ID]
	case "template":
		name = obj.Label()
	case "connector":
		if s.Connectors != nil {
			if c, err := s.Connectors.GetConnector(obj.ID, owner); err == nil {
				name = c.Name
			}
		}
	}
	if name != "" {
		d["objectName"] = name
	}
	return d
}

// granteeName is the half of grantNames that says who holds the grant.
func (s *Server) granteeName(ctx context.Context, d map[string]string, sub authz.Subject) {
	if sub.IsGroup() {
		if gs, ok := s.groupStore(); ok {
			if g, err := gs.GetGroup(ctx, sub.GroupID); err == nil {
				d["granteeGroupName"] = g.Name
			}
		}
	} else if sub.IsRole() {
		// granteeRole already says it.
	} else if email := s.actorEmail(ctx, sub.UserID); email != "" {
		d["granteeEmail"] = email
	}
}

// grantTarget validates the {objType} and {id} path values and, on success,
// authorizes the caller to write the object.
// It returns the resolved authz.Object; on any failure it writes the response and
// returns ok=false so the handler just returns.
func (s *Server) grantTarget(w http.ResponseWriter, r *http.Request) (authz.Object, bool) {
	objType := r.PathValue("objType")
	if !grantableTypes[objType] {
		writeError(w, http.StatusBadRequest, errors.New("resource type cannot be shared"))
		return authz.Object{}, false
	}
	// Sharing requires write on the object: 403 when the caller cannot edit it. A
	// cluster is shared by whoever may remove it: Can edit on a cluster includes
	// delete, so an editor sharing one would hand themselves the delete they lack.
	verb := "write"
	if objType == "connector" {
		verb = "delete"
	}
	act := authz.Action(objType + ":" + verb)
	// The read comes first now, because it is what makes the id mean anything and
	// authorize refuses an id no read returned. It moves the answer for an id that is
	// not the caller's from 403 to 404, and only for that case: an id they do own
	// still meets the role gate as before.
	obj, err := s.grantObjectOwned(r, objType, r.PathValue("id"))
	if err != nil {
		if r.Method != http.MethodGet {
			s.refuseUnread(r, act, objType, r.PathValue("id"), err)
		}
		writeError(w, http.StatusNotFound, errors.New(objType+" not found"))
		return authz.Object{}, false
	}
	if err := s.authorize(r, act, obj); err != nil {
		writeAuthzErr(w, err)
		return authz.Object{}, false
	}
	return obj, true
}

// grantObjectOwned reads the object a grant names out of the store it lives in, so
// a share list is not handed out for an id belonging to another team or to
// nobody. The authorize call cannot answer this: ownerResolver.OwnerTeam resolves
// all three of these types to the caller's own team, so the id never reaches a row.
// The read is therefore also what mints the object authorize will accept.
// See api/authz.go.
func (s *Server) grantObjectOwned(r *http.Request, objType, id string) (authz.Object, error) {
	owner := s.ownerID(r)
	missing := errors.New(objType + " not found")
	switch objType {
	case "workflow":
		_, obj, err := store.OwnedWorkflow(s.Store, id, owner)
		if err != nil {
			return authz.Object{}, err
		}
		return obj, nil
	case "template":
		// Both seams are optional and these routes mount without either, so fail closed.
		if s.Templates == nil {
			return authz.Object{}, missing
		}
		_, obj, err := store.OwnedTemplate(s.Templates, id, owner)
		if err != nil {
			return authz.Object{}, err
		}
		return obj, nil
	case "connector":
		if s.Connectors == nil {
			return authz.Object{}, missing
		}
		_, obj, err := store.OwnedConnector(s.Connectors, id, owner)
		if err != nil {
			return authz.Object{}, err
		}
		return obj, nil
	}
	return authz.Object{}, missing
}

// listGrants returns the explicit grants held on the object.
func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) {
	obj, ok := s.grantTarget(w, r)
	if !ok {
		return
	}
	grants, err := s.Authz.GrantsFor(r.Context(), obj)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]grantView, 0, len(grants))
	for _, g := range grants {
		out = append(out, grantViewOf(g.Subject(), g.Relation))
	}
	writeJSON(w, http.StatusOK, out)
}

// createGrant shares the object with a teammate: body {userId, relation}. The
// relation must be viewer|editor and the grantee must be a member of the owning
// team (you can only share within the team that owns the resource).
func (s *Server) createGrant(w http.ResponseWriter, r *http.Request) {
	obj, ok := s.grantTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		UserID   string `json:"userId"`
		GroupID  string `json:"groupId"`
		Relation string `json:"relation"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	sub := authz.Subject{UserID: body.UserID, GroupID: body.GroupID}
	if !oneSubject(sub) {
		writeError(w, http.StatusBadRequest, errGrantSubject)
		return
	}
	if !grantableRelations[obj.Type][body.Relation] {
		writeError(w, http.StatusBadRequest, errGrantRelation)
		return
	}
	if !s.granteeInOwningTeam(r, sub) {
		s.recordAudit(r, s.ownerID(r), auditActionGrantCreate, store.AuditOutcomeDenied, obj.Type, obj.Label(),
			grantAuditDetails(sub, body.Relation, "grantee_not_in_owning_team"))
		writeError(w, http.StatusNotFound, errors.New("that user or group is not part of this team"))
		return
	}
	if err := s.Authz.Grant(r.Context(), obj, body.Relation, sub); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionGrantCreate, store.AuditOutcomeSuccess, obj.Type, obj.Label(),
		s.grantNames(r, grantAuditDetails(sub, body.Relation, ""), sub, obj))
	writeJSON(w, http.StatusOK, grantViewOf(sub, body.Relation))
}

// revokeGrant removes a grant: DELETE .../grants/{userId}?relation=viewer|editor.
func (s *Server) revokeGrant(w http.ResponseWriter, r *http.Request) {
	s.revoke(w, r, authz.Subject{UserID: r.PathValue("userId")})
}

func (s *Server) revokeGroupGrant(w http.ResponseWriter, r *http.Request) {
	s.revoke(w, r, authz.Subject{GroupID: r.PathValue("groupId")})
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request, sub authz.Subject) {
	obj, ok := s.grantTarget(w, r)
	if !ok {
		return
	}
	relation := r.URL.Query().Get("relation")
	if !oneSubject(sub) {
		writeError(w, http.StatusBadRequest, errGrantSubject)
		return
	}
	if !grantableRelations[obj.Type][relation] {
		writeError(w, http.StatusBadRequest, errGrantRelation)
		return
	}
	if err := s.revokeShare(r.Context(), obj, relation, sub); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionGrantRevoke, store.AuditOutcomeSuccess, obj.Type, obj.Label(),
		s.grantNames(r, grantAuditDetails(sub, relation, ""), sub, obj))
	w.WriteHeader(http.StatusNoContent)
}

// granteeInOwningTeam reports whether the grantee is on the team that owns the
// request's resources. A resource can only be shared with a teammate on its owning
// team. With no team store there is no roster to find them on, so the answer is no.
func (s *Server) granteeInOwningTeam(r *http.Request, sub authz.Subject) bool {
	if sub.IsGroup() {
		gs, ok := s.groupStore()
		if !ok {
			return false
		}
		g, err := gs.GetGroup(r.Context(), sub.GroupID)
		return err == nil && g.TeamID == s.ownerID(r)
	}
	ts, ok := s.teamStore()
	if !ok {
		//failopen:allow granteeInOwningTeam open=false 0326-the-error-that-became-an-answer.md -- with no roster nobody can be shown to be on the owning team
		return false
	}
	if _, err := ts.GetMembership(r.Context(), s.ownerID(r), sub.UserID); err != nil {
		return false
	}
	return true
}

func (s *Server) groupStore() (auth.GroupStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	gs, ok := s.Auth.Store.(auth.GroupStore)
	return gs, ok
}
