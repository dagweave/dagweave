package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// machineStore is the memory store, except the rows in owners read back as one person's machine.
type machineStore struct {
	*store.Memory
	owners map[string]string
}

func newMachineStore() *machineStore {
	return &machineStore{Memory: store.NewMemory(), owners: map[string]string{}}
}

func (m *machineStore) mark(c store.Connector) store.Connector {
	if u, ok := m.owners[c.ID]; ok {
		c.Kind, c.OwnerUserID = store.ConnectorKindLocal, u
	}
	return c
}

func (m *machineStore) GetConnector(id, owner string) (store.Connector, error) {
	c, err := m.Memory.GetConnector(id, owner)
	return m.mark(c), err
}

func (m *machineStore) GetConnectorByID(id string) (store.Connector, error) {
	c, err := m.Memory.GetConnectorByID(id)
	return m.mark(c), err
}

func (m *machineStore) ListConnectors(owner string) ([]store.Connector, error) {
	cs, err := m.Memory.ListConnectors(owner)
	for i := range cs {
		cs[i] = m.mark(cs[i])
	}
	return cs, err
}

func (m *machineStore) addMachine(t *testing.T, team, userID, name string) string {
	t.Helper()
	id, _, err := m.CreateConnector(team, name)
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	m.owners[id] = userID
	return id
}

// machinesTeam is a team with an owner and a member, one machine each, and a cluster.
type machinesTeam struct {
	s                   *Server
	st                  *machineStore
	owner, member       auth.User
	team                string
	ownerMac, memberMac string
	cluster             string
}

func newMachinesTeam(t *testing.T, plan string) machinesTeam {
	t.Helper()
	s, as := teamServer()
	s.TeamsEnabled = true
	st := newMachineStore()
	s.Connectors, s.Audit = st, st
	owner := mkTeamUser(t, as, "owner@test")
	member := mkTeamUser(t, as, "member@test")
	team := createTeamAs(t, s, owner, "Acme")
	if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: team, UserID: member.ID, Role: auth.RoleEditor, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	cluster, _, _ := st.CreateConnector(team, "prod")
	return machinesTeam{
		s: s, st: st, owner: owner, member: member, team: team,
		ownerMac:  st.addMachine(t, team, owner.ID, "owners-mac"),
		memberMac: st.addMachine(t, team, member.ID, "members-mac"),
		cluster:   cluster,
	}
}

func (m machinesTeam) list(t *testing.T, u auth.User) machinesResponse {
	t.Helper()
	w := httptest.NewRecorder()
	m.s.listMachines(w, reqAsTeamMember(http.MethodGet, "", u, m.team))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/machines: %d %s", w.Code, w.Body)
	}
	var out machinesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (m machinesTeam) remove(u auth.User, id string) int {
	w := httptest.NewRecorder()
	r := reqAsTeamMember(http.MethodDelete, "", u, m.team)
	r.SetPathValue("id", id)
	m.s.deleteMachine(w, r)
	return w.Code
}

func TestAMemberListsOnlyTheirOwnMachines(t *testing.T) {
	m := newMachinesTeam(t, "starter")
	got := m.list(t, m.member)
	if len(got.Mine) != 1 || got.Mine[0].ID != m.memberMac {
		t.Fatalf("member's mine = %+v, want just their machine", got.Mine)
	}
	if got.Everyone != nil {
		t.Fatalf("a member was shown everyone's machines: %+v", *got.Everyone)
	}
	if got.Mine[0].OwnerEmail != "" {
		t.Fatalf("mine carries %+v", got.Mine[0])
	}
}

func TestAnOwnerListsEveryonesMachinesWithTheirEmail(t *testing.T) {
	m := newMachinesTeam(t, "starter")
	got := m.list(t, m.owner)
	if len(got.Mine) != 1 || got.Mine[0].ID != m.ownerMac {
		t.Fatalf("owner's mine = %+v", got.Mine)
	}
	if got.Everyone == nil || len(*got.Everyone) != 2 {
		t.Fatalf("owner's everyone = %v, want both machines and no cluster", got.Everyone)
	}
	emails := map[string]string{}
	for _, v := range *got.Everyone {
		emails[v.ID] = v.OwnerEmail
	}
	if emails[m.memberMac] != "member@test" || emails[m.ownerMac] != "owner@test" {
		t.Fatalf("emails = %v", emails)
	}
}

func TestRemovingAMachine(t *testing.T) {
	m := newMachinesTeam(t, "starter")
	if code := m.remove(m.member, m.ownerMac); code != http.StatusNotFound {
		t.Fatalf("a member removing the owner's machine: %d, want 404", code)
	}
	if code := m.remove(m.owner, m.cluster); code != http.StatusNotFound {
		t.Fatalf("a cluster through /api/machines: %d, want 404", code)
	}
	if code := m.remove(m.owner, m.memberMac); code != http.StatusNoContent {
		t.Fatalf("an owner revoking a member's machine: %d, want 204", code)
	}
	if code := m.remove(m.owner, m.ownerMac); code != http.StatusNoContent {
		t.Fatalf("an owner removing their own machine: %d, want 204", code)
	}
	events, err := m.st.ListAudit(store.AuditFilter{OwnerID: m.team, Action: auditActionMachineRemove})
	if err != nil || len(events) != 2 {
		t.Fatalf("audit = %d events (err %v), want 2", len(events), err)
	}
}

func TestAMemberRemovesTheirOwnMachine(t *testing.T) {
	m := newMachinesTeam(t, "starter")
	if code := m.remove(m.member, m.memberMac); code != http.StatusNoContent {
		t.Fatalf("%d, want 204", code)
	}
}

func TestTheClusterRoutesLeaveMachinesAlone(t *testing.T) {
	m := newMachinesTeam(t, "pro")
	w := httptest.NewRecorder()
	m.s.listConnectors(w, reqAsTeamMember(http.MethodGet, "", m.owner, m.team))
	var cs []connectorView
	_ = json.Unmarshal(w.Body.Bytes(), &cs)
	if len(cs) != 1 || cs[0].ID != m.cluster {
		t.Fatalf("GET /api/connectors = %+v, want only the cluster", cs)
	}
	w = httptest.NewRecorder()
	r := reqAsTeamMember(http.MethodDelete, "", m.owner, m.team)
	r.SetPathValue("id", m.memberMac)
	m.s.deleteConnector(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("DELETE /api/connectors on a machine: %d, want 404", w.Code)
	}
}

// Someone dropped from the team by a group sync, which never touches the
// connector store, still has machines. The channel refuses them.
func TestTheChannelRefusesAMachineWhoseOwnerLeftTheTeam(t *testing.T) {
	m := newMachinesTeam(t, "starter")
	ctx := context.Background()
	get := func(id string) store.Connector {
		c, err := m.st.GetConnectorByID(id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if err := m.s.localConnectGrace(ctx, get(m.memberMac)); err != nil {
		t.Fatalf("while a member: %v, want let in", err)
	}

	ts, _ := m.s.teamStore()
	if err := ts.RemoveMember(ctx, m.team, m.member.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.s.localConnectGrace(ctx, get(m.memberMac)); !errors.Is(err, errLocalOwnerLeft) {
		t.Fatalf("after leaving: %v, want errLocalOwnerLeft", err)
	}
	if err := m.s.localConnectGrace(ctx, get(m.ownerMac)); err != nil {
		t.Fatalf("the owner's machine: %v, want let in", err)
	}
	if err := m.s.localConnectGrace(ctx, get(m.cluster)); err != nil {
		t.Fatalf("the cluster: %v, want let in", err)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := m.st.BindEnrollment(m.memberMac, pub, "members-mac", "v1"); err != nil {
		t.Fatal(err)
	}
	i := newBearerInterceptor(m.st)
	i.localGate = m.s.localConnectGrace
	_, err := i.admit(ctx, "Bearer "+mintAssertion(t, priv, m.memberMac, time.Now().Add(time.Minute)))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("on the channel: %v, want permission_denied", err)
	}
}
