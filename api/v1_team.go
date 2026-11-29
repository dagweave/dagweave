// The Team settings screens over the public API: members, invites, groups,
// alerts, SSO, sharing, dispatch scopes and run identities. Each route hands the
// request to the UI's own handler, so the Owner and Admin checks and the feature
// gates are that handler's. Two things stay in the app: an invite's link, which
// is a one-time secret, and anything that mints a credential.

package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

type v1NameRequest struct {
	Name string `json:"name"`
}

type v1MemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

type v1RoleRequest struct {
	Role string `json:"role"`
}

type v1GroupRequest struct {
	Name       string `json:"name"`
	IDPGroupID string `json:"idpGroupId"`
	SSORole    string `json:"ssoRole"`
}

type v1GroupMemberRequest struct {
	UserID   string `json:"userId"`
	InviteID string `json:"inviteId"`
}

type v1SSORequest struct {
	Provider     string `json:"provider"`
	Domain       string `json:"domain"`
	AdminSubject string `json:"adminSubject"`
}

type v1EnforcedRequest struct {
	Enforced bool `json:"enforced"`
}

type v1GrantRequest struct {
	UserID   string `json:"userId"`
	GroupID  string `json:"groupId"`
	Relation string `json:"relation"`
}

type v1DispatchGrantRequest struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
	UserID         string `json:"userId"`
	GroupID        string `json:"groupId"`
}

type v1ScopingRequest struct {
	Mode string `json:"mode"`
}

type v1EphemeralRequest struct {
	ConnectorID    string `json:"connectorId"`
	ArgoInstanceID string `json:"argoInstanceId"`
	Namespace      string `json:"namespace"`
	GroupID        string `json:"groupId"`
	Mode           string `json:"mode"`
}

type v1NoteRequest struct {
	Note string `json:"note"`
}

type v1AutoApproveRequest struct {
	AutoApprove bool `json:"autoApprove"`
}

type v1AskRequest struct {
	Capability string `json:"capability"`
}

const inviteLinkNote = "Nobody was emailed, so revoke this invite and invite them from the app, where you'll see the link once."

// v1CreateInvite is Invite. The reply leaves out the link, which lets anyone who
// holds it join, because the replay guard would keep it for a day. The invite is
// emailed, and when it wasn't the reply says what to do.
func (s *Server) v1CreateInvite(w http.ResponseWriter, r *http.Request) {
	rec := &capturedResponse{header: http.Header{}}
	s.createInvite(rec, r)
	if rec.status != http.StatusOK {
		copyCaptured(w, rec)
		return
	}
	var out map[string]string
	if err := json.Unmarshal(rec.body.Bytes(), &out); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	delete(out, "link")
	if out["mail"] != inviteMailSent {
		out["note"] = inviteLinkNote
	}
	writeJSON(w, http.StatusOK, out)
}

// v1RevokeGrant takes the subject and relation in the body, where the UI puts them in the path and query.
func (s *Server) v1RevokeGrant(w http.ResponseWriter, r *http.Request) {
	var req v1GrantRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.URL.RawQuery = url.Values{"relation": {req.Relation}}.Encode()
	if req.GroupID != "" {
		r.SetPathValue("groupId", req.GroupID)
		s.revokeGroupGrant(w, r)
		return
	}
	r.SetPathValue("userId", req.UserID)
	s.revokeGrant(w, r)
}

// v1RevokeDispatchGrant takes the subject in the body, where the UI puts it in the path.
func (s *Server) v1RevokeDispatchGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID  string `json:"userId"`
		GroupID string `json:"groupId"`
	}
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.SetPathValue("userId", req.UserID)
	r.SetPathValue("groupId", req.GroupID)
	s.revokeDispatchScope(w, r)
}

// v1DecideSASpec is the five buttons on a run identity, one route with the action in the path.
func (s *Server) v1DecideSASpec(w http.ResponseWriter, r *http.Request) {
	body, err := decodeStrict(r, &v1NoteRequest{})
	if err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	switch r.PathValue("action") {
	case "submit":
		s.submitSASpec(w, r)
	case "approve":
		s.approveSASpec(w, r)
	case "reject":
		s.rejectSASpec(w, r)
	case "revoke":
		s.revokeSASpec(w, r)
	case "fork":
		s.forkSASpec(w, r)
	default:
		writeError(w, http.StatusBadRequest, errors.New("action must be submit, approve, reject, revoke or fork"))
	}
}
