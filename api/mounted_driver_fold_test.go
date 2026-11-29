// What five guards answer when their membership read fails instead of missing. A
// failed read must not become "the team is not there" (404) or "the caller is not
// in it" (403), since a caller does not retry either, and a wrapped miss must still
// read as a miss. The store is membershipOutage from
// api/mounted_billing_guard_test.go, which stands in for GetMembership alone so
// every route below still runs end to end.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// driverOutage is what a pool that cannot be reached looks like: not a sentinel,
// and its text is asserted on every 500 below so the status is provably this read.
var driverOutage = errors.New("the pool is gone")

// wrappedMiss is the miss with context on it, which nothing in the tree adds
// today. Every guard here has to keep reading it as a miss anyway, or the first
// caller to add a %w turns a refusal into an outage.
func wrappedMiss() error { return fmt.Errorf("loading the membership: %w", auth.ErrMemberNotFound) }

// teamOutageServer is a teams-on server where owner@test owns one team and holds
// a session pinned to it, with GetMembership answering read instead of reading.
func teamOutageServer(t *testing.T, read error) (*Server, string, string) {
	t.Helper()
	s, as := teamServer()
	s.TeamsEnabled = true
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")
	token := teamSession(t, s, as, owner, tid)
	s.Auth.Store = membershipOutage{as, read}
	return s, tid, token
}

// assertOutageBody checks a 500 keeps the driver's own words to itself. The status
// already tells an outage (500) from a miss (404), and in production the driver's
// text is a pgx connection failure with the host, the user, the database and the
// port in it.
func assertOutageBody(t *testing.T, route string, read error, w *httptest.ResponseRecorder) {
	t.Helper()
	if read == driverOutage && strings.Contains(w.Body.String(), driverOutage.Error()) {
		t.Errorf("%s handed the caller the driver's own words: %s", route, w.Body.String())
	}
}

// TestTeamManagerGuardTellsAnOutageFromAMissThroughTheMountedRoute drives the
// notifications read, one of the thirteen routes behind requireTeamManager, with
// the guard's membership read answering four ways. The miss is driven bare and
// wrapped because both are a caller who is not in the team, and neither may
// become the 500 the outage gets.
func TestTeamManagerGuardTellsAnOutageFromAMissThroughTheMountedRoute(t *testing.T) {
	rows := []struct {
		name string
		read error
		want int
	}{
		{"reads the row", nil, http.StatusOK},
		{"bare miss", auth.ErrMemberNotFound, http.StatusNotFound},
		{"wrapped miss", wrappedMiss(), http.StatusNotFound},
		{"cannot read", driverOutage, http.StatusInternalServerError},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			s, tid, token := teamOutageServer(t, row.read)
			w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/teams/"+tid+"/notifications", nil), token)
			if w.Code != row.want {
				t.Fatalf("notifications with a membership read that %s: %d, want %d: %s", row.name, w.Code, row.want, w.Body.String())
			}
			assertOutageBody(t, "notifications", row.read, w)
		})
	}
}

// TestRosterGateTellsAnOutageFromAMissThroughTheMountedRoute is the same fold in
// the roster route, where a 404 is right only when the store said the caller is not
// in the team.
func TestRosterGateTellsAnOutageFromAMissThroughTheMountedRoute(t *testing.T) {
	rows := []struct {
		name string
		read error
		want int
	}{
		{"reads the row", nil, http.StatusOK},
		{"bare miss", auth.ErrMemberNotFound, http.StatusNotFound},
		{"wrapped miss", wrappedMiss(), http.StatusNotFound},
		{"cannot read", driverOutage, http.StatusInternalServerError},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			s, tid, token := teamOutageServer(t, row.read)
			w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/teams/"+tid+"/members", nil), token)
			if w.Code != row.want {
				t.Fatalf("roster with a membership read that %s: %d, want %d: %s", row.name, w.Code, row.want, w.Body.String())
			}
			assertOutageBody(t, "roster", row.read, w)
		})
	}
}

// TestSwitchTeamTellsAnOutageFromAMissThroughTheMountedRoute is the worst case: a
// pool that cannot be read must not tell a member they do not belong to their own
// team, a 403 they will not retry.
func TestSwitchTeamTellsAnOutageFromAMissThroughTheMountedRoute(t *testing.T) {
	rows := []struct {
		name string
		read error
		want int
	}{
		{"reads the row", nil, http.StatusOK},
		{"bare miss", auth.ErrMemberNotFound, http.StatusForbidden},
		{"wrapped miss", wrappedMiss(), http.StatusForbidden},
		{"cannot read", driverOutage, http.StatusInternalServerError},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			s, tid, token := teamOutageServer(t, row.read)
			w := throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/teams/switch",
				strings.NewReader(`{"teamId":"`+tid+`"}`)), token)
			if w.Code != row.want {
				t.Fatalf("switch with a membership read that %s: %d, want %d: %s", row.name, w.Code, row.want, w.Body.String())
			}
			assertOutageBody(t, "switch", row.read, w)
		})
	}
}

// TestListTeamsTellsAnOutageFromAMissThroughTheMountedRoute drives the switcher's
// own list. A miss keeps the empty role, because
// ListTeamsForUser named the team a line above and the row leaving between the
// two calls is nothing the caller can act on; only a failure changes.
func TestListTeamsTellsAnOutageFromAMissThroughTheMountedRoute(t *testing.T) {
	rows := []struct {
		name string
		read error
		want int
		role string
	}{
		{"reads the row", nil, http.StatusOK, auth.RoleOwner.String()},
		{"bare miss", auth.ErrMemberNotFound, http.StatusOK, ""},
		{"wrapped miss", wrappedMiss(), http.StatusOK, ""},
		{"cannot read", driverOutage, http.StatusInternalServerError, ""},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			s, _, token := teamOutageServer(t, row.read)
			w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/teams", nil), token)
			if w.Code != row.want {
				t.Fatalf("list teams with a membership read that %s: %d, want %d: %s", row.name, w.Code, row.want, w.Body.String())
			}
			if row.read == driverOutage {
				assertOutageBody(t, "list teams", row.read, w)
				return
			}
			var out struct {
				Teams []teamView `json:"teams"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode %s: %v", w.Body.String(), err)
			}
			if len(out.Teams) != 1 || out.Teams[0].Role != row.role {
				t.Fatalf("list teams with a membership read that %s: %+v, want one team with role %q", row.name, out.Teams, row.role)
			}
		})
	}
}

// TestRoleAdapterTellsAWrappedMissFromAnOutageThroughTheMountedRoute drives the
// RBAC gate on ?mode=registry, whose only role read is membershipAdapter.Role.
// The wrapped row is the case that matters: an adapter that compared with == would
// read a wrapped miss as a failed check, and the gate would refuse an editor with
// a 503.
func TestRoleAdapterTellsAWrappedMissFromAnOutageThroughTheMountedRoute(t *testing.T) {
	rows := []struct {
		name string
		read error
		want int
	}{
		{"reads the row", nil, http.StatusOK},
		{"bare miss", auth.ErrMemberNotFound, http.StatusForbidden},
		{"wrapped miss", wrappedMiss(), http.StatusForbidden},
		{"cannot read", driverOutage, http.StatusServiceUnavailable},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			s, as, _, editor := compileRegistryServer(t)
			// Only the checker's store is swapped, so the session and the mint still read the real one.
			s.Authz = BuildEmbeddedChecker(membershipOutage{as, row.read}, true, nil)

			w := compileThroughTheMount(s, "registry", pinnedSession(t, s, as, editor))
			if w.Code != row.want {
				t.Fatalf("registry compile with a role read that %s: %d, want %d: %s", row.name, w.Code, row.want, w.Body.String())
			}
			assertOutageBody(t, "registry compile", row.read, w)
		})
	}
}
