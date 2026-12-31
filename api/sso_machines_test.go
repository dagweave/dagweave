package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// syncedTeam is the device fixture with acme's roster owned by an enforced directory
// connection, and a machine for each thing a removal must and must not touch.
type syncedTeam struct {
	deviceFixture
	bobMac, bobOtherMac, aliceMac, cluster string
}

func newSyncedTeam(t *testing.T, provider string) syncedTeam {
	t.Helper()
	f := syncedTeam{deviceFixture: newDeviceFixture(t)}
	f.s.Dispatcher = NewDispatcher()
	ctx := context.Background()
	if err := f.as.CreateTeam(ctx, auth.Team{ID: "other", Name: "Other"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "other", UserID: f.bob.ID, Role: auth.RoleEditor}); err != nil {
		t.Fatalf("add member: %v", err)
	}
	createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Platform", "platform", auth.RoleEditor.String())
	if err := f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test", Provider: provider, AdminSubject: "admin@test"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := f.as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := f.as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	machine := func(team, userID, name string) string {
		id, _, err := f.ms.CreateMachine(team, userID, name)
		if err != nil {
			t.Fatalf("create machine: %v", err)
		}
		return id
	}
	f.bobMac = machine("acme", f.bob.ID, "bobs-mac")
	f.bobOtherMac = machine("other", f.bob.ID, "bobs-other-mac")
	f.aliceMac = machine("acme", f.alice.ID, "alices-mac")
	cluster, _, err := f.ms.CreateConnector("acme", "prod")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	f.cluster = cluster
	return f
}

// recheck runs the request-path sync for u with a directory that answers dir.
func (f syncedTeam) recheck(t *testing.T, cookie *http.Cookie, dir auth.GroupDirectory) {
	t.Helper()
	f.s.Directory = dir
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(cookie)
	f.s.syncSSOGroups(r, "acme")
}

func (f syncedTeam) member(t *testing.T, u auth.User) bool {
	t.Helper()
	_, err := f.as.GetMembership(context.Background(), "acme", u.ID)
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		t.Fatalf("membership: %v", err)
	}
	return err == nil
}

func (f syncedTeam) has(id string) bool {
	_, err := f.ms.GetConnectorByID(id)
	return err == nil
}

func (f syncedTeam) revocations(t *testing.T) []store.AuditEvent {
	t.Helper()
	events, err := f.ms.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionMachineRevoke})
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	return events
}

func TestGroupSyncRemovalRevokesMachines(t *testing.T) {
	signIn := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil)
	}
	for _, tc := range []struct {
		name, provider string
		sync           func(t *testing.T, f syncedTeam)
	}{
		{"recheck", auth.ProviderGoogle, func(t *testing.T, f syncedTeam) {
			f.recheck(t, f.session(t, f.bob, ""), &countingDirectory{})
		}},
		{"oidc", auth.ProviderOIDC, func(_ *testing.T, f syncedTeam) {
			f.s.syncOIDCGroups(signIn(), auth.ProviderOIDC, f.bob, nil)
		}},
		{"github", auth.ProviderGitHub, func(t *testing.T, f syncedTeam) {
			c, err := f.as.SSOConnectionByTeam(context.Background(), "acme")
			if err != nil {
				t.Fatalf("connection: %v", err)
			}
			f.s.syncSSOTeams(signIn(), f.bob, c, claimGroups(nil), c.HDDomain)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSyncedTeam(t, tc.provider)
			stream := f.s.Dispatcher.Subscribe(f.bobMac)
			others := map[string]*subscriber{}
			for _, id := range []string{f.bobOtherMac, f.aliceMac, f.cluster} {
				others[id] = f.s.Dispatcher.Subscribe(id)
			}

			tc.sync(t, f)

			if f.member(t, f.bob) {
				t.Fatal("bob is still a member")
			}
			if f.has(f.bobMac) {
				t.Fatal("bob's machine survived the removal")
			}
			select {
			case <-stream.done:
			default:
				t.Fatal("bob's machine kept its open stream")
			}
			for id, sub := range others {
				if !f.has(id) {
					t.Fatalf("connector %s was deleted", id)
				}
				select {
				case <-sub.done:
					t.Fatalf("connector %s lost its stream", id)
				default:
				}
			}
			events := f.revocations(t)
			if len(events) != 1 || events[0].ObjectID != f.bobMac {
				t.Fatalf("audit = %+v, want one row for bob's machine", events)
			}
			var details map[string]string
			if err := json.Unmarshal(events[0].Details, &details); err != nil || details["userId"] != f.bob.ID {
				t.Fatalf("audit details = %s (err %v)", events[0].Details, err)
			}
		})
	}
}

type failingDirectory struct{}

func (failingDirectory) GroupsFor(context.Context, string, string) ([]string, error) {
	return nil, errors.New("directory down")
}

func TestGroupSyncKeepsMachinesWhenNobodyIsRemoved(t *testing.T) {
	for _, tc := range []struct {
		name  string
		owner bool
		dir   auth.GroupDirectory
	}{
		{"directory error", false, failingDirectory{}},
		{"keeps a role", false, &countingDirectory{groups: []string{"platform"}}},
		{"owner", true, &countingDirectory{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSyncedTeam(t, auth.ProviderGoogle)
			u := f.bob
			if tc.owner {
				u = f.alice
			}
			f.recheck(t, f.session(t, u, ""), tc.dir)
			if !f.member(t, u) || !f.has(f.bobMac) || !f.has(f.aliceMac) {
				t.Fatal("a member or a machine was removed")
			}
			if events := f.revocations(t); len(events) != 0 {
				t.Fatalf("audit = %+v, want none", events)
			}
		})
	}
}

// revokeFailsOnce is a connector store whose first RevokeMachines fails.
type revokeFailsOnce struct {
	*store.Memory
	failed bool
}

func (r *revokeFailsOnce) RevokeMachines(ownerID, userID string) ([]string, error) {
	if !r.failed {
		r.failed = true
		return nil, errors.New("store down")
	}
	return r.Memory.RevokeMachines(ownerID, userID)
}

func TestGroupSyncRetriesWhenRevokingFails(t *testing.T) {
	f := newSyncedTeam(t, auth.ProviderGoogle)
	f.s.Connectors = &revokeFailsOnce{Memory: f.ms}
	cookie := f.session(t, f.bob, "")

	f.recheck(t, cookie, &countingDirectory{})
	if !f.member(t, f.bob) || !f.has(f.bobMac) {
		t.Fatal("after a failed revoke, bob should still be a member with a machine")
	}
	if err := f.as.TouchSessionGroups(context.Background(), auth.HashToken(cookie.Value), time.Now().Add(-ssoGroupRecheck-time.Minute)); err != nil {
		t.Fatalf("age the check: %v", err)
	}
	f.recheck(t, cookie, &countingDirectory{})
	if f.member(t, f.bob) || f.has(f.bobMac) {
		t.Fatal("the next sync did not remove both the machine and the membership")
	}
}
