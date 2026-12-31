//go:build pg_integration && fga_integration

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/dagweave/dagweave/store"
)

func moveStore(t *testing.T, url string) *store.Postgres {
	t.Helper()
	ws, err := store.NewPostgres(context.Background(), url)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(ws.Close)
	return ws
}

func TestTemplateShareMovePostgres(t *testing.T) {
	url := pgtest.Fresh(t)
	server := func(url string) *Server {
		ws := moveStore(t, url)
		as, err := auth.NewPostgresStore(context.Background(), url)
		if err != nil {
			t.Fatalf("auth store: %v", err)
		}
		t.Cleanup(as.Close)
		return &Server{Templates: ws, Audit: ws, Auth: &Auth{Store: as}, TeamsEnabled: true, Authz: BuildEmbeddedChecker(as, true, nil)}
	}
	// One pooled connection is enough for the pass while it holds the lock.
	small := url + "?pool_max_conns=1"
	if strings.Contains(url, "?") {
		small = url + "&pool_max_conns=1"
	}
	s := server(url)
	moveScenario(t, s, server(small))

	// bob's share is back under the name, as an older server would leave it. The real binary moves it before it
	// listens, by the audit log, which it reads with AUDIT_ENABLED unset too.
	name := mintShared(t, s.Templates, "acme", "other")
	if err := s.Authz.Grant(context.Background(), sharedByName(name), "editor", person("bob")); err != nil {
		t.Fatal(err)
	}
	logged := bootServer(t, "DATABASE_URL="+url, "AUTH_ENABLED=true", "ALLOWED_ORIGINS=http://localhost:3000", "TEAMS_ENABLED=true", "RBAC_ENABLED=true")
	want := map[string]string{"acme": "g-acme", "other": "bob g-other"}
	if got := sharesByPlace(t, s.Templates, s.Authz, name); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("shares after a start = %v, want %v\n%s", got, want, logged)
	}
}

// bootServer starts cmd/server with exactly env and returns what it logged before it listened.
func bootServer(t *testing.T, env ...string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "server")
	if out, err := exec.Command("go", "build", "-o", bin, "../cmd/server").CombinedOutput(); err != nil {
		t.Fatalf("build cmd/server: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Env = append([]string{"ADDR=127.0.0.1:0"}, env...)
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	var logged strings.Builder
	for sc := bufio.NewScanner(pipe); sc.Scan(); {
		logged.WriteString(sc.Text() + "\n")
		if strings.Contains(sc.Text(), "listening on") {
			return logged.String()
		}
	}
	t.Fatalf("the server did not start\n%s", logged.String())
	return ""
}

func TestTemplateShareMoveOpenFGA(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)
	storeID, err := fga.GetStoreId()
	if err != nil {
		t.Fatalf("store id: %v", err)
	}
	modelID, err := fga.GetAuthorizationModelId()
	if err != nil {
		t.Fatalf("model id: %v", err)
	}
	url := pgtest.Fresh(t)
	as := auth.NewMemoryStore()
	server := func() *Server {
		checker, err := BuildFGAChecker(as, true, nil, apiURL, storeID, modelID, "")
		if err != nil {
			t.Fatalf("checker: %v", err)
		}
		ws := moveStore(t, url)
		return &Server{Templates: ws, Audit: ws, Auth: &Auth{Store: as}, TeamsEnabled: true, Authz: checker}
	}
	moveScenario(t, server(), server())
}

// moveScenario runs the pass over whichever stores the two servers, which share a database, were built on.
func moveScenario(t *testing.T, s, second *Server) {
	t.Helper()
	ctx := context.Background()
	teams, groups, alice, bob := seedScenario(t, s.Auth.Store)
	name := mintShared(t, s.Templates, teams[0], teams[1])
	old := func(sub authz.Subject) {
		t.Helper()
		if err := s.Authz.Grant(ctx, sharedByName(name), "editor", sub); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	want := func(places map[string]string) {
		t.Helper()
		if got, want := fmt.Sprint(sharesByPlace(t, s.Templates, s.Authz, name)), fmt.Sprint(places); got != want {
			t.Fatalf("shares = %s, want %s", got, want)
		}
	}
	run := func(on *Server) string {
		t.Helper()
		return loggedBy(t, func() { on.MoveTemplateShares(ctx, on.Audit) })
	}
	removals := func(team string) int {
		t.Helper()
		rows, err := s.Audit.ListAudit(store.AuditFilter{OwnerID: team, Action: auditActionGrantRevoke})
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	details, err := json.Marshal(grantAuditDetails(person(bob), "editor", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Audit.AppendAudit(store.AuditEvent{OwnerID: teams[1], Action: auditActionGrantCreate, Outcome: store.AuditOutcomeSuccess,
		ObjectType: "template", ObjectID: name, Details: details}); err != nil {
		t.Fatal(err)
	}

	// A move by the audit log and one by group, and a removal: alice is in both teams and nothing is on record.
	old(person(bob))
	old(group(groups[0]))
	old(person(alice))

	// Another server holds the lock past this one's time: nothing changes and the start goes on.
	if err := second.Templates.WithTemplateShareLock(ctx, func() {
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		loggedBy(t, func() { s.MoveTemplateShares(short, s.Audit) })
	}); err != nil {
		t.Fatalf("lock: %v", err)
	}
	want(map[string]string{"name": alice + " " + bob + " " + groups[0]})

	run(s)
	settled := map[string]string{teams[0]: groups[0], teams[1]: bob}
	want(settled)
	if a, b := removals(teams[0]), removals(teams[1]); a != 1 || b != 1 {
		t.Fatalf("removal rows = %d and %d, want 1 and 1", a, b)
	}

	if out := run(second); out != "" {
		t.Fatalf("second run logged %q", out)
	}
	want(settled)

	// Half done: the new share is written and the old one is still there.
	old(group(groups[0]))
	if out := run(second); !strings.Contains(out, "1 moved to their team's template, 0 removed, 0 left") {
		t.Fatalf("finishing a half-done run logged %q", out)
	}
	want(settled)

	// Two at once: each share is settled by one of them, and a removal is recorded once.
	for i := range 20 {
		old(person(fmt.Sprintf("stranger-%d", i)))
	}
	old(group(groups[1]))
	out := loggedBy(t, func() {
		var wg sync.WaitGroup
		for _, on := range []*Server{s, second} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				on.MoveTemplateShares(ctx, on.Audit)
			}()
		}
		wg.Wait()
	})
	if strings.Count(out, "1 moved to their team's template, 20 removed, 0 left") != 1 || strings.Contains(out, "left the") {
		t.Fatalf("two runs at once logged %q", out)
	}
	want(map[string]string{teams[0]: groups[0], teams[1]: bob + " " + groups[1]})
	if n := removals(teams[0]); n != 21 {
		t.Fatalf("removal rows = %d, want 21", n)
	}
}
