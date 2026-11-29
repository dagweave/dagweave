// What the handlers that write a sentinel themselves answer, driven through the
// mux. These never went through writeSentinelErr, so the writer's own tests do not
// cover them, and two of them picked a different status from the read beside them.
package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// ghostTeamServer is mountedTeamServer with the two switch surfaces wired and a
// session pinned to a team that has a membership row and no team row. That pair
// is what gets a caller past member:manage and into a store call that answers
// ErrTeamNotFound, which is otherwise only reachable by racing a team delete.
// The default plan carries FeatRBACFine so the missing team still clears it.
func ghostTeamServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, mem, as := mountedTeamServer(t)
	s.SASpecs = mem
	s.DispatchScopes = mem

	ctx := t.Context()
	if err := as.CreateUser(ctx, auth.User{ID: "ghostadmin", Email: "ghostadmin@test"}); err != nil {
		t.Fatalf("CreateUser ghostadmin: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "ghost", UserID: "ghostadmin", Role: auth.RoleOwner}); err != nil {
		t.Fatalf("AddMember ghostadmin: %v", err)
	}
	token, err := s.Auth.Sessions.Issue(ctx, "ghostadmin")
	if err != nil {
		t.Fatalf("Issue ghostadmin: %v", err)
	}
	if err := as.SetActiveTeam(ctx, auth.HashToken(token), "ghost"); err != nil {
		t.Fatalf("SetActiveTeam ghost: %v", err)
	}
	return s, token
}

// TestTeamSwitchesAgreeWithTheirReadsThroughTheMountedRoute: both switches are a
// GET and a PUT over one team column, and both must answer the same status for the
// same sentinel on the same team, so each row drives both verbs and requires one answer.
func TestTeamSwitchesAgreeWithTheirReadsThroughTheMountedRoute(t *testing.T) {
	s, ghost := ghostTeamServer(t)

	switches := []struct{ name, path, body string }{
		{"sa-approval", "/api/sa-approval", `{"autoApprove":true}`},
		{"dispatch-scoping", "/api/dispatch-scoping", `{"mode":"enforce"}`},
	}
	for _, sw := range switches {
		t.Run(sw.name, func(t *testing.T) {
			read := throughTheMount(s, httptest.NewRequest(http.MethodGet, sw.path, nil), ghost)
			if read.Code != http.StatusNotFound {
				t.Fatalf("GET %s for a team that is not there: %d, want 404: %s", sw.path, read.Code, read.Body.String())
			}
			write := throughTheMount(s, httptest.NewRequest(http.MethodPut, sw.path, strings.NewReader(sw.body)), ghost)
			if write.Code != read.Code {
				t.Errorf("PUT %s answered %d where its own GET answers %d, for the same missing team: %s",
					sw.path, write.Code, read.Code, write.Body.String())
			}
		})
	}
}

// TestTeamSwitchesStillWriteThroughTheMountedRoute checks that a real team still
// gets through: a 404 there would mean the route is broken.
func TestTeamSwitchesStillWriteThroughTheMountedRoute(t *testing.T) {
	s, mem, as := mountedTeamServer(t)
	s.SASpecs = mem
	s.DispatchScopes = mem
	alice := sessionFor(t, s, as, "alice")

	writes := []struct{ name, path, body string }{
		{"sa-approval", "/api/sa-approval", `{"autoApprove":true}`},
		{"dispatch-scoping", "/api/dispatch-scoping", `{"mode":"enforce"}`},
	}
	for _, wr := range writes {
		t.Run(wr.name, func(t *testing.T) {
			w := throughTheMount(s, httptest.NewRequest(http.MethodPut, wr.path, strings.NewReader(wr.body)), alice)
			if w.Code != http.StatusOK {
				t.Fatalf("PUT %s for acme: %d, want 200: %s", wr.path, w.Code, w.Body.String())
			}
		})
	}
	team, err := as.GetTeam(t.Context(), "acme")
	if err != nil {
		t.Fatalf("GetTeam acme: %v", err)
	}
	if !team.SAAutoApprove {
		t.Error("acme's auto-approve is off after a PUT that answered 200")
	}
	if team.DispatchScoping != auth.DispatchScopingEnforce {
		t.Errorf("acme's dispatch scoping is %q after a PUT that answered 200, want enforce", team.DispatchScoping)
	}
}

// TestWriteSentinelErrAnswersEverySentinelItMaps covers the map itself, including
// the group not-found case no route can reach: every handler that could raise it
// loads the group first and answers 404 there, so only a delete landing between
// those two calls gets this far. A merge that drops a row from the map fails here.
func TestWriteSentinelErrAnswersEverySentinelItMaps(t *testing.T) {
	mapped := []struct {
		err  error
		want int
	}{
		{store.ErrNotFound, http.StatusNotFound},
		{auth.ErrTeamNotFound, http.StatusNotFound},
		{auth.ErrMemberNotFound, http.StatusNotFound},
		{auth.ErrInviteNotFound, http.StatusNotFound},
		{auth.ErrGroupNotFound, http.StatusNotFound},
		{auth.ErrGroupExists, http.StatusConflict},
		{errors.New("the pool is gone"), http.StatusInternalServerError},
	}
	for _, m := range mapped {
		t.Run(m.err.Error(), func(t *testing.T) {
			for name, err := range map[string]error{
				"bare":    m.err,
				"wrapped": fmt.Errorf("writing the row: %w", m.err),
			} {
				w := httptest.NewRecorder()
				writeSentinelErr(w, err)
				if w.Code != m.want {
					t.Errorf("a %s %v answered %d, want %d", name, m.err, w.Code, m.want)
				}
			}
		})
	}
}

// TestWriteAuthzErrReadsAWrappedCarrier is not driven through the mount because
// no route wraps one yet. It fails as soon as a refusal gains context, which would
// otherwise turn every 402, 403 and 404 into a 500.
func TestWriteAuthzErrReadsAWrappedCarrier(t *testing.T) {
	statuses := []int{http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound}
	for _, want := range statuses {
		t.Run(http.StatusText(want), func(t *testing.T) {
			carrier := &httpError{status: want, err: errors.New("denied")}
			for name, err := range map[string]error{
				"bare":    error(carrier),
				"wrapped": fmt.Errorf("checking the run: %w", carrier),
			} {
				w := httptest.NewRecorder()
				writeAuthzErr(w, err)
				if w.Code != want {
					t.Errorf("a %s carrier answered %d, want %d: %s", name, w.Code, want, w.Body.String())
				}
			}
		})
	}
}
