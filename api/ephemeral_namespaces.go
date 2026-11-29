// A namespace a group keeps, or a namespace a run gets and loses. The namespace is
// the one Kubernetes boundary that actually stops a lateral read, and deleting it
// takes the pods, the volumes and anything else the workflow made.
//
// Two things shape everything here. An ownerReference cannot make a namespace the
// child of anything, so nothing collects one on its own and dagweave's delete is
// somebody's explicit act. And a namespace-scoped Argo controller cannot watch a
// namespace that did not exist when it started, so a namespace per run needs a
// cluster-scoped install and is refused everywhere else, unknown included.
package api

import (
	"errors"
	"fmt"
	"strings"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// namespaceAckTimeout bounds the wait for the connector to create or delete a
// namespace. Longer than an apply ack for the same reason run identity's is:
// dispatching anyway would submit a Workflow into a namespace that is not there.
// A var only so a test can sit through it.
var namespaceAckTimeout = 30 * time.Second

// groupNamespaceTTL is the deadline stamped on a per-group namespace, and it is
// long. A group keeps its namespace, so the deadline is not a lifetime, it is the
// backstop for a dagweave that stops asking. Every explicit action refreshes it.
const groupNamespaceTTL = 30 * 24 * time.Hour

// runNamespaceTTL is the backstop for a per-run namespace. The run's own terminal
// transition is what usually deletes it; this covers a run that never reports one.
// It has to outlast a long run, though the connector's sweep refuses to reap a
// namespace still holding a live Workflow anyway.
const runNamespaceTTL = 24 * time.Hour

// maxNamespaceName is the longest name Kubernetes will take for a namespace.
const maxNamespaceName = 63

// errEphemeralNamespace is what a caller sees when the cluster would not give the run its namespace.
var errEphemeralNamespace = errors.New("the cluster would not create the namespace this run needs")

// errReleaseNamespace is the refusal in the other direction, and the pre-flight on
// that side too. It is a second sentinel and not a reword of the one above,
// because that sentence is right where it is used. An admin who asked for a delete
// and is told a create failed goes looking for a namespace that is still there.
var errReleaseNamespace = errors.New("the cluster would not delete the namespace Dagweave made")

// errPerRunNeedsClusterArgo is the refusal for a per-run namespace on an Argo
// install that cannot run anything in it. It is a refusal and not a warning
// because otherwise every run of that team would hang at PENDING.
var errPerRunNeedsClusterArgo = errors.New(
	"a namespace per run needs Argo Workflows installed cluster-wide. If yours is, set spec.argoInstallScope " +
		"on the ArgoConnection")

// ephemeralNamespaceFor rewrites the dispatch target when the scope this dispatch
// resolves to has a namespace dagweave owns. It returns the namespace to actually
// use, which for anything but a per-run scope is the one it was given.
//
// A per-run scope's namespace column is a base name, not a namespace: the grant
// names the base, and each run gets its own underneath it. That is why the rewrite
// happens here, after the scope check has already passed on the base.
func (s *Server) ephemeralNamespaceFor(owner, connectorID, argoInstanceID, namespace, actorID, runToken string) (string, error) {
	sc, ok, err := s.ephemeralScope(owner, connectorID, argoInstanceID, namespace)
	if err != nil {
		return "", err
	}
	if !ok || sc.EphemeralMode != store.EphemeralNSPerRun {
		return namespace, nil
	}
	if err := s.requireClusterScopedArgo(connectorID, argoInstanceID); err != nil {
		return "", err
	}
	name := runNamespaceName(namespace, runToken)
	if err := s.provisionNamespace(store.EphemeralNamespace{
		OwnerID: owner, ConnectorID: connectorID, ArgoInstanceID: argoInstanceID,
		Name: name, RunID: runToken, Mode: store.EphemeralNSPerRun,
		ExpiresAt: time.Now().Add(runNamespaceTTL),
	}, actorID); err != nil {
		return "", err
	}
	return name, nil
}

// ephemeralScope resolves the dispatch target to its scope row, when there is one
// and it is dagweave-managed. Everything else is a team that has not asked for any
// of this, which is every team until someone does. A read that failed is not that.
func (s *Server) ephemeralScope(owner, connectorID, argoInstanceID, namespace string) (store.DispatchScope, bool, error) {
	if s.DispatchScopes == nil || s.EphemeralNamespaces == nil {
		return store.DispatchScope{}, false, nil
	}
	sc, err := s.DispatchScopes.FindDispatchScope(owner, connectorID, argoInstanceID, namespace)
	if errors.Is(err, store.ErrNotFound) {
		return store.DispatchScope{}, false, nil
	}
	if err != nil {
		return store.DispatchScope{}, false, storeUnavailable("dispatch: reading the scope behind the namespace", err)
	}
	if !sc.Ephemeral {
		return store.DispatchScope{}, false, nil
	}
	return sc, true, nil
}

// requireClusterScopedArgo refuses per-run on anything but a declared cluster-scoped
// install. Unknown is refused like namespaced: the connector reports what the
// operator wrote on the ArgoConnection and guesses nothing, so unknown means nobody
// has said, and acting on nobody having said is how every run ends up hanging.
func (s *Server) requireClusterScopedArgo(connectorID, argoInstanceID string) error {
	if s.Connectors == nil {
		return errPerRunNeedsClusterArgo
	}
	c, err := s.Connectors.GetConnectorByID(connectorID)
	if err != nil {
		return err
	}
	for _, si := range c.ServedInstances {
		if argoInstanceID != "" && si.ArgoInstanceID != argoInstanceID {
			continue
		}
		if si.ArgoInstallScope == store.ArgoScopeCluster {
			return nil
		}
	}
	return errPerRunNeedsClusterArgo
}

// provisionNamespace writes the ledger row first, then asks the connector. The row
// has to exist before the command does: a create that lands while dagweave is
// restarting is still a namespace somebody has to delete, and the ledger is the
// only thing that will remember to.
func (s *Server) provisionNamespace(ns store.EphemeralNamespace, actorID string) error {
	row, err := s.EphemeralNamespaces.CreateEphemeralNamespace(ns)
	if err != nil {
		return err
	}
	commandID, err := newCommandID()
	if err != nil {
		return err
	}
	cmd := &connectorv1.Command{
		CommandId: commandID,
		Payload: &connectorv1.Command_EnsureNamespace{
			EnsureNamespace: &connectorv1.EnsureNamespace{
				Target: &connectorv1.ResourceTarget{
					Namespace: row.Name, ArgoInstanceId: row.ArgoInstanceID,
				},
				GroupId:    row.GroupID,
				RunId:      row.RunID,
				TtlSeconds: int64(time.Until(row.ExpiresAt).Seconds()),
			},
		},
	}
	ack, err := s.awaitNamespaceAck(row.ConnectorID, commandID, cmd, errEphemeralNamespace)
	if err != nil {
		s.auditNamespace(row, actorID, auditActionNamespaceCreate, nil, err.Error())
		return err
	}
	if ack == nil {
		reason, why := s.explainLostAck(row.ConnectorID, namespaceAckTimeout)
		s.auditNamespace(row, actorID, auditActionNamespaceCreate, nil, reason)
		return fmt.Errorf("%w: %s", errEphemeralNamespace, why)
	}
	if !ack.GetOk() {
		s.auditNamespace(row, actorID, auditActionNamespaceCreate, ack, "refused")
		return &clusterRefused{fmt.Errorf("%w: %s", errEphemeralNamespace, ack.GetError())}
	}
	if err := s.EphemeralNamespaces.SetEphemeralNamespaceState(row.ID, row.OwnerID, store.EphemeralNSReady); err != nil {
		return err
	}
	s.auditNamespace(row, actorID, auditActionNamespaceCreate, ack, "")
	return nil
}

// releaseNamespace asks the connector to delete a namespace and moves the ledger
// row on. The row only reaches `deleted` when the connector says the namespace is
// actually gone. A namespace held Terminating by a finalizer stays `deleting`, so
// the reconcile keeps looking at it and an operator can see one that never went.
func (s *Server) releaseNamespace(row store.EphemeralNamespace, actorID string) error {
	if err := s.EphemeralNamespaces.SetEphemeralNamespaceState(row.ID, row.OwnerID, store.EphemeralNSDeleting); err != nil {
		return err
	}
	commandID, err := newCommandID()
	if err != nil {
		return err
	}
	cmd := &connectorv1.Command{
		CommandId: commandID,
		Payload: &connectorv1.Command_ReleaseNamespace{
			ReleaseNamespace: &connectorv1.ReleaseNamespace{
				Target: &connectorv1.ResourceTarget{
					Namespace: row.Name, ArgoInstanceId: row.ArgoInstanceID,
				},
			},
		},
	}
	ack, err := s.awaitNamespaceAck(row.ConnectorID, commandID, cmd, errReleaseNamespace)
	if err != nil || ack == nil {
		// An offline connector is ordinary here: the reconcile re-enqueues the delete.
		reason := "no_ack"
		if err != nil {
			reason = err.Error()
		}
		s.auditNamespace(row, actorID, auditActionNamespaceDelete, nil, reason)
		return nil
	}
	if !ack.GetOk() {
		s.auditNamespace(row, actorID, auditActionNamespaceDelete, ack, "refused")
		return fmt.Errorf("%w: %s", errReleaseNamespace, ack.GetError())
	}
	if !ack.GetTerminating() {
		if err := s.EphemeralNamespaces.SetEphemeralNamespaceState(row.ID, row.OwnerID, store.EphemeralNSDeleted); err != nil {
			return err
		}
	}
	s.auditNamespace(row, actorID, auditActionNamespaceDelete, ack, "")
	return nil
}

// RunNamespaceReleaser is the terminal-run hook the ConnectorService calls,
// satisfied by *Server. It is an interface so the connector-facing service does
// not have to hold the whole REST server just to take a namespace away.
type RunNamespaceReleaser interface {
	ReleaseRunNamespace(owner, runID string)
}

// ReleaseRunNamespace is the terminal-run hook. Most namespaces go here; the TTL
// and the connector's own sweep are what covers a run that never reports an end.
func (s *Server) ReleaseRunNamespace(owner, runID string) {
	if s.EphemeralNamespaces == nil || runID == "" {
		return
	}
	row, err := s.EphemeralNamespaces.FindEphemeralNamespaceForRun(owner, runID)
	if err != nil || row.State == store.EphemeralNSDeleted || row.State == store.EphemeralNSDeleting {
		return
	}
	if err := s.releaseNamespace(row, ""); err != nil {
		logNamespaceError("release the namespace a finished run had", row, err)
	}
}

// awaitNamespaceAck enqueues the command and waits for the connector's answer,
// mirroring awaitRunIdentityAck. A connector with no live stream cannot answer, and
// a buffered create would leave the run submitted into a namespace that does not
// exist, so on the create path that is a refusal and not an optimistic pass.
// undeliverable is the caller's own sentinel, so the pre-flight's sentence names
// the direction its reader asked for and the create path keeps its 503.
func (s *Server) awaitNamespaceAck(connectorID, commandID string, cmd *connectorv1.Command, undeliverable error) (*connectorv1.NamespaceResult, error) {
	if !s.Dispatcher.CanReachConnector(connectorID) {
		return nil, fmt.Errorf("%w: the cluster isn't connected", undeliverable)
	}
	ch, release := s.Dispatcher.AwaitNamespace(connectorID, commandID)
	defer release()
	if err := s.Dispatcher.Enqueue(connectorID, cmd); err != nil {
		return nil, err
	}
	timer := time.NewTimer(namespaceAckTimeout)
	defer timer.Stop()
	select {
	case ack := <-ch:
		return ack, nil
	case <-timer.C:
		return nil, nil
	}
}

// auditNamespace records the create and the delete, refusals included. A namespace
// appearing and disappearing in someone's cluster is exactly the kind of thing the
// trail is for.
func (s *Server) auditNamespace(row store.EphemeralNamespace, actorID, action string, ack *connectorv1.NamespaceResult, reason string) {
	details := map[string]any{
		"namespace": row.Name,
		"mode":      row.Mode,
		"connector": row.ConnectorID,
	}
	if row.GroupID != "" {
		details["groupId"] = row.GroupID
	}
	if row.RunID != "" {
		details["runId"] = row.RunID
	}
	outcome := store.AuditOutcomeSuccess
	if reason != "" {
		outcome = store.AuditOutcomeDenied
		details["reason"] = reason
	}
	if ack != nil {
		details["terminating"] = ack.GetTerminating()
		if e := ack.GetError(); e != "" {
			details["error"] = e
		}
	}
	s.auditEvent(nil, row.OwnerID, actorID, "", action, outcome, "namespace", row.ID, details)
}

// runNamespaceName mints a per-run namespace under the scope's base name. The base
// has to be under the operator's prefix for the connector to accept it, and the
// connector refuses if it is not, so nothing here has to know what the prefix is.
//
// When the two will not fit, the base gives way. The run id is the only part that
// differs between two runs of one scope, so spending it to keep the base whole
// would give every run of a 62-character base the same name, and one namespace
// for every run is what per-run avoids. Keeping the run id whole is also what
// baseNamespace in run_diff.go assumes when it strips the suffix back off.
// Nothing here re-derives a name after the fact: the ledger records the name it
// was minted with, so a base that starts truncating leaves earlier rows alone.
func runNamespaceName(base, runID string) string {
	suffix := strings.ToLower(runID)
	if budget := max(maxNamespaceName-len(suffix)-1, 0); len(base) > budget {
		base = base[:budget]
	}
	return base + "-" + suffix
}
