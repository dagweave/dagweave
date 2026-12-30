package ghapp

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testAppID = "4288517"

// newTestKey returns a fresh RSA key for a test. 2048 bits is the smallest key
// GitHub accepts; it keeps key generation fast.
func newTestKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func pkcs1PEM(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	return pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
}

func pkcs8PEM(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

// newTestClient builds a Client signing with key and talking to baseURL.
func newTestClient(t *testing.T, key *rsa.PrivateKey, baseURL string) *Client {
	t.Helper()
	c, err := New(Config{AppID: testAppID, PrivateKey: pkcs1PEM(t, key), BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// verifyAppJWT parses and validates a bearer App JWT against key's public half,
// returning its claims. It fails the test on any verification error.
func verifyAppJWT(t *testing.T, raw string, key *rsa.PrivateKey) *jwt.RegisteredClaims {
	t.Helper()
	claims := &jwt.RegisteredClaims{}
	// Skip time-based claim validation: tests sign with an injected fixed clock,
	// so exp is asserted explicitly rather than against the wall clock.
	tok, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) {
		return &key.PublicKey, nil
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithoutClaimsValidation())
	if err != nil {
		t.Fatalf("verify app jwt: %v", err)
	}
	if tok.Method.Alg() != "RS256" {
		t.Fatalf("alg = %q, want RS256", tok.Method.Alg())
	}
	return claims
}

// bearer strips the "Bearer " prefix from an Authorization header value.
func bearer(t *testing.T, r *http.Request) string {
	t.Helper()
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		t.Fatalf("missing bearer authorization header, got %q", r.Header.Get("Authorization"))
	}
	return raw
}

// TestParsePrivateKey covers both accepted PEM encodings plus the rejection
// paths, so a malformed key fails loudly at construction.
func TestParsePrivateKey(t *testing.T) {
	key := newTestKey(t)
	tests := []struct {
		name    string
		pem     []byte
		wantErr bool
	}{
		{"pkcs1", pkcs1PEM(t, key), false},
		{"pkcs8", pkcs8PEM(t, key), false},
		{"empty", nil, true},
		{"garbage", []byte("not a pem"), true},
		{"wrong type", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{1, 2, 3}}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parsePrivateKey(tt.pem)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

// TestAppJWTClaims asserts the App JWT signs with RS256, issues as the App id,
// and never exceeds GitHub's 10-minute lifetime ceiling.
func TestAppJWTClaims(t *testing.T) {
	key := newTestKey(t)
	c := newTestClient(t, key, "")

	now := time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC)
	raw, err := c.appJWT(now)
	if err != nil {
		t.Fatal(err)
	}
	claims := verifyAppJWT(t, raw, key)

	if claims.Issuer != testAppID {
		t.Errorf("iss = %q, want %q", claims.Issuer, testAppID)
	}
	if claims.IssuedAt == nil || !claims.IssuedAt.Time.Before(now) {
		t.Errorf("iat = %v, want backdated before %v", claims.IssuedAt, now)
	}
	if claims.ExpiresAt == nil {
		t.Fatal("exp missing")
	}
	if !claims.ExpiresAt.Time.After(now) {
		t.Errorf("exp = %v, want after %v", claims.ExpiresAt, now)
	}
	if window := claims.ExpiresAt.Time.Sub(claims.IssuedAt.Time); window > 10*time.Minute {
		t.Errorf("exp-iat = %v, exceeds GitHub 10m ceiling", window)
	}
}

// TestInstallationTokenMintAndCache verifies a token is minted with a valid App
// JWT, returned, cached (no second network call), and re-minted once expiry
// nears.
func TestInstallationTokenMintAndCache(t *testing.T) {
	key := newTestKey(t)

	var mints int
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/42/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		mints++
		verifyAppJWT(t, bearer(t, r), key) // request must carry a valid App JWT
		w.Header().Set("Content-Type", "application/json")
		// expires_at one hour out, keyed off a fixed clock so the test controls refresh.
		exp := time.Date(2026, 7, 13, 13, 0, 0, 0, time.UTC).Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"token":"ghs_installtoken","expires_at":"` + exp + `"}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	clock := time.Date(2026, 7, 13, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return clock }

	tok, err := c.InstallationToken(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if tok != "ghs_installtoken" {
		t.Fatalf("token = %q", tok)
	}

	// Second call within the token's life is served from cache: no new mint.
	if _, err := c.InstallationToken(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	if mints != 1 {
		t.Fatalf("mints = %d, want 1 (cached second call)", mints)
	}

	// Advance past (expiry - refresh window): the token is re-minted.
	clock = time.Date(2026, 7, 13, 12, 59, 30, 0, time.UTC)
	if _, err := c.InstallationToken(context.Background(), 42); err != nil {
		t.Fatal(err)
	}
	if mints != 2 {
		t.Fatalf("mints = %d, want 2 (refresh near expiry)", mints)
	}
}

// TestInstallations parses the App's installation list into id + account login.
func TestInstallations(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, bearer(t, r), key)
		_, _ = w.Write([]byte(`[
			{"id":42,"account":{"login":"acme"}},
			{"id":43,"account":{"login":"tim"}}
		]`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, err := c.Installations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Installation{{ID: 42, Account: "acme"}, {ID: 43, Account: "tim"}}
	if len(got) != len(want) {
		t.Fatalf("got %d installations, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("installation[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// installationPage writes one page of GET /app/installations: n rows whose ids
// start at first. GitHub's per_page maximum is 100, so a full page is the signal
// there is another one behind it.
func installationPage(w http.ResponseWriter, first, n int) {
	rows := make([]string, 0, n)
	for i := range n {
		rows = append(rows, fmt.Sprintf(`{"id":%d,"account":{"login":"org%d"}}`, first+i, first+i))
	}
	_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
}

// TestInstallationsFollowsThePages covers paging. This call is the whole width of
// the repo list, so reading page one and stopping serves the first hundred accounts
// and calls them the App's whole reach, with nothing anywhere saying the list was
// cut.
//
// The stand-in serves a full page and then a short one, because that is the only
// arrangement the bug fails: against a fixture that fits on one page the unpaged
// version passes, which makes the assertion decoration.
func TestInstallationsFollowsThePages(t *testing.T) {
	const onPageTwo = 3
	key := newTestKey(t)
	pages := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, bearer(t, r), key)
		page := r.URL.Query().Get("page")
		pages[page]++
		if page == "1" {
			installationPage(w, 1, 100)
			return
		}
		installationPage(w, 101, onPageTwo)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, err := c.Installations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := 100 + onPageTwo; len(got) != want {
		t.Fatalf("got %d installations, want %d: an App on more than a page of accounts serves the "+
			"first page and calls it the whole App, and the box has no other source for the number",
			len(got), want)
	}
	if last := got[len(got)-1]; last.ID != 100+onPageTwo || last.Account != "org103" {
		t.Errorf("the last installation is %+v, want the last row of page two", last)
	}
	if pages["1"] != 1 || pages["2"] != 1 {
		t.Errorf("the pages were asked for %v, want one of each: a short page is the end of the list "+
			"and asking again past it spends a round trip on nothing", pages)
	}
}

// TestUserInstallationsFollowsThePages is the same call one endpoint over, and the
// one somebody is looking at when they claim: an admin of more than a hundred
// installations gets offered the first hundred and no way to say so.
func TestUserInstallationsFollowsThePages(t *testing.T) {
	const onPageTwo = 2
	key := newTestKey(t)
	pages := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"gho_user"}`))
	})
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) {
		if got := bearer(t, r); got != "gho_user" {
			t.Errorf("user installations bearer = %q, want the user token", got)
		}
		page := r.URL.Query().Get("page")
		pages[page]++
		rows, first, n := []string{}, 1, 100
		if page != "1" {
			first, n = 101, onPageTwo
		}
		for i := range n {
			rows = append(rows, fmt.Sprintf(`{"id":%d,"account":{"login":"org%d"}}`, first+i, first+i))
		}
		_, _ = w.Write([]byte(`{"total_count":102,"installations":[` + strings.Join(rows, ",") + `]}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c, err := New(Config{AppID: testAppID, PrivateKey: pkcs1PEM(t, key), BaseURL: ts.URL,
		ClientID: "iv1", ClientSecret: "shh", OAuthBaseURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.UserInstallations(context.Background(), "code")
	if err != nil {
		t.Fatal(err)
	}
	if want := 100 + onPageTwo; len(got) != want {
		t.Fatalf("got %d installations, want %d: the claim screen offers this list, so a page-one read "+
			"hides the installation somebody came here to connect", len(got), want)
	}
	if pages["1"] != 1 || pages["2"] != 1 {
		t.Errorf("the pages were asked for %v, want one of each", pages)
	}
}

// TestInstallURL builds the install link off GET /app's html_url, and asks
// GitHub once: the settings modal reads it on every open, and the answer is
// fixed for the life of the App.
func TestInstallURL(t *testing.T) {
	key := newTestKey(t)
	calls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, bearer(t, r), key)
		calls++
		_, _ = w.Write([]byte(`{"slug":"dagweave","html_url":"https://github.com/apps/dagweave"}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	const want = "https://github.com/apps/dagweave/installations/new"
	for i := 0; i < 3; i++ {
		got, err := c.InstallURL(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("InstallURL() = %q, want %q", got, want)
		}
	}
	if calls != 1 {
		t.Fatalf("GET /app called %d times for 3 reads, want 1: the App's own URL never changes", calls)
	}
}

// TestRepositories parses owner/name and follows pagination, using an
// installation token (not the App JWT) on the repositories endpoint.
func TestRepositories(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/42/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		exp := time.Now().Add(time.Hour).Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"token":"ghs_installtoken","expires_at":"` + exp + `"}`))
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if got := bearer(t, r); got != "ghs_installtoken" {
			t.Errorf("repositories bearer = %q, want installation token", got)
		}
		// Page 1 returns a full page (forcing a second fetch); page 2 the rest.
		if r.URL.Query().Get("page") == "1" {
			repos := make([]string, 0, 100)
			for i := 0; i < 100; i++ {
				repos = append(repos, `{"name":"filler","owner":{"login":"acme"}}`)
			}
			_, _ = w.Write([]byte(`{"total_count":101,"repositories":[` + strings.Join(repos, ",") + `]}`))
			return
		}
		_, _ = w.Write([]byte(`{"total_count":101,"repositories":[{"name":"widget","owner":{"login":"acme"}}]}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, err := c.Repositories(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 101 {
		t.Fatalf("got %d repos, want 101 (both pages)", len(got))
	}
	last := got[len(got)-1]
	if last.Owner != "acme" || last.Name != "widget" || last.FullName() != "acme/widget" {
		t.Errorf("last repo = %+v (full %q), want acme/widget", last, last.FullName())
	}
}

// TestAccessibleRepos walks every installation, aggregates their repos, dedups a
// repo reachable through two installations, and carries the default branch.
func TestAccessibleRepos(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, bearer(t, r), key)
		_, _ = w.Write([]byte(`[{"id":42,"account":{"login":"acme"}},{"id":43,"account":{"login":"tim"}}]`))
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		exp := time.Now().Add(time.Hour).Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"token":"ghs_installtoken","expires_at":"` + exp + `"}`))
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		// The two installations return overlapping repos so dedup is exercised.
		_, _ = w.Write([]byte(`{"total_count":2,"repositories":[` +
			`{"name":"widget","owner":{"login":"acme"},"default_branch":"main"},` +
			`{"name":"shared","owner":{"login":"acme"},"default_branch":"trunk"}]}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)
	got, unreachable, err := c.AccessibleRepos(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(unreachable) != 0 {
		t.Errorf("unreachable = %+v, want none: both installations answered", unreachable)
	}
	// Two installations each serve {widget, shared}; dedup leaves 2 unique repos.
	if len(got) != 2 {
		t.Fatalf("got %d repos, want 2 deduped across installations: %+v", len(got), got)
	}
	if got[0].FullName() != "acme/widget" || got[0].DefaultBranch != "main" {
		t.Errorf("first repo = %+v, want acme/widget@main", got[0])
	}
}

// TestTheFanoutKeepsItsConnectionsForTheNextLoad covers connection reuse. The
// standard library keeps two idle connections per host; a fan-out that opens one
// per slot then keeps two throws the rest away and dials them again on the next
// load, which against an HTTP/1.1 endpoint is a fresh TLS handshake per account
// per load. api.github.com answers HTTP/2 and carries the whole fan-out on one
// connection, so nothing there notices either way; this stand-in is HTTP/1.1,
// which is what GITHUB_API_URL can be pointed at and what the arithmetic is about.
//
// A later load must not dial. The premise is the first one really opening a
// connection per account, since a load that opened two has nothing for a pool to
// keep.
func TestTheFanoutKeepsItsConnectionsForTheNextLoad(t *testing.T) {
	const accounts = RepoFanoutConcurrency
	key := newTestKey(t)
	var mu sync.Mutex
	opened := 0
	arrived := 0
	together := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /app/installations", func(w http.ResponseWriter, _ *http.Request) {
		installationPage(w, 1, accounts)
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"token":"ghs_installtoken","expires_at":"2099-01-01T00:00:00Z"}`))
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, _ *http.Request) {
		// Held until every account of this load is here, so each one holds its own connection.
		mu.Lock()
		all := together
		if arrived++; arrived == accounts {
			arrived = 0
			together = make(chan struct{})
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(10 * time.Second):
			t.Errorf("fewer than %d accounts were being read at once", accounts)
		}
		_, _ = w.Write([]byte(`{"total_count":1,"repositories":[{"name":"tools","owner":{"login":"acme"}}]}`))
	})
	ts := httptest.NewUnstartedServer(mux)
	ts.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			mu.Lock()
			opened++
			mu.Unlock()
		}
	}
	ts.Start()
	defer ts.Close()
	dialled := func() int {
		mu.Lock()
		defer mu.Unlock()
		return opened
	}

	c := newTestClient(t, key, ts.URL)
	if _, _, err := c.AccessibleRepos(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := dialled()
	if first < accounts {
		t.Fatalf("the first load opened %d connections for %d accounts, want at least one each: a load "+
			"that did not open them cannot show them being kept", first, accounts)
	}

	// Repeated because net/http can drop a healthy connection on a busy machine
	// (maxWriteWaitBeforeConnReuse) or accept a spare dial late. A pool that is
	// too small dials in every load, so one load that does not is proof enough.
	const laterLoads = 5
	var again int
	for range laterLoads {
		before := dialled()
		if _, _, err := c.AccessibleRepos(context.Background()); err != nil {
			t.Fatal(err)
		}
		if again = dialled() - before; again == 0 {
			return
		}
	}
	t.Errorf("each of %d later loads dialled new connections, the last one %d, want a load that dials none: "+
		"the pool holds two per host by default and a fan-out this wide throws the rest away, so "+
		"every load after the first pays to open them again", laterLoads, again)
}

// TestRepoInstallationToken covers both branches Publish-via-app depends on:
// a repo the App can reach resolves to an installation and mints a token (ok),
// and a repo it cannot reach (GitHub 404) reports ok=false with no error so the
// caller falls back to a user PAT.
func TestRepoInstallationToken(t *testing.T) {
	key := newTestKey(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/widget/installation", func(w http.ResponseWriter, r *http.Request) {
		verifyAppJWT(t, bearer(t, r), key) // resolved with the App JWT, not a token
		_, _ = w.Write([]byte(`{"id":42}`))
	})
	mux.HandleFunc("GET /repos/acme/stranger/installation", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	mux.HandleFunc("POST /app/installations/42/access_tokens", func(w http.ResponseWriter, _ *http.Request) {
		exp := time.Now().Add(time.Hour).Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"token":"ghs_installtoken","expires_at":"` + exp + `"}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	c := newTestClient(t, key, ts.URL)

	tok, ok, err := c.RepoInstallationToken(context.Background(), "acme", "widget")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || tok != "ghs_installtoken" {
		t.Fatalf("accessible repo = (%q, ok=%v), want (ghs_installtoken, true)", tok, ok)
	}

	tok, ok, err = c.RepoInstallationToken(context.Background(), "acme", "stranger")
	if err != nil {
		t.Fatalf("404 must not error (PAT fallback), got %v", err)
	}
	if ok || tok != "" {
		t.Fatalf("unreachable repo = (%q, ok=%v), want (\"\", false)", tok, ok)
	}
}

// TestNewFromEnvUnconfigured asserts the disabled default: no App id yields a nil
// Client, no key required, and no network call.
func TestNewFromEnvUnconfigured(t *testing.T) {
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
	t.Setenv("GITHUB_APP_PRIVATE_KEY_PATH", "")

	c, err := NewFromEnv()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if c != nil {
		t.Fatal("want nil client when GITHUB_APP_ID unset")
	}
}

// TestNewFromEnvConfigured builds a Client from inline PEM env, and errors when
// the App id is set without any key.
func TestNewFromEnvConfigured(t *testing.T) {
	key := newTestKey(t)

	t.Run("inline key", func(t *testing.T) {
		t.Setenv("GITHUB_APP_ID", testAppID)
		t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pkcs1PEM(t, key)))
		t.Setenv("GITHUB_APP_PRIVATE_KEY_PATH", "")

		c, err := NewFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		if c == nil {
			t.Fatal("want non-nil client")
		}
		if c.baseURL != defaultBaseURL {
			t.Errorf("baseURL = %q, want default", c.baseURL)
		}
	})

	t.Run("id without key", func(t *testing.T) {
		t.Setenv("GITHUB_APP_ID", testAppID)
		t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
		t.Setenv("GITHUB_APP_PRIVATE_KEY_PATH", "")

		if _, err := NewFromEnv(); err == nil {
			t.Fatal("want error when App id set without a private key")
		}
	})
}
