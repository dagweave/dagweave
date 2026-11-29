// Run identity at dispatch, driven through dispatchRun instead of a handler,
// because cron fires and webhooks arrive there too. The first test matters most: a
// team that has approved nothing dispatches as before, and no command reaches the
// connector.
package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
	"sigs.k8s.io/yaml"
)

// identityServer is the spec server plus a connector stream that answers
// EnsureRunIdentity with whatever reply says.
func identityServer(t *testing.T, reply func(*connectorv1.EnsureRunIdentity) *connectorv1.RunIdentityResult) (*Server, *store.Memory, *auth.MemoryStore, string, string, func()) {
	t.Helper()
	s, mem, as, connID, wfID := scopeServer(t)
	s.SASpecs = mem

	// A live subscriber is what makes the ack wait real; without one the dispatch refuses outright.
	sub := s.Dispatcher.Subscribe(connID)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range s.Dispatcher.drain(connID) {
				if eri := cmd.GetEnsureRunIdentity(); eri != nil {
					s.Dispatcher.ResolveRunIdentity(connID, cmd.GetCommandId(), reply(eri))
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	return s, mem, as, connID, wfID, func() {
		close(stop)
		<-done
		s.Dispatcher.Unsubscribe(connID, sub)
	}
}

// approveSpec creates and approves a spec bound to subject on the target's scope.
func approveSpec(t *testing.T, s *Server, mem *store.Memory, connID, subjectType, subjectID string) store.SASpec {
	t.Helper()
	sc, err := mem.EnsureDispatchScope(store.DispatchScope{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	sp, err := mem.CreateSASpec(store.SASpec{
		OwnerID: "acme", Name: "prod-reader", State: store.SASpecApproved,
		TemplateID: "read-configmaps", Params: json.RawMessage(`{"namespace":"prod"}`),
		SubjectType: subjectType, SubjectID: subjectID, CreatedBy: "alice", ScopeIDs: []string{sc.ID},
	})
	if err != nil {
		t.Fatalf("CreateSASpec: %v", err)
	}
	return sp
}

// okReply is a connector that builds whatever it is asked for.
func okReply(m *connectorv1.EnsureRunIdentity) *connectorv1.RunIdentityResult {
	return &connectorv1.RunIdentityResult{
		Ok: true, Name: m.GetName(), Namespace: m.GetTarget().GetNamespace(),
		ServiceAccountName: m.GetName(),
		RenderedRules:      []string{"apiGroups= resources=configmaps verbs=get"},
	}
}

// The migration test. Nobody has approved a spec, so dispatch is unchanged and the
// connector is never asked for anything.
func TestDispatchWithoutAnApprovedSpecIsUnchanged(t *testing.T) {
	asked := false
	s, _, _, connID, wfID, stop := identityServer(t, func(m *connectorv1.EnsureRunIdentity) *connectorv1.RunIdentityResult {
		asked = true
		return okReply(m)
	})
	defer stop()

	for _, tc := range []struct{ name, actor string }{
		{"a person clicking run", "alice"},
		{"a cron fire, nobody logged in", ""},
	} {
		runID, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", tc.actor, nil, nil, nil, false, nil)
		if err != nil {
			t.Fatalf("%s: dispatchRun refused a team with no approved spec: %v", tc.name, err)
		}
		if runID == "" {
			t.Fatalf("%s: dispatchRun returned no run id", tc.name)
		}
	}
	if asked {
		t.Fatal("the connector was asked to build an identity nobody approved")
	}
}

// The whole path: an approved spec, an ack, and spec.serviceAccountName on the
// submitted Workflow, plus the run-id label the connector's sweep matches on.
func TestApprovedSpecStampsTheServiceAccount(t *testing.T) {
	s, mem, _, connID, wfID, stop := identityServer(t, okReply)
	defer stop()
	spec := approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")

	runID, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil)
	if err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}

	want := runIdentityName(runID)
	events := specEvents(t, mem, auditActionRunIdentityProvision)
	if len(events) != 1 {
		t.Fatalf("recorded %d runidentity.provision events, want 1", len(events))
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	if details["serviceAccount"] != want || details["saSpecId"] != spec.ID {
		t.Fatalf("audit details = %v, want the service account and the spec id", details)
	}
	rules, _ := details["renderedRules"].([]any)
	if len(rules) != 1 || !strings.Contains(rules[0].(string), "configmaps") {
		t.Fatalf("the audit records the template id but not the rules it rendered to: %v", details["renderedRules"])
	}
}

// The manifest rewrite itself, checked directly so the YAML shape is pinned.
func TestInjectRunIdentityStampsSpecAndLabel(t *testing.T) {
	manifest := []byte("apiVersion: argoproj.io/v1alpha1\nkind: Workflow\nmetadata:\n  generateName: wf-\nspec:\n  entrypoint: main\n")
	out, err := injectRunIdentity(manifest, "dagweave-run-abc", "abc")
	if err != nil {
		t.Fatalf("injectRunIdentity: %v", err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	spec := doc["spec"].(map[string]any)
	if spec["serviceAccountName"] != "dagweave-run-abc" {
		t.Fatalf("spec.serviceAccountName = %v, want the run identity", spec["serviceAccountName"])
	}
	if spec["entrypoint"] != "main" {
		t.Fatal("the rewrite dropped the compiled spec")
	}
	labels := doc["metadata"].(map[string]any)["labels"].(map[string]any)
	if labels[labelRunID] != "abc" {
		t.Fatalf("metadata.labels = %v, want the run-id the sweep matches on", labels)
	}

	// No spec approved means no rewrite at all, byte for byte.
	same, err := injectRunIdentity(manifest, "", "abc")
	if err != nil {
		t.Fatalf("injectRunIdentity (no identity): %v", err)
	}
	if string(same) != string(manifest) {
		t.Fatal("a dispatch with no approved spec rewrote the manifest")
	}
}

// The escalation-prevention path as a caller sees it: the cluster refused, the
// run does not start, and the operator-facing reason survives intact.
func TestClusterRefusalStopsTheRun(t *testing.T) {
	refusal := "run identity: the cluster refused to let this connector grant those permissions " +
		"(roles.rbac.authorization.k8s.io \"x\" is forbidden: attempting to grant RBAC permissions not currently held). " +
		"Nothing was created"
	s, mem, _, connID, wfID, stop := identityServer(t, func(m *connectorv1.EnsureRunIdentity) *connectorv1.RunIdentityResult {
		return &connectorv1.RunIdentityResult{Ok: false, Error: refusal}
	})
	defer stop()
	approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")

	_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil)
	if err == nil {
		t.Fatal("dispatchRun submitted a run whose identity the cluster refused")
	}
	if !strings.Contains(err.Error(), "not currently held") || !strings.Contains(err.Error(), "Nothing was created") {
		t.Fatalf("the cluster's reason did not reach the caller: %v", err)
	}

	events := specEvents(t, mem, auditActionRunIdentityProvision)
	if len(events) != 1 || events[0].Outcome != store.AuditOutcomeDenied {
		t.Fatalf("recorded %+v, want one denied runidentity.provision", events)
	}
	var details map[string]any
	_ = json.Unmarshal(events[0].Details, &details)
	if details["reason"] != "refused" {
		t.Fatalf("audit details = %v, want reason=refused", details)
	}
}

// A spec bound to a group reaches its members and nobody else.
func TestGroupSpecReachesItsMembers(t *testing.T) {
	s, mem, as, connID, wfID, stop := identityServer(t, okReply)
	defer stop()
	ctx := context.Background()
	if err := as.CreateGroup(ctx, auth.Group{ID: "release", TeamID: "acme", Name: "release", Source: auth.GroupSourceManual}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := as.AddGroupMember(ctx, auth.GroupMember{GroupID: "release", UserID: "alice"}); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	approveSpec(t, s, mem, connID, store.SASubjectGroup, "release")

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("alice (in release) dispatch: %v", err)
	}
	if got := len(specEvents(t, mem, auditActionRunIdentityProvision)); got != 1 {
		t.Fatalf("recorded %d provisions for a group member, want 1", got)
	}
	// bob is not in the group, so no identity applies and dispatch is unchanged for him.
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("bob (not in release) dispatch: %v", err)
	}
	if got := len(specEvents(t, mem, auditActionRunIdentityProvision)); got != 1 {
		t.Fatalf("recorded %d provisions after bob dispatched, want still 1", got)
	}
}

// A trigger fire has no actor, so only a team-wide spec applies to it.
func TestTriggerFireUsesOnlyATeamSpec(t *testing.T) {
	s, mem, _, connID, wfID, stop := identityServer(t, okReply)
	defer stop()
	approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "trig-1", "cron", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("cron fire: %v", err)
	}
	if got := len(specEvents(t, mem, auditActionRunIdentityProvision)); got != 0 {
		t.Fatalf("a cron fire picked up a user-bound spec (%d provisions); nobody is logged in", got)
	}
}

// An offline connector cannot build the identity, so the run is refused instead of
// queued against a ServiceAccount that will never exist.
func TestOfflineConnectorRefusesRatherThanQueues(t *testing.T) {
	s, mem, _, connID, wfID := scopeServer(t)
	s.SASpecs = mem
	approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")

	_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil)
	if err == nil {
		t.Fatal("dispatchRun queued a run whose identity nothing can build")
	}
	if !strings.Contains(err.Error(), "isn't connected") {
		t.Fatalf("error = %v, want the connector-not-connected refusal", err)
	}
}

// A revoked spec stops the next dispatch and nothing else.
func TestRevokedSpecStopsBeingUsed(t *testing.T) {
	s, mem, _, connID, wfID, stop := identityServer(t, okReply)
	defer stop()
	sp := approveSpec(t, s, mem, connID, store.SASubjectUser, "alice")

	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}
	if _, err := mem.TransitionSASpec(sp.ID, "acme", store.SASpecApproved, store.SASpecRevoked, "alice", ""); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "alice", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatch after revoke: %v", err)
	}
	if got := len(specEvents(t, mem, auditActionRunIdentityProvision)); got != 1 {
		t.Fatalf("recorded %d provisions, want 1: a revoked spec must not be used again", got)
	}
}
