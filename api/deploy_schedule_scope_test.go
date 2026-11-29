// Deploy-schedule against dispatch scoping, driven through the real mux so the route
// the SPA posts to is the one being gated. Argo's cron controller fires a schedule's
// children itself, so the install is the only moment a refusal can happen.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// browserFor mints a session pinned to teamID and hands back a client carrying it,
// which is what activeTeamID reads. reqAsTeam's context overlay does not survive the mux.
func browserFor(t *testing.T, as *auth.MemoryStore, srv *httptest.Server, uid, teamID string) *http.Client {
	t.Helper()
	token := "session-" + uid + "-" + teamID
	if err := as.CreateSession(context.Background(), auth.Session{
		TokenHash:    auth.HashToken(token),
		UserID:       uid,
		CreatedAt:    time.Now(),
		ExpiresAt:    time.Now().Add(time.Hour),
		LastSeenAt:   time.Now(),
		ActiveTeamID: &teamID,
	}); err != nil {
		t.Fatalf("CreateSession for %s: %v", uid, err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: sessionCookie, Value: token, Path: "/"}})
	return &http.Client{Jar: jar}
}

// deployScheduleAs posts the picker's body and reports the status with the body, so
// a case can say what came back when it is not what it wanted.
func deployScheduleAs(t *testing.T, c *http.Client, base, wfID, connID, argoInstanceID, namespace string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"connectorId":%q,"argoInstanceId":%q,"namespace":%q}`, connID, argoInstanceID, namespace)
	req, err := http.NewRequest(http.MethodPost, base+"/api/workflows/"+wfID+"/deploy-schedule", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("build deploy-schedule request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// The SPA sends it on every write, and without it the mux answers before the handler.
	req.Header.Set(csrfHeader, "XMLHttpRequest")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("post deploy-schedule: %v", err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	if _, err := out.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read deploy-schedule body: %v", err)
	}
	return resp.StatusCode, out.String()
}

// cronWorkflowFor saves a CronWorkflow-kind canvas owned by acme, which is the only
// kind deploy-schedule will apply.
func cronWorkflowFor(t *testing.T, mem *store.Memory, name, spec string) string {
	t.Helper()
	ir := fmt.Appendf(nil,
		`{"workflowId":%q,"name":%q,"kind":"CronWorkflow","cron":{"schedule":%q},"nodes":[],"edges":[]}`,
		name, name, spec)
	id, err := mem.Create(ir, name, "", "acme")
	if err != nil {
		t.Fatalf("save %s: %v", name, err)
	}
	return id
}

// cronInstalls reports the (instance, namespace) targets the connector was actually
// asked to install a CronWorkflow on, which is the only record of what left dagweave.
func cronInstalls(s *Server, connectorID string) [][2]string {
	var out [][2]string
	for _, cmd := range s.Dispatcher.drain(connectorID) {
		apply := cmd.GetApplyCronWorkflow()
		if apply == nil {
			continue
		}
		out = append(out, [2]string{apply.GetTarget().GetArgoInstanceId(), apply.GetTarget().GetNamespace()})
	}
	return out
}

// scheduleScopeFixture is scopeServer with a CronWorkflow to deploy, a live server,
// and bob holding a real dispatch grant on (inst-1, prod) and on nothing else. Without
// a grant every refusal below would pass against an empty scope set and prove nothing.
func scheduleScopeFixture(t *testing.T) (*Server, *store.Memory, *httptest.Server, *http.Client, string, string) {
	t.Helper()
	s, mem, as, connID, _ := scopeServer(t)
	// scopeServer's handlers are called directly, so it needs no session verifier; the mux does.
	s.Auth.Sessions = auth.NewSessions(as, 0)
	wfID := cronWorkflowFor(t, mem, "nightly", "0 3 * * *")

	sc, err := mem.EnsureDispatchScope(store.DispatchScope{
		OwnerID: "acme", ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("EnsureDispatchScope: %v", err)
	}
	if err := s.Authz.Grant(context.Background(), authz.Object{Type: "namespace", ID: sc.ID},
		authz.RelationDispatcher, authz.Subject{UserID: "bob"}); err != nil {
		t.Fatalf("Grant: %v", err)
	}
	enforce(t, as)

	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, mem, srv, browserFor(t, as, srv, "bob", "acme"), connID, wfID
}

// bob is an editor, so capRun is his but capDispatch is not, and no coarse role reaches
// it. Without the gate the second call below would install a standing CronWorkflow in a
// namespace he cannot start a run in, and Argo's cron controller would fire it forever.
func TestDeployScheduleRefusesANamespaceTheCallerCannotDispatchTo(t *testing.T) {
	s, mem, srv, bob, connID, wfID := scheduleScopeFixture(t)

	// Fatally and first, or a caller who could deploy nowhere would fail below for the wrong reason.
	if code, body := deployScheduleAs(t, bob, srv.URL, wfID, connID, "inst-1", "prod"); code != http.StatusOK {
		t.Fatalf("deploy into the granted namespace: status %d: %s", code, body)
	}

	code, body := deployScheduleAs(t, bob, srv.URL, wfID, connID, "inst-1", "secret")
	if code != http.StatusForbidden {
		t.Fatalf("deploy into an ungranted namespace: status %d, want 403: %s", code, body)
	}

	// The same namespace name on a cluster nobody granted is still a cluster nobody granted.
	if code, body := deployScheduleAs(t, bob, srv.URL, wfID, connID, "inst-2", "prod"); code != http.StatusForbidden {
		t.Fatalf("deploy into prod on an ungranted instance: status %d, want 403: %s", code, body)
	}

	// What actually left dagweave, which is the half a status code cannot show.
	installs := cronInstalls(s, connID)
	if len(installs) != 1 || installs[0] != [2]string{"inst-1", "prod"} {
		t.Fatalf("connector was asked to install on %v, want only the granted (inst-1, prod)", installs)
	}

	events := deniedEvents(t, mem)
	if len(events) != 2 {
		t.Fatalf("recorded %d dispatch refusals, want 2; a refused install is exactly the event the trail is for", len(events))
	}
	named := map[string]bool{}
	for _, e := range events {
		var details map[string]any
		if err := json.Unmarshal(e.Details, &details); err != nil {
			t.Fatalf("decode audit details: %v", err)
		}
		named[fmt.Sprint(details["namespace"])] = true
		if e.ActorUserID != "bob" {
			t.Fatalf("audit actor = %q, want bob; a schedule has no trigger to blame", e.ActorUserID)
		}
	}
	if !named["secret"] || !named["prod"] {
		t.Fatalf("refusals named %v, want both namespaces the two refused installs asked for", named)
	}
}

// A team that never turned scoping on deploys a schedule as it always did. This catches
// a gate placed above the enforcement switch.
func TestUnscopedTeamDeploysScheduleUnchanged(t *testing.T) {
	s, mem, as, connID, _ := scopeServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	wfID := cronWorkflowFor(t, mem, "nightly", "0 3 * * *")
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	// No enforce, no scope rows, no grants, and alice holds no dispatch anywhere.
	alice := browserFor(t, as, srv, "alice", "acme")
	if code, body := deployScheduleAs(t, alice, srv.URL, wfID, connID, "inst-1", "prod"); code != http.StatusOK {
		t.Fatalf("an unconfigured team was refused its own schedule: status %d: %s", code, body)
	}
	if installs := cronInstalls(s, connID); len(installs) != 1 {
		t.Fatalf("connector was asked to install on %v, want the one target the deploy named", installs)
	}
	if got := deniedEvents(t, mem); len(got) != 0 {
		t.Fatalf("an unconfigured team recorded %d dispatch refusals, want 0", len(got))
	}
	if scopes, _ := mem.ListDispatchScopes("acme"); len(scopes) != 0 {
		t.Fatalf("deploying created %d scope rows, want 0; rows appear on grant, not on deploy", len(scopes))
	}
}
