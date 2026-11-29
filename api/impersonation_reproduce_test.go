package api

import (
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// Read-only support is not support: the most useful thing a support engineer does
// is press Run on the workflow the user says is broken. These tests pin how far the
// line moved and how far it did not.

func TestSupportMayReproduceTheProblem(t *testing.T) {
	for _, a := range []authz.Action{authz.ActionWorkflowRun, authz.ActionNamespaceDispatch} {
		if !impersonationMayReproduce(a) {
			t.Errorf("%s is refused, so support still cannot reproduce a failure", a)
		}
	}
}

// Everything a mutation could otherwise do stays refused. If this list ever
// shrinks, it should be because a specific action was argued for.
func TestNothingElseCameWithIt(t *testing.T) {
	for _, a := range []authz.Action{
		authz.ActionWorkflowWrite,
		authz.ActionWorkflowCreate,
		authz.ActionWorkflowDelete,
		authz.ActionTemplateCreate,
		authz.ActionTemplateDelete,
		authz.ActionConnectorCreate, // mints an enrollment token, shown once
		authz.ActionConnectorDelete,
		authz.ActionTriggerCreate, // mints a webhook secret and a signing key
		authz.ActionTriggerWrite,
		authz.ActionTriggerDelete,
		authz.ActionSourceCreate,
		authz.ActionSourceDelete,
		authz.ActionRepoWrite,
		authz.ActionMemberManage,
		authz.ActionBillingManage,
	} {
		if impersonationMayReproduce(a) || isReadOnlyAction(a) {
			t.Errorf("%s is allowed under impersonation and should not be", a)
		}
	}
}

// Reads must stay allowed.
func TestReadsAreStillReads(t *testing.T) {
	for _, a := range []authz.Action{
		authz.ActionWorkflowRead,
		authz.ActionConnectorRead,
		authz.ActionTriggerRead,
		authz.ActionRunLogs,
		authz.ActionRunArtifacts,
	} {
		if !isReadOnlyAction(a) {
			t.Errorf("%s stopped counting as a read", a)
		}
	}
}
