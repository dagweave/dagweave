// Cleaning up shares with no admin there: a group sync takes somebody off the team, or
// they left before a removal cleaned up after them. What is left waits to be handed over.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const waitingPath = "/api/teams/acme/waiting-permissions"

type waitingRow struct {
	ScopeID, UserID, Email, ClusterName, ArgoInstanceID, Namespace string

	Triggers []struct{ ID, Type, WorkflowID, WorkflowName string }
}

func (f *removalFixture) waiting(t *testing.T) []waitingRow {
	t.Helper()
	w := do(t, f.s, http.MethodGet, waitingPath, "", f.alice)
	var out []waitingRow
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("the waiting list = %d %s", w.Code, w.Body)
	}
	return out
}

// waitingBody hands the run permission on scope, held by from, over; to is as in handOverBody.
func waitingBody(scope, from, to string) string {
	return fmt.Sprintf(`{"scopeId":%q,"fromUserId":%q,%s}`, scope, from, to)
}

func (f *removalFixture) giveOn(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, f.s, http.MethodPost, waitingPath+"/hand-over", body, f.alice)
}

// trail is what acme's trail says happened to shares, oldest first.
func (f *removalFixture) trail(t *testing.T) []string {
	t.Helper()
	events, err := f.ws.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range slices.Backward(events) {
		if !strings.HasPrefix(e.Action, "scope.") && !strings.HasPrefix(e.Action, "grant.") {
			continue
		}
		var d map[string]string
		if err := json.Unmarshal(e.Details, &d); err != nil {
			t.Fatalf("details of %s: %v", e.Action, err)
		}
		what := d["objectName"]
		if what == "" {
			what = d["clusterName"] + "/" + d["namespace"]
		}
		row := fmt.Sprintf("%s %s %s %s%s %s", e.Action, what, d["relation"], d["granteeEmail"], d["granteeGroupName"], d["reason"])
		for _, extra := range []string{d["source"], d["fromEmail"], e.ActorUserID} {
			if extra != "" {
				row += " " + extra
			}
		}
		out = append(out, row)
	}
	return out
}

// leave takes somebody off acme the way it went before a removal cleaned up.
func (f *removalFixture) leave(t *testing.T, user string) {
	t.Helper()
	if err := f.as.RemoveMember(context.Background(), "acme", user); err != nil {
		t.Fatalf("remove %s: %v", user, err)
	}
}

// waitingBob is bob gone, with the run permission a schedule needs still his.
func waitingBob(t *testing.T) (*removalFixture, string) {
	t.Helper()
	f := memoryRemovalFixture(t)
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
	schedule := f.trigger(t, store.TriggerTypeCron, true)
	f.enforce(t)
	f.leave(t, "bob")
	return f, schedule
}

// syncedRemovalFixture has acme's roster owned by an enforced directory connection.
func syncedRemovalFixture(t *testing.T, provider string) *removalFixture {
	t.Helper()
	f := memoryRemovalFixture(t)
	as, ctx := f.as.(*auth.MemoryStore), context.Background()
	if err := as.UpdateMemberRole(ctx, "acme", "alice", auth.RoleOwner); err != nil {
		t.Fatal(err)
	}
	createMappedGroupAs(t, f.s, "alice", "acme", "Platform", "platform", auth.RoleEditor.String())
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test", Provider: provider, AdminSubject: "admin@test"}); err != nil {
		t.Fatal(err)
	}
	if err := as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatal(err)
	}
	return f
}

// recheck returns a call that runs the request-path sync for bob, due every time, with
// a directory that has him in no group.
func (f *removalFixture) recheck(t *testing.T) func() {
	t.Helper()
	token, err := f.s.Auth.Sessions.Issue(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	f.s.Directory = &countingDirectory{}
	return func() {
		t.Helper()
		if err := f.as.(*auth.MemoryStore).TouchSessionGroups(context.Background(), auth.HashToken(token), time.Now().Add(-2*ssoGroupRecheck)); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		f.s.syncSSOGroups(r, "acme")
	}
}

func TestGroupSyncRemovalCleansUpShares(t *testing.T) {
	bob := auth.User{ID: "bob", Email: "bob@test"}
	signIn := func() *http.Request { return httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil) }
	for _, tc := range []struct {
		name, provider string
		sync           func(t *testing.T, f *removalFixture)
	}{
		{"recheck", auth.ProviderGoogle, func(t *testing.T, f *removalFixture) { f.recheck(t)() }},
		{"oidc", auth.ProviderOIDC, func(_ *testing.T, f *removalFixture) { f.s.syncOIDCGroups(signIn(), auth.ProviderOIDC, bob, nil) }},
		{"github", auth.ProviderGitHub, func(t *testing.T, f *removalFixture) {
			c, err := f.as.(*auth.MemoryStore).SSOConnectionByTeam(context.Background(), "acme")
			if err != nil {
				t.Fatal(err)
			}
			f.s.syncSSOTeams(signIn(), bob, c, claimGroups(nil), c.HDDomain)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := syncedRemovalFixture(t, tc.provider)
			f.grant(t, "acme workflow", "editor", person("bob"))
			f.grant(t, "acme template", "viewer", person("bob"))
			f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
			f.grant(t, "acme workflow", "editor", person("carol"))
			f.grant(t, "other template", "viewer", person("bob"))
			schedule, webhook := f.trigger(t, store.TriggerTypeCron, true), f.trigger(t, store.TriggerTypeWebhook, true)
			f.enforce(t)
			runs := func(when string) {
				t.Helper()
				for _, id := range []string{schedule, webhook} {
					if r := f.refusal(t, id); r != "" {
						t.Fatalf("%s a trigger is refused: %s", when, r)
					}
				}
			}

			tc.sync(t, f)

			if f.isMember(t, "bob") {
				t.Fatal("bob is still a member")
			}
			rest := []string{"acme workflow editor carol", "other template viewer bob"}
			if got, want := f.shares(t), lines(append(rest, "acme namespace dispatcher bob")...); got != want {
				t.Fatalf("shares after the sync =\n%s\nwant\n%s", got, want)
			}
			runs("after the sync")
			list := f.waiting(t)
			if len(list) != 1 || len(list[0].Triggers) != 2 {
				t.Fatalf("waiting = %+v", list)
			}
			p := list[0]
			if p.ScopeID != f.scope.ID || p.UserID != "bob" || p.Email != "bob@test" || p.ClusterName != "cluster-acme" || p.Namespace != "prod" ||
				p.Triggers[0].WorkflowName != "nightly-acme" || lines(p.Triggers[0].ID, p.Triggers[1].ID) != lines(schedule, webhook) {
				t.Fatalf("waiting = %+v", p)
			}

			if w := f.giveOn(t, waitingBody(p.ScopeID, p.UserID, `"userId":"carol"`)); w.Code != http.StatusNoContent {
				t.Fatalf("hand over = %d %s", w.Code, w.Body)
			}
			if got, want := f.shares(t), lines(append(rest, "acme namespace dispatcher carol")...); got != want {
				t.Fatalf("shares after the hand-over =\n%s\nwant\n%s", got, want)
			}
			runs("after the hand-over")
			if list := f.waiting(t); len(list) != 0 {
				t.Fatalf("still waiting: %+v", list)
			}
			got, want := strings.Join(f.trail(t), "\n"), strings.Join([]string{
				"grant.revoke nightly-acme editor bob@test member_removed group_sync",
				"grant.revoke " + f.tpl + " viewer bob@test member_removed group_sync",
				"scope.revoke cluster-acme/ dispatcher bob@test member_removed group_sync",
				"scope.keep cluster-acme/prod dispatcher bob@test needed_by_trigger group_sync",
				"scope.grant cluster-acme/prod dispatcher carol@test waiting_permission_handed_over bob@test alice",
				"scope.revoke cluster-acme/prod dispatcher bob@test waiting_permission_handed_over alice",
			}, "\n")
			if got != want {
				t.Fatalf("trail =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Every call the removal makes fails once in turn. Whichever it was, bob is still a member
// with the schedule permitted, and the next sync finishes with one row for each change.
func TestGroupSyncRemovalRetriesCleanUp(t *testing.T) {
	hit := map[string]int{}
	for at := 1; ; at++ {
		f := syncedRemovalFixture(t, auth.ProviderGoogle)
		f.grant(t, "acme workflow", "editor", person("bob"))
		f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		schedule := f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		sync := f.recheck(t)

		calls := &faults{at: at}
		ms := faultyRemovalStore{f.ws.(*store.Memory), calls}
		f.s.Store, f.s.Templates, f.s.Connectors, f.s.Triggers, f.s.DispatchScopes = ms, ms, ms, ms, ms
		f.s.Authz = faultyChecker{f.s.Authz, calls}
		sync()
		calls.at = 0
		if r := f.refusal(t, schedule); r != "" {
			t.Fatalf("after %s failed the schedule is refused: %s", calls.hit, r)
		}
		if calls.hit == "" {
			break
		}
		hit[calls.hit]++
		if !f.isMember(t, "bob") {
			t.Fatalf("bob was removed though %s failed", calls.hit)
		}

		sync()
		if got := f.shares(t); f.isMember(t, "bob") || got != "acme namespace dispatcher bob" {
			t.Fatalf("after %s failed once, the next sync left member=%v and\n%s", calls.hit, f.isMember(t, "bob"), got)
		}
		if got := f.trail(t); len(got) != 3 {
			t.Fatalf("after %s failed once the trail has\n%s", calls.hit, strings.Join(got, "\n"))
		}
	}
	if hit["Revoke"] != 2 || hit["GrantsFor"] == 0 || hit["ListTriggers"] == 0 || hit["RevokeMachines"] != 1 {
		t.Errorf("failed at %v", hit)
	}
}

// inOrder fails the test when a grant is deleted before another run permission stands beside it.
type inOrder struct {
	authz.Checker
	t *testing.T
}

func (c inOrder) Revoke(ctx context.Context, obj authz.Object, rel string, sub authz.Subject) error {
	if held, err := c.GrantsFor(ctx, obj); err != nil || len(held) != 2 {
		c.t.Errorf("deleted with %v held: %v", held, err)
	}
	return c.Checker.Revoke(ctx, obj, rel, sub)
}

// Two permissions that differ only by Argo instance have to read differently.
func TestWaitingPermissionsTellInstancesApart(t *testing.T) {
	ctx := context.Background()
	f := memoryRemovalFixture(t)
	second, err := f.ws.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: f.conn, ArgoInstanceID: "inst-2", Namespace: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	for _, sc := range []store.DispatchScope{f.scope, second} {
		if err := f.s.Authz.Grant(ctx, dispatchGrantObject(sc), authz.RelationDispatcher, authz.Subject{UserID: "bob"}); err != nil {
			t.Fatal(err)
		}
	}
	f.enforce(t)
	f.leave(t, "bob")

	list := f.waiting(t)
	var instances []string
	for _, p := range list {
		if p.ClusterName != list[0].ClusterName || p.Namespace != "prod" {
			t.Fatalf("waiting = %+v", list)
		}
		instances = append(instances, p.ArgoInstanceID)
	}
	slices.Sort(instances)
	if !slices.Equal(instances, []string{"inst-1", "inst-2"}) {
		t.Fatalf("instances = %q in %+v", instances, list)
	}
}

func TestWaitingPermissionHandOver(t *testing.T) {
	ctx := context.Background()
	t.Run("rejoining first", func(t *testing.T) {
		f, _ := waitingBob(t)
		if list := f.waiting(t); len(list) != 1 {
			t.Fatalf("waiting = %+v", list)
		}
		if err := f.as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: "bob", Role: auth.RoleViewer}); err != nil {
			t.Fatal(err)
		}
		if list := f.waiting(t); len(list) != 0 {
			t.Fatalf("waiting after bob came back = %+v", list)
		}
		if w := f.giveOn(t, waitingBody(f.scope.ID, "bob", `"userId":"carol"`)); w.Code != http.StatusConflict {
			t.Fatalf("taking a member's permission = %d %s, want 409", w.Code, w.Body)
		}
		if got := f.shares(t); got != "acme namespace dispatcher bob" {
			t.Fatalf("shares = %s", got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		f, _ := waitingBob(t)
		scopes, err := f.ws.ListDispatchScopes("other")
		if err != nil || len(scopes) != 1 {
			t.Fatalf("other's scopes = %v, %v", scopes, err)
		}
		carol := `"userId":"carol"`
		for name, tc := range map[string]struct {
			body string
			code int
		}{
			"to somebody on another team":   {waitingBody(f.scope.ID, "bob", `"userId":"dave"`), http.StatusNotFound},
			"to another team's group":       {waitingBody(f.scope.ID, "bob", `"groupId":"g-other"`), http.StatusNotFound},
			"to an unknown group":           {waitingBody(f.scope.ID, "bob", `"groupId":"nope"`), http.StatusNotFound},
			"to the person who left":        {waitingBody(f.scope.ID, "bob", `"userId":"bob"`), http.StatusNotFound},
			"to nobody":                     {waitingBody(f.scope.ID, "bob", `"userId":""`), http.StatusBadRequest},
			"to a member and a group":       {waitingBody(f.scope.ID, "bob", carol+`,"groupId":"g-acme"`), http.StatusBadRequest},
			"from nobody":                   {waitingBody(f.scope.ID, "", carol), http.StatusBadRequest},
			"no scope":                      {waitingBody("", "bob", carol), http.StatusBadRequest},
			"an unknown scope":              {waitingBody("nope", "bob", carol), http.StatusNotFound},
			"another team's scope":          {waitingBody(scopes[0].ID, "bob", carol), http.StatusNotFound},
			"from somebody without one":     {waitingBody(f.scope.ID, "dave", carol), http.StatusNotFound},
			"something that isn't a object": {`[]`, http.StatusBadRequest},
		} {
			if w := f.giveOn(t, tc.body); w.Code != tc.code {
				t.Errorf("%s = %d %s, want %d", name, w.Code, w.Body, tc.code)
			}
		}
		for user, code := range map[string]int{"carol": http.StatusForbidden, "dave": http.StatusNotFound} {
			sess, err := f.s.Auth.Sessions.Issue(ctx, user)
			if err != nil {
				t.Fatal(err)
			}
			c := &http.Cookie{Name: sessionCookie, Value: sess}
			if w := do(t, f.s, http.MethodGet, waitingPath, "", c); w.Code != code {
				t.Errorf("%s reads the list = %d %s, want %d", user, w.Code, w.Body, code)
			}
			if w := do(t, f.s, http.MethodPost, waitingPath+"/hand-over", waitingBody(f.scope.ID, "bob", carol), c); w.Code != code {
				t.Errorf("%s hands over = %d %s, want %d", user, w.Code, w.Body, code)
			}
		}
		if got := f.shares(t); got != "acme namespace dispatcher bob" {
			t.Fatalf("a refused hand-over left %s", got)
		}
	})

	t.Run("the old one goes last", func(t *testing.T) {
		f, schedule := waitingBob(t)
		f.s.Authz = inOrder{f.s.Authz, t}
		if w := f.giveOn(t, waitingBody(f.scope.ID, "bob", `"groupId":"g-acme"`)); w.Code != http.StatusNoContent {
			t.Fatalf("hand over = %d %s", w.Code, w.Body)
		}
		if got := f.shares(t); got != "acme namespace dispatcher g-acme" || f.refusal(t, schedule) != "" {
			t.Fatalf("shares = %s, refusal %q", got, f.refusal(t, schedule))
		}
	})

	t.Run("a retry finishes it", func(t *testing.T) {
		hit := map[string]int{}
		for at := 1; ; at++ {
			f, schedule := waitingBob(t)
			body := waitingBody(f.scope.ID, "bob", `"userId":"carol"`)
			calls := &faults{at: at}
			f.s.Authz = faultyChecker{f.s.Authz, calls}
			w := f.giveOn(t, body)
			calls.at = 0
			if r := f.refusal(t, schedule); r != "" {
				t.Fatalf("after %s failed the schedule is refused: %s", calls.hit, r)
			}
			if calls.hit != "" {
				hit[calls.hit]++
				if w.Code != http.StatusInternalServerError {
					t.Fatalf("after %s failed the answer is %d %s", calls.hit, w.Code, w.Body)
				}
			}
			// Again after a success too, for a client that lost the answer.
			if w := f.giveOn(t, body); w.Code != http.StatusNoContent {
				t.Fatalf("after %q failed the retry = %d %s", calls.hit, w.Code, w.Body)
			}
			if got := f.shares(t); got != "acme namespace dispatcher carol" {
				t.Fatalf("after %q failed the retry left\n%s", calls.hit, got)
			}
			if got := f.trail(t); len(got) != 2 {
				t.Fatalf("after %q failed the trail has\n%s", calls.hit, strings.Join(got, "\n"))
			}
			if calls.hit == "" {
				break
			}
		}
		if hit["Grant"] != 1 || hit["Revoke"] != 1 {
			t.Errorf("failed at %v", hit)
		}
	})

	t.Run("a whole cluster", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		whole, err := f.ws.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: f.conn})
		if err != nil {
			t.Fatal(err)
		}
		f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
		// Only a run permission waits.
		f.grant(t, "acme connector", "viewer", person("bob"))
		schedule := f.trigger(t, store.TriggerTypeCron, true)
		f.trigger(t, store.TriggerTypeWebhook, false)
		f.enforce(t)
		f.leave(t, "bob")
		list := f.waiting(t)
		if len(list) != 1 || list[0].ScopeID != whole.ID || list[0].ClusterName != "cluster-acme" || list[0].Namespace != "" ||
			len(list[0].Triggers) != 1 || list[0].Triggers[0].ID != schedule {
			t.Fatalf("waiting = %+v", list)
		}
		if w := f.giveOn(t, waitingBody(whole.ID, "bob", `"userId":"carol"`)); w.Code != http.StatusNoContent {
			t.Fatalf("hand over = %d %s", w.Code, w.Body)
		}
		if got := f.shares(t); got != lines("acme connector dispatcher carol", "acme connector viewer bob") || f.refusal(t, schedule) != "" {
			t.Fatalf("shares = %s, refusal %q", got, f.refusal(t, schedule))
		}
	})

	t.Run("nothing depends on it", func(t *testing.T) {
		f, _ := waitingBob(t)
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("carol"))
		w := do(t, f.s, http.MethodGet, waitingPath, "", f.alice)
		if list := f.waiting(t); len(list) != 1 || list[0].UserID != "bob" || !strings.Contains(w.Body.String(), `"triggers":[]`) {
			t.Fatalf("waiting = %s", w.Body)
		}
	})

	t.Run("public API and tools", func(t *testing.T) {
		f, v, tok := publicRemovalFixture(t)
		f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
		schedule := f.trigger(t, store.TriggerTypeCron, true)
		f.enforce(t)
		f.leave(t, "bob")

		_, resp := v.callTool(t, tok, "dagweave_list_waiting_permissions", map[string]any{"teamId": "acme"})
		if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, schedule) || !strings.Contains(text, f.scope.ID) {
			t.Fatalf("the list = %s", text)
		}
		path := "/api/v1/teams/acme/waiting-permissions/hand-over"
		if w := v.send(http.MethodPost, path, tok, "w-1", waitingBody(f.scope.ID, "bob", `"userId":"carol","extra":1`)); w.Code != http.StatusBadRequest {
			t.Fatalf("an undeclared field = %d %s, want 400", w.Code, w.Body)
		}
		if w := v.send(http.MethodPost, path, tok, "w-2", waitingBody(f.scope.ID, "bob", `"userId":"carol"`)); w.Code != http.StatusNoContent {
			t.Fatalf("hand over = %d %s", w.Code, w.Body)
		}
		f.leave(t, "carol")
		_, resp = v.callTool(t, tok, "dagweave_hand_over_waiting_permission", map[string]any{
			"teamId": "acme", "scopeId": f.scope.ID, "fromUserId": "carol", "groupId": "g-acme", mcpIdempotencyArg: "w-3"})
		if text, isErr := toolText(t, resp); isErr {
			t.Fatalf("hand over = %s", text)
		}
		if got := f.shares(t); got != "acme namespace dispatcher g-acme" || f.refusal(t, schedule) != "" {
			t.Fatalf("shares = %s, refusal %q", got, f.refusal(t, schedule))
		}
	})
}

// testUpgrade cleans up after bob and erin, who left acme, on replicas servers at once.
// Either's run permission in prod would do, and so would bob's on the whole cluster.
func (f *removalFixture) testUpgrade(t *testing.T, replicas int) {
	t.Helper()
	ctx := context.Background()
	if err := f.as.CreateUser(ctx, auth.User{ID: "erin", Email: "erin@test"}); err != nil {
		t.Fatal(err)
	}
	dev, err := f.ws.EnsureDispatchScope(store.DispatchScope{OwnerID: "acme", ConnectorID: f.conn, ArgoInstanceID: "inst-1", Namespace: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	f.objects["acme dev"] = authz.Object{Type: "namespace", ID: dev.ID}
	f.seedEveryShare(t)
	// The group would make prod's schedule need nobody.
	if err := f.s.Authz.Revoke(ctx, f.objects["acme namespace"], authz.RelationDispatcher, group("g-acme")); err != nil {
		t.Fatal(err)
	}
	f.grant(t, "acme namespace", authz.RelationDispatcher, person("erin"))
	f.grant(t, "acme workflow", "viewer", person("erin"))
	f.grant(t, "acme dev", authz.RelationDispatcher, person("bob"))
	f.grant(t, "acme dev", authz.RelationDispatcher, authz.Subject{TeamID: "acme", Role: authz.RoleEditor})
	schedule := f.trigger(t, store.TriggerTypeCron, true)
	if _, err := f.ws.CreateTrigger(store.Trigger{OwnerID: "acme", WorkflowID: f.wf, ConnectorID: f.conn, ArgoInstanceID: "inst-1", Namespace: "dev",
		Type: store.TriggerTypeWebhook, Enabled: true, DispatchScopeID: dev.ID}); err != nil {
		t.Fatal(err)
	}
	f.enforce(t)
	f.leave(t, "bob")

	start := func() {
		var wg sync.WaitGroup
		for range replicas {
			wg.Go(func() { f.s.CleanUpShares(ctx) })
		}
		wg.Wait()
	}
	start()
	list := f.waiting(t)
	if len(list) != 1 || list[0].ScopeID != f.scope.ID || len(list[0].Triggers) != 1 || list[0].Triggers[0].ID != schedule {
		t.Fatalf("waiting = %+v, want one of prod's", list)
	}
	want := lines("acme namespace dispatcher "+list[0].UserID, "acme workflow editor carol", "acme template viewer g-acme", "acme dev dispatcher editor",
		"other workflow editor bob", "other template editor bob", "other connector viewer bob", "other namespace dispatcher bob")
	if got := f.shares(t); got != want {
		t.Fatalf("shares after the clean-up =\n%s\nwant\n%s", got, want)
	}
	if r := f.refusal(t, schedule); r != "" {
		t.Fatalf("the schedule is refused: %s", r)
	}
	trail := f.trail(t)
	count := map[string]int{}
	for _, row := range trail {
		action, _, _ := strings.Cut(row, " ")
		count[action]++
		if !strings.Contains(row, "@test "+map[bool]string{true: reasonNeededByTrigger, false: reasonNotAMember}[action == auditActionScopeKeep]) {
			t.Errorf("row %q leaves out who or why", row)
		}
	}
	// Bob's ten viewer, editor, runner and deleter shares, and erin's one.
	if count[auditActionGrantRevoke] != 11 || count[auditActionScopeRevoke] != 3 || count[auditActionScopeKeep] != 1 || len(trail) != 15 {
		t.Fatalf("trail =\n%s", strings.Join(trail, "\n"))
	}

	start()
	if got := f.shares(t); got != want {
		t.Fatalf("shares after the second run =\n%s\nwant\n%s", got, want)
	}
	if got := f.trail(t); len(got) != len(trail) {
		t.Fatalf("the second run wrote more:\n%s", strings.Join(got[len(trail):], "\n"))
	}
}

// staleRoster still lists nobody but alice, as if everybody else joined a moment ago.
type staleRoster struct {
	*auth.MemoryStore
	err   error
	empty bool
}

func (s staleRoster) ListMembers(ctx context.Context, team string) ([]auth.TeamMember, error) {
	if team != "acme" {
		return s.MemoryStore.ListMembers(ctx, team)
	}
	if s.err != nil || s.empty {
		return nil, s.err
	}
	return []auth.TeamMember{{TeamID: team, UserID: "alice", Role: auth.RoleAdmin}}, nil
}

func (s staleRoster) GetMembership(ctx context.Context, team, user string) (auth.TeamMember, error) {
	if s.empty && team == "acme" {
		return auth.TeamMember{}, auth.ErrMemberNotFound
	}
	return s.MemoryStore.GetMembership(ctx, team, user)
}

// oneAtATime fails the test when a grant changes outside the lock every clean-up shares.
type oneAtATime struct {
	authz.Checker
	*store.Memory
	t             *testing.T
	held, changes *int
}

func (o oneAtATime) WithTemplateShareLock(ctx context.Context, fn func()) error {
	*o.held++
	defer func() { *o.held-- }()
	return o.Memory.WithTemplateShareLock(ctx, fn)
}

func (o oneAtATime) changed() {
	*o.changes++
	if *o.held != 1 {
		o.t.Errorf("a grant changed with the lock held %d times", *o.held)
	}
}

func (o oneAtATime) Grant(ctx context.Context, obj authz.Object, rel string, sub authz.Subject) error {
	o.changed()
	return o.Checker.Grant(ctx, obj, rel, sub)
}

func (o oneAtATime) Revoke(ctx context.Context, obj authz.Object, rel string, sub authz.Subject) error {
	o.changed()
	return o.Checker.Revoke(ctx, obj, rel, sub)
}

// afterAnother runs another server's whole clean-up while the first waits for the lock.
type afterAnother struct {
	*store.Memory
	another *func()
}

func (a afterAnother) WithTemplateShareLock(ctx context.Context, fn func()) error {
	if run := *a.another; run != nil {
		*a.another = nil
		run()
	}
	return a.Memory.WithTemplateShareLock(ctx, fn)
}

func TestUpgradeCleanUp(t *testing.T) {
	ctx := context.Background()
	t.Run("twice", func(t *testing.T) { memoryRemovalFixture(t).testUpgrade(t, 1) })

	t.Run("another server got there first", func(t *testing.T) {
		f, _ := waitingBob(t)
		f.grant(t, "acme workflow", "editor", person("bob"))
		another := func() { f.s.CleanUpShares(ctx) }
		f.s.Templates = afterAnother{f.ws.(*store.Memory), &another}
		f.s.CleanUpShares(ctx)
		if got := f.trail(t); len(got) != 2 || f.shares(t) != "acme namespace dispatcher bob" {
			t.Fatalf("shares = %s, trail =\n%s", f.shares(t), strings.Join(got, "\n"))
		}
	})

	t.Run("the next holder leaves too", func(t *testing.T) {
		f, _ := waitingBob(t)
		f.s.CleanUpShares(ctx)
		if w := f.giveOn(t, waitingBody(f.scope.ID, "bob", `"userId":"carol"`)); w.Code != http.StatusNoContent {
			t.Fatalf("hand over = %d %s", w.Code, w.Body)
		}
		f.leave(t, "carol")
		f.s.CleanUpShares(ctx)
		got := strings.Join(f.trail(t), "\n")
		for _, who := range []string{"bob", "carol"} {
			if strings.Count(got, "scope.keep cluster-acme/prod dispatcher "+who+"@test") != 1 {
				t.Errorf("not kept once for %s:\n%s", who, got)
			}
		}
	})

	t.Run("one clean-up at a time", func(t *testing.T) {
		for name, tc := range map[string]struct {
			left    bool
			changes int
			run     func(f *removalFixture)
		}{
			"removal":    {false, 1, func(f *removalFixture) { f.remove(t, "") }},
			"group sync": {false, 1, func(f *removalFixture) { f.recheck(t)() }},
			"hand-over":  {true, 2, func(f *removalFixture) { f.giveOn(t, waitingBody(f.scope.ID, "bob", `"userId":"carol"`)) }},
			"upgrade":    {true, 1, func(f *removalFixture) { f.s.CleanUpShares(ctx) }},
		} {
			f := syncedRemovalFixture(t, auth.ProviderGoogle)
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
			if tc.left {
				f.leave(t, "bob")
			}
			o := oneAtATime{f.s.Authz, f.ws.(*store.Memory), t, new(int), new(int)}
			f.s.Authz, f.s.Templates = o, o
			tc.run(f)
			if *o.changes != tc.changes {
				t.Errorf("%s changed %d grants, want %d", name, *o.changes, tc.changes)
			}
		}
	})

	t.Run("a token of the team's own", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		id, err := f.as.(*auth.MemoryStore).CreateAPIToken(ctx, auth.APIToken{Kind: auth.APITokenKindTeam, TeamID: "acme", Name: "ci", TokenHash: "h", CreatedBy: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		f.grant(t, "acme namespace", authz.RelationDispatcher, person(auth.TokenPrincipal(id)))
		f.s.CleanUpShares(ctx)
		if got := f.shares(t); !strings.HasPrefix(got, "acme namespace dispatcher ") || len(f.waiting(t)) != 0 {
			t.Fatalf("shares = %q, waiting %+v", got, f.waiting(t))
		}
	})

	t.Run("teams turned off", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		f.grant(t, "acme workflow", "editor", person("bob"))
		f.leave(t, "bob")
		f.s.TeamsEnabled = false
		f.s.CleanUpShares(ctx)
		if got := f.shares(t); got != "acme workflow editor bob" {
			t.Fatalf("shares = %q", got)
		}
	})

	t.Run("nothing needs them", func(t *testing.T) {
		for name, prepare := range map[string]func(f *removalFixture){
			"no restriction": func(f *removalFixture) { f.trigger(t, store.TriggerTypeCron, true) },
			"paused": func(f *removalFixture) {
				f.trigger(t, store.TriggerTypeCron, false)
				f.enforce(t)
			},
		} {
			f := memoryRemovalFixture(t)
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
			prepare(f)
			f.leave(t, "bob")
			f.s.CleanUpShares(ctx)
			if got := f.shares(t); got != "" {
				t.Errorf("%s: left %s", name, got)
			}
		}
	})

	t.Run("a roster that says nothing", func(t *testing.T) {
		for name, roster := range map[string]staleRoster{
			"unreadable":  {err: context.DeadlineExceeded},
			"empty":       {empty: true},
			"just joined": {},
		} {
			f := memoryRemovalFixture(t)
			f.grant(t, "acme workflow", "editor", person("bob"))
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("carol"))
			// Dave left other, which is still cleaned up.
			f.grant(t, "other workflow", "editor", person("dave"))
			if err := f.as.RemoveMember(ctx, "other", "dave"); err != nil {
				t.Fatal(err)
			}
			roster.MemoryStore = f.as.(*auth.MemoryStore)
			f.s.Auth.Store = roster
			f.s.CleanUpShares(ctx)
			if got, want := f.shares(t), lines("acme workflow editor bob", "acme namespace dispatcher carol"); got != want {
				t.Errorf("%s: shares =\n%s\nwant\n%s", name, got, want)
			}
		}
	})

	t.Run("a personal team", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		if err := auth.EnsurePersonalTeam(ctx, f.as, auth.User{ID: "alice", Email: "alice@test"}); err != nil {
			t.Fatal(err)
		}
		wf, err := f.ws.Create([]byte(`{"workflowId":"wf","name":"wf","kind":"Workflow","nodes":[],"edges":[]}`), "mine", "", "alice")
		if err != nil {
			t.Fatal(err)
		}
		f.objects["personal workflow"] = authz.Object{Type: "workflow", ID: wf}
		f.grant(t, "personal workflow", "editor", person("alice"))
		f.grant(t, "personal workflow", "editor", person("bob"))
		f.s.CleanUpShares(ctx)
		if got := f.shares(t); got != "personal workflow editor alice" {
			t.Fatalf("shares = %s", got)
		}
	})

	t.Run("a start finishes what the last one failed on", func(t *testing.T) {
		var out bytes.Buffer
		log.SetOutput(&out)
		defer log.SetOutput(os.Stderr)
		hit := map[string]int{}
		for at := 1; ; at++ {
			f := memoryRemovalFixture(t)
			f.grant(t, "acme workflow", "editor", person("bob"))
			f.grant(t, "acme connector", authz.RelationDispatcher, person("bob"))
			f.grant(t, "acme namespace", authz.RelationDispatcher, person("bob"))
			f.grant(t, "other workflow", "editor", person("dave"))
			schedule := f.trigger(t, store.TriggerTypeCron, true)
			f.enforce(t)
			f.leave(t, "bob")
			if err := f.as.RemoveMember(ctx, "other", "dave"); err != nil {
				t.Fatal(err)
			}
			calls := &faults{at: at}
			ms := faultyRemovalStore{f.ws.(*store.Memory), calls}
			f.s.Store, f.s.Templates, f.s.Connectors, f.s.Triggers, f.s.DispatchScopes = ms, ms, ms, ms, ms
			f.s.Authz = faultyChecker{f.s.Authz, calls}
			f.s.Auth.Store = faultyRemovalAuth{f.as.(*auth.MemoryStore), calls}

			out.Reset()
			f.s.CleanUpShares(ctx)
			calls.at = 0
			if got := out.String(); strings.Count(got, "share clean-up:") != 1 || strings.Contains(got, "the first was team") != (calls.hit != "") {
				t.Fatalf("after %q failed the log says\n%s", calls.hit, got)
			}
			if r := f.refusal(t, schedule); r != "" {
				t.Fatalf("after %q failed the schedule is refused: %s", calls.hit, r)
			}
			// One team's failure leaves the other's clean-up alone.
			if got := f.shares(t); strings.Contains(got, "acme workflow") && strings.Contains(got, "other workflow") {
				t.Fatalf("after %q failed neither team was cleaned up:\n%s", calls.hit, got)
			}
			f.s.CleanUpShares(ctx)
			if got := f.shares(t); got != "acme namespace dispatcher bob" {
				t.Fatalf("after %q failed the next start left\n%s", calls.hit, got)
			}
			if got := f.trail(t); len(got) != 3 {
				t.Fatalf("after %q failed the trail has\n%s", calls.hit, strings.Join(got, "\n"))
			}
			if calls.hit == "" {
				break
			}
			hit[calls.hit]++
		}
		if hit["Revoke"] != 3 || hit["ListMembers"] == 0 || hit["ListTriggers"] == 0 {
			t.Errorf("failed at %v", hit)
		}
	})
}
