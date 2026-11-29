// Injecting the run identity at dispatch. dagweave resolves the approved spec for
// whoever is dispatching, asks the connector to build it, waits for the ack, and
// stamps the resulting ServiceAccount name onto the manifest. The wait is not
// optional: a Workflow naming a ServiceAccount that does not exist yet is
// rejected at admission.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// runIdentityAckTimeout bounds the wait for the connector to build the identity.
// Longer than an apply ack, because a refusal here has to be reported:
// dispatching anyway would submit a Workflow that cannot start.
// A var only so a test can sit through it.
var runIdentityAckTimeout = 30 * time.Second

// runIdentityOrphanTTL is how long an identity may sit with no Workflow before the
// connector's sweep reaps it. It bounds only the crash window between create and
// submit; a live run's identity is kept alive by its ownerReference, not a clock.
const runIdentityOrphanTTL = 30 * time.Minute

// Label the connector's sweep matches on to find the Workflow an orphaned identity belongs to.
const labelRunID = "dagweave.io/run-id"

// errRunIdentity is what a caller sees when the cluster would not build the identity.
var errRunIdentity = errors.New("Couldn't set up this run's identity on the cluster")

// provisionRunIdentity resolves the approved spec covering this dispatch, has the
// connector build it, and returns the ServiceAccount name to stamp on the
// Workflow. An empty name means no spec applies, which is every dispatch until a
// team approves one, and leaves the manifest exactly as it was.
func (s *Server) provisionRunIdentity(owner, connectorID, argoInstanceID, namespace, actorID, runID string) (string, error) {
	sp, ok, err := s.approvedSASpecFor(owner, connectorID, argoInstanceID, namespace, actorID)
	if err != nil || !ok {
		return "", err
	}
	params := map[string]string{}
	if len(sp.Params) > 0 {
		if err := json.Unmarshal(sp.Params, &params); err != nil {
			return "", fmt.Errorf("run identity spec %s has unreadable parameters: %w", sp.ID, err)
		}
	}
	name := runIdentityName(runID)
	commandID, err := newCommandID()
	if err != nil {
		return "", err
	}
	cmd := &connectorv1.Command{
		CommandId: commandID,
		Payload: &connectorv1.Command_EnsureRunIdentity{
			EnsureRunIdentity: &connectorv1.EnsureRunIdentity{
				Target:     &connectorv1.ResourceTarget{Namespace: namespace, ArgoInstanceId: argoInstanceID},
				Name:       name,
				TemplateId: sp.TemplateID,
				Params:     params,
				RunId:      runID,
				Labels:     map[string]string{"dagweave.io/sa-spec": sp.ID},
				TtlSeconds: int64(runIdentityOrphanTTL.Seconds()),
			},
		},
	}

	ack, err := s.awaitRunIdentityAck(connectorID, commandID, cmd)
	if err != nil {
		return "", err
	}
	if ack == nil {
		reason, why := s.explainLostAck(connectorID, runIdentityAckTimeout)
		s.auditRunIdentity(owner, actorID, runID, sp, nil, reason)
		return "", fmt.Errorf("%w: %s", errRunIdentity, why)
	}
	if !ack.GetOk() {
		s.auditRunIdentity(owner, actorID, runID, sp, ack, "refused")
		return "", &clusterRefused{fmt.Errorf("%w: %s", errRunIdentity, ack.GetError())}
	}
	s.auditRunIdentity(owner, actorID, runID, sp, ack, "")
	return ack.GetServiceAccountName(), nil
}

// approvedSASpecFor finds the approved spec covering this target that names the
// actor, one of their groups, or the whole team. A trigger fire has no actor, so
// only a team-wide spec applies to it.
func (s *Server) approvedSASpecFor(owner, connectorID, argoInstanceID, namespace, actorID string) (store.SASpec, bool, error) {
	if s.SASpecs == nil || s.DispatchScopes == nil {
		return store.SASpec{}, false, nil
	}
	sc, err := s.DispatchScopes.FindDispatchScope(owner, connectorID, argoInstanceID, namespace)
	if errors.Is(err, store.ErrNotFound) {
		return store.SASpec{}, false, nil
	}
	if err != nil {
		return store.SASpec{}, false, err
	}
	specs, err := s.SASpecs.ListApprovedSASpecs(owner, sc.ID)
	if err != nil || len(specs) == 0 {
		return store.SASpec{}, false, err
	}
	groups := s.groupsOf(owner, actorID)
	for _, sp := range specs {
		switch sp.SubjectType {
		case store.SASubjectTeam:
			if sp.SubjectID == owner {
				return sp, true, nil
			}
		case store.SASubjectUser:
			if actorID != "" && sp.SubjectID == actorID {
				return sp, true, nil
			}
		case store.SASubjectGroup:
			if groups[sp.SubjectID] {
				return sp, true, nil
			}
		}
	}
	return store.SASpec{}, false, nil
}

// groupsOf resolves the actor's groups in the owning team, the same expansion the checker does for a group grant.
func (s *Server) groupsOf(owner, actorID string) map[string]bool {
	out := map[string]bool{}
	if actorID == "" {
		return out
	}
	gs, ok := s.groupStore()
	if !ok {
		return out
	}
	ids, err := gs.GroupIDsForUser(context.Background(), owner, actorID)
	if err != nil {
		return out
	}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// awaitRunIdentityAck enqueues the command and waits for the connector's answer,
// mirroring awaitApplyAck. A connector with no live stream cannot answer, and a
// buffered command would leave the run submitted against an identity that does
// not exist, so that is a refusal.
func (s *Server) awaitRunIdentityAck(connectorID, commandID string, cmd *connectorv1.Command) (*connectorv1.RunIdentityResult, error) {
	if !s.Dispatcher.CanReachConnector(connectorID) {
		return nil, fmt.Errorf("%w: the cluster isn't connected", errRunIdentity)
	}
	ch, release := s.Dispatcher.AwaitRunIdentity(connectorID, commandID)
	defer release()
	if err := s.Dispatcher.Enqueue(connectorID, cmd); err != nil {
		return nil, err
	}
	timer := time.NewTimer(runIdentityAckTimeout)
	defer timer.Stop()
	select {
	case ack := <-ch:
		return ack, nil
	case <-timer.C:
		return nil, nil
	}
}

// auditRunIdentity records what the connector says it actually applied, not just
// the template id. A failed run's permissions are gone by the time anyone
// investigates, and "it ran as something, but not what" is not an answer.
func (s *Server) auditRunIdentity(owner, actorID, runID string, sp store.SASpec, ack *connectorv1.RunIdentityResult, reason string) {
	details := map[string]any{
		"saSpecId":   sp.ID,
		"saSpecName": sp.Name,
		"templateId": sp.TemplateID,
		"runId":      runID,
	}
	outcome := store.AuditOutcomeSuccess
	if reason != "" {
		outcome = store.AuditOutcomeDenied
		details["reason"] = reason
	}
	if ack != nil {
		details["serviceAccount"] = ack.GetServiceAccountName()
		details["namespace"] = ack.GetNamespace()
		details["renderedRules"] = ack.GetRenderedRules()
		if e := ack.GetError(); e != "" {
			details["error"] = e
		}
	}
	s.auditEvent(nil, owner, actorID, "", auditActionRunIdentityProvision, outcome, "saspec", sp.ID, details)
}

// runIdentityName is the shared metadata.name of the three objects, derived from
// the run so an operator can trace one back to the other with kubectl alone.
func runIdentityName(runID string) string {
	return "dagweave-run-" + strings.ToLower(runID)
}

// injectRunIdentity stamps spec.serviceAccountName and the run-id label the
// connector's sweep matches on. It leaves the manifest untouched when no spec
// applied, which is every dispatch until a team approves one.
func injectRunIdentity(manifest []byte, serviceAccount, runID string) ([]byte, error) {
	if serviceAccount == "" {
		return manifest, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return nil, err
	}
	spec, ok := doc["spec"].(map[string]any)
	if !ok {
		spec = map[string]any{}
		doc["spec"] = spec
	}
	spec["serviceAccountName"] = serviceAccount

	meta, ok := doc["metadata"].(map[string]any)
	if !ok {
		meta = map[string]any{}
		doc["metadata"] = meta
	}
	labels, ok := meta["labels"].(map[string]any)
	if !ok {
		labels = map[string]any{}
		meta["labels"] = labels
	}
	labels[labelRunID] = runID
	return yaml.Marshal(doc)
}
