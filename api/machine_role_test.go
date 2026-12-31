package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// machineRoleFixture is the synced team served over HTTP, with a key bound to bob's
// machine and a mapped group for each role a sync can move him to.
type machineRoleFixture struct {
	syncedTeam
	key  ed25519.PrivateKey
	app  *httptest.Server
	loki *fakeLokiPush
}

func newMachineRoleFixture(t *testing.T, provider string) machineRoleFixture {
	t.Helper()
	f := machineRoleFixture{syncedTeam: newSyncedTeam(t, provider), loki: &fakeLokiPush{}}
	createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Readers", "readers", auth.RoleViewer.String())
	createMappedGroupAs(t, f.s, f.alice.ID, "acme", "Leads", "leads", auth.RoleAdmin.String())
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.ms.BindEnrollment(f.bobMac, pub, "bobs-mac", "v1"); err != nil {
		t.Fatalf("BindEnrollment: %v", err)
	}
	f.key = key

	lokiSrv := httptest.NewServer(f.loki)
	t.Cleanup(lokiSrv.Close)
	f.s.LogIngest = NewLokiIngest(lokiSrv.URL, f.ms)
	svc := NewConnectorService(f.ms, f.ms, f.s.Dispatcher, nil)
	svc.keepaliveEvery = 10 * time.Millisecond
	f.app = httptest.NewServer(f.s.OuterHandler(svc))
	t.Cleanup(f.app.Close)
	return f
}

// answer is what a machine was told: a status and, when refused, the message.
type answer struct{ code, message string }

// channel opens bob's Commands stream and sends a heartbeat, which must be answered alike.
func (f machineRoleFixture) channel(t *testing.T) answer {
	t.Helper()
	told := func(err error) answer {
		if err == nil {
			return answer{code: "ok"}
		}
		var ce *connect.Error
		if !errors.As(err, &ce) {
			t.Fatalf("channel: %v", err)
		}
		return answer{ce.Code().String(), ce.Message()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, f.app.URL)

	open := connect.NewRequest(&connectorv1.CommandStreamRequest{ConnectorId: f.bobMac, WantsKeepalive: true})
	open.Header().Set("Authorization", bearerFor(t, f.key, f.bobMac))
	stream, err := client.Commands(ctx, open)
	if err == nil {
		// The first keepalive shows the stream was let in.
		if !stream.Receive() {
			if err = stream.Err(); err == nil {
				t.Fatal("the stream ended with no answer")
			}
		}
		cancel()
		_ = stream.Close()
	}
	streamed := told(err)

	beat := connect.NewRequest(&connectorv1.HeartbeatRequest{ConnectorId: f.bobMac})
	beat.Header().Set("Authorization", bearerFor(t, f.key, f.bobMac))
	_, err = client.Heartbeat(context.Background(), beat)
	if called := told(err); called != streamed {
		t.Fatalf("heartbeat answered %+v and the stream %+v", called, streamed)
	}
	return streamed
}

func httpAnswer(t *testing.T, resp *http.Response) answer {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var refused struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &refused)
	return answer{strconv.Itoa(resp.StatusCode), refused.Error}
}

// token asks for bob's machine's short-lived API token.
func (f machineRoleFixture) token(t *testing.T) answer {
	t.Helper()
	return httpAnswer(t, push(t, f.app.URL+"/api/v1/machine/token", bearerFor(t, f.key, f.bobMac), "", ""))
}

// logs pushes one batch from bob's machine.
func (f machineRoleFixture) logs(t *testing.T) answer {
	t.Helper()
	signed := signAssertion(t, f.key, f.bobMac, logIngestAudience, time.Now().Add(time.Minute))
	return httpAnswer(t, push(t, f.app.URL+"/api/logs/push", "Bearer "+signed, "", `{"streams":[]}`))
}

func (f machineRoleFixture) tokens(t *testing.T) int {
	t.Helper()
	list, err := f.as.ListAPITokens(context.Background(), f.bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func (f machineRoleFixture) logWrites(*testing.T) int {
	orgs, _ := f.loki.writes()
	return len(orgs)
}

// setRole changes bob's role the way the People page does.
func (f machineRoleFixture) setRole(t *testing.T, role authz.Role) {
	t.Helper()
	if w := patchRole(t, f.s, f.alice, "acme", f.bob.ID, role.String()); w.Code != http.StatusOK {
		t.Fatalf("make bob %s: status %d, body %s", role, w.Code, w.Body)
	}
}

// machineChecks are the three places a connected machine is checked, with what each answers.
var machineChecks = []struct {
	name            string
	ask             func(machineRoleFixture, *testing.T) answer
	accept, refuse  string
	onLookupFailure string
	// passed counts what the check let through; nil where there is nothing to count.
	passed func(machineRoleFixture, *testing.T) int
}{
	{"channel", machineRoleFixture.channel, "ok", "permission_denied", "ok", nil},
	{"token", machineRoleFixture.token, "201", "403", "500", machineRoleFixture.tokens},
	{"logs", machineRoleFixture.logs, "204", "403", "204", machineRoleFixture.logWrites},
}

func TestMachineOfAViewerIsRefused(t *testing.T) {
	for _, c := range machineChecks {
		t.Run(c.name, func(t *testing.T) {
			f := newMachineRoleFixture(t, auth.ProviderGoogle)
			before, err := f.ms.GetConnectorByID(f.bobMac)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.ask(f, t); got.code != c.accept {
				t.Fatalf("as an editor: %+v, want %s", got, c.accept)
			}
			passed := 0
			if c.passed != nil {
				if passed = c.passed(f, t); passed != 1 {
					t.Fatalf("as an editor %d got through, want 1", passed)
				}
			}

			f.setRole(t, auth.RoleViewer)
			got := c.ask(f, t)
			if want := (answer{c.refuse, errLocalOwnerRole.Error()}); got != want {
				t.Fatalf("as a viewer: %+v, want %+v", got, want)
			}
			if !strings.Contains(got.message, "role") {
				t.Fatalf("the refusal does not name the role: %q", got.message)
			}
			if c.passed != nil {
				if now := c.passed(f, t); now != passed {
					t.Fatalf("while refused %d got through", now-passed)
				}
			}

			f.setRole(t, auth.RoleEditor)
			if got := c.ask(f, t); got.code != c.accept {
				t.Fatalf("as an editor again: %+v, want %s", got, c.accept)
			}
			after, err := f.ms.GetConnectorByID(f.bobMac)
			if err != nil || !bytes.Equal(after.PublicKey, before.PublicKey) {
				t.Fatalf("the machine did not keep its row and key: %+v (err %v)", after, err)
			}
		})
	}
}

func TestMachineOfAViewerWithARunGrantIsRefused(t *testing.T) {
	f := newMachineRoleFixture(t, auth.ProviderGoogle)
	ctx := reqAsTeam(http.MethodGet, "", f.bob.ID, "acme").Context()
	f.s.Authz = BuildEmbeddedChecker(f.as, true, nil)
	wf, err := f.ms.Create(json.RawMessage(`{"name":"w","nodes":[],"edges":[]}`), "w", "", "acme")
	if err != nil {
		t.Fatal(err)
	}
	f.setRole(t, auth.RoleViewer)
	bob, obj := authz.Subject{UserID: f.bob.ID}, ownedWorkflowObj(t, f.ms, wf, "acme")
	if ok, err := f.s.Authz.Can(ctx, bob, authz.ActionWorkflowRun, obj); err != nil || ok {
		t.Fatalf("before the grant: can run = %v (err %v), want no", ok, err)
	}
	if err := f.s.Authz.Grant(ctx, obj, authz.RelationRunner, bob); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.s.Authz.Can(ctx, bob, authz.ActionWorkflowRun, obj); err != nil || !ok {
		t.Fatalf("after the grant: can run = %v (err %v), want yes", ok, err)
	}
	for _, c := range machineChecks {
		if got, want := c.ask(f, t), (answer{c.refuse, errLocalOwnerRole.Error()}); got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}

// roleWrites is a team store that calls stored after each role change it has saved.
type roleWrites struct {
	*auth.MemoryStore
	stored func(role authz.Role)
}

func (r roleWrites) UpdateMemberRole(ctx context.Context, teamID, userID string, role authz.Role) error {
	err := r.MemoryStore.UpdateMemberRole(ctx, teamID, userID, role)
	if err == nil {
		r.stored(role)
	}
	return err
}

func ended(sub *subscriber) bool {
	select {
	case <-sub.done:
		return true
	default:
		return false
	}
}

func TestDemotionEndsTheMachinesStream(t *testing.T) {
	signIn := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil)
	}
	readers := []string{"readers"}
	for _, tc := range []struct {
		name, provider string
		demote         func(t *testing.T, f machineRoleFixture)
	}{
		{"people", auth.ProviderGoogle, func(t *testing.T, f machineRoleFixture) {
			f.setRole(t, auth.RoleViewer)
		}},
		{"recheck", auth.ProviderGoogle, func(t *testing.T, f machineRoleFixture) {
			f.recheck(t, f.session(t, f.bob, ""), &countingDirectory{groups: readers})
		}},
		{"oidc", auth.ProviderOIDC, func(_ *testing.T, f machineRoleFixture) {
			f.s.syncOIDCGroups(signIn(), auth.ProviderOIDC, f.bob, readers)
		}},
		{"github", auth.ProviderGitHub, func(t *testing.T, f machineRoleFixture) {
			c, err := f.as.SSOConnectionByTeam(context.Background(), "acme")
			if err != nil {
				t.Fatalf("connection: %v", err)
			}
			f.s.syncSSOTeams(signIn(), f.bob, c, claimGroups(readers), c.HDDomain)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMachineRoleFixture(t, tc.provider)
			stream := f.s.Dispatcher.Subscribe(f.bobMac)
			others := map[string]*subscriber{}
			for _, id := range []string{f.bobOtherMac, f.aliceMac, f.cluster} {
				others[id] = f.s.Dispatcher.Subscribe(id)
			}
			writes := 0
			f.s.Auth.Store = roleWrites{f.as, func(role authz.Role) {
				writes++
				if role != auth.RoleViewer {
					t.Errorf("stored role %s, want viewer", role)
				}
				if ended(stream) {
					t.Error("the stream ended before the new role was stored")
				}
			}}

			tc.demote(t, f)

			if writes != 1 || roleOf(t, f.as, "acme", f.bob.ID) != auth.RoleViewer {
				t.Fatalf("bob was not made a viewer once: %d role changes", writes)
			}
			if !ended(stream) {
				t.Fatal("bob's machine kept its open stream")
			}
			if c, err := f.ms.GetConnectorByID(f.bobMac); err != nil || !c.Enrolled {
				t.Fatalf("bob's machine was not kept: %+v (err %v)", c, err)
			}
			for id, sub := range others {
				if ended(sub) {
					t.Errorf("connector %s lost its stream", id)
				}
			}
		})
	}
}

func TestRoleChangesThatCanRunKeepTheStream(t *testing.T) {
	for _, tc := range []struct {
		name string
		move func(t *testing.T, f machineRoleFixture, role authz.Role)
	}{
		{"people", func(t *testing.T, f machineRoleFixture, role authz.Role) {
			f.setRole(t, role)
		}},
		{"sync", func(t *testing.T, f machineRoleFixture, role authz.Role) {
			group := map[authz.Role]string{auth.RoleAdmin: "leads", auth.RoleEditor: "platform"}[role]
			f.recheck(t, f.session(t, f.bob, ""), &countingDirectory{groups: []string{group}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMachineRoleFixture(t, auth.ProviderGoogle)
			stream := f.s.Dispatcher.Subscribe(f.bobMac)
			for _, role := range []authz.Role{auth.RoleAdmin, auth.RoleEditor} {
				tc.move(t, f, role)
				if got := roleOf(t, f.as, "acme", f.bob.ID); got != role {
					t.Fatalf("bob is %s, want %s", got, role)
				}
				if ended(stream) {
					t.Fatalf("becoming %s ended the machine's stream", role)
				}
			}
		})
	}
}

func TestMachineRoleLookupFailure(t *testing.T) {
	for _, c := range machineChecks {
		t.Run(c.name, func(t *testing.T) {
			f := newMachineRoleFixture(t, auth.ProviderGoogle)
			f.setRole(t, auth.RoleViewer)
			f.s.Auth.Store = membershipDown{f.as}
			if got := c.ask(f, t); got.code != c.onLookupFailure {
				t.Fatalf("with the lookup failing: %+v, want %s", got, c.onLookupFailure)
			}
		})
	}
}

func TestMachineOfSomebodyWhoLeftKeepsItsMessage(t *testing.T) {
	f := newMachineRoleFixture(t, auth.ProviderGoogle)
	if err := f.as.RemoveMember(context.Background(), "acme", f.bob.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range machineChecks {
		if got, want := c.ask(f, t), (answer{c.refuse, errLocalOwnerLeft.Error()}); got != want {
			t.Errorf("%s: %+v, want %+v", c.name, got, want)
		}
	}
}

// listFails is a connector store that cannot list a team's connectors.
type listFails struct{ *store.Memory }

func (listFails) ListConnectors(string) ([]store.Connector, error) {
	return nil, errors.New("store down")
}

// A demotion that could not find the machines to disconnect changes nothing, so it can be tried again.
func TestDemotionThatCannotListMachinesChangesNoRole(t *testing.T) {
	f := newMachineRoleFixture(t, auth.ProviderGoogle)
	stream := f.s.Dispatcher.Subscribe(f.bobMac)
	readers := &countingDirectory{groups: []string{"readers"}}

	f.s.Connectors = listFails{f.ms}
	if w := patchRole(t, f.s, f.alice, "acme", f.bob.ID, "viewer"); w.Code != http.StatusInternalServerError {
		t.Fatalf("People page: status %d, want 500", w.Code)
	}
	f.recheck(t, f.session(t, f.bob, ""), readers)
	if got := roleOf(t, f.as, "acme", f.bob.ID); got != auth.RoleEditor || ended(stream) {
		t.Fatalf("after a failed list bob is %s (stream ended: %v), want an editor with a stream", got, ended(stream))
	}

	f.s.Connectors = f.ms
	f.recheck(t, f.session(t, f.bob, ""), readers)
	if got := roleOf(t, f.as, "acme", f.bob.ID); got != auth.RoleViewer || !ended(stream) {
		t.Fatalf("after the next sync bob is %s (stream ended: %v), want a viewer with none", got, ended(stream))
	}
}

func TestDemotionWithoutConnectors(t *testing.T) {
	for name, strip := range map[string]func(*Server){
		"no dispatcher": func(s *Server) { s.Dispatcher = nil },
		"no connectors": func(s *Server) { s.Connectors = nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newMachineRoleFixture(t, auth.ProviderGoogle)
			strip(f.s)
			f.setRole(t, auth.RoleViewer)
			if got := roleOf(t, f.as, "acme", f.bob.ID); got != auth.RoleViewer {
				t.Fatalf("bob is %s, want viewer", got)
			}
		})
	}
}

// ownedCluster is a connector store whose cluster connectors also name userID.
type ownedCluster struct {
	*store.Memory
	userID string
}

func (o ownedCluster) ListConnectors(owner string) ([]store.Connector, error) {
	cs, err := o.Memory.ListConnectors(owner)
	for i := range cs {
		if cs[i].Kind != store.ConnectorKindLocal {
			cs[i].OwnerUserID = o.userID
		}
	}
	return cs, err
}

func TestDemotionLeavesAClusterThatNamesTheMember(t *testing.T) {
	f := newMachineRoleFixture(t, auth.ProviderGoogle)
	f.s.Connectors = ownedCluster{f.ms, f.bob.ID}
	stream, cluster := f.s.Dispatcher.Subscribe(f.bobMac), f.s.Dispatcher.Subscribe(f.cluster)
	f.setRole(t, auth.RoleViewer)
	if !ended(stream) || ended(cluster) {
		t.Fatalf("ended: machine %v, cluster %v, want only the machine", ended(stream), ended(cluster))
	}
}

func TestMachineRoleIsNotCheckedWithTeamsOff(t *testing.T) {
	f := newMachineRoleFixture(t, auth.ProviderGoogle)
	f.setRole(t, auth.RoleViewer)
	f.s.TeamsEnabled = false
	for _, c := range machineChecks {
		if got := c.ask(f, t); got.code != c.accept {
			t.Errorf("%s: %+v, want %s", c.name, got, c.accept)
		}
	}
}

// Connecting a new machine answers a viewer as it did before connected ones were held to the same rule.
func TestDeviceLoginRefusesAViewer(t *testing.T) {
	f := newDeviceFixture(t)
	approved, pending := f.start(t), f.start(t)
	bob := f.session(t, f.bob, "")
	if w := f.decide(t, "approve", approved.UserCode, bob); w.Code != http.StatusNoContent {
		t.Fatalf("approve as an editor: status %d, body %s", w.Code, w.Body)
	}
	if err := f.as.UpdateMemberRole(context.Background(), "acme", f.bob.ID, auth.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if w := f.decide(t, "approve", pending.UserCode, bob); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), errMachineRole.Error()) {
		t.Errorf("approve as a viewer: status %d, body %s", w.Code, w.Body)
	}
	if code, body := f.poll(t, approved.DeviceCode); code != "access_denied" || body["error_description"] != errMachineRole.Error() {
		t.Errorf("poll after a demotion: %q %v", code, body)
	}
}
