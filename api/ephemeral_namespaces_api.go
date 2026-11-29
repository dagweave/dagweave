// The admin surface for a group's namespace, and the sweep that catches the ones
// nobody closed. Both live behind the same member:manage gate the rest of dispatch
// scoping does: whoever decides who is on the team decides who gets a namespace.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// namespaceReconcileInterval paces the ledger sweep. It is the third and slowest
// of the three things that delete a namespace, behind the run's own terminal
// transition and the connector's in-cluster sweep, and it is the one that survives
// a connector being offline for a week.
const namespaceReconcileInterval = 10 * time.Minute

// ephemeralNamespaceView is a ledger row on the wire.
type ephemeralNamespaceView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Mode      string `json:"mode"`
	State     string `json:"state"`
	GroupID   string `json:"groupId,omitempty"`
	RunID     string `json:"runId,omitempty"`
	ExpiresAt string `json:"expiresAt"`
}

func ephemeralNamespaceViewOf(ns store.EphemeralNamespace) ephemeralNamespaceView {
	return ephemeralNamespaceView{
		ID: ns.ID, Name: ns.Name, Mode: ns.Mode, State: ns.State,
		GroupID: ns.GroupID, RunID: ns.RunID,
		ExpiresAt: ns.ExpiresAt.UTC().Format(time.RFC3339),
	}
}

// createEphemeralScope gives a group a namespace of its own, or sets a scope up to
// mint one per run: body {connectorId, argoInstanceId, namespace, groupId, mode}.
//
// The two modes differ in when the namespace appears. A group namespace is created
// here and now, which is what makes it work on any Argo install: the operator has
// time to point a controller at it. A per-run scope creates nothing yet and takes
// `namespace` as the base each run's namespace is minted under, which needs a
// cluster-scoped controller and is refused without one.
func (s *Server) createEphemeralScope(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	if s.EphemeralNamespaces == nil {
		writeError(w, http.StatusNotFound, errors.New("ephemeral namespaces aren't turned on for this server"))
		return
	}
	var body struct {
		ConnectorID    string `json:"connectorId"`
		ArgoInstanceID string `json:"argoInstanceId"`
		Namespace      string `json:"namespace"`
		GroupID        string `json:"groupId"`
		Mode           string `json:"mode"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	mode := strings.TrimSpace(body.Mode)
	if mode != store.EphemeralNSPerGroup && mode != store.EphemeralNSPerRun {
		writeError(w, http.StatusBadRequest, errors.New("mode must be group or run"))
		return
	}
	connectorID := strings.TrimSpace(body.ConnectorID)
	namespace := strings.TrimSpace(body.Namespace)
	groupID := strings.TrimSpace(body.GroupID)
	if connectorID == "" || namespace == "" {
		writeError(w, http.StatusBadRequest, errors.New("a connectorId and a namespace are required"))
		return
	}
	if s.Connectors != nil {
		if _, err := s.Connectors.GetConnector(connectorID, owner); err != nil {
			writeError(w, http.StatusNotFound, errors.New("cluster not found"))
			return
		}
	}
	// grantDispatchScope and createGrant ask this before granting; asked here before the row and the namespace exist.
	if groupID != "" && !s.granteeInOwningTeam(r, authz.Subject{GroupID: groupID}) {
		s.recordAudit(r, owner, auditActionScopeGrant, store.AuditOutcomeDenied, "namespace", "",
			grantAuditDetails(authz.Subject{GroupID: groupID}, authz.RelationDispatcher, "grantee_not_in_owning_team"))
		writeError(w, http.StatusNotFound, errors.New("that user or group is not part of this team"))
		return
	}
	// Refused before anything is written, so a team that cannot use per-run does not end up with a scope that refuses every dispatch.
	if mode == store.EphemeralNSPerRun {
		if err := s.requireClusterScopedArgo(connectorID, strings.TrimSpace(body.ArgoInstanceID)); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
	}

	sc, err := s.DispatchScopes.EnsureDispatchScope(store.DispatchScope{
		OwnerID: owner, ConnectorID: connectorID,
		ArgoInstanceID: strings.TrimSpace(body.ArgoInstanceID), Namespace: namespace,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Not found here is the row the line above just ensured, so it is ours and not a miss.
	sc, err = s.DispatchScopes.SetDispatchScopeEphemeral(sc.ID, owner, mode)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if mode == store.EphemeralNSPerRun {
		writeJSON(w, http.StatusOK, dispatchScopeViewOf(sc))
		return
	}

	if err := s.provisionNamespace(store.EphemeralNamespace{
		OwnerID: owner, ConnectorID: connectorID, ArgoInstanceID: sc.ArgoInstanceID,
		Name: namespace, GroupID: groupID, Mode: store.EphemeralNSPerGroup,
		ExpiresAt: time.Now().Add(groupNamespaceTTL),
	}, s.actorID(r)); err != nil {
		// The scope keeps its flag; the reconcile is what retries the create.
		writeDispatchErr(w, err)
		return
	}
	// The group holds dispatch on its own namespace, or the scope it just got is one it cannot use.
	if groupID != "" {
		if err := s.Authz.Grant(r.Context(), dispatchGrantObject(sc),
			authz.RelationDispatcher, authz.Subject{GroupID: groupID}); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		s.recordAudit(r, owner, auditActionScopeGrant, store.AuditOutcomeSuccess, "namespace", sc.ID,
			grantAuditDetails(authz.Subject{GroupID: groupID}, authz.RelationDispatcher, ""))
	}
	writeJSON(w, http.StatusOK, dispatchScopeViewOf(sc))
}

// deleteEphemeralScope takes the namespace away and clears the flag. The scope row
// and its grants stay: revoking access is a separate decision from removing the
// namespace, and conflating them would silently un-grant a whole group.
func (s *Server) deleteEphemeralScope(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.scopeAdmin(w, r)
	if !ok {
		return
	}
	if s.EphemeralNamespaces == nil {
		writeError(w, http.StatusNotFound, errors.New("ephemeral namespaces aren't turned on for this server"))
		return
	}
	sc, err := s.DispatchScopes.GetDispatchScope(r.PathValue("scopeId"), owner)
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("dispatch scope not found"))
		return
	}
	// The read above already answers 404 for this scope id; a concurrent delete is the same miss.
	if _, err := s.DispatchScopes.SetDispatchScopeEphemeral(sc.ID, owner, ""); err != nil {
		writeSentinelErr(w, err)
		return
	}
	row, err := s.EphemeralNamespaces.GetEphemeralNamespaceByName(owner, sc.Namespace)
	if errors.Is(err, store.ErrNotFound) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if err := s.releaseNamespace(row, s.actorID(r)); err != nil {
		// Not writeDispatchErr like the create door: a refusal is the only failure that reaches here, and it wears no mark that switch reads.
		writeError(w, http.StatusBadGateway, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// NamespaceReaper re-enqueues the deletes nobody closed. It is the backstop for a
// connector that was offline when the delete was first sent, and for a dagweave
// that died between writing the ledger row and asking for anything at all.
//
// It never gives up on a row. A namespace held Terminating by a finalizer stays in
// `deleting` forever, and the sweep keeps naming it, which is the only way an
// operator finds out one never went.
type NamespaceReaper struct {
	Server   *Server
	Interval time.Duration
	Now      func() time.Time
}

// NewNamespaceReaper wires a reaper over the server's ledger.
func (s *Server) NewNamespaceReaper(interval time.Duration) *NamespaceReaper {
	return &NamespaceReaper{Server: s, Interval: interval, Now: time.Now}
}

// Run drives the reaper until ctx is cancelled.
func (r *NamespaceReaper) Run(ctx context.Context) {
	iv := r.Interval
	if iv <= 0 {
		iv = namespaceReconcileInterval
	}
	ticker := time.NewTicker(iv)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Tick()
		}
	}
}

// Tick re-enqueues a delete for every open row past its deadline. A row already in
// `deleting` gets one again: delete is idempotent in the connector, and
// the first one may have been buffered for a stream that never attached.
func (r *NamespaceReaper) Tick() {
	s := r.Server
	if s == nil || s.EphemeralNamespaces == nil {
		return
	}
	rows, err := s.EphemeralNamespaces.ListOpenEphemeralNamespaces(r.now())
	if err != nil {
		log.Printf("namespace reaper: list open namespaces: %v", err)
		return
	}
	for _, row := range rows {
		if err := s.releaseNamespace(row, ""); err != nil {
			logNamespaceError("reconcile an ephemeral namespace past its deadline", row, err)
		}
	}
}

func (r *NamespaceReaper) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// logNamespaceError names the namespace, because the operator's recovery path is a
// kubectl against that name.
func logNamespaceError(what string, row store.EphemeralNamespace, err error) {
	log.Printf("ephemeral namespace: %s %s (owner %s, connector %s): %v",
		what, row.Name, row.OwnerID, row.ConnectorID, err)
}
