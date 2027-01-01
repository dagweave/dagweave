package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// The source registry is an owner-scoped resource modelled directly on the connector CRUD surface
// (api/connectors.go). A source names a readable DB/bucket the owning connector may
// enumerate; dagweave stores the registration and nothing else; the credential, the
// connection and the binding to a k8s Secret all stay in the cluster.
//
// A source is meaningless without a connector, so createSource/deleteSource
// verify the caller owns the connector the source binds to, reusing the connector-owned
// gate (authorizeOwnedConnector) the cluster-import path uses.

// sourceCreateRequest registers a source. There is no Secret name to
// give: the connector reads the whole connection out of a Secret it finds by an
// operator-applied label, and dagweave has no say in which one.
type sourceCreateRequest struct {
	ConnectorID string `json:"connectorId"`
	Name        string `json:"name"`
	Type        string `json:"type"`
}

// sourceIDLabel is the label the connector matches a source Secret on. It is the
// connector's constant: it is SourceIDLabel in the connector's
// internal/source/reader.go. dagweave applies nothing and verifies nothing: it
// only says what to apply.
const sourceIDLabel = "sources.connector.dagweave.io/id"

// sourceView is the list/create view of a source. The id is the operator's half of
// the binding: it is the value they label the source's Secret with, which is the
// only thing that decides which credential a read uses. SecretLabel
// says so in the response, because the id alone does not: the Clusters form shows
// it to copy, and a script or an assistant registering a source gets it here.
type sourceView struct {
	ID string `json:"id"`
	// The whole label and not the key: joining it to the id is what gets typed wrong.
	SecretLabel string    `json:"secretLabel"`
	ConnectorID string    `json:"connectorId"`
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	CreatedAt   time.Time `json:"createdAt"`
}

func toSourceView(s store.Source) sourceView {
	return sourceView{
		ID:          s.ID,
		SecretLabel: sourceIDLabel + "=" + s.ID,
		ConnectorID: s.ConnectorID,
		Name:        s.Name,
		Type:        s.Type,
		CreatedAt:   s.CreatedAt,
	}
}

// validSourceType reports whether t is a registrable source type. v1 ships
// postgres and s3; an unknown type is a 400 at registration.
func validSourceType(t string) bool {
	return t == store.SourceTypePostgres || t == store.SourceTypeS3
}

func (s *Server) createSource(w http.ResponseWriter, r *http.Request) {
	// RBAC (source:create), before any store work.
	if err := s.authorize(r, authz.ActionSourceCreate, authz.Object{Type: "source"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req sourceCreateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.TrimSpace(req.Type)
	req.ConnectorID = strings.TrimSpace(req.ConnectorID)
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, errors.New("name is required"))
		return
	}
	if !validSourceType(req.Type) {
		writeError(w, http.StatusBadRequest, errors.New(`type must be "postgres" or "s3"`))
		return
	}
	if req.ConnectorID == "" {
		writeError(w, http.StatusBadRequest, errors.New("connectorId is required"))
		return
	}
	// A source is only reachable through a connector the caller owns, so binding
	// one requires proving ownership of that connector (uniform 404 otherwise).
	if _, err := s.authorizeOwnedConnector(w, r, req.ConnectorID); err != nil {
		return // response already written
	}
	id, err := s.Sources.CreateSource(store.Source{
		OwnerID:     s.ownerID(r),
		ConnectorID: req.ConnectorID,
		Name:        req.Name,
		Type:        req.Type,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Not the 404 deleteSource gives: this id and owner are both ours from two lines up, so a miss is the row we just wrote going.
	src, err := s.Sources.GetSource(id, s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionSourceCreate, store.AuditOutcomeSuccess, "source", id,
		map[string]string{"connectorId": req.ConnectorID, "type": req.Type, "name": req.Name})
	writeJSON(w, http.StatusOK, toSourceView(src))
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionSourceRead, authz.Object{Type: "source"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	srcs, err := s.Sources.ListSources(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]sourceView, 0, len(srcs))
	for _, src := range srcs {
		out = append(out, toSourceView(src))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteSource(w http.ResponseWriter, r *http.Request) {
	_, obj, err := store.OwnedSource(s.Sources, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionSourceDelete, "source", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionSourceDelete, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.Sources.DeleteSource(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionSourceDelete, store.AuditOutcomeSuccess, "source", r.PathValue("id"), nil)
	w.WriteHeader(http.StatusNoContent)
}
