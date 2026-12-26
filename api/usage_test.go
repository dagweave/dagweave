package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// bytesPerGB is the factor between the ledger's bytes and whole decimal gigabytes.
const bytesPerGB = 1_000_000_000

// usageServer builds the world GET /api/usage reads: auth and teams on and the in-memory log ledger the Loki sampler would be filling.
//
// Each user's personal team id is their user id, which is the aliasing the real signup path uses and what makes ownerID resolve to a team when the session has no active-team pin.
func usageServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory, map[string]string) {
	t.Helper()
	as := auth.NewMemoryStore()
	ms := store.NewMemory()
	ctx := context.Background()

	ids := map[string]string{}
	for _, email := range []string{"alice@test", "bob@test"} {
		seedUser(t, as, email, "correct-horse")
		u, err := as.UserByEmail(ctx, email)
		if err != nil {
			t.Fatalf("lookup %s: %v", email, err)
		}
		if err := as.SetEmailVerified(ctx, u.ID); err != nil {
			t.Fatalf("verify %s: %v", email, err)
		}
		if err := as.CreateTeam(ctx, auth.Team{ID: u.ID, Name: email, Personal: true}); err != nil {
			t.Fatalf("CreateTeam %s: %v", email, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: u.ID, UserID: u.ID, Role: auth.RoleOwner}); err != nil {
			t.Fatalf("AddMember %s: %v", email, err)
		}
		ids[email] = u.ID
	}

	s := &Server{
		Store: ms,
		Audit: ms,
		Auth: &Auth{
			Sessions: auth.NewSessions(as, 0),
			Store:    as,
		},
		TeamsEnabled: true,
	}
	return s, as, ms, ids
}

// hostedUsageServer is usageServer with a ledger the test fills directly, so a
// team can have sent logs over months rather than over one real-time scrape.
func hostedUsageServer(t *testing.T) (*Server, *auth.MemoryStore, *store.Memory, map[string]string) {
	t.Helper()
	s, as, ms, ids := usageServer(t)
	s.Store = sentLedger{Memory: ms, sent: &ledgerRows{}}
	return s, as, ms, ids
}

// sendLogs records gb sent evenly over the last days days for the team.
func sendLogs(s *Server, teamID string, gb, days int) {
	now := time.Now()
	s.Store.(sentLedger).sent.addDaily(teamID, now.Add(-day(days)), now, float64(gb)*bytesPerGB/float64(days))
}

func (l sentLedger) EverMeteredLogs(teamID string) (bool, error) {
	rows, _ := l.sent.LogUsageSince(teamID, time.Time{})
	return len(rows) > 0, nil
}

// gbOf is bytes as whole GB, rounded, for figures spread over time in floats.
func gbOf(b uint64) int { return int(math.Round(float64(b) / bytesPerGB)) }

// getUsage calls the mounted route as email through the full handler.
func getUsage(t *testing.T, s *Server, as *auth.MemoryStore, email string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, s, http.MethodGet, "/api/usage", "", issueCookie(t, s, as, email))
}

// decodeUsage reads a 200 body into the view.
func decodeUsage(t *testing.T, w *httptest.ResponseRecorder) logUsageView {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", w.Code, w.Body)
	}
	var got logUsageView
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return got
}

// Users decide what to keep from this, so the failure that matters is one team reading another's. Alice and Bob send two orders of magnitude apart so a crossed read is loud.
func TestLogUsageIsOwnerScoped(t *testing.T) {
	s, as, _, ids := hostedUsageServer(t)
	sendLogs(s, ids["alice@test"], 3, 10)
	sendLogs(s, ids["bob@test"], 260, 10)

	alice := decodeUsage(t, getUsage(t, s, as, "alice@test"))
	if gbOf(alice.SentBytes) != 3 {
		t.Fatalf("alice holds %d bytes, want her own 3 GB", alice.SentBytes)
	}
	bob := decodeUsage(t, getUsage(t, s, as, "bob@test"))
	if gbOf(bob.SentBytes) != 260 {
		t.Fatalf("bob = %+v, want his own 260 GB", bob)
	}

	// Naming another team in the request must change nothing.
	named := do(t, s, http.MethodGet, "/api/usage?teamId="+ids["bob@test"], "", issueCookie(t, s, as, "alice@test"))
	if got := decodeUsage(t, named); gbOf(got.SentBytes) != 3 {
		t.Fatalf("alice asked for bob's team by id and was served %d bytes; one tenant saw another's usage", got.SentBytes)
	}
}

// A team whose logs never reach Loki, on a deployment that hosts none, gets nothing at all: a zero would be a claim about a pipeline dagweave cannot see.
func TestLogUsageWithoutHostedLogsIsNotZero(t *testing.T) {
	s, as, _, ids := hostedUsageServer(t)
	sendLogs(s, ids["alice@test"], 7, 10)

	w := getUsage(t, s, as, "bob@test")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a team with no hosted logs (body %s)", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"sentBytes"`) {
		t.Fatalf("an unmetered team was handed a storage figure: %s", w.Body)
	}
}

// Where this deployment ingests logs, a team sees its figures, all zero, before
// the first line arrives.
func TestLogUsageAnswersAHostedTeamBeforeItsFirstLine(t *testing.T) {
	s, as, _, _ := hostedUsageServer(t)
	s.LogIngest = NewLokiIngest("http://loki:3100", store.NewMemory())

	got := decodeUsage(t, getUsage(t, s, as, "bob@test"))
	if got.SentBytes != 0 || got.Since != "" || got.BytesPerDay != 0 {
		t.Fatalf("a hosted team with nothing sent = %+v, want nothing sent", got)
	}
}

// Reading the usage must not move it, and every read is in the trail.
func TestLogUsageIsFreeToAsk(t *testing.T) {
	s, as, ms, ids := hostedUsageServer(t)
	sendLogs(s, ids["alice@test"], 5, 10)

	first := decodeUsage(t, getUsage(t, s, as, "alice@test"))
	second := decodeUsage(t, getUsage(t, s, as, "alice@test"))
	if first.SentBytes != second.SentBytes {
		t.Fatalf("asking twice moved the figure from %d to %d", first.SentBytes, second.SentBytes)
	}

	events, err := ms.ListAudit(store.AuditFilter{OwnerID: ids["alice@test"], Action: auditActionUsageView})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	// Two opens inside the fold are one row, and it is a read, so "Changes only" hides it.
	if len(events) != 1 || !events[0].Read {
		t.Errorf("%s events = %+v, want one read row", auditActionUsageView, events)
	}
}
