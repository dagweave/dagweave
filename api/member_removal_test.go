// Removing a member end to end: what was shared with them by name goes for good, and
// a trigger only they kept permitted is handed over first.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

type removalStore interface {
	store.Store
	store.TemplateStore
	store.AuditStore
	store.ConnectorStore
	store.RunStore
	store.TriggerStore
	store.DispatchScopeStore
}

type removalAuth interface {
	auth.Store
	auth.TeamStore
	auth.GroupStore
	auth.APITokenStore
}

// removalFixture is two teams, acme and other. bob is in both and is the one who leaves
// acme, where alice is an admin and carol an editor. dave is only in other.
type removalFixture struct {
	s     *Server
	ws    removalStore
	as    removalAuth
	alice *http.Cookie

	conn, wf, tpl string
	scope         store.DispatchScope
	// objects is every shared thing in both teams, by the name shares prints.
	objects map[string]authz.Object
}

func newRemovalFixture(t *testing.T, ws removalStore, as removalAuth, checker authz.Checker) *removalFixture {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	f := &removalFixture{ws: ws, as: as, objects: map[string]authz.Object{}}
	f.s = &Server{
		Store: ws, Templates: ws, Audit: ws, Connectors: ws, Runs: ws, Triggers: ws, DispatchScopes: ws,
		Dispatcher:   NewDispatcher(),
		Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
		TeamsEnabled: true,
		Authz:        checker,
	}
	for _, u := range []string{"alice", "bob", "carol", "dave"} {
		must(as.CreateUser(ctx, auth.User{ID: u, Email: u + "@test"}))
	}
	for team, members := range map[string]map[string]authz.Role{
		"acme":  {"alice": auth.RoleAdmin, "bob": auth.RoleEditor, "carol": auth.RoleEditor},
		"other": {"bob": auth.RoleEditor, "dave": auth.RoleEditor},
	} {
		must(as.CreateTeam(ctx, auth.Team{ID: team, Name: team}))
		for u, role := range members {
			must(as.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: u, Role: role}))
		}
		must(as.CreateGroup(ctx, auth.Group{ID: "g-" + team, TeamID: team, Name: "g-" + team, Source: auth.GroupSourceManual}))
	}
	f.tpl = mintShared(t, ws, "acme", "other")
	for _, team := range []string{"acme", "other"} {
		conn, _, err := ws.CreateConnector(team, "cluster-"+team)
		must(err)
		wf, err := ws.Create([]byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","nodes":[],"edges":[]}`), "nightly-"+team, "", team)
		must(err)
		tpl, _, err := ws.GetTemplateRef(team, f.tpl)
		must(err)
		sc, err := ws.EnsureDispatchScope(store.DispatchScope{OwnerID: team, ConnectorID: conn, ArgoInstanceID: "inst-1", Namespace: "prod"})
		must(err)
		if team == "acme" {
			f.conn, f.wf, f.scope = conn, wf, sc
		}
		f.objects[team+" workflow"] = authz.Object{Type: "workflow", ID: wf}
		f.objects[team+" template"] = authz.Object{Type: "template", ID: tpl, Name: f.tpl}
		f.objects[team+" connector"] = authz.Object{Type: "connector", ID: conn}
		f.objects[team+" namespace"] = authz.Object{Type: "namespace", ID: sc.ID}
	}
	sess, err := f.s.Auth.Sessions.Issue(ctx, "alice")
	must(err)
	f.alice = &http.Cookie{Name: sessionCookie, Value: sess}
	return f
}

func memoryRemovalFixture(t *testing.T) *removalFixture {
	t.Helper()
	as := auth.NewMemoryStore()
	return newRemovalFixture(t, store.NewMemory(), as, BuildEmbeddedChecker(as, true, nil))
}

func (f *removalFixture) grant(t *testing.T, on, relation string, to authz.Subject) {
	t.Helper()
	if err := f.s.Authz.Grant(context.Background(), f.objects[on], relation, to); err != nil {
		t.Fatalf("grant %s on %s: %v", relation, on, err)
	}
}

// shares is every stored grant in both teams, one line each.
func (f *removalFixture) shares(t *testing.T) string {
	t.Helper()
	out := []string{}
	for on, obj := range f.objects {
		grants, err := f.s.Authz.GrantsFor(context.Background(), obj)
		if err != nil {
			t.Fatalf("GrantsFor %s: %v", on, err)
		}
		for _, g := range grants {
			out = append(out, on+" "+g.Relation+" "+g.UserID+g.GroupID+g.Role.String())
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func lines(l ...string) string { sort.Strings(l); return strings.Join(l, "\n") }

func (f *removalFixture) enforce(t *testing.T) {
	t.Helper()
	if err := f.as.SetDispatchScoping(context.Background(), "acme", auth.DispatchScopingEnforce); err != nil {
		t.Fatalf("SetDispatchScoping: %v", err)
	}
}

func (f *removalFixture) trigger(t *testing.T, typ string, enabled bool) string {
	t.Helper()
	tr := store.Trigger{OwnerID: "acme", WorkflowID: f.wf, ConnectorID: f.conn, ArgoInstanceID: "inst-1", Namespace: "prod",
		Type: typ, Enabled: enabled, DispatchScopeID: f.scope.ID}
	if typ == store.TriggerTypeCron {
		tr.CronSpec = "* * * * *"
	}
	id, err := f.ws.CreateTrigger(tr)
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	return id
}

// refusal is what a trigger firing now is told, "" when it may run.
func (f *removalFixture) refusal(t *testing.T, triggerID string) string {
	t.Helper()
	refusal, _, err := f.s.dispatchDecision("acme", f.conn, "inst-1", "prod", "", triggerID)
	if err != nil {
		t.Fatalf("dispatchDecision: %v", err)
	}
	return refusal
}

func (f *removalFixture) remove(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, f.s, http.MethodDelete, "/api/teams/acme/members/bob", body, f.alice)
}

func (f *removalFixture) isMember(t *testing.T, user string) bool {
	t.Helper()
	_, err := f.as.GetMembership(context.Background(), "acme", user)
	if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
		t.Fatalf("GetMembership: %v", err)
	}
	return err == nil
}

// blockingReply is the part of a refusal, and of the list, a client acts on.
type blockingReply struct {
	Error    string
	Blocking []struct {
		ObjectType, ObjectID, Relation, ClusterName, Namespace string

		Triggers []struct{ ID, Type, WorkflowID, WorkflowName string }
	}
}

func (b blockingReply) triggerIDs() []string {
	ids := []string{}
	for _, p := range b.Blocking {
		for _, tr := range p.Triggers {
			ids = append(ids, tr.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func decodeBlocking(t *testing.T, body string) blockingReply {
	t.Helper()
	var b blockingReply
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return b
}

// handOver is a request body with one entry; to is `"userId":"x"` or `"groupId":"x"`.
func handOverBody(objType, objID, relation, to string) string {
	return fmt.Sprintf(`{"handOver":[{"objectType":%q,"objectId":%q,"relation":%q,%s}]}`, objType, objID, relation, to)
}

func (f *removalFixture) runPermission(to string) string {
	return handOverBody("namespace", f.scope.ID, authz.RelationDispatcher, to)
}

// seedEveryShare gives bob one of each share and run permission in acme, and leaves
// what has to outlive him beside them. It returns only the latter, as shares prints it.
func (f *removalFixture) seedEveryShare(t *testing.T) string {
	t.Helper()
	for _, r := range []string{"viewer", "editor", authz.RelationRunner, authz.RelationDeleter} {
		f.grant(t, "acme workflow", r, person("bob"))
	}
	for _, r := range []string{"viewer", "editor", authz.RelationDeleter} {
		f.grant(t, "acme template", r, person("bob"))
		f.grant(t, "acme connector", r, person("bob"))
	}
	f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))

	f.grant(t, "acme workflow", "editor", person("carol"))
	f.grant(t, "acme template", "viewer", group("g-acme"))
	f.grant(t, "acme namespace", authz.RelationDispatcher, group("g-acme"))
	f.grant(t, "other workflow", "editor", person("bob"))
	f.grant(t, "other template", "editor", person("bob"))
	f.grant(t, "other connector", "viewer", person("bob"))
	f.grant(t, "other namespace", authz.RelationDispatcher, person("bob"))
	return lines("acme workflow editor carol", "acme template viewer g-acme", "acme namespace dispatcher g-acme",
		"other workflow editor bob", "other template editor bob", "other connector viewer bob", "other namespace dispatcher bob")
}

func (f *removalFixture) testDelete(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	want := f.seedEveryShare(t)
	if w := f.remove(t, ""); w.Code != http.StatusNoContent {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body)
	}
	if f.isMember(t, "bob") {
		t.Fatal("bob is still a member")
	}
	if got := f.shares(t); got != want {
		t.Fatalf("shares after the removal =\n%s\nwant\n%s", got, want)
	}

	if w := do(t, f.s, http.MethodPost, "/api/teams/acme/members", `{"email":"bob@test","role":"viewer"}`, f.alice); w.Code != http.StatusOK {
		t.Fatalf("add bob back = %d %s", w.Code, w.Body)
	}
	if got := f.shares(t); got != want {
		t.Fatalf("shares after rejoining =\n%s\nwant\n%s", got, want)
	}
	ok, err := f.s.Authz.Can(contextWithActiveTeam(contextWithUser(ctx, auth.User{ID: "bob"}), "acme"),
		person("bob"), authz.ActionWorkflowWrite, f.objects["acme workflow"])
	if ok || err != nil {
		t.Fatalf("bob, back as a viewer, may edit the workflow: %v, %v", ok, err)
	}
}

func (f *removalFixture) testRefuse(t *testing.T) {
	t.Helper()
	f.grant(t, "acme workflow", "editor", person("bob"))
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	machine, _, err := f.ws.CreateMachine("acme", "bob", "bobs-laptop")
	if err != nil {
		t.Fatal(err)
	}
	schedule, webhook := f.trigger(t, store.TriggerTypeCron, true), f.trigger(t, store.TriggerTypeWebhook, true)
	want := lines(schedule, webhook)
	f.enforce(t)
	before := f.shares(t)

	w := f.remove(t, "")
	if w.Code != http.StatusConflict {
		t.Fatalf("remove bob = %d %s, want 409", w.Code, w.Body)
	}
	b := decodeBlocking(t, w.Body.String())
	if got := strings.Join(b.triggerIDs(), "\n"); got != want {
		t.Fatalf("the refusal names %q, want %q: %s", got, want, w.Body)
	}
	for _, part := range []string{"bob@test", "schedule", "webhook", "nightly-acme", "prod", "cluster-acme"} {
		if !strings.Contains(b.Error, part) {
			t.Errorf("the message leaves out %q: %s", part, b.Error)
		}
	}
	p := b.Blocking[0]
	if len(b.Blocking) != 1 || p.ObjectType != "namespace" || p.ObjectID != f.scope.ID || p.Relation != authz.RelationDispatcher ||
		p.ClusterName != "cluster-acme" || p.Namespace != "prod" || p.Triggers[0].WorkflowName != "nightly-acme" || p.Triggers[0].WorkflowID != f.wf {
		t.Fatalf("blocking = %+v", b.Blocking)
	}
	if got := f.shares(t); got != before {
		t.Fatalf("a refused removal changed the shares to\n%s\nfrom\n%s", got, before)
	}
	if _, err := f.ws.GetConnectorByID(machine); err != nil || !f.isMember(t, "bob") {
		t.Fatalf("a refused removal took the machine (%v) or the membership", err)
	}
}

func (f *removalFixture) testHandOver(t *testing.T, to, holder string) {
	t.Helper()
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	schedule, webhook := f.trigger(t, store.TriggerTypeCron, true), f.trigger(t, store.TriggerTypeWebhook, true)
	f.enforce(t)
	if w := f.remove(t, f.runPermission(to)); w.Code != http.StatusNoContent {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body)
	}
	if got, want := f.shares(t), "acme namespace dispatcher "+holder; got != want {
		t.Fatalf("shares = %q, want %q", got, want)
	}
	for _, id := range []string{schedule, webhook} {
		if r := f.refusal(t, id); r != "" {
			t.Errorf("the trigger is refused after the hand-over: %s", r)
		}
	}
	if f.isMember(t, "bob") {
		t.Fatal("bob is still a member")
	}
}

func TestMemberRemovalDeletesTheirShares(t *testing.T) {
	memoryRemovalFixture(t).testDelete(t)

	// The scopes of a deleted cluster stay, and so do the grants on both.
	t.Run("on a cluster that is gone", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		if err := f.ws.DeleteConnector(f.conn, "acme"); err != nil {
			t.Fatal(err)
		}
		if w := f.remove(t, ""); w.Code != http.StatusNoContent || f.shares(t) != "" {
			t.Fatalf("remove bob = %d %s, leaving %q", w.Code, w.Body, f.shares(t))
		}
	})
}

func TestMemberRemovalRefusesWhileAScheduleDependsOnThem(t *testing.T) {
	t.Run("by name on the namespace", func(t *testing.T) { memoryRemovalFixture(t).testRefuse(t) })

	t.Run("by name on the whole cluster", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
		schedule := f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		w := f.remove(t, "")
		b := decodeBlocking(t, w.Body.String())
		if w.Code != http.StatusConflict || !slices.Equal(b.triggerIDs(), []string{schedule}) || b.Blocking[0].ObjectType != "connector" || b.Blocking[0].ObjectID != f.conn {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
		if w := f.remove(t, handOverBody("connector", f.conn, authz.RelationDispatcher, `"userId":"carol"`)); w.Code != http.StatusNoContent {
			t.Fatalf("remove bob with a hand-over = %d %s", w.Code, w.Body)
		}
		if r := f.refusal(t, schedule); r != "" {
			t.Fatalf("the schedule is refused: %s", r)
		}
	})

	// Nobody else holds the role the permission was given to, so it stops counting when bob goes.
	t.Run("as the last holder of a role", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		ctx := context.Background()
		for user, role := range map[string]authz.Role{"alice": auth.RoleAdmin, "bob": auth.RoleOwner} {
			if err := f.as.UpdateMemberRole(ctx, "acme", user, role); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.as.CreateUser(ctx, auth.User{ID: "erin", Email: "erin@test"}); err != nil {
			t.Fatal(err)
		}
		if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: "erin", Role: auth.RoleOwner}); err != nil {
			t.Fatal(err)
		}
		owners := authz.Subject{TeamID: "acme", Role: auth.RoleOwner}
		f.grant(t, "acme namespace", authz.RelationDispatcher, owners)
		schedule := f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		check := do(t, f.s, http.MethodGet, "/api/teams/acme/members/bob/removal", "", f.alice)
		if b := decodeBlocking(t, check.Body.String()); check.Code != http.StatusOK || len(b.Blocking) != 0 {
			t.Fatalf("erin is an owner too, and the list = %d %s", check.Code, check.Body)
		}
		if err := f.as.UpdateMemberRole(ctx, "acme", "erin", auth.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		plan, err := f.s.planRemoval(ctx, "acme", "bob")
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.shares) != 0 || len(plan.blocking) != 1 || plan.blocking[0].Triggers[0].ID != schedule {
			t.Fatalf("shares %+v, blocking %+v", plan.shares, plan.blocking)
		}
		over, err := f.s.checkHandOver(ctx, "acme", plan, []handOverRequest{{ObjectType: "namespace", ObjectID: f.scope.ID, Relation: authz.RelationDispatcher, UserID: "carol"}})
		if err != nil || len(over) != 1 {
			t.Fatalf("handing over what a role gave = %v, %v", over, err)
		}
	})

	// The other trigger types carry a standing permission just the same.
	t.Run("a github trigger", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		id := f.trigger(t, store.TriggerTypeGithub, true)
		f.enforce(t)
		if w := f.remove(t, ""); w.Code != http.StatusConflict || !slices.Equal(decodeBlocking(t, w.Body.String()).triggerIDs(), []string{id}) {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
	})
}

func TestMemberRemovalHandsOver(t *testing.T) {
	t.Run("to a member", func(t *testing.T) { memoryRemovalFixture(t).testHandOver(t, `"userId":"carol"`, "carol") })
	t.Run("to a group", func(t *testing.T) { memoryRemovalFixture(t).testHandOver(t, `"groupId":"g-acme"`, "g-acme") })

	t.Run("a share nothing depends on", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme workflow", authz.RelationRunner, person("bob"))
		f.grant(t, "acme template", "editor", person("bob"))
		f.grant(t, "acme connector", "viewer", person("bob"))
		body := fmt.Sprintf(`{"handOver":[
			{"objectType":"workflow","objectId":%q,"relation":"runner","userId":"carol"},
			{"objectType":"template","objectId":%q,"relation":"editor","groupId":"g-acme"}]}`, f.wf, f.tpl)
		if w := f.remove(t, body); w.Code != http.StatusNoContent {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
		if got, want := f.shares(t), lines("acme workflow runner carol", "acme template editor g-acme"); got != want {
			t.Fatalf("shares =\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("the same entry twice", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme workflow", "editor", person("bob"))
		one := fmt.Sprintf(`{"objectType":"workflow","objectId":%q,"relation":"editor","userId":"carol"}`, f.wf)
		if w := f.remove(t, `{"handOver":[`+one+`,`+one+`]}`); w.Code != http.StatusNoContent {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
		rows, err := f.ws.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionGrantCreate})
		if err != nil || len(rows) != 1 {
			t.Fatalf("%d rows, %v; want 1", len(rows), err)
		}
	})

	t.Run("not to just anybody", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		f.grant(t, "acme workflow", "editor", person("bob"))
		f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		before := f.shares(t)
		good := strings.TrimSuffix(f.runPermission(`"userId":"carol"`), "]}")
		for name, tc := range map[string]struct {
			body string
			code int
		}{
			"somebody in another team": {f.runPermission(`"userId":"dave"`), http.StatusNotFound},
			"another team's group":     {f.runPermission(`"groupId":"g-other"`), http.StatusNotFound},
			"no such group":            {f.runPermission(`"groupId":"nope"`), http.StatusNotFound},
			"the person leaving":       {f.runPermission(`"userId":"bob"`), http.StatusBadRequest},
			"nobody":                   {f.runPermission(`"userId":""`), http.StatusBadRequest},
			"two at once":              {f.runPermission(`"userId":"carol","groupId":"g-acme"`), http.StatusBadRequest},
			"a share they don't hold":  {handOverBody("workflow", f.wf, authz.RelationDeleter, `"userId":"carol"`), http.StatusBadRequest},
			"another team's workflow":  {handOverBody("workflow", f.objects["other workflow"].ID, "editor", `"userId":"carol"`), http.StatusBadRequest},
			"a good one, then a bad one": {good + `,{"objectType":"workflow","objectId":"` + f.wf + `","relation":"editor","userId":"dave"}]}`,
				http.StatusNotFound},
			"not JSON":                    {`{"handOver":`, http.StatusBadRequest},
			"the wrong share handed over": {handOverBody("workflow", f.wf, "editor", `"userId":"carol"`), http.StatusConflict},
		} {
			if w := f.remove(t, tc.body); w.Code != tc.code || !strings.Contains(w.Body.String(), `"error"`) {
				t.Errorf("%s: %d %s, want %d", name, w.Code, w.Body, tc.code)
			}
			if got := f.shares(t); got != before || !f.isMember(t, "bob") {
				t.Fatalf("%s: a refused request changed something: %s", name, got)
			}
		}
	})
}

// lostGrants says yes to every grant and keeps none.
type lostGrants struct{ authz.Checker }

func (lostGrants) Grant(context.Context, authz.Object, string, authz.Subject) error { return nil }

// The permission is looked up again between the hand-over and the first deletion.
func TestMemberRemovalChecksTheHandOverTookHold(t *testing.T) {
	f := memoryRemovalFixture(t)
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	id := f.trigger(t, store.TriggerTypeCron, true)
	f.enforce(t)
	f.s.Authz = lostGrants{f.s.Authz}
	w := f.remove(t, f.runPermission(`"userId":"carol"`))
	if w.Code != http.StatusConflict || !slices.Equal(decodeBlocking(t, w.Body.String()).triggerIDs(), []string{id}) {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body)
	}
	if got := f.shares(t); got != "acme namespace dispatcher bob" || !f.isMember(t, "bob") {
		t.Fatalf("shares = %s", got)
	}
}

func TestMemberRemovalDoesNotBlock(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(t *testing.T, f *removalFixture)
		// allowed is whether the trigger may still fire afterwards.
		allowed bool
	}{
		"another person holds it": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, true)
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("carol"))
			f.enforce(t)
		}, true},
		"another person holds the whole cluster": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, true)
			f.grant(t, "acme connector", authz.RelationDispatcher, person("carol"))
			f.enforce(t)
		}, true},
		"a group holds it": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, true)
			f.grant(t, "acme namespace", authz.RelationDispatcher, group("g-acme"))
			f.enforce(t)
		}, true},
		"a role somebody else has holds it": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, true)
			f.grant(t, "acme namespace", authz.RelationDispatcher, authz.Subject{TeamID: "acme", Role: auth.RoleEditor})
			f.enforce(t)
		}, true},
		"scoping is off": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, true)
		}, true},
		"only a paused schedule": {func(t *testing.T, f *removalFixture) {
			f.trigger(t, store.TriggerTypeCron, false)
			f.trigger(t, store.TriggerTypeWebhook, false)
			f.enforce(t)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := memoryRemovalFixture(t)
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
			tc.setup(t, f)
			if w := f.remove(t, ""); w.Code != http.StatusNoContent {
				t.Fatalf("remove bob = %d %s", w.Code, w.Body)
			}
			if got := f.shares(t); strings.Contains(got, "bob") {
				t.Fatalf("bob still holds %s", got)
			}
			triggers, err := f.ws.ListTriggers("acme")
			if err != nil {
				t.Fatal(err)
			}
			if r := f.refusal(t, triggers[0].ID); (r == "") != tc.allowed {
				t.Fatalf("the trigger is told %q afterwards", r)
			}
		})
	}

	// It can't run today either, so his leaving takes nothing from it.
	t.Run("a schedule nobody permits", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme workflow", "editor", person("bob"))
		f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		if w := f.remove(t, ""); w.Code != http.StatusNoContent {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
	})

	t.Run("sharing is off for the server", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.s.Authz = nil
		check := do(t, f.s, http.MethodGet, "/api/teams/acme/members/bob/removal", "", f.alice)
		if check.Code != http.StatusOK || strings.TrimSpace(check.Body.String()) != `{"shares":[],"blocking":[],"tokens":[]}` {
			t.Fatalf("the list = %d %s", check.Code, check.Body)
		}
		if w := f.remove(t, ""); w.Code != http.StatusNoContent {
			t.Fatalf("remove bob = %d %s", w.Code, w.Body)
		}
	})
}

// faults fails the nth store or checker call a removal makes, and remembers which it was.
type faults struct {
	at, seen int
	hit      string
}

func (f *faults) next(call string) error {
	f.seen++
	if f.seen != f.at {
		return nil
	}
	f.hit = call
	return errors.New("injected: " + call)
}

type faultyChecker struct {
	authz.Checker
	*faults
}

func (c faultyChecker) Grant(ctx context.Context, obj authz.Object, rel string, sub authz.Subject) error {
	if err := c.next("Grant"); err != nil {
		return err
	}
	return c.Checker.Grant(ctx, obj, rel, sub)
}

func (c faultyChecker) Revoke(ctx context.Context, obj authz.Object, rel string, sub authz.Subject) error {
	if err := c.next("Revoke"); err != nil {
		return err
	}
	return c.Checker.Revoke(ctx, obj, rel, sub)
}

func (c faultyChecker) GrantsFor(ctx context.Context, obj authz.Object) ([]authz.Grantee, error) {
	if err := c.next("GrantsFor"); err != nil {
		return nil, err
	}
	return c.Checker.GrantsFor(ctx, obj)
}

type faultyRemovalStore struct {
	*store.Memory
	*faults
}

func (s faultyRemovalStore) RevokeMachines(owner, user string) ([]string, error) {
	if err := s.next("RevokeMachines"); err != nil {
		return nil, err
	}
	return s.Memory.RevokeMachines(owner, user)
}

func (s faultyRemovalStore) ListConnectors(owner string) ([]store.Connector, error) {
	if err := s.next("ListConnectors"); err != nil {
		return nil, err
	}
	return s.Memory.ListConnectors(owner)
}

func (s faultyRemovalStore) ListTriggers(owner string) ([]store.Trigger, error) {
	if err := s.next("ListTriggers"); err != nil {
		return nil, err
	}
	return s.Memory.ListTriggers(owner)
}

func (s faultyRemovalStore) ListDispatchScopes(owner string) ([]store.DispatchScope, error) {
	if err := s.next("ListDispatchScopes"); err != nil {
		return nil, err
	}
	return s.Memory.ListDispatchScopes(owner)
}

func (s faultyRemovalStore) ListOwnerTemplateRefs(ctx context.Context, owner string) ([]store.TemplateRef, error) {
	if err := s.next("ListOwnerTemplateRefs"); err != nil {
		return nil, err
	}
	return s.Memory.ListOwnerTemplateRefs(ctx, owner)
}

func (s faultyRemovalStore) WorkflowNames(ctx context.Context, owner string) (map[string]string, error) {
	if err := s.next("WorkflowNames"); err != nil {
		return nil, err
	}
	return s.Memory.WorkflowNames(ctx, owner)
}

type faultyRemovalAuth struct {
	*auth.MemoryStore
	*faults
}

func (s faultyRemovalAuth) RemoveMemberByOther(ctx context.Context, team, user string) error {
	if err := s.next("RemoveMemberByOther"); err != nil {
		return err
	}
	return s.MemoryStore.RemoveMemberByOther(ctx, team, user)
}

func (s faultyRemovalAuth) GetGroup(ctx context.Context, id string) (auth.Group, error) {
	if err := s.next("GetGroup"); err != nil {
		return auth.Group{}, err
	}
	return s.MemoryStore.GetGroup(ctx, id)
}

func (s faultyRemovalAuth) GetTeam(ctx context.Context, id string) (auth.Team, error) {
	if err := s.next("GetTeam"); err != nil {
		return auth.Team{}, err
	}
	return s.MemoryStore.GetTeam(ctx, id)
}

func (s faultyRemovalAuth) ListMembers(ctx context.Context, id string) ([]auth.TeamMember, error) {
	if err := s.next("ListMembers"); err != nil {
		return nil, err
	}
	return s.MemoryStore.ListMembers(ctx, id)
}

func TestMemberRemovalFailurePartWay(t *testing.T) {
	hit := map[string]int{}
	for at := 1; ; at++ {
		as, mem := auth.NewMemoryStore(), store.NewMemory()
		checker := BuildEmbeddedChecker(as, true, nil)
		f := newRemovalFixture(t, mem, as, checker)
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
		f.grant(t, "acme workflow", "editor", person("bob"))
		f.grant(t, "acme template", "editor", person("bob"))
		if _, _, err := mem.CreateMachine("acme", "bob", "bobs-laptop"); err != nil {
			t.Fatal(err)
		}
		schedule, webhook := f.trigger(t, store.TriggerTypeCron, true), f.trigger(t, store.TriggerTypeWebhook, true)
		f.enforce(t)
		body := fmt.Sprintf(`{"handOver":[
			{"objectType":"namespace","objectId":%q,"relation":"dispatcher","userId":"carol"},
			{"objectType":"workflow","objectId":%q,"relation":"editor","groupId":"g-acme"}]}`, f.scope.ID, f.wf)

		broken := &faults{at: at}
		ws := faultyRemovalStore{mem, broken}
		f.s.Store, f.s.Connectors, f.s.Triggers, f.s.DispatchScopes, f.s.Templates = ws, ws, ws, ws, ws
		f.s.Auth.Store, f.s.Authz = faultyRemovalAuth{as, broken}, faultyChecker{checker, broken}
		w := f.remove(t, body)
		f.s.Store, f.s.Connectors, f.s.Triggers, f.s.DispatchScopes, f.s.Templates = mem, mem, mem, mem, mem
		f.s.Auth.Store, f.s.Authz = as, checker

		for _, id := range []string{schedule, webhook} {
			if r := f.refusal(t, id); r != "" {
				t.Fatalf("call %d (%s): a trigger lost its permission: %s", at, broken.hit, r)
			}
		}
		if w.Code != http.StatusNoContent {
			hit[broken.hit]++
			want := http.StatusInternalServerError
			if broken.hit == "GetTeam" {
				want = http.StatusServiceUnavailable
			}
			if broken.hit == "" || w.Code != want {
				t.Fatalf("call %d (%s) = %d %s", at, broken.hit, w.Code, w.Body)
			}
			if !f.isMember(t, "bob") {
				t.Fatalf("call %d (%s) failed and bob is no longer a member", at, broken.hit)
			}
			// The same request again, and nothing else, finishes it.
			if w := f.remove(t, body); w.Code != http.StatusNoContent {
				t.Fatalf("again after call %d (%s) = %d %s", at, broken.hit, w.Code, w.Body)
			}
		}
		if got, want := f.shares(t), lines("acme namespace dispatcher carol", "acme workflow editor g-acme"); got != want || f.isMember(t, "bob") {
			t.Fatalf("call %d (%s): shares at the end =\n%s\nwant\n%s", at, broken.hit, got, want)
		}
		if machines, _ := mem.ListConnectors("acme"); len(machines) != 1 {
			t.Fatalf("call %d (%s): %d connectors at the end, want only the cluster", at, broken.hit, len(machines))
		}
		// A repeat records nothing twice.
		created, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionScopeGrant})
		if err != nil || len(created) != 1 {
			t.Fatalf("call %d (%s): %d hand-over rows, %v; want 1", at, broken.hit, len(created), err)
		}
		if broken.hit == "" {
			break
		}
	}
	for _, call := range []string{"Grant", "Revoke", "GrantsFor", "RevokeMachines", "RemoveMemberByOther", "ListConnectors", "ListTriggers",
		"ListDispatchScopes", "ListOwnerTemplateRefs", "WorkflowNames", "ListMembers", "GetTeam", "GetGroup"} {
		if hit[call] == 0 {
			t.Errorf("no removal failed at %s: %v", call, hit)
		}
	}
	if hit["Grant"] != 2 || hit["Revoke"] != 4 {
		t.Errorf("failed at %d grants and %d revokes, want each of 2 and 4", hit["Grant"], hit["Revoke"])
	}
}

func TestMemberRemovalAudit(t *testing.T) {
	f := memoryRemovalFixture(t)
	f.grant(t, "acme workflow", "editor", person("bob"))
	f.grant(t, "acme template", "viewer", person("bob"))
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	f.trigger(t, store.TriggerTypeCron, true)
	f.enforce(t)
	body := fmt.Sprintf(`{"handOver":[
		{"objectType":"namespace","objectId":%q,"relation":"dispatcher","userId":"carol"},
		{"objectType":"workflow","objectId":%q,"relation":"editor","groupId":"g-acme"}]}`, f.scope.ID, f.wf)
	if w := f.remove(t, body); w.Code != http.StatusNoContent {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body)
	}

	events, err := f.ws.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range events {
		var d map[string]string
		if err := json.Unmarshal(e.Details, &d); err != nil {
			t.Fatalf("details of %s: %v", e.Action, err)
		}
		if e.Action == auditActionTeamMemberRemove {
			got = append(got, e.Action+" "+d["email"])
			continue
		}
		if d["reason"] != "member_removed" || e.ActorUserID != "alice" || e.Outcome != store.AuditOutcomeSuccess {
			t.Errorf("%s: reason %q, actor %q, outcome %q", e.Action, d["reason"], e.ActorUserID, e.Outcome)
		}
		what := d["objectName"]
		if what == "" {
			what = d["clusterName"] + "/" + d["namespace"]
		}
		got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s %s to %s%s from %s", e.Action, e.ObjectID, what, d["relation"],
			d["granteeEmail"], d["granteeGroupName"], d["fromEmail"])))
	}
	sort.Strings(got)
	want := lines(
		"scope.grant "+f.scope.ID+" cluster-acme/prod dispatcher to carol@test from bob@test",
		"grant.create "+f.wf+" nightly-acme editor to g-acme from bob@test",
		"grant.revoke "+f.wf+" nightly-acme editor to bob@test from",
		"grant.revoke "+f.tpl+" "+f.tpl+" viewer to bob@test from",
		"scope.revoke "+f.scope.ID+" cluster-acme/prod dispatcher to bob@test from",
		"team.member.remove bob@test",
	)
	if strings.Join(got, "\n") != want {
		t.Fatalf("trail =\n%s\nwant\n%s", strings.Join(got, "\n"), want)
	}
	if rows, _ := f.ws.ListAudit(store.AuditFilter{OwnerID: "alice", Limit: 100, Action: auditActionGrantRevoke}); len(rows) != 0 {
		t.Fatalf("%d rows went to alice's own team", len(rows))
	}
}

// publicRemovalFixture is the fixture with the public API on it, and alice's token.
func publicRemovalFixture(t *testing.T) (*removalFixture, *v1Fixture, string) {
	t.Helper()
	f := memoryRemovalFixture(t)
	v := &v1Fixture{srv: f.s, auth: f.as.(*auth.MemoryStore), store: f.ws.(*store.Memory)}
	f.s.Idempotency = v.store
	return f, v, v.mint(t, f.alice.Value, scopeTeamRead, scopeTeamWrite).Token
}

func TestMemberRemovalV1(t *testing.T) {
	f, v, tok := publicRemovalFixture(t)
	const path = "/api/v1/teams/acme/members/bob"
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	f.grant(t, "acme workflow", "editor", person("bob"))
	schedule, webhook := f.trigger(t, store.TriggerTypeCron, true), f.trigger(t, store.TriggerTypeWebhook, true)
	want := lines(schedule, webhook)
	f.enforce(t)
	past, soon := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for _, k := range []auth.APIToken{
		{ID: "k1", TeamID: "acme", Name: "laptop"},
		{ID: "k2", TeamID: "acme", Name: "until later", ExpiresAt: &soon},
		{ID: "k3", TeamID: "acme", Name: "revoked", RevokedAt: &past},
		{ID: "k4", TeamID: "acme", Name: "expired", ExpiresAt: &past},
		{ID: "k5", TeamID: "other", Name: "elsewhere"},
	} {
		k.UserID, k.Kind, k.TokenHash = "bob", auth.APITokenKindPersonal, "hash-"+k.ID
		if _, err := f.as.CreateAPIToken(context.Background(), k); err != nil {
			t.Fatal(err)
		}
	}

	w := v.get(path+"/removal", tok)
	var list struct {
		Shares []struct {
			ObjectType, ObjectID, Name, Relation, ClusterName, Namespace string
		}
		Tokens []struct{ Name string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("the list = %d %s", w.Code, w.Body)
	}
	if got := fmt.Sprint(list.Shares); got != fmt.Sprintf("[{workflow %s nightly-acme editor  } {namespace %s prod dispatcher cluster-acme prod}]", f.wf, f.scope.ID) {
		t.Errorf("shares = %s", got)
	}
	names := []string{}
	for _, k := range list.Tokens {
		names = append(names, k.Name)
	}
	if lines(names...) != lines("laptop", "until later") || strings.Contains(w.Body.String(), "hash") {
		t.Errorf("tokens = %v in %s", names, w.Body)
	}
	if got := strings.Join(decodeBlocking(t, w.Body.String()).triggerIDs(), "\n"); got != want {
		t.Errorf("blocking in the list = %q, want %q", got, want)
	}
	if ui := do(t, f.s, http.MethodGet, "/api/teams/acme/members/bob/removal", "", f.alice); ui.Body.String() != w.Body.String() {
		t.Errorf("the app's list = %s, the API's = %s", ui.Body, w.Body)
	}

	w = v.send(http.MethodDelete, path, tok, "r-1", "")
	if b := decodeBlocking(t, w.Body.String()); w.Code != http.StatusConflict || strings.Join(b.triggerIDs(), "\n") != want || b.Error == "" {
		t.Fatalf("remove bob = %d %s, want 409 naming both", w.Code, w.Body)
	}
	if w := v.send(http.MethodDelete, path, tok, "r-2", `{"handover":[],"extra":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an undeclared field = %d %s, want 400", w.Code, w.Body)
	}
	// The key of the refused call is free again.
	if w := v.send(http.MethodDelete, path, tok, "r-1", f.runPermission(`"userId":"carol"`)); w.Code != http.StatusNoContent {
		t.Fatalf("remove bob with a hand-over = %d %s", w.Code, w.Body)
	}
	if got := f.shares(t); got != "acme namespace dispatcher carol" || f.isMember(t, "bob") {
		t.Fatalf("shares = %s", got)
	}

	// Only those who may remove a member may read the list, and only of a member.
	if w := v.get(path+"/removal", tok); w.Code != http.StatusNotFound {
		t.Errorf("the list for somebody who left = %d %s, want 404", w.Code, w.Body)
	}
	if w := v.send(http.MethodDelete, path, tok, "r-3", ""); w.Code != http.StatusNotFound {
		t.Errorf("removing them again = %d %s, want 404", w.Code, w.Body)
	}
	for user, code := range map[string]int{"carol": http.StatusForbidden, "dave": http.StatusNotFound} {
		sess, err := f.s.Auth.Sessions.Issue(context.Background(), user)
		if err != nil {
			t.Fatal(err)
		}
		c := &http.Cookie{Name: sessionCookie, Value: sess}
		if w := do(t, f.s, http.MethodGet, "/api/teams/acme/members/alice/removal", "", c); w.Code != code {
			t.Errorf("%s reads the list = %d %s, want %d", user, w.Code, w.Body, code)
		}
	}
}

func TestMemberRemovalMCP(t *testing.T) {
	f, v, tok := publicRemovalFixture(t)
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	schedule := f.trigger(t, store.TriggerTypeCron, true)
	f.enforce(t)
	args := func(key string, more map[string]any) map[string]any {
		out := map[string]any{"teamId": "acme", "userId": "bob", mcpIdempotencyArg: key}
		for k, val := range more {
			out[k] = val
		}
		return out
	}

	_, resp := v.callTool(t, tok, "dagweave_get_member_removal", map[string]any{"teamId": "acme", "userId": "bob"})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, schedule) || !strings.Contains(text, f.scope.ID) {
		t.Fatalf("the list = %s", text)
	}
	_, resp = v.callTool(t, tok, "dagweave_remove_member", args("m-1", nil))
	text, isErr := toolText(t, resp)
	if !isErr || !strings.Contains(text, "bob@test") {
		t.Fatalf("remove bob = %s, want a refusal", text)
	}
	// Everything the next call needs is in the refusal.
	for _, part := range []string{schedule, `"objectType":"namespace"`, `"objectId":"` + f.scope.ID + `"`, `"relation":"dispatcher"`} {
		if !strings.Contains(text, part) {
			t.Errorf("the refusal leaves out %s: %s", part, text)
		}
	}
	for name, bad := range map[string]any{"a string": "carol", "a list of strings": []any{"carol"},
		"a list with a number in it": []any{map[string]any{"objectType": "namespace", "userId": 3}}} {
		_, resp = v.callTool(t, tok, "dagweave_remove_member", args("m-2", map[string]any{"handOver": bad}))
		if text, isErr := toolText(t, resp); !isErr || !strings.Contains(text, "handOver") {
			t.Errorf("handOver as %s = %s, want it refused by name", name, text)
		}
	}
	_, resp = v.callTool(t, tok, "dagweave_remove_member", args("m-3", map[string]any{"handOver": []any{
		map[string]any{"objectType": "namespace", "objectId": f.scope.ID, "relation": "dispatcher", "userId": "carol"}}}))
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("remove bob with a hand-over = %s", text)
	}
	if got := f.shares(t); got != "acme namespace dispatcher carol" || f.isMember(t, "bob") || f.refusal(t, schedule) != "" {
		t.Fatalf("shares = %s", got)
	}
}

// A scope is a cluster, an Argo instance and a namespace, so the instance is what tells
// two permissions apart when the other two match.
func TestMemberRemovalTellsInstancesApart(t *testing.T) {
	f := memoryRemovalFixture(t)
	second, err := f.ws.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: f.conn, ArgoInstanceID: "inst-2", Namespace: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	f.objects["acme second namespace"] = authz.Object{Type: "namespace", ID: second.ID}
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	f.grant(t, "acme second namespace", authz.RelationDispatcher, person("bob"))
	f.trigger(t, store.TriggerTypeCron, true)
	if _, err := f.ws.CreateTrigger(store.Trigger{OwnerID: "acme", WorkflowID: f.wf, ConnectorID: f.conn, ArgoInstanceID: "inst-2",
		Namespace: "prod", Type: store.TriggerTypeCron, CronSpec: "* * * * *", Enabled: true, DispatchScopeID: second.ID}); err != nil {
		t.Fatal(err)
	}
	f.enforce(t)

	type place struct{ ClusterName, Namespace, ArgoInstanceID string }
	var list struct{ Shares, Blocking []place }
	w := do(t, f.s, http.MethodGet, "/api/teams/acme/members/bob/removal", "", f.alice)
	if err := json.Unmarshal(w.Body.Bytes(), &list); w.Code != http.StatusOK || err != nil {
		t.Fatalf("list = %d %s, %v", w.Code, w.Body, err)
	}
	want := []place{{"cluster-acme", "prod", "inst-1"}, {"cluster-acme", "prod", "inst-2"}}
	// Shares come in instance order. Blocking follows the scopes, so it is sorted here.
	slices.SortFunc(list.Blocking, func(a, b place) int { return strings.Compare(a.ArgoInstanceID, b.ArgoInstanceID) })
	for name, got := range map[string][]place{"shares": list.Shares, "blocking": list.Blocking} {
		if !slices.Equal(got, want) {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	refused := f.remove(t, "")
	msg := decodeBlocking(t, refused.Body.String()).Error
	for _, id := range []string{"inst-1", "inst-2"} {
		if !strings.Contains(msg, fmt.Sprintf("Argo instance %q", id)) {
			t.Errorf("refusal %d does not name %s: %s", refused.Code, id, msg)
		}
	}
}

// Two permissions can differ only by Argo instance, so the trail records it.
func TestMemberRemovalAuditNamesTheInstance(t *testing.T) {
	f := memoryRemovalFixture(t)
	scope := func(instance string) string {
		sc, err := f.ws.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: f.conn, ArgoInstanceID: instance, Namespace: "prod"})
		if err != nil {
			t.Fatal(err)
		}
		f.objects["acme namespace "+instance] = authz.Object{Type: "namespace", ID: sc.ID}
		return sc.ID
	}
	second, none := scope("inst-2"), scope("")
	for _, on := range []string{"acme namespace", "acme namespace inst-2", "acme namespace "} {
		f.grant(t, on, authz.RelationDispatcher, person("bob"))
	}
	handOver := fmt.Sprintf(`{"handOver":[
		{"objectType":"namespace","objectId":%q,"relation":"dispatcher","userId":"carol"},
		{"objectType":"namespace","objectId":%q,"relation":"dispatcher","userId":"carol"}]}`, f.scope.ID, second)
	if w := f.remove(t, handOver); w.Code != http.StatusNoContent {
		t.Fatalf("remove bob = %d %s", w.Code, w.Body)
	}
	// dave is not on acme, so this one is waiting to be handed over.
	f.grant(t, "acme namespace inst-2", authz.RelationDispatcher, person("dave"))
	if w := f.giveOn(t, waitingBody(second, "dave", `"userId":"alice"`)); w.Code != http.StatusNoContent {
		t.Fatalf("hand over dave's = %d %s", w.Code, w.Body)
	}

	events, err := f.ws.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range events {
		if e.Action != auditActionScopeGrant && e.Action != auditActionScopeRevoke {
			continue
		}
		var d map[string]string
		if err := json.Unmarshal(e.Details, &d); err != nil {
			t.Fatalf("details of %s: %v", e.Action, err)
		}
		instance, ok := d["argoInstanceId"]
		if !ok {
			instance = "no instance"
		}
		got = append(got, fmt.Sprintf("%s %s %s %s", e.Action, e.ObjectID, d["granteeEmail"], instance))
	}
	sort.Strings(got)
	want := lines(
		"scope.grant "+f.scope.ID+" carol@test inst-1",
		"scope.grant "+second+" carol@test inst-2",
		"scope.grant "+second+" alice@test inst-2",
		"scope.revoke "+f.scope.ID+" bob@test inst-1",
		"scope.revoke "+second+" bob@test inst-2",
		"scope.revoke "+second+" dave@test inst-2",
		"scope.revoke "+none+" bob@test no instance",
	)
	if strings.Join(got, "\n") != want {
		t.Fatalf("trail =\n%s\nwant\n%s", strings.Join(got, "\n"), want)
	}
}

// The group's delete dialog names what goes with it, so the read is held to the same people as the removal list.
func TestGroupAccess(t *testing.T) {
	f := memoryRemovalFixture(t)
	ctx := context.Background()
	group := authz.Subject{GroupID: "g-acme"}
	f.grant(t, "acme workflow", "editor", group)
	f.grant(t, "acme namespace", authz.RelationDispatcher, group)
	f.grant(t, "acme template", "viewer", person("bob"))

	const path = "/api/teams/acme/groups/g-acme/access"
	w := do(t, f.s, http.MethodGet, path, "", f.alice)
	var got struct {
		Shares []memberShare `json:"shares"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != http.StatusOK || err != nil {
		t.Fatalf("admin reads = %d %s", w.Code, w.Body)
	}
	lines := []string{}
	for _, s := range got.Shares {
		lines = append(lines, s.ObjectType+" "+s.Relation+" "+s.Name+" "+s.ClusterName)
	}
	if want := []string{"workflow editor nightly-acme ", "namespace dispatcher prod cluster-acme"}; !slices.Equal(lines, want) {
		t.Fatalf("shares = %q, want %q", lines, want)
	}

	// A group of another team is not there to be read through this one.
	if w := do(t, f.s, http.MethodGet, "/api/teams/acme/groups/g-other/access", "", f.alice); w.Code != http.StatusNotFound {
		t.Errorf("another team's group = %d %s, want 404", w.Code, w.Body)
	}
	for _, u := range []string{"erin", "zed"} {
		if err := f.as.CreateUser(ctx, auth.User{ID: u, Email: u + "@test"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []auth.TeamMember{{TeamID: "acme", UserID: "erin", Role: auth.RoleViewer}, {TeamID: "other", UserID: "zed", Role: auth.RoleAdmin}} {
		if err := f.as.AddMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for user, code := range map[string]int{"carol": http.StatusForbidden, "erin": http.StatusForbidden, "zed": http.StatusNotFound} {
		sess, err := f.s.Auth.Sessions.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		c := &http.Cookie{Name: sessionCookie, Value: sess}
		if w := do(t, f.s, http.MethodGet, path, "", c); w.Code != code {
			t.Errorf("%s reads the group's access = %d %s, want %d", user, w.Code, w.Body, code)
		}
	}
}
