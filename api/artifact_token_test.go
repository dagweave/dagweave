// The cases that matter are the refusals: a caller who cannot read the run gets no capability for its artifacts, and a caller who can gets one for the object asked for and nothing else. The mint is the only place the run-read decision is made, because the artifact origin never sees a session.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const (
	artifactOrigin = "https://dagweaveusercontent.com"
	reportKey      = "runs/r1/report.html"
	logsKey        = "runs/r1/main.log"
)

// twoArtifactRun is a finished run carrying two artifacts in one bucket, which is what makes "one artifact" a claim worth checking.
func twoArtifactRun(t *testing.T, st *store.Memory, owner string) string {
	t.Helper()
	arts, err := json.Marshal([]runArtifact{
		{Name: "report", Bucket: "artifacts", Key: reportKey},
		{Name: "logs", Bucket: "artifacts", Key: logsKey},
	})
	if err != nil {
		t.Fatalf("marshal artifacts: %v", err)
	}
	id, err := st.CreateRun(store.Run{OwnerID: owner, Phase: "SUCCEEDED", Artifacts: arts})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	return id
}

// mintFor drives the handler as uid and hands back the recorder.
func mintFor(s *Server, runID, uid, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodPost, body, uid)
	r.SetPathValue("id", runID)
	s.mintArtifactToken(w, r)
	return w
}

func artifactServer(st *store.Memory) (*Server, *mintCounter) {
	tokens := &mintCounter{ArtifactTokenStore: st}
	return &Server{Store: st, Runs: st, ArtifactTokens: tokens, ArtifactOrigin: artifactOrigin}, tokens
}

// TestMintArtifactTokenNamesOneArtifact is the shape of the capability: a URL on
// the artifact origin whose token resolves to the one object asked for.
func TestMintArtifactTokenNamesOneArtifact(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, tokens := artifactServer(st)

	w := mintFor(s, runID, "u1", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("mint status %d, want 200: %s", w.Code, w.Body)
	}
	var got artifactTokenResponse
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	prefix := artifactOrigin + artifactCapabilityPath
	if !strings.HasPrefix(got.URL, prefix) {
		t.Fatalf("minted %q, want it on the artifact origin (%q); bytes on the app origin are a first-party "+
			"script with the session cookie behind them", got.URL, prefix)
	}
	if got.ExpiresAt.After(time.Now().Add(time.Hour)) {
		t.Fatalf("the capability lives until %v, which is not a matter of minutes", got.ExpiresAt)
	}

	tok, err := st.ArtifactTokenByHash(store.HashToken(strings.TrimPrefix(got.URL, prefix)), time.Now())
	if err != nil {
		t.Fatalf("the minted URL's token resolves to nothing: %v", err)
	}
	if tok.RunID != runID || tok.Key != reportKey {
		t.Fatalf("the URL opens %+v, want %s of run %s", tok, reportKey, runID)
	}
	if tok.OwnerID != "u1" {
		t.Fatalf("the capability records owner %q, want u1; the redeeming request has no session, so this "+
			"is the only thing its read of the run can be scoped by", tok.OwnerID)
	}
	if tokens.minted != 1 {
		t.Fatalf("one mint recorded %d capabilities, want 1", tokens.minted)
	}
}

// TestMintArtifactTokenAnotherOwnersRun: the owner-scoped load is the first of
// the three gates, and a held run id from another team must not get past it.
func TestMintArtifactTokenAnotherOwnersRun(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, tokens := artifactServer(st)

	w := mintFor(s, runID, "u2", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("another tenant minting on a held run id: status %d, want 404; a capability handed out "+
			"here is readable with no session at all", w.Code)
	}
	if tokens.minted != 0 {
		t.Fatalf("%d capabilities were recorded for a refused caller", tokens.minted)
	}
}

// TestMintArtifactTokenRBACDenied isolates the authorize gate: the caller here
// owns the run, so the owner-scoped load would hand it over, and run:read is the
// only thing standing between them and a capability for its bytes.
func TestMintArtifactTokenRBACDenied(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, tokens := artifactServer(st)
	// Use a checker that refuses this action: an empty role on a team whose id is your own user id is the OWNER (authz/embedded.go), and every coarse role holds capRunArtifacts, so no role denies this action. allowOnly says what the fixture means: the handler asks before it mints.
	s.Authz = allowing()

	body := `{"bucket":"artifacts","key":"` + reportKey + `"}`
	if w := mintFor(s, runID, "u1", body); w.Code != http.StatusForbidden {
		t.Fatalf("a caller authorize refused: status %d, want 403; this is "+
			"the gate three endpoints once shipped without", w.Code)
	}
	if tokens.minted != 0 {
		t.Fatalf("%d capabilities were recorded for a caller authorize refused", tokens.minted)
	}
	// The same request with the action allowed still works, so the case above is the gate and not a broken fixture.
	s.Authz = checkerFor("u1", authz.RoleViewer)
	if w := mintFor(s, runID, "u1", body); w.Code != http.StatusOK {
		t.Fatalf("a viewer on the owning team, with RBAC on: status %d, want 200: %s", w.Code, w.Body)
	}
}

// TestMintArtifactTokenNeedsRunArtifacts: a caller holding run:read (the run's
// name, phase and duration) is refused the capability that opens what the run
// wrote. Pointing the gate back at ActionRunRead turns the first case green while
// nothing else moves.
func TestMintArtifactTokenNeedsRunArtifacts(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, tokens := artifactServer(st)
	body := `{"bucket":"artifacts","key":"` + reportKey + `"}`

	s.Authz = allowing(authz.ActionRunRead)
	if w := mintFor(s, runID, "u1", body); w.Code != http.StatusForbidden {
		t.Fatalf("run:read without run:artifacts: status %d, want 403; seeing that a run happened is not "+
			"being handed the rows it failed on", w.Code)
	}
	if tokens.minted != 0 {
		t.Fatalf("%d capabilities were recorded for a caller holding only run:read", tokens.minted)
	}

	// The same request with the action the gate names, so the refusal above is the gate and not a broken fixture.
	s.Authz = allowing(authz.ActionRunArtifacts)
	if w := mintFor(s, runID, "u1", body); w.Code != http.StatusOK {
		t.Fatalf("run:artifacts on a run the caller owns: status %d, want 200: %s", w.Code, w.Body)
	}
}

// TestRunDetailOffersTheViewerOnRunArtifacts: the View control is drawn from
// artifactViewer, so a caller who would be refused the mint must not be shown it.
// The flag is also what says the deployment can serve bytes at all, and one half
// going false has to be enough.
func TestRunDetailOffersTheViewerOnRunArtifacts(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, _ := artifactServer(st)
	s.ArtifactBytes = &fakeArtifactSource{}
	s.AllowedOrigins = []string{appOrigin}

	detail := func(t *testing.T) runDetail {
		t.Helper()
		w := httptest.NewRecorder()
		r := reqAs(http.MethodGet, "", "u1")
		r.SetPathValue("id", runID)
		s.getRun(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET run = %d, want 200: %s", w.Code, w.Body)
		}
		var d runDetail
		if err := json.NewDecoder(w.Body).Decode(&d); err != nil {
			t.Fatalf("decode detail: %v", err)
		}
		return d
	}

	s.Authz = allowing(authz.ActionRunRead, authz.ActionRunArtifacts)
	if !detail(t).ArtifactViewer {
		t.Fatal("a caller holding run:artifacts was offered no viewer, so every case below passes for the wrong reason")
	}
	s.Authz = allowing(authz.ActionRunRead)
	if detail(t).ArtifactViewer {
		t.Fatal("the run detail offered a View button to a caller the mint behind it refuses")
	}
}

// TestMintArtifactTokenAdoptedRunNeedsDispatch: an adopted run is only visible
// to whoever holds dispatch on its connector, and requireMaySeeRun is where that
// is decided for every other run read.
func TestMintArtifactTokenAdoptedRunNeedsDispatch(t *testing.T) {
	st := store.NewMemory()
	arts, _ := json.Marshal([]runArtifact{{Name: "report", Bucket: "artifacts", Key: reportKey}})
	runID, err := st.CreateRun(store.Run{OwnerID: "u1", Phase: "SUCCEEDED", Adopted: true, ConnectorID: "conn-1", Artifacts: arts})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	s, tokens := artifactServer(st)
	s.Authz = checkerFor("u1", authz.RoleEditor)

	w := mintFor(s, runID, "u1", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("an editor with no dispatch grant minting on an adopted run: status %d, want 404; the run "+
			"detail refuses to show it and this would hand out its bytes", w.Code)
	}
	if tokens.minted != 0 {
		t.Fatalf("%d capabilities were recorded on a run the caller may not see", tokens.minted)
	}
}

// TestMintArtifactTokenObjectNotOnTheRun: the object is named by the caller, so without this check a capability for a run's artifacts is a capability for every object the read credentials reach.
func TestMintArtifactTokenObjectNotOnTheRun(t *testing.T) {
	st := store.NewMemory()
	runID := twoArtifactRun(t, st, "u1")
	s, tokens := artifactServer(st)

	for _, tc := range []struct {
		name string
		body string
	}{
		{"a key this run never wrote", `{"bucket":"artifacts","key":"runs/somebody-elses/report.html"}`},
		{"another bucket entirely", `{"bucket":"secrets","key":"` + reportKey + `"}`},
		{"the prefix rather than the object", `{"bucket":"artifacts","key":"runs/r1/"}`},
		{"no object at all", `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if w := mintFor(s, runID, "u1", tc.body); w.Code != http.StatusNotFound {
				t.Fatalf("status %d, want 404", w.Code)
			}
		})
	}
	if tokens.minted != 0 {
		t.Fatalf("%d capabilities were minted for objects the run never produced", tokens.minted)
	}
}

// TestArtifactMintUnmountedWithoutAnOrigin: no artifact domain, no route, so no
// URL resolves to the app and renders hostile HTML first-party.
func TestArtifactMintUnmountedWithoutAnOrigin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		origin  string
		allowed []string
		want    bool
	}{
		{"unset", "", nil, false},
		{"a domain of its own", artifactOrigin, []string{"https://app.dagweave.com"}, true},
		{"also in the CORS allowlist", artifactOrigin, []string{"https://app.dagweave.com", artifactOrigin}, false},
		{"in the allowlist with the trailing slash an operator types", artifactOrigin, []string{artifactOrigin + "/"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{ArtifactOrigin: tc.origin, AllowedOrigins: tc.allowed}
			if got := s.artifactOriginUsable(); got != tc.want {
				t.Fatalf("artifactOriginUsable() = %v, want %v; an origin the app trusts for credentialed "+
					"CORS is not a place to put bytes a workflow wrote", got, tc.want)
			}
		})
	}
}

// mintCounter watches the seam itself, so a refusal that records a capability on its way out cannot pass as a refusal.
type mintCounter struct {
	store.ArtifactTokenStore
	minted int
}

func (c *mintCounter) MintArtifactToken(ownerID, runID, bucket, key string, expiresAt time.Time) (string, error) {
	c.minted++
	return c.ArtifactTokenStore.MintArtifactToken(ownerID, runID, bucket, key, expiresAt)
}
