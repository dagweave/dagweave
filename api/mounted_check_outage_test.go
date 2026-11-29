// A permission or plan check that could not reach its backend has not refused
// anybody. Every route read off the mux is sent the same request twice, once
// with both seams answering and once with both failing, and a route whose answer
// changes has to change to 503. None may carry the backend's words.
package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// canOutage is a checker whose decisions fail; grants still read and write through.
type canOutage struct{ authz.Checker }

func (canOutage) Can(context.Context, authz.Subject, authz.Action, authz.Object) (bool, error) {
	return false, driverOutage
}

func (canOutage) ListObjects(context.Context, authz.Subject, authz.Action, string) ([]string, error) {
	return nil, driverOutage
}

type checkedServer struct {
	mux     http.Handler
	session func(*http.Request)
	bearer  func(*http.Request)
	audit   store.AuditStore
}

// checkedServerFor is productionConfigServer with an owner signed in to a team on the widest plan, so a healthy check says yes.
func checkedServerFor(t *testing.T, down bool) checkedServer {
	t.Helper()
	s := productionConfigServer(t)
	as := s.Auth.Store.(*auth.MemoryStore)
	ctx := context.Background()
	owner := mkTeamUser(t, as, "owner@test")
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: owner.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	session, err := s.Auth.Sessions.Issue(ctx, owner.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if err := as.SetActiveTeam(ctx, auth.HashToken(session), "acme"); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if _, err := as.CreateAPIToken(ctx, auth.APIToken{UserID: owner.ID, TeamID: "acme", Name: "runner", TokenHash: hash, Scopes: allScopes()}); err != nil {
		t.Fatalf("create token: %v", err)
	}
	s.Authz = BuildEmbeddedChecker(as, true, nil)
	if down {
		s.Authz = canOutage{s.Authz}
	}
	return checkedServer{mux: s.browserMux(), session: sessionOn(session), bearer: bearerOn(plaintext), audit: s.Audit}
}

func TestAPermissionOrPlanOutageAnswers503WhereverItChangesTheAnswer(t *testing.T) {
	up := checkedServerFor(t, false)
	down := checkedServerFor(t, true)

	changed := 0
	for _, p := range registeredPatterns(t, up.mux.(*http.ServeMux)) {
		if _, open := openBrowserRoutes[p]; open {
			continue
		}
		method, target, unprobeable := probeFor(p)
		if unprobeable != "" {
			continue
		}
		upCred, downCred := up.session, down.session
		if strings.HasPrefix(target, v1Prefix) {
			upCred, downCred = up.bearer, down.bearer
		}
		route := method + " " + target
		healthy := serveOn(up.mux, method, target, "{}", upCred)
		failing := serveOn(down.mux, method, target, "{}", downCred)
		if strings.Contains(failing.Body.String(), driverOutage.Error()) {
			t.Errorf("%s handed the caller the backend's own words: %s", route, failing.Body)
		}
		if failing.Code == healthy.Code {
			continue
		}
		changed++
		if failing.Code != http.StatusServiceUnavailable {
			t.Errorf("%s answered %d with the checks answering and %d with them down; a check that could not answer is a 503", route, healthy.Code, failing.Code)
		}
	}
	// A fixture whose checks nobody reaches would change nothing and pass.
	if changed < 20 {
		t.Fatalf("only %d routes answered differently with the checks down, so this is not reaching them", changed)
	}

	events, err := down.audit.ListAudit(store.AuditFilter{OwnerID: "acme"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	failed := 0
	for _, e := range events {
		if e.Outcome != store.AuditOutcomeFailure {
			continue
		}
		failed++
		if strings.Contains(string(e.Details), driverOutage.Error()) {
			t.Errorf("the %s audit row carries the backend's words, and the team's admins read that trail: %s", e.Action, e.Details)
		}
	}
	if failed == 0 {
		t.Fatal("no failed check reached the audit trail, so the row above was never tested")
	}
}
