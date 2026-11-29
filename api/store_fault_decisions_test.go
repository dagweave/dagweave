// A read that failed is not an answer. Each test here breaks the one read behind
// a decision that could treat the failure as its most permissive answer, and
// expects the dispatch to be held back instead.
package api

import (
	"errors"
	"testing"

	"github.com/dagweave/dagweave/store"
)

type scopeReadOutage struct{ store.DispatchScopeStore }

func (scopeReadOutage) FindDispatchScope(string, string, string, string) (store.DispatchScope, error) {
	return store.DispatchScope{}, driverOutage
}

// bob has no dispatch grant, so on an enforcing team only a switch misread as off would let him through.
func TestAScopingSwitchNobodyCouldReadRefusesTheDispatch(t *testing.T) {
	s, _, as, connID, wfID := scopeServer(t)
	enforce(t, as)
	s.Auth.Store = identityOutage{MemoryStore: as, fail: map[string]bool{"GetTeam": true}}

	_, err := s.dispatchRun("acme", wfID, connID, "prod", "inst-1", "", "manual", "bob", nil, nil, nil, false, nil)
	if !errors.Is(err, errStoreUnavailable) {
		t.Fatalf("dispatch with the scoping switch unreadable = %v, want the outage", err)
	}
}

// A failed read must not mean not ephemeral, which would put the run into the shared base namespace with every other run.
func TestAPerRunScopeNobodyCouldReadRefusesTheDispatch(t *testing.T) {
	s, mem, connID, wfID, _, stop := namespaceServer(t, okNamespace)
	defer stop()
	ephemeralScope(t, mem, connID, "dw-runs", store.EphemeralNSPerRun)
	reportArgoScope(t, mem, connID, store.ArgoScopeCluster)
	s.DispatchScopes = scopeReadOutage{mem}

	if _, err := dispatch(t, s, connID, wfID, "dw-runs"); !errors.Is(err, errStoreUnavailable) {
		t.Fatalf("dispatch with its scope unreadable = %v, want the outage rather than a run in the base namespace", err)
	}
}
