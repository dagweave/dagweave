package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

const noticesPath = "/api/removal-notices"

func noticesOf(t *testing.T, s *Server, c *http.Cookie) []removalNoticeView {
	t.Helper()
	w := do(t, s, http.MethodGet, noticesPath, "", c)
	var out []removalNoticeView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out == nil || w.Code != http.StatusOK {
		t.Fatalf("the notices = %d %s", w.Code, w.Body)
	}
	return out
}

// Somebody else taking a person off a team, by hand or through a directory, is told to that
// person until they dismiss it. Nobody else sees it or can dismiss it.
func TestARemovedMemberIsToldOnce(t *testing.T) {
	ctx := context.Background()
	session := func(t *testing.T, f *removalFixture, user string) *http.Cookie {
		t.Helper()
		token, err := f.s.Auth.Sessions.Issue(ctx, user)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: sessionCookie, Value: token}
	}
	told := func(t *testing.T, f *removalFixture, user string, want ...string) []removalNoticeView {
		t.Helper()
		got, names := noticesOf(t, f.s, session(t, f, user)), []string{}
		for _, n := range got {
			names = append(names, n.TeamName)
		}
		if !slices.Equal(names, want) {
			t.Fatalf("%s is told of %q, want %q", user, names, want)
		}
		return got
	}
	dismiss := func(t *testing.T, f *removalFixture, user, id string) {
		t.Helper()
		if w := do(t, f.s, http.MethodDelete, noticesPath+"/"+id, "", session(t, f, user)); w.Code != http.StatusNoContent {
			t.Fatalf("%s dismissing = %d %s", user, w.Code, w.Body)
		}
	}

	t.Run("removed by another", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		if err := f.as.RenameTeam(ctx, "acme", "Acme Ltd"); err != nil {
			t.Fatal(err)
		}
		told(t, f, "bob")
		if w := f.remove(t, ""); w.Code != http.StatusNoContent {
			t.Fatalf("remove = %d %s", w.Code, w.Body)
		}
		n := told(t, f, "bob", "Acme Ltd")[0]
		// Another session of his still has it, and nobody else does.
		told(t, f, "bob", "Acme Ltd")
		for _, other := range []string{"alice", "carol", "dave"} {
			told(t, f, other)
			dismiss(t, f, other, n.ID)
		}
		told(t, f, "bob", "Acme Ltd")

		dismiss(t, f, "bob", n.ID)
		told(t, f, "bob")
		dismiss(t, f, "bob", n.ID)
		if w := f.remove(t, ""); w.Code != http.StatusNotFound {
			t.Fatalf("removing him again = %d %s", w.Code, w.Body)
		}
		told(t, f, "bob")
	})

	t.Run("a removal that is refused", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		carol := session(t, f, "carol")
		if w := do(t, f.s, http.MethodDelete, "/api/teams/acme/members/bob", "", carol); w.Code != http.StatusForbidden {
			t.Fatalf("an editor removing a member = %d %s", w.Code, w.Body)
		}
		told(t, f, "bob")
	})

	for name, tc := range map[string]struct {
		provider string
		sync     func(t *testing.T, f *removalFixture)
	}{
		"removed by the periodic recheck": {auth.ProviderGoogle, func(t *testing.T, f *removalFixture) { f.recheck(t)() }},
		"removed at a sign-in": {auth.ProviderOIDC, func(_ *testing.T, f *removalFixture) {
			r := httptest.NewRequest(http.MethodGet, "/api/auth/callback", nil)
			f.s.syncOIDCGroups(r, auth.ProviderOIDC, auth.User{ID: "bob", Email: "bob@test"}, nil)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := syncedRemovalFixture(t, tc.provider)
			tc.sync(t, f)
			if f.isMember(t, "bob") {
				t.Fatal("bob is still a member")
			}
			n := told(t, f, "bob", "acme")[0]
			tc.sync(t, f)
			told(t, f, "bob", "acme")
			dismiss(t, f, "bob", n.ID)
			tc.sync(t, f)
			told(t, f, "bob")
			told(t, f, "carol")
		})
	}

	t.Run("left by choice", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		if w := do(t, f.s, http.MethodDelete, "/api/teams/acme/members/alice", "", f.alice); w.Code != http.StatusNoContent {
			t.Fatalf("leave = %d %s", w.Code, w.Body)
		}
		if f.isMember(t, "alice") {
			t.Fatal("alice is still a member")
		}
		told(t, f, "alice")
	})

	t.Run("signed out", func(t *testing.T) {
		f := memoryRemovalFixture(t)
		for _, method := range []string{http.MethodGet, http.MethodDelete} {
			path := noticesPath
			if method == http.MethodDelete {
				path += "/x"
			}
			if w := do(t, f.s, method, path, "", nil); w.Code != http.StatusUnauthorized {
				t.Errorf("%s = %d %s", method, w.Code, w.Body)
			}
		}
	})

	t.Run("an admin acting as the person", func(t *testing.T) {
		s, as, _, secret := impServer(t)
		imp := startImp(t, s, as, secret)
		target, err := as.UserByEmail(ctx, "target@test")
		if err != nil {
			t.Fatal(err)
		}
		if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
			t.Fatal(err)
		}
		addMemberDirect(t, as, "acme", target, auth.RoleEditor)
		if err := as.RemoveMemberByOther(ctx, "acme", target.ID); err != nil {
			t.Fatal(err)
		}
		n := noticesOf(t, s, imp)
		if len(n) != 1 {
			t.Fatalf("notices = %+v", n)
		}
		if w := do(t, s, http.MethodDelete, noticesPath+"/"+n[0].ID, "", imp); w.Code != http.StatusForbidden {
			t.Fatalf("impersonated dismissal = %d %s", w.Code, w.Body)
		}
		if got := noticesOf(t, s, imp); len(got) != 1 {
			t.Fatalf("notices after it = %+v", got)
		}
	})
}
