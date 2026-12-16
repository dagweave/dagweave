package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The documents below are shaped the way each provider issues them: the
// discovery fields, the claim names and the quirks that differ from a plain
// OpenID Connect provider.

const (
	entraTenant   = "72f988bf-86f1-41af-91ab-2d7cd011db47"
	entraClientID = "6731de76-14a6-49ae-97bc-6eba6914391e"
	entraIssuer   = "https://login.microsoftonline.com/" + entraTenant + "/v2.0"
)

func entraToken(t *testing.T, extra map[string]any) string {
	m := map[string]any{
		"aud": entraClientID, "iss": entraIssuer, "iat": float64(time.Now().Unix()),
		"nbf": float64(time.Now().Unix()), "exp": float64(time.Now().Add(time.Hour).Unix()),
		"name": "Carol Jones", "preferred_username": "carol@acme.co.uk", "email": "carol@acme.co.uk",
		"oid": "9f1c7d3e-2b6a-4e0d-8a41-5d2f3c6b7a10", "sub": "AAAAAAAAAAAAAAAAAAAAAGq9h3kWl0UqXx3bq4Zr7Yk",
		"tid": entraTenant, "ver": "2.0", "rh": "1.AQ4A", "uti": "k3_x", "aio": "Df2U",
		"groups": []any{"0b5c1d1e-5f4c-4f1a-9a55-0c7c4f6a2b31", "D6E1B8A2-3C47-4B9E-A1F0-77C2E5B90A44"},
	}
	for k, v := range extra {
		m[k] = v
	}
	return unsignedJWT(t, m)
}

// Entra's groups are object ids, in whatever case the directory returns them; the mapping lowercases them.
func TestEntraTokenCarriesGroupObjectIDs(t *testing.T) {
	c, err := parseIDToken(entraToken(t, nil), entraIssuer, entraClientID, "groups", time.Now())
	if err != nil || c.Email != "carol@acme.co.uk" || len(c.Groups) != 2 || c.Groups[1] != "D6E1B8A2-3C47-4B9E-A1F0-77C2E5B90A44" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

// Past 200 groups Entra drops the claim and sends a pointer instead. Reading that as no groups would strip the person's team roles at sign-in.
func TestEntraGroupsOverageIsRefusedNotReadAsNoGroups(t *testing.T) {
	tok := entraToken(t, map[string]any{
		"groups":         nil,
		"_claim_names":   map[string]any{"groups": "src1"},
		"_claim_sources": map[string]any{"src1": map[string]any{"endpoint": "https://graph.windows.net/" + entraTenant + "/users/9f1c7d3e/getMemberObjects"}},
	})
	_, err := parseIDToken(tok, entraIssuer, entraClientID, "groups", time.Now())
	if err == nil || !strings.Contains(err.Error(), "200 groups") || !strings.Contains(err.Error(), "assigned to the application") {
		t.Fatalf("an overage token was read as %v", err)
	}
}

// The email claim in Entra is not proof of ownership; xms_edov says whether the tenant owns the address's domain.
func TestEntraUnverifiedEmailDomainWithholdsTheAddress(t *testing.T) {
	c, err := parseIDToken(entraToken(t, map[string]any{"xms_edov": false}), entraIssuer, entraClientID, "groups", time.Now())
	if err != nil || c.Email != "" {
		t.Fatalf("an address from an unverified domain came through: %+v, %v", c, err)
	}
	c, err = parseIDToken(entraToken(t, map[string]any{"xms_edov": true}), entraIssuer, entraClientID, "groups", time.Now())
	if err != nil || c.Email == "" {
		t.Fatalf("a verified domain lost its address: %+v, %v", c, err)
	}
}

// entraDiscovery is the v2.0 document for one tenant, with the endpoints Microsoft publishes.
func entraDiscovery(issuer, tenant string) map[string]any {
	base := "https://login.microsoftonline.com/" + tenant
	return map[string]any{
		"token_endpoint": base + "/oauth2/v2.0/token", "authorization_endpoint": base + "/oauth2/v2.0/authorize",
		"jwks_uri": base + "/discovery/v2.0/keys", "issuer": issuer,
		"userinfo_endpoint": "https://graph.microsoft.com/oidc/userinfo", "end_session_endpoint": base + "/oauth2/v2.0/logout",
		"response_types_supported":              []string{"code", "id_token", "code id_token"},
		"scopes_supported":                      []string{"openid", "profile", "email", "offline_access"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat", "name", "email", "preferred_username", "oid", "tid"},
		"tenant_region_scope":                   "WW",
	}
}

type rewriteHost struct{ to *url.URL }

func (r rewriteHost) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.to.Scheme, r.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

// Microsoft answers every tenant spelling at login.microsoftonline.com; the test stands a server in for that host.
func serveEntraHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimSuffix(r.URL.Path, "/.well-known/openid-configuration")
		tenant := strings.Split(strings.Trim(path, "/"), "/")[0]
		var doc map[string]any
		switch {
		case strings.HasSuffix(r.URL.Path, "/v2.0/.well-known/openid-configuration") && (tenant == entraTenant || tenant == "acme.onmicrosoft.com"):
			doc = entraDiscovery(entraIssuer, entraTenant)
		case strings.HasSuffix(r.URL.Path, "/v2.0/.well-known/openid-configuration"):
			// common, organizations and consumers name no single tenant, so the issuer is a template.
			doc = entraDiscovery("https://login.microsoftonline.com/{tenantid}/v2.0", tenant)
		default:
			// The v1 document, whose issuer is the old security token service.
			doc = entraDiscovery("https://sts.windows.net/"+entraTenant+"/", entraTenant)
		}
		_ = json.NewEncoder(w).Encode(doc)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = rewriteHost{to: u}
	t.Cleanup(func() { http.DefaultClient.Transport = old })
}

func TestEntraDiscovery(t *testing.T) {
	serveEntraHost(t)
	ctx := context.Background()
	for _, issuer := range []string{
		entraIssuer,
		// The tenant's domain name stands for its id; the document and every token name the id.
		"https://login.microsoftonline.com/acme.onmicrosoft.com/v2.0",
		"https://login.microsoftonline.com/acme.onmicrosoft.com/v2.0/",
	} {
		d, err := discoverOIDC(ctx, issuer)
		if err != nil || d.Issuer != entraIssuer {
			t.Errorf("%s: got %+v, %v", issuer, d, err)
		}
	}
	// The provider then checks tokens against the issuer the document named.
	p, err := NewOIDC(ctx, OIDCConfig{Issuer: "https://login.microsoftonline.com/acme.onmicrosoft.com/v2.0", ClientID: entraClientID})
	if err != nil || p.(*oidcProvider).issuerURL() != entraIssuer {
		t.Fatalf("NewOIDC: %v", err)
	}
	for issuer, want := range map[string]string{
		"https://login.microsoftonline.com/common/v2.0":        "tenant",
		"https://login.microsoftonline.com/organizations/v2.0": "tenant",
		"https://login.microsoftonline.com/" + entraTenant:     "v2.0",
	} {
		if _, err := discoverOIDC(ctx, issuer); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v does not say %q", issuer, err, want)
		}
	}
	// A look-alike host does not get the tenant-name allowance.
	if entraIssuerMatches("https://login.evil.example/acme.onmicrosoft.com/v2.0", entraIssuer) {
		t.Error("another host was treated as Entra")
	}
}

// Okta's two authorization servers: the org one has the bare domain as issuer, a custom one has a path.
func oktaDiscovery(issuer string) map[string]any {
	return map[string]any{
		"issuer": issuer, "authorization_endpoint": issuer + "/v1/authorize", "token_endpoint": issuer + "/v1/token",
		"userinfo_endpoint": issuer + "/v1/userinfo", "jwks_uri": issuer + "/v1/keys",
		"scopes_supported":                      []string{"openid", "profile", "email", "address", "phone", "offline_access", "groups"},
		"claims_supported":                      []string{"iss", "ver", "sub", "aud", "iat", "exp", "jti", "auth_time", "amr", "idp", "nonce", "name", "email", "email_verified", "preferred_username", "groups"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "client_secret_jwt", "private_key_jwt", "none"},
		"subject_types_supported":               []string{"public"},
	}
}

func oktaToken(t *testing.T, issuer, aud string, extra map[string]any) string {
	m := map[string]any{
		"sub": "00u1a2b3c4d5E6F7g8h9", "ver": 1, "iss": issuer, "aud": aud,
		"iat": float64(time.Now().Unix()), "exp": float64(time.Now().Add(time.Hour).Unix()),
		"jti": "ID.x7Y", "amr": []any{"pwd", "mfa"}, "idp": "00o1a2b3c4d5E6F7g8h9", "auth_time": float64(time.Now().Unix()),
		"name": "Carol Jones", "email": "carol@acme.co.uk", "email_verified": true, "preferred_username": "carol@acme.co.uk",
		"groups": []any{"Everyone", "Engineers"},
	}
	for k, v := range extra {
		m[k] = v
	}
	return unsignedJWT(t, m)
}

func TestOktaOrgAndCustomAuthorizationServers(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	for _, prefix := range []string{"", "/oauth2/default"} {
		prefix := prefix
		mux.HandleFunc("GET "+prefix+"/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(oktaDiscovery(base + prefix))
		})
		mux.HandleFunc("POST "+prefix+"/v1/token", func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			// Okta hands a refresh token only to a client that asked for offline_access.
			resp := map[string]any{
				"token_type": "Bearer", "expires_in": 3600, "access_token": "eyJraWQiOi", "scope": r.Form.Get("scope"),
				"id_token": oktaToken(t, base+prefix, "0oa1b2c3D4e5F6g7h8i9", nil),
			}
			if r.Form.Get("grant_type") == "authorization_code" {
				resp["refresh_token"] = "rt-1"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL
	for _, prefix := range []string{"", "/oauth2/default"} {
		p, err := NewOIDC(context.Background(), OIDCConfig{
			Issuer: base + prefix + "/", ClientID: "0oa1b2c3D4e5F6g7h8i9", ClientSecret: "s",
			RedirectURL: "https://app.test/api/auth/oidc/callback", Name: "Okta",
			Scopes: []string{"openid", "email", "profile", "groups", "offline_access"},
		})
		if err != nil {
			t.Fatalf("%q: NewOIDC: %v", prefix, err)
		}
		c, err := p.(oidcClaimer).loginClaims(context.Background(), "code")
		if err != nil || c.Email != "carol@acme.co.uk" || len(c.Groups) != 2 || c.Groups[1] != "Engineers" || c.RefreshToken != "rt-1" {
			t.Fatalf("%q: got %+v, %v", prefix, c, err)
		}
	}
}

// With no groups claim configured on the Okta app, the token has none; that is no groups, not a failure, and the setup page tells the admin.
func TestOktaTokenWithoutAGroupsClaim(t *testing.T) {
	iss := "https://acme.okta.com"
	c, err := parseIDToken(oktaToken(t, iss, "0oa1", map[string]any{"groups": nil}), iss, "0oa1", "groups", time.Now())
	if err != nil || len(c.Groups) != 0 || c.Email == "" {
		t.Fatalf("got %+v, %v", c, err)
	}
}
