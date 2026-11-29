// The login screen draws "Continue with GitHub" and "Use a passkey" out of one
// config document, and it can only do that because a server with neither still
// answers and names them false. A request that did not answer names nothing at
// all, so the screen has to tell the two apart. This pins the half of that
// distinction the server owns, and the sentence the screen shows for the other
// half, which is public copy on the one page anonymous visitors reach.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// loginFlags is what /api/config told the login screen, and it fails unless the
// route answered: an error is the one thing it must never be.
func loginFlags(t *testing.T, srv *httptest.Server) map[string]any {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/config = %d; the screen reads anything but an answer as a fault, and a box that simply has no GitHub login would show one", resp.StatusCode)
	}
	var cfg map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return cfg
}

func TestConfigNamesTheLoginMethodsABoxDoesNotHave(t *testing.T) {
	as := auth.NewMemoryStore()
	plain := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth:  &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
	}).Handler())
	defer plain.Close()

	cfg := loginFlags(t, plain)
	for _, flag := range []string{"githubOAuth", "googleOAuth", "webauthnEnabled", "emailVerification"} {
		v, ok := cfg[flag]
		if !ok {
			t.Errorf("/api/config leaves %s out entirely, so the login screen has no answer to tell apart from a failed request", flag)
			continue
		}
		if v != false {
			t.Errorf("%s = %v on a box configured with none of it", flag, v)
		}
	}

	gs := auth.NewMemoryStore()
	withGitHub := httptest.NewServer((&Server{
		Store: store.NewMemory(),
		Auth:  &Auth{Sessions: auth.NewSessions(gs, 0), Store: gs, GitHub: fakeOAuth{}},
	}).Handler())
	defer withGitHub.Close()

	if got := loginFlags(t, withGitHub)["githubOAuth"]; got != true {
		t.Errorf("githubOAuth is %v with GitHub configured, so the button the only credential somebody has would never render", got)
	}
}

// Where the sentence lives, and the prop that decides it is said at all.
const (
	loginScreenFile   = "../web/src/AuthScreen.tsx"
	loginScreenAnchor = "configFailed"
)

var signInUnknownCopy = regexp.MustCompile(`const SIGN_IN_OPTIONS_UNKNOWN =\s*"([^"]*)";`)

func TestTheLoginScreenNamesNoMoneyWhenConfigDidNotArrive(t *testing.T) {
	src, err := os.ReadFile(loginScreenFile)
	if err != nil {
		t.Fatal(err)
	}
	body := stripComments(string(src))

	if !strings.Contains(body, loginScreenAnchor) {
		t.Fatalf("%s no longer reads %s, so the screen has gone back to showing a failed lookup as an absence", loginScreenFile, loginScreenAnchor)
	}
	m := signInUnknownCopy.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("%s no longer holds SIGN_IN_OPTIONS_UNKNOWN, so the sentence this guard reads has moved or gone", loginScreenFile)
	}
	if strings.Contains(m[1], "$") {
		t.Errorf("the login screen quotes a price at a stranger who cannot even sign in: %q", m[1])
	}
}
