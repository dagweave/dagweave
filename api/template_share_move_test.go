package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

var errUnread = errors.New("store away")

// strictChecker refuses a second write of a tuple and a delete of a missing one, as
// OpenFGA does, counts the writes, and fails or hangs where a test says so.
type strictChecker struct {
	authz.Checker
	writes int
	fail   func(op string, obj authz.Object, sub authz.Subject) error
}

func (c *strictChecker) check(op string, obj authz.Object, sub authz.Subject) error {
	if c.fail == nil {
		return nil
	}
	return c.fail(op, obj, sub)
}

func (c *strictChecker) holds(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) bool {
	held, _ := c.Checker.GrantsFor(ctx, obj)
	for _, g := range held {
		if g.Relation == relation && g.UserID == sub.UserID && g.GroupID == sub.GroupID {
			return true
		}
	}
	return false
}

func (c *strictChecker) Grant(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	if err := c.check("grant", obj, sub); err != nil {
		return err
	}
	if c.holds(ctx, obj, relation, sub) {
		return errors.New("tuple already exists")
	}
	c.writes++
	return c.Checker.Grant(ctx, obj, relation, sub)
}

func (c *strictChecker) Revoke(ctx context.Context, obj authz.Object, relation string, sub authz.Subject) error {
	if err := c.check("revoke", obj, sub); err != nil {
		return err
	}
	if !c.holds(ctx, obj, relation, sub) {
		return errors.New("tuple does not exist")
	}
	c.writes++
	return c.Checker.Revoke(ctx, obj, relation, sub)
}

func (c *strictChecker) GrantsFor(ctx context.Context, obj authz.Object) ([]authz.Grantee, error) {
	if err := c.check("read", obj, authz.Subject{}); err != nil {
		return nil, err
	}
	return c.Checker.GrantsFor(ctx, obj)
}

// moveFixture is a server whose teams acme and other hold a template of one name.
type moveFixture struct {
	t    *testing.T
	s    *Server
	mem  *store.Memory
	as   *auth.MemoryStore
	chk  *strictChecker
	name string
}

func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	s, mem, name := twoTeams(t)
	f := &moveFixture{t: t, s: s, mem: mem, as: s.Auth.Store.(*auth.MemoryStore), name: name}
	f.chk = &strictChecker{Checker: s.Authz}
	s.Authz = f.chk
	for _, team := range []string{"acme", "other"} {
		if err := f.as.CreateGroup(context.Background(), auth.Group{ID: "g-" + team, TeamID: team, Name: "ops of " + team}); err != nil {
			t.Fatalf("CreateGroup: %v", err)
		}
	}
	return f
}

// old stores an editor share the way an earlier version did, under the name.
func (f *moveFixture) old(name string, sub authz.Subject) {
	f.t.Helper()
	if err := f.chk.Checker.Grant(context.Background(), sharedByName(name), "editor", sub); err != nil {
		f.t.Fatalf("seed: %v", err)
	}
}

func (f *moveFixture) event(team, action, outcome, user, relation string, at time.Time, wrap func(any) any) {
	f.t.Helper()
	var details any = grantAuditDetails(authz.Subject{UserID: user}, relation, "")
	if wrap != nil {
		details = wrap(details)
	}
	raw, err := json.Marshal(details)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.mem.AppendAudit(store.AuditEvent{OwnerID: team, Action: action, Outcome: outcome,
		ObjectType: "template", ObjectID: f.name, Details: raw, OccurredAt: at}); err != nil {
		f.t.Fatalf("AppendAudit: %v", err)
	}
}

func (f *moveFixture) made(team, user string, at time.Time) {
	f.t.Helper()
	f.event(team, auditActionGrantCreate, store.AuditOutcomeSuccess, user, "editor", at, nil)
}

func (f *moveFixture) revoked(team, user string, at time.Time) {
	f.t.Helper()
	f.event(team, auditActionGrantRevoke, store.AuditOutcomeSuccess, user, "editor", at, nil)
}

// move runs the pass and returns what it logged.
func (f *moveFixture) move() string {
	f.t.Helper()
	return loggedBy(f.t, func() { f.s.MoveTemplateShares(context.Background(), f.mem) })
}

// loggedBy is what fn logged. The output is put back first, as a pass that ran out of time may still be logging.
func loggedBy(t *testing.T, fn func()) string {
	t.Helper()
	logged := captureLog(t)
	fn()
	log.SetOutput(os.Stderr)
	return logged.String()
}

// want compares every stored share of a name: "name" is the old place, the rest are teams.
func (f *moveFixture) want(name string, places map[string]string) {
	f.t.Helper()
	if got, want := fmt.Sprint(sharesByPlace(f.t, f.s.Templates, f.chk.Checker, name)), fmt.Sprint(places); got != want {
		f.t.Fatalf("shares of %s = %s, want %s", name, got, want)
	}
}

func sharesByPlace(t *testing.T, ts store.TemplateStore, chk authz.Checker, name string) map[string]string {
	t.Helper()
	refs, err := ts.ListTemplateRefs(context.Background())
	if err != nil {
		t.Fatalf("ListTemplateRefs: %v", err)
	}
	objs := map[string]authz.Object{"name": sharedByName(name)}
	for _, ref := range refs {
		if ref.Name == name {
			objs[ref.OwnerID] = sharedByID(ref)
		}
	}
	got := map[string]string{}
	for place, obj := range objs {
		held, err := chk.GrantsFor(context.Background(), obj)
		if err != nil {
			t.Fatalf("GrantsFor: %v", err)
		}
		var who []string
		for _, g := range held {
			who = append(who, g.UserID+g.GroupID)
		}
		sort.Strings(who)
		if len(who) > 0 {
			got[place] = strings.Join(who, " ")
		}
	}
	return got
}

// revoke ends a person's editor share in acme the way the web does.
func (f *moveFixture) revoke(user string) int {
	w := httptest.NewRecorder()
	f.s.revokeGrant(w, grantReq(http.MethodDelete, "", "alice", "acme", "template", f.name, user, "editor"))
	return w.Code
}

func (f *moveFixture) mint(owner, base string) string {
	f.t.Helper()
	name, _, err := f.mem.ResolveOrMint(owner, base, "hash", []byte(`{"kind":"WorkflowTemplate"}`), nil)
	if err != nil {
		f.t.Fatalf("mint: %v", err)
	}
	return name
}

func person(id string) authz.Subject { return authz.Subject{UserID: id} }
func group(id string) authz.Subject  { return authz.Subject{GroupID: id} }

func TestTemplateShareMoveCases(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	t.Run("only one team has the name", func(t *testing.T) {
		f := newMoveFixture(t)
		name := f.mint("acme", "solo")
		// The global catalog is not a team.
		if got := f.mint(store.GlobalOwner, "solo"); got != name {
			t.Fatalf("names differ: %s, %s", name, got)
		}
		f.old(name, person("dave"))
		// No membership is needed when there is only one place the share can belong.
		f.old(name, person("carol"))
		if code := sharePublish(f.s, "dave", "acme", name); code != http.StatusForbidden {
			t.Fatalf("write before the move = %d, want 403", code)
		}
		out := f.move()
		f.want(name, map[string]string{"acme": "carol dave"})
		if code := sharePublish(f.s, "dave", "acme", name); code != http.StatusOK {
			t.Fatalf("write after the move = %d, want 200", code)
		}
		if !strings.Contains(out, "2 moved to their team's template, 0 removed, 0 left") {
			t.Fatalf("no summary line in %q", out)
		}
	})

	t.Run("a group share", func(t *testing.T) {
		f := newMoveFixture(t)
		ctx := context.Background()
		if err := f.as.CreateTeam(ctx, auth.Team{ID: "third"}); err != nil {
			t.Fatal(err)
		}
		if err := f.as.CreateGroup(ctx, auth.Group{ID: "g-third", TeamID: "third", Name: "third"}); err != nil {
			t.Fatal(err)
		}
		f.old(f.name, group("g-other"))
		f.old(f.name, group("g-third"))
		f.old(f.name, group("g-gone"))
		f.move()
		f.want(f.name, map[string]string{"other": "g-other"})
	})

	t.Run("the audit log names the team", func(t *testing.T) {
		f := newMoveFixture(t)
		for _, u := range []string{"erin", "finn", "gale"} {
			addViewer(t, f.s, "acme", u)
			addViewer(t, f.s, "other", u)
		}
		for _, u := range []string{"dave", "erin", "finn", "gale"} {
			f.old(f.name, person(u))
		}
		// dave and erin share an instant that a page of 500 rows ends on.
		f.made("acme", "dave", t0)
		f.made("acme", "erin", t0)
		for i := range 499 {
			f.made("acme", "somebody", t0.Add(time.Duration(i+1)*time.Second))
		}
		// Neither a refused share nor one of another permission counts.
		f.event("other", auditActionGrantCreate, store.AuditOutcomeDenied, "dave", "editor", t0, nil)
		f.event("other", auditActionGrantCreate, store.AuditOutcomeSuccess, "dave", "viewer", t0, nil)
		// Shared in both teams.
		f.made("acme", "finn", t0)
		f.made("other", "finn", t0.Add(time.Hour))
		// A row holds its details one level down behind an undeclared proxy, and again under impersonation.
		f.event("other", auditActionGrantCreate, store.AuditOutcomeSuccess, "gale", "editor", t0, func(d any) any {
			return forwardedDetails(impersonatedDetails(d, "gale", "gale@test"), "10.0.0.1")
		})
		f.move()
		f.want(f.name, map[string]string{"acme": "dave erin finn", "other": "finn gale"})
	})

	t.Run("the audit log shows a later revoke", func(t *testing.T) {
		f := newMoveFixture(t)
		addViewer(t, f.s, "acme", "erin")
		addViewer(t, f.s, "other", "erin")
		addViewer(t, f.s, "acme", "finn")
		addViewer(t, f.s, "other", "finn")
		for _, u := range []string{"dave", "erin", "finn", "bob"} {
			f.old(f.name, person(u))
		}
		// Made again in the other team after the revoke.
		f.made("acme", "dave", t0)
		f.revoked("acme", "dave", t0.Add(time.Hour))
		f.made("other", "dave", t0.Add(2*time.Hour))
		// Revoked from the other team, which ended the one stored share.
		f.made("acme", "erin", t0)
		f.revoked("other", "erin", t0.Add(time.Hour))
		// At one instant the revoke counts as the later.
		f.revoked("acme", "finn", t0)
		f.made("other", "finn", t0)
		// Nothing is left on record, so bob's one team decides.
		f.made("other", "bob", t0)
		f.revoked("other", "bob", t0.Add(time.Hour))
		f.move()
		f.want(f.name, map[string]string{"acme": "bob", "other": "dave"})
	})

	t.Run("no record and one matching team", func(t *testing.T) {
		f := newMoveFixture(t)
		// A personal team carries its owner's id and may have no membership row.
		mintShared(t, f.mem, "acme", "other", "erin")
		f.old(f.name, person("bob"))
		f.old(f.name, person("carol"))
		f.old(f.name, person("erin"))
		f.move()
		f.want(f.name, map[string]string{"acme": "bob", "other": "carol", "erin": "erin"})
	})

	t.Run("no record and several matching teams", func(t *testing.T) {
		f := newMoveFixture(t)
		f.old(f.name, person("dave"))
		f.move()
		f.want(f.name, map[string]string{})
	})

	t.Run("no record and no matching team", func(t *testing.T) {
		f := newMoveFixture(t)
		catalog := f.mint(store.GlobalOwner, "catalog")
		f.old(f.name, person("stranger"))
		f.old(catalog, person("dave"))
		f.move()
		f.want(f.name, map[string]string{})
		f.want(catalog, map[string]string{})
	})
}

// failingAppend fails for one team only.
type failingAppend struct {
	store.AuditStore
	team string
}

func (a failingAppend) AppendAudit(e store.AuditEvent) (string, error) {
	if e.OwnerID == a.team {
		return "", errUnread
	}
	return a.AuditStore.AppendAudit(e)
}

func TestTemplateShareMoveRecordsRemovals(t *testing.T) {
	rows := func(f *moveFixture, team string) []store.AuditEvent {
		t.Helper()
		got, err := f.mem.ListAudit(store.AuditFilter{OwnerID: team, Action: auditActionGrantRevoke})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	setup := func(t *testing.T) *moveFixture {
		f := newMoveFixture(t)
		if err := f.as.CreateUser(context.Background(), auth.User{ID: "dave", Email: "dave@test"}); err != nil {
			t.Fatal(err)
		}
		f.old(f.name, person("dave"))
		return f
	}
	t.Run("audit on", func(t *testing.T) {
		f := setup(t)
		f.s.Audit = f.mem
		out := f.move()
		for _, part := range []string{`removed the editor share`, fmt.Sprintf("%q", f.name), `person "dave"`, "0 moved to their team's template, 1 removed"} {
			if !strings.Contains(out, part) {
				t.Errorf("log %q lacks %q", out, part)
			}
		}
		for _, team := range []string{"acme", "other"} {
			got := rows(f, team)
			if len(got) != 1 {
				t.Fatalf("%s has %d rows, want 1", team, len(got))
			}
			e := got[0]
			if e.Outcome != store.AuditOutcomeSuccess || e.ObjectType != "template" || e.ObjectID != f.name || e.ActorUserID != "" || e.ActorEmail != "" {
				t.Errorf("row = %+v", e)
			}
			var d map[string]string
			if err := json.Unmarshal(e.Details, &d); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"granteeUserId": "dave", "granteeEmail": "dave@test", "relation": "editor",
				"reason": reasonTemplateShareTeam, "objectName": f.name}
			if fmt.Sprint(d) != fmt.Sprint(want) {
				t.Errorf("details = %v, want %v", d, want)
			}
		}
	})
	t.Run("a group", func(t *testing.T) {
		f := newMoveFixture(t)
		f.s.Audit = f.mem
		f.old(f.name, group("g-gone"))
		if out := f.move(); !strings.Contains(out, `group "g-gone"`) {
			t.Errorf("log %q does not name the group", out)
		}
		if got := rows(f, "acme"); len(got) != 1 || !strings.Contains(string(got[0].Details), `"granteeGroupId":"g-gone"`) {
			t.Errorf("rows = %+v", got)
		}
	})
	t.Run("audit off", func(t *testing.T) {
		f := setup(t)
		if out := f.move(); !strings.Contains(out, `person "dave"`) {
			t.Errorf("log %q does not name the person", out)
		}
		if n := len(rows(f, "acme")) + len(rows(f, "other")); n != 0 {
			t.Errorf("%d rows with audit off, want 0", n)
		}
	})
	t.Run("one team's row fails", func(t *testing.T) {
		f := setup(t)
		f.s.Audit = failingAppend{f.mem, "acme"}
		if out := f.move(); !strings.Contains(out, errUnread.Error()) {
			t.Errorf("log %q does not show the failure", out)
		}
		f.want(f.name, map[string]string{})
		if n := len(rows(f, "other")); n != 1 {
			t.Errorf("other has %d rows, want 1", n)
		}
	})
	t.Run("not while the old share is still stored", func(t *testing.T) {
		f := setup(t)
		f.s.Audit = f.mem
		f.chk.fail = func(op string, _ authz.Object, _ authz.Subject) error {
			if op == "revoke" {
				return errUnread
			}
			return nil
		}
		if out := f.move(); strings.Contains(out, "removed the") {
			t.Errorf("log %q claims a removal", out)
		}
		if n := len(rows(f, "acme")); n != 0 {
			t.Errorf("%d rows, want 0", n)
		}
	})
}

func TestTemplateShareMoveTwiceChangesNothing(t *testing.T) {
	f := newMoveFixture(t)
	f.s.Audit = f.mem
	f.old(f.name, person("bob"))
	f.old(f.name, person("dave"))
	f.old(f.name, group("g-other"))
	f.move()
	want := map[string]string{"acme": "bob", "other": "g-other"}
	f.want(f.name, want)
	writes := f.chk.writes
	if out := f.move(); out != "" {
		t.Errorf("second run logged %q", out)
	}
	f.want(f.name, want)
	if f.chk.writes != writes {
		t.Errorf("second run wrote %d times, want 0", f.chk.writes-writes)
	}
	if got, _ := f.mem.ListAudit(store.AuditFilter{OwnerID: "acme"}); len(got) != 1 {
		t.Errorf("acme has %d rows, want 1", len(got))
	}
	// With nothing left under the name, a revoke is the plain one.
	if code := f.revoke("bob"); code != http.StatusNoContent {
		t.Errorf("revoke after the move = %d, want 204", code)
	}
}

func TestTemplateShareMoveFinishesAfterAFailure(t *testing.T) {
	for _, op := range []string{"grant", "revoke"} {
		t.Run(op, func(t *testing.T) {
			f := newMoveFixture(t)
			f.old(f.name, person("bob"))
			f.old(f.name, person("carol"))
			f.chk.fail = func(got string, _ authz.Object, sub authz.Subject) error {
				if got == op && sub.UserID == "bob" {
					return errUnread
				}
				return nil
			}
			out := f.move()
			if !strings.Contains(out, `left the editor share`) || !strings.Contains(out, "1 moved to their team's template, 0 removed, 1 left") {
				t.Errorf("log = %q", out)
			}
			half := map[string]string{"name": "bob", "other": "carol"}
			if op == "revoke" {
				half["acme"] = "bob"
			}
			f.want(f.name, half)
			f.chk.fail = nil
			f.move()
			f.want(f.name, map[string]string{"acme": "bob", "other": "carol"})
		})
	}
	// A share revoked between the two runs must not come back with the second.
	t.Run("revoked in between", func(t *testing.T) {
		f := newMoveFixture(t)
		f.old(f.name, person("bob"))
		f.old(f.name, person("carol"))
		f.chk.fail = func(op string, _ authz.Object, _ authz.Subject) error {
			if op == "revoke" {
				return errUnread
			}
			return nil
		}
		f.move()
		if code := f.revoke("bob"); code != http.StatusInternalServerError {
			t.Fatalf("revoke while the old share cannot go = %d, want 500", code)
		}
		f.want(f.name, map[string]string{"name": "bob carol", "acme": "bob", "other": "carol"})
		f.chk.fail = nil
		if code := f.revoke("bob"); code != http.StatusNoContent {
			t.Fatalf("revoke = %d", code)
		}
		f.move()
		f.want(f.name, map[string]string{"other": "carol"})
	})
	// A share the pass has not moved is under the name alone, so there is none under the id to delete.
	t.Run("revoked before it moved", func(t *testing.T) {
		f := newMoveFixture(t)
		f.s.Audit = f.mem
		f.old(f.name, person("bob"))
		if code := f.revoke("bob"); code != http.StatusNoContent {
			t.Fatalf("revoke = %d, want 204", code)
		}
		f.want(f.name, map[string]string{})
		got, err := f.mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionGrantRevoke})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("acme has %d revoke rows, want 1", len(got))
		}
	})
}

type unreadTrail struct {
	store.AuditStore
	list func() error
}

func (a unreadTrail) ListAudit(f store.AuditFilter) ([]store.AuditEvent, error) {
	if err := a.list(); err != nil {
		return nil, err
	}
	return a.AuditStore.ListAudit(f)
}

type unreadTemplates struct {
	store.TemplateStore
	list, lock error
}

func (s unreadTemplates) ListTemplateRefs(ctx context.Context) ([]store.TemplateRef, error) {
	if s.list != nil {
		return nil, s.list
	}
	return s.TemplateStore.ListTemplateRefs(ctx)
}

func (s unreadTemplates) WithTemplateShareLock(ctx context.Context, fn func()) error {
	if s.lock != nil {
		return s.lock
	}
	return s.TemplateStore.WithTemplateShareLock(ctx, fn)
}

type unreadAuth struct {
	*auth.MemoryStore
	member, group error
}

func (s unreadAuth) GetMembership(ctx context.Context, team, user string) (auth.TeamMember, error) {
	if s.member != nil {
		return auth.TeamMember{}, s.member
	}
	return s.MemoryStore.GetMembership(ctx, team, user)
}

func (s unreadAuth) GetGroup(ctx context.Context, id string) (auth.Group, error) {
	if s.group != nil {
		return auth.Group{}, s.group
	}
	return s.MemoryStore.GetGroup(ctx, id)
}

func TestTemplateShareMoveKeepsWhatItCannotRead(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	hang := func() error { <-stop; return errUnread }
	cases := map[string]struct {
		sub    authz.Subject
		broken func(f *moveFixture) store.AuditStore
	}{
		"the audit log": {person("dave"), func(f *moveFixture) store.AuditStore {
			return unreadTrail{f.mem, func() error { return errUnread }}
		}},
		"no audit log at all": {person("dave"), func(*moveFixture) store.AuditStore { return nil }},
		"an audit log that hangs": {person("dave"), func(f *moveFixture) store.AuditStore {
			return unreadTrail{f.mem, hang}
		}},
		"more audit rows at one instant than a page": {person("dave"), func(f *moveFixture) store.AuditStore {
			for range 501 {
				f.made("acme", "somebody", t0)
			}
			return f.mem
		}},
		"the team's members": {person("dave"), func(f *moveFixture) store.AuditStore {
			f.s.Auth.Store = unreadAuth{MemoryStore: f.as, member: errUnread}
			return f.mem
		}},
		"the team list": {person("dave"), func(f *moveFixture) store.AuditStore {
			f.s.Templates = unreadTemplates{TemplateStore: f.mem, list: errUnread}
			return f.mem
		}},
		"the lock": {person("dave"), func(f *moveFixture) store.AuditStore {
			f.s.Templates = unreadTemplates{TemplateStore: f.mem, lock: errUnread}
			return f.mem
		}},
		"the group": {group("g-gone"), func(f *moveFixture) store.AuditStore {
			f.s.Auth.Store = unreadAuth{MemoryStore: f.as, group: errUnread}
			return f.mem
		}},
		"the permission store": {person("dave"), func(f *moveFixture) store.AuditStore {
			f.chk.fail = func(op string, obj authz.Object, _ authz.Subject) error {
				if op == "read" && obj.ID == f.name {
					return errUnread
				}
				return nil
			}
			return f.mem
		}},
		"the share on the team's template": {person("bob"), func(f *moveFixture) store.AuditStore {
			f.chk.fail = func(op string, obj authz.Object, _ authz.Subject) error {
				if op == "read" && obj.ID != f.name {
					return errUnread
				}
				return nil
			}
			return f.mem
		}},
	}
	for what, c := range cases {
		t.Run(what, func(t *testing.T) {
			f := newMoveFixture(t)
			f.old(f.name, c.sub)
			trail := c.broken(f)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			out := loggedBy(t, func() { f.s.MoveTemplateShares(ctx, trail) })
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("the start waited %s", took)
			}
			if out == "" {
				t.Error("nothing logged")
			}
			if f.chk.writes != 0 {
				t.Errorf("%d writes, want 0", f.chk.writes)
			}
			f.chk.fail = nil
			f.s.Templates, f.s.Auth.Store = f.mem, f.as
			f.want(f.name, map[string]string{"name": c.sub.UserID + c.sub.GroupID})
			if c.sub.UserID == "dave" {
				for _, team := range []string{"acme", "other"} {
					if code := sharePublish(f.s, "dave", team, f.name); code != http.StatusForbidden {
						t.Errorf("write in %s = %d, want 403", team, code)
					}
				}
			}
		})
	}
	// Names a pass has no time left for are not tried one by one.
	t.Run("past the time limit", func(t *testing.T) {
		f := newMoveFixture(t)
		f.old(f.name, person("bob"))
		reads := 0
		f.chk.fail = func(string, authz.Object, authz.Subject) error { reads++; return nil }
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		(&templateShareMove{s: f.s}).run(ctx)
		if reads != 0 {
			t.Errorf("%d reads, want 0", reads)
		}
	})
}
