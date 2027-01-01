// One table for the audit trail's owner scoping and filters, driven over both implementations. A
// leak here is a longer list, not an error, so every case has a row of bob's that matches its
// filter and must not appear. Memory filters in a Go loop and Postgres builds a WHERE clause with
// hand-numbered placeholders, and the api suite runs on memory only.
package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Whole seconds, because Postgres keeps TIMESTAMPTZ only to the microsecond.
var auditBase = time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)

// Bob acts the same actions at the same minutes as alice, so dropping the owner clause doubles every list below.
func auditFixture() []AuditEvent {
	at := func(m int) time.Time { return auditBase.Add(time.Duration(m) * time.Minute) }
	return []AuditEvent{
		{ID: "al-1", OwnerID: "alice", OccurredAt: at(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "auth.login", Outcome: AuditOutcomeSuccess},
		// The one row a token raised. Bob's twin carries the same token name under a different id.
		{ID: "al-2", OwnerID: "alice", OccurredAt: at(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorCredential: AuditCredentialToken, ActorTokenID: "tk-alice", ActorTokenName: "CI deploy", Action: "workflow.publish", Outcome: AuditOutcomeSuccess},
		{ID: "al-3", OwnerID: "alice", OccurredAt: at(2), ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "auth.login", Outcome: AuditOutcomeDenied},
		{ID: "al-4", OwnerID: "alice", OccurredAt: at(3), ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "workflow.run", Outcome: AuditOutcomeFailure},
		// Written last and sorted second, so the actions list cannot pass on insertion order.
		{ID: "al-5", OwnerID: "alice", OccurredAt: at(4), ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "team.member.add", Outcome: AuditOutcomeSuccess},

		{ID: "bo-1", OwnerID: "bob", OccurredAt: at(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "auth.login", Outcome: AuditOutcomeSuccess},
		{ID: "bo-2", OwnerID: "bob", OccurredAt: at(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorCredential: AuditCredentialToken, ActorTokenID: "tk-bob", ActorTokenName: "CI deploy", Action: "workflow.publish", Outcome: AuditOutcomeSuccess},
		{ID: "bo-3", OwnerID: "bob", OccurredAt: at(2), ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "auth.login", Outcome: AuditOutcomeDenied},
		{ID: "bo-4", OwnerID: "bob", OccurredAt: at(3), ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "workflow.run", Outcome: AuditOutcomeFailure},
		{ID: "bo-5", OwnerID: "bob", OccurredAt: at(4), ActorUserID: "u-raj", ActorEmail: "raj@x.io", Action: "connector.enroll", Outcome: AuditOutcomeSuccess},

		{ID: "gl-1", OwnerID: GlobalOwner, OccurredAt: at(0), ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "auth.login", Outcome: AuditOutcomeSuccess},
		{ID: "gl-2", OwnerID: GlobalOwner, OccurredAt: at(1), ActorUserID: "u-ann", ActorEmail: "ann@x.io", Action: "cluster.connect", Outcome: AuditOutcomeSuccess},
	}
}

func mustAppendAll(t *testing.T, s AuditStore, events ...AuditEvent) {
	t.Helper()
	for _, e := range events {
		if _, err := s.AppendAudit(e); err != nil {
			t.Fatalf("AppendAudit(%s): %v", e.ID, err)
		}
	}
}

func mustListAudit(t *testing.T, s AuditStore, f AuditFilter) []AuditEvent {
	t.Helper()
	got, err := s.ListAudit(f)
	if err != nil {
		t.Fatalf("ListAudit(owner %q): %v", f.OwnerID, err)
	}
	return got
}

func auditIDs(events []AuditEvent) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.ID
	}
	return out
}

// Fourteen values go into the INSERT positionally and fourteen come back, so a swapped pair of them still compiles.
func auditDiff(t *testing.T, want, got AuditEvent) string {
	t.Helper()
	var diffs []string
	for _, f := range []struct{ name, want, got string }{
		{"ID", want.ID, got.ID},
		{"OwnerID", want.OwnerID, got.OwnerID},
		{"ActorUserID", want.ActorUserID, got.ActorUserID},
		{"ActorEmail", want.ActorEmail, got.ActorEmail},
		{"ActorIP", want.ActorIP, got.ActorIP},
		{"ActorCredential", want.ActorCredential, got.ActorCredential},
		{"ActorTokenID", want.ActorTokenID, got.ActorTokenID},
		{"ActorTokenName", want.ActorTokenName, got.ActorTokenName},
		{"Action", want.Action, got.Action},
		{"ObjectType", want.ObjectType, got.ObjectType},
		{"ObjectID", want.ObjectID, got.ObjectID},
		{"Outcome", want.Outcome, got.Outcome},
		{"Details", compactJSON(t, want.Details), compactJSON(t, got.Details)},
	} {
		if f.want != f.got {
			diffs = append(diffs, fmt.Sprintf("%s = %q, want %q", f.name, f.got, f.want))
		}
	}
	if !want.OccurredAt.Equal(got.OccurredAt) {
		diffs = append(diffs, fmt.Sprintf("OccurredAt = %s, want %s", got.OccurredAt.UTC(), want.OccurredAt.UTC()))
	}
	return strings.Join(diffs, "; ")
}

func runAuditTrail(t *testing.T, s AuditStore) {
	t.Helper()
	mustAppendAll(t, s, auditFixture()...)

	// Fatal and ahead of the subtests: subtests are independent, so a premise written as a case leaves the rest green in the run where it goes red.
	aliceTrail := []string{"al-5", "al-4", "al-3", "al-2", "al-1"}
	if got := auditIDs(mustListAudit(t, s, AuditFilter{OwnerID: "alice"})); !slices.Equal(got, aliceTrail) {
		t.Fatalf("alice's own trail reads back as %v, want %v; nothing below proves anything until it does", got, aliceTrail)
	}
	// Absence proves nothing on a table bob never wrote to, so this leg writes his rows too.
	bobTrail := []string{"bo-5", "bo-4", "bo-3", "bo-2", "bo-1"}
	if got := auditIDs(mustListAudit(t, s, AuditFilter{OwnerID: "bob"})); !slices.Equal(got, bobTrail) {
		t.Fatalf("bob's trail reads back as %v, want %v; without rows of his to leak, every scoping case below passes on an empty table", got, bobTrail)
	}

	t.Run("AppendAudit", func(t *testing.T) {
		// An owner of this leg's own, so the rows it writes cannot move the lists below.
		full := AuditEvent{
			ID: "ca-1", OwnerID: "carol", OccurredAt: auditBase.Add(5 * time.Minute),
			ActorUserID: "u-ann", ActorEmail: "ann@x.io", ActorIP: "203.0.113.7",
			ActorCredential: AuditCredentialToken, ActorTokenID: "tk-9", ActorTokenName: "CI deploy",
			Action: "grant.create", ObjectType: "workflow", ObjectID: "wf-42",
			Outcome: AuditOutcomeSuccess,
			// jsonb sorts keys by length then bytes on the way in; this literal is already in that order.
			Details: json.RawMessage(`{"ip":"203.0.113.7","role":"admin"}`),
		}
		mustAppendAll(t, s, full)

		// A blank id and a zero time are the ordinary call: api/audit.go fills in neither.
		before := time.Now().Add(-time.Second)
		id, err := s.AppendAudit(AuditEvent{OwnerID: "carol", Action: "auth.login", Outcome: AuditOutcomeSuccess})
		if err != nil {
			t.Fatalf("AppendAudit with a blank id: %v", err)
		}
		if id == "" {
			t.Fatal("AppendAudit allocated no id, so the caller has no handle on the event it just recorded")
		}

		trail := mustListAudit(t, s, AuditFilter{OwnerID: "carol"})
		if got := auditIDs(trail); !slices.Equal(got, []string{id, "ca-1"}) {
			t.Fatalf("carol's trail = %v, want [%s ca-1]; an append that returns an id and stores nothing is how the event you came looking for goes missing", got, id)
		}
		if at := trail[0].OccurredAt; at.Before(before) || at.After(time.Now().Add(time.Second)) {
			t.Fatalf("a zero OccurredAt was stored as %s, want a stamp from around now; an unstamped event sorts below every real one and falls off the end of the trail", at.UTC())
		}
		if diff := auditDiff(t, full, trail[1]); diff != "" {
			t.Fatalf("the appended event came back changed: %s; a swapped pair of the eleven records the wrong actor against the wrong object", diff)
		}
	})

	t.Run("ListAudit", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			f    AuditFilter
			want []string
			why  string
		}{
			{"a tenant reads its whole trail and nobody else's",
				AuditFilter{OwnerID: "alice"},
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"bob's five are the same actions by the same actors at the same minutes, so this list is the owner clause and the newest-first order and nothing else"},
			{"the action filter stays inside the tenant",
				AuditFilter{OwnerID: "alice", Action: "auth.login"},
				[]string{"al-3", "al-1"},
				"bob has two sign-ins of his own here, so an owner clause that widens shows one tenant who has been logging in to another"},
			{"the actor filter matches an email inside the tenant",
				AuditFilter{OwnerID: "alice", Actor: "ann@x.io"},
				[]string{"al-5", "al-2", "al-1"},
				"the same human acts for both teams in this fixture, which is the case an actor search that forgets the owner gets worst"},
			{"the actor filter matches a user id",
				AuditFilter{OwnerID: "alice", Actor: "u-ann"},
				[]string{"al-5", "al-2", "al-1"},
				"the id and the email are one bind read twice, so a placeholder numbered wrong compares an email against a user id and finds nobody"},
			{"the actor filter matches a token name",
				AuditFilter{OwnerID: "alice", Actor: "CI deploy"},
				[]string{"al-2"},
				"the Actor column prints a token name, so this is what a reader pastes back into the box, and bob's token is called the same thing"},
			{"the actor filter matches a token id",
				AuditFilter{OwnerID: "alice", Actor: "tk-alice"},
				[]string{"al-2"},
				"names are neither unique nor fixed, so the id is the handle that still selects one assistant after somebody renames theirs"},
			{"the actor filter matches part of an email, any case",
				AuditFilter{OwnerID: "alice", Actor: "ANN@"},
				[]string{"al-5", "al-2", "al-1"},
				"a reader types the part of the address they remember"},
			{"the actor filter matches part of a token name, any case",
				AuditFilter{OwnerID: "alice", Actor: "ci DEP"},
				[]string{"al-2"},
				"a token name is found the same way an email is"},
			{"part of a user id matches nothing",
				AuditFilter{OwnerID: "alice", Actor: "u-an"},
				[]string{},
				"ids are exact handles"},
			{"part of a token id matches nothing",
				AuditFilter{OwnerID: "alice", Actor: "tk-al"},
				[]string{},
				"ids are exact handles"},
			{"a percent sign in the actor filter is a plain character",
				AuditFilter{OwnerID: "alice", Actor: "%"},
				[]string{},
				"no actor has one, so matching anything means it ran as a wildcard"},
			{"an underscore in the actor filter is a plain character",
				AuditFilter{OwnerID: "alice", Actor: "a_n"},
				[]string{},
				"no actor has one, so matching anything means it ran as a wildcard"},
			{"a backslash in the actor filter is a plain character",
				AuditFilter{OwnerID: "alice", Actor: `\`},
				[]string{},
				"no actor has one"},
			{"the outcome filter stays inside the tenant",
				AuditFilter{OwnerID: "alice", Outcome: AuditOutcomeDenied},
				[]string{"al-3"},
				"refusals are the page a reviewer opens first, and bob was refused at the same minute"},
			{"the window takes From inclusive and To exclusive",
				AuditFilter{OwnerID: "alice", From: auditBase.Add(1 * time.Minute), To: auditBase.Add(3 * time.Minute)},
				[]string{"al-3", "al-2"},
				"al-2 sits exactly on From and al-4 exactly on To, so a boundary flipped either way moves this list"},
			{"From with no To is inclusive and open above",
				AuditFilter{OwnerID: "alice", From: auditBase.Add(3 * time.Minute)},
				[]string{"al-5", "al-4"},
				"an open-ended From is its own clause with its own placeholder, and no other case reaches it: al-4 sits exactly on the boundary, and bob's bo-4 and bo-5 are in the same window"},
			{"the Before cursor is strictly earlier",
				AuditFilter{OwnerID: "alice", Before: auditBase.Add(2 * time.Minute)},
				[]string{"al-2", "al-1"},
				"Before is the pagination cursor, and an inclusive one makes every page repeat its own first row forever"},
			{"the page size bounds the newest end",
				AuditFilter{OwnerID: "alice", Limit: 2},
				[]string{"al-5", "al-4"},
				"a LIMIT taken before the ordering pages the oldest events, so a reviewer asking what just happened is shown what happened first"},
			{"a non-positive limit is a default page, not an empty one",
				AuditFilter{OwnerID: "alice", Limit: 0},
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"the clamp turns 0 into a page of 50; passed through raw it is LIMIT 0 and the whole trail reads as empty"},
			{"every predicate at once",
				AuditFilter{OwnerID: "alice", Action: "auth.login", Actor: "raj@x.io", Outcome: AuditOutcomeDenied,
					From: auditBase.Add(2 * time.Minute), To: auditBase.Add(4 * time.Minute), Before: auditBase.Add(3 * time.Minute), Limit: 5},
				[]string{"al-3"},
				"seven binds and a LIMIT, numbered by hand as the WHERE is built, and bob's bo-3 matches all seven but the owner"},
			{"the auth-off box reads its own trail",
				AuditFilter{OwnerID: GlobalOwner},
				[]string{"gl-2", "gl-1"},
				"with auth off every row on the box is owned by GlobalOwner, so an owner clause that excludes the empty string leaves the trail permanently blank"},
			{"a second owner is read alongside the first",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "bob", Action: "connector.enroll"},
				[]string{"bo-5"},
				"this is the sign-in a team cannot see today: written against the user because login has no team yet, and read for a team that is not the user"},
			{"the first owner is still read",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "bob", Action: "team.member.add"},
				[]string{"al-5"},
				"a second owner spelled as a replacement rather than an addition takes the team's own trail away in exchange for the sign-ins"},
			{"an unset second owner is not the box",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: ""},
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"GlobalOwner is the empty string, so a second owner bound without a guard hands alice gl-1 and gl-2, and gl-1 is the refused sign-in of somebody who is not her"},
			{"a second owner equal to the first does not double the trail",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "alice"},
				[]string{"al-5", "al-4", "al-3", "al-2", "al-1"},
				"a solo user resolves both owners to the same id by the aliasing trick, which is the ordinary read and must not report every event twice"},
			{"the second owner shifts every placeholder after it",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "bob", Action: "connector.enroll", Actor: "raj@x.io",
					Outcome: AuditOutcomeSuccess, From: auditBase.Add(4 * time.Minute), Limit: 5},
				[]string{"bo-5"},
				"the WHERE is built with hand-numbered binds, so a second owner that takes $2 and leaves the rest counting from one compares an action against an owner"},
			{"an owner's auth rows can be left out",
				AuditFilter{OwnerID: "alice", OwnerAuthRowsHidden: true},
				[]string{"al-5", "al-4", "al-2"},
				"a personal team's id is its account's, so a member reading it would otherwise get the account's sign-ins, and al-1 and al-3 are those"},
			{"leaving them out keeps the second owner's",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "bob", OwnerAuthRowsHidden: true, Action: "auth.login"},
				[]string{"bo-3", "bo-1"},
				"bob is the reader here, and his own sign-ins are what the second owner exists to bring back"},
			{"the hidden rows' pattern shifts every placeholder after it",
				AuditFilter{OwnerID: "alice", AlsoOwnerID: "bob", OwnerAuthRowsHidden: true, Action: "team.member.add", Actor: "ann@x.io",
					Outcome: AuditOutcomeSuccess, From: auditBase.Add(4 * time.Minute), Limit: 5},
				[]string{"al-5"},
				"the prefix takes a bind of its own, so every placeholder after it moves, and a miscount compares an action against a pattern"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := auditIDs(mustListAudit(t, s, tc.f)); !slices.Equal(got, tc.want) {
					t.Fatalf("ListAudit = %v, want %v; %s", got, tc.want, tc.why)
				}
			})
		}
	})

	t.Run("ListAuditActions", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			owner string
			also  string
			want  []string
			why   string
		}{
			{"the options are one tenant's actions, deduplicated and sorted", "alice", "",
				[]string{"auth.login", "team.member.add", "workflow.publish", "workflow.run"},
				"alice signed in twice and bob enrolled a connector, so this one list is the DISTINCT, the sort and the owner clause together"},
			{"the auth-off box gets its own options", GlobalOwner, "",
				[]string{"auth.login", "cluster.connect"},
				"an owner clause that excludes the empty string empties the action filter on every single-tenant install"},
			{"the second owner's actions are offered too", "alice", "bob",
				[]string{"auth.login", "connector.enroll", "team.member.add", "workflow.publish", "workflow.run"},
				"the dropdown is built from this list and filters the other one, so an action the trail returns and this omits is a row nobody can search for"},
			{"an unset second owner does not offer the box's", "alice", "",
				[]string{"auth.login", "team.member.add", "workflow.publish", "workflow.run"},
				"cluster.connect is the box's alone, and offering it is the same unguarded empty string one function call earlier"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.ListAuditActions(AuditFilter{OwnerID: tc.owner, AlsoOwnerID: tc.also})
				if err != nil {
					t.Fatalf("ListAuditActions(%q, %q): %v", tc.owner, tc.also, err)
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("ListAuditActions(%q, %q) = %v, want %v; %s", tc.owner, tc.also, got, tc.want, tc.why)
				}
			})
		}

		got, err := s.ListAuditActions(AuditFilter{OwnerID: "alice", OwnerAuthRowsHidden: true})
		if err != nil {
			t.Fatalf("ListAuditActions with alice's auth rows hidden: %v", err)
		}
		if want := []string{"team.member.add", "workflow.publish", "workflow.run"}; !slices.Equal(got, want) {
			t.Fatalf("ListAuditActions with alice's auth rows hidden = %v, want %v; offering auth.login says her sign-ins are in the trail", got, want)
		}
	})
}

// The memory half of the table, in `go test ./store/...` with no tag.
// runAuditNames is shared with the Postgres store, as runAuditTrail is.
func runAuditNames(t *testing.T, s AuditStore) {
	t.Helper()
	at := time.Now().Add(-time.Hour)
	row := func(owner, outcome, objectType, objectID, details string) AuditEvent {
		at = at.Add(time.Second)
		return AuditEvent{OwnerID: owner, OccurredAt: at, Action: "x.y", Outcome: outcome,
			ObjectType: objectType, ObjectID: objectID, Details: json.RawMessage(details)}
	}
	mustAppendAll(t, s,
		row("names-a", AuditOutcomeSuccess, "group", "g", `{"name":"Old"}`),
		row("names-a", AuditOutcomeSuccess, "group", "g", `{"details":{"details":{"objectName":"New"}}}`),
		row("names-a", AuditOutcomeSuccess, "group", "g", `{"userId":"u"}`),
		row("names-a", AuditOutcomeDenied, "group", "g", `{"name":"Typed"}`),
		row("names-b", AuditOutcomeSuccess, "group", "g", `{"name":"Theirs"}`),
		row("names-a", AuditOutcomeSuccess, "user", "u", `{"name":"Person"}`),
		row("names-a", AuditOutcomeSuccess, "group", "unasked", `{"name":"Unasked"}`),
		row("names-a", AuditOutcomeSuccess, "group", "blank", `{"name":""}`),
	)
	got, err := s.ListAuditNames("names-a", []string{"g", "u", "blank", "missing"})
	want := map[string]map[string]string{"group": {"g": "New"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ListAuditNames = %v (%v), want %v", got, err, want)
	}
}

func TestMemoryAuditNames(t *testing.T) {
	runAuditNames(t, NewMemory())
}

func TestMemoryAuditTrail(t *testing.T) {
	runAuditTrail(t, NewMemory())
}
