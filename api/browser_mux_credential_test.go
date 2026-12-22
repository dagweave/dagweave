// Every route behind the browser surface carries its own protect or requireAuth wrapper and
// its own tests, but nothing reads the mux itself. A route registered without a wrapper
// compiles, serves, and looks exactly like one registered with it, so this test checks the
// mount.
package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// openBrowserRoutes names each pattern that answers a caller holding nothing,
// and why that is the right answer. Everything else has to refuse.
var openBrowserRoutes = map[string]string{
	"GET /api/node-types":                   "the palette, read off the embedded registry before anybody has signed in",
	"GET /api/ir-schema":                    "the embedded IR schema, the same bytes for every caller",
	"GET /api/schedule-preview":             "the next three times a cron spec fires, which the demo canvas's schedule field shows with no session; reads nothing stored",
	"GET /api/examples":                     "the bundled Argo corpus, the same bytes for every caller",
	"GET /api/blueprints":                   "the bundled blueprints, the same bytes for every caller",
	"GET /api/catalog":                      "the bundled catalog, the same bytes for every caller",
	"GET /api/config":                       "which sign-in methods exist, which the login screen has to ask before it can draw itself",
	"GET /api/version":                      "the commit this binary was built from, the same bytes for every caller, and what somebody diagnosing an outage asks before they have a session",
	"POST /api/compile":                     "the canvas compiles as you type and the demo canvas has no session; bounded instead by boundPublicCompute",
	"POST /api/decompile":                   "paste-a-manifest, same as compile; bounded instead by boundPublicCompute",
	"POST /api/expressions/check":           "says whether a step's field will parse, as you type, on the demo canvas too; reads nothing stored and is bounded by boundPublicCompute",
	"GET /api/expressions/vocabulary":       "the names Argo lets an expression use, the same bytes for every caller",
	"POST /api/auth/signup":                 "creating the account that becomes the credential",
	"POST /api/auth/login":                  "spending the credential for a session",
	"POST /api/auth/logout":                 "clearing a cookie, which needs no proof that the cookie was valid",
	"GET /api/auth/github":                  "the OAuth kick-off, which redirects rather than answering",
	"GET /api/auth/github/callback":         "the OAuth return leg, authenticated by the state parameter and the code",
	"GET /api/auth/google":                  "the same kick-off for Google, redirecting rather than answering",
	"GET /api/auth/google/callback":         "the same return leg for Google, on its own state cookie so a GitHub flow in another tab cannot answer for it",
	"GET /api/auth/oidc":                    "the same kick-off for the operator's OIDC provider",
	"GET /api/auth/oidc/callback":           "the same return leg for OIDC, on its own state cookie",
	"GET /api/auth/saml":                    "the same kick-off for the operator's SAML provider",
	"POST /api/auth/saml/acs":               "where the SAML provider posts; the signed response is the credential, checked against the request ID the relay state signs",
	"GET /api/auth/saml/callback":           "the SAML return leg, authenticated by the sealed code the ACS minted",
	"GET /api/auth/saml/metadata":           "the service provider half the operator imports into their SAML provider, the same bytes for every caller",
	"POST /api/auth/discover":               "asking which way in an address uses, which the login screen needs before it can draw its second step and therefore before any session exists. It says whether a domain belongs to a team, which was weighed and accepted, and is throttled per IP rather than per address so it cannot be turned into a lockout",
	"GET /api/auth/verify":                  "the emailed verification link, authenticated by the token in the query",
	"POST /api/auth/verify":                 "the same token, posted",
	"POST /api/auth/verify/resend-request":  "asking for the mail that is the way IN, before a session exists at all: signup issues none and an unverified login is refused, so a caller holding nothing is the only caller this can have",
	"POST /api/auth/password/reset-request": "asking for the mail that is the way back in when the session is what you lost",
	"POST /api/auth/password/reset":         "spending the emailed token, which is the credential here",
	"POST /api/invites/signup":              "the invited address may have no account to sign in with yet; the invite token is the authority, and only the emailed one can set a password, since the owner holds the other",
	"POST /api/invites/lookup":              "the invite page has to know who a link is for before anybody is signed in; it answers only a token holder",
	"POST /api/v1/tokens":                   "does nothing but say that tokens are made in the app, to anyone who asks",
	"POST /api/v1/connectors":               "does nothing but say that connectors are added in the app, to anyone who asks",
	"POST /api/v1/machine/token":            "a machine that dagweave login signed in has no Dagweave token yet; the signed connector assertion in the Authorization header is the credential, checked as the connector wire checks it, and throttled per IP",
	"POST /api/v1/oidc/github/token":        "a GitHub Actions job has no Dagweave credential yet; the signed GitHub ID token in the body is the credential, checked against GitHub's keys and a team's trust rules, and throttled per IP",
}

// TestNoBrowserRouteAnswersWithoutASession drives every route behind the session gate with
// nothing attached and requires a refusal.
//
// The refusal has to be a 401 or a 404, not any 4xx. Half the open routes here answer 400 to a
// junk body, so a 4xx rule would pass a genuinely unguarded route whenever its handler
// disliked the probe document. 401 is requireAuth, 404 is requireSuperadmin hiding a route it
// will not serve; a mounted pattern cannot 404 for any other reason, because the mux matched
// it to get there.
//
// It drives the raw mux instead of Handler(): through Handler() every write with no CSRF
// header is a 403 before routing, which would report the whole surface as guarded whether or
// not any route checked anything.
func TestNoBrowserRouteAnswersWithoutASession(t *testing.T) {
	s := productionConfigServer(t)
	mux := s.browserMux()

	patterns := registeredPatterns(t, mux)
	seen := map[string]bool{}
	for _, p := range patterns {
		seen[p] = true
		if _, open := openBrowserRoutes[p]; open {
			continue
		}
		method, target, unprobeable := probeFor(p)
		if unprobeable != "" {
			t.Errorf("%s: %s", p, unprobeable)
			continue
		}
		req := httptest.NewRequest(method, target, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized && w.Code != http.StatusNotFound {
			t.Errorf("%s answered %d to a caller holding no session, want 401 or 404: either it authenticates something, or it belongs in openBrowserRoutes with a reason", p, w.Code)
		}
	}

	for p := range openBrowserRoutes {
		if !seen[p] {
			t.Errorf("openBrowserRoutes still names %q, which browserMux no longer mounts", p)
		}
	}
}

// TestV1RefusesASessionCookie: the csrf middleware exempts /api/v1 by prefix,
// which is only safe while nothing under it reads a cookie. A session cookie
// accepted there would be a cookie-authenticated write with no CSRF check in
// front of it, reachable from any page on the internet.
func TestV1RefusesASessionCookie(t *testing.T) {
	f := newV1Fixture(t)
	_, session := f.user(t, "v1@test")
	h := f.srv.browserMux()

	writes := 0
	for _, rt := range f.srv.v1Routes() {
		if rt.readOnly {
			continue
		}
		writes++
		target := wildcard.ReplaceAllString(rt.pattern, "probe")
		req := httptest.NewRequest(rt.method, target, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s answered %d to a valid session cookie, want 401: the csrf middleware exempts this prefix, so a cookie accepted here is a cross-site write", rt.method, rt.pattern, w.Code)
		}
	}
	// A fixture that stopped mounting the writes would drive nothing and pass.
	if writes < 5 {
		t.Fatalf("only %d write routes under %s: the fixture is not mounting the surface this guards", writes, v1Prefix)
	}
}
