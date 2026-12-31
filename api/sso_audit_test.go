package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// groupSyncPaths is each caller of the group sync, run for u with u in groups.
var groupSyncPaths = []struct {
	name, provider string
	sync           func(t *testing.T, f syncedTeam, u auth.User, groups []string)
}{
	{"recheck", auth.ProviderGoogle, func(t *testing.T, f syncedTeam, u auth.User, groups []string) {
		f.recheck(t, f.session(t, u, ""), &countingDirectory{groups: groups})
	}},
	{"oidc", auth.ProviderOIDC, func(_ *testing.T, f syncedTeam, u auth.User, groups []string) {
		f.s.syncOIDCGroups(httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil), auth.ProviderOIDC, u, groups)
	}},
	{"github", auth.ProviderGitHub, func(t *testing.T, f syncedTeam, u auth.User, groups []string) {
		c, err := f.as.SSOConnectionByTeam(context.Background(), "acme")
		if err != nil {
			t.Fatalf("connection: %v", err)
		}
		f.s.syncSSOTeams(httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil), u, c, claimGroups(groups), c.HDDomain)
	}},
}

func memberRemovals(t *testing.T, f syncedTeam) []store.AuditEvent {
	t.Helper()
	events, err := f.ms.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionTeamMemberRemove})
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	return events
}

func TestGroupSyncRemovalWritesAuditRow(t *testing.T) {
	for _, tc := range groupSyncPaths {
		t.Run(tc.name, func(t *testing.T) {
			f := newSyncedTeam(t, tc.provider)
			tc.sync(t, f, f.bob, nil)
			// A second sync finds nobody to remove.
			tc.sync(t, f, f.bob, nil)

			events := memberRemovals(t, f)
			if len(events) != 1 {
				t.Fatalf("audit = %+v, want one row", events)
			}
			e := events[0]
			if e.ObjectType != "user" || e.ObjectID != f.bob.ID || e.Outcome != store.AuditOutcomeSuccess {
				t.Fatalf("audit row = %+v, want a success for user bob", e)
			}
			if e.ActorUserID != "" || e.ActorEmail != "" || e.ActorCredential != "" {
				t.Fatalf("audit row = %+v, want no actor", e)
			}
			var details map[string]string
			if err := json.Unmarshal(e.Details, &details); err != nil || details["source"] != "group_sync" {
				t.Fatalf("audit details = %s (err %v)", e.Details, err)
			}
		})
	}
}

func TestGroupSyncWithoutRemovalWritesNoAuditRow(t *testing.T) {
	for _, tc := range groupSyncPaths {
		t.Run(tc.name, func(t *testing.T) {
			f := newSyncedTeam(t, tc.provider)
			tc.sync(t, f, f.bob, []string{"platform"})
			tc.sync(t, f, f.alice, nil) // an owner is never removed
			// A removal that fails part way leaves bob a member.
			f.s.Connectors = &revokeFailsOnce{Memory: f.ms}
			tc.sync(t, f, f.bob, nil)

			if !f.member(t, f.bob) || !f.member(t, f.alice) {
				t.Fatal("a member was removed")
			}
			if events := memberRemovals(t, f); len(events) != 0 {
				t.Fatalf("audit = %+v, want none", events)
			}
		})
	}
}
