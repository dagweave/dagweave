// An identity provider that does not answer at boot leaves its button off and goes live once it answers.
package api

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crewjam/saml"

	"github.com/dagweave/dagweave/auth"
)

func fastProviderRetry(t *testing.T) context.Context {
	t.Helper()
	providerRetryWait = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		providerRetryWait = 5 * time.Second
	})
	return ctx
}

func setupChecksFor(t *testing.T, s *Server, admin *http.Cookie) map[string]setupCheck {
	t.Helper()
	var body struct{ Checks []setupCheck }
	w := do(t, s, http.MethodGet, "/api/admin/setup/checks", "", admin)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil {
		t.Fatalf("checks: status %d, body %s", w.Code, w.Body)
	}
	out := map[string]setupCheck{}
	for _, c := range body.Checks {
		out[c.ID] = c
	}
	return out
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("%s did not happen within 5s", what)
}

// flakyIssuer answers OIDC discovery only once up is set, and 503 before.
func flakyIssuer(t *testing.T, up *atomic.Bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/auth", "token_endpoint": srv.URL + "/token"})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSAMLThatDoesNotAnswerAtBootGoesLiveLater(t *testing.T) {
	ctx := fastProviderRetry(t)
	s, as, _ := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	idpKey, idpCert, _, _ := samlTestKeys(t)
	_, _, certPEM, keyPEM := samlTestKeys(t)
	idp := &saml.IdentityProvider{Key: idpKey, Signer: idpKey, Certificate: idpCert}
	var up atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		b, _ := xml.Marshal(idp.Metadata())
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	md, _ := url.Parse(srv.URL + "/metadata")
	sso, _ := url.Parse(srv.URL + "/sso")
	idp.MetadataURL, idp.SSOURL = *md, *sso
	cfg := SAMLConfig{MetadataURL: md.String(), BaseURL: "https://app.test", CertificatePEM: certPEM, KeyPEM: keyPEM, Name: "Keycloak"}

	if err := s.Auth.StartSAML(ctx, cfg); err != nil {
		t.Fatalf("an identity provider that answered 503 stopped boot: %v", err)
	}
	if s.samlButton() != "" {
		t.Fatal("the SAML button showed before the identity provider answered")
	}
	if c := setupChecksFor(t, s, admin)["saml"]; c.OK || !strings.Contains(c.Detail, "503") {
		t.Fatalf("the saml check should fail with the status: %+v", c)
	}
	up.Store(true)
	eventually(t, "the SAML provider going live", func() bool { return s.Auth.saml() != nil })
	if s.samlButton() != "Keycloak" {
		t.Fatalf("button %q once live", s.samlButton())
	}
	if c := setupChecksFor(t, s, admin)["saml"]; !c.OK {
		t.Fatalf("the saml check once live: %+v", c)
	}
	if w := do(t, s, http.MethodGet, "/api/auth/saml", "", nil); w.Code != http.StatusFound && w.Code != http.StatusSeeOther {
		t.Fatalf("SAML sign-in once live: status %d, body %s", w.Code, w.Body)
	}
}

func TestAWrongSettingStillStopsBoot(t *testing.T) {
	ctx := fastProviderRetry(t)
	s, _, _ := setupServer(t)
	missing := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(missing.Close)
	_, _, certPEM, keyPEM := samlTestKeys(t)
	if err := s.Auth.StartSAML(ctx, SAMLConfig{MetadataURL: missing.URL + "/metadata", BaseURL: "https://app.test", CertificatePEM: certPEM, KeyPEM: keyPEM}); err == nil {
		t.Fatal("a metadata URL that answers 404 should stop boot")
	}
	if err := s.Auth.StartOIDC(ctx, OIDCConfig{Issuer: missing.URL}); err == nil {
		t.Fatal("an issuer that answers 404 should stop boot")
	}
}

func TestEnvOIDCThatDoesNotAnswerAtBootGoesLiveLater(t *testing.T) {
	ctx := fastProviderRetry(t)
	s, as, _ := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	var up atomic.Bool
	idp := flakyIssuer(t, &up)
	// A client saved on the setup page must not answer in the place of OIDC_ISSUER while that issuer is down.
	s.Auth.setLiveOIDC(fakeOIDC{})
	if err := s.Auth.StartOIDC(ctx, OIDCConfig{Issuer: idp.URL, ClientID: "dw-client", RedirectURL: "https://app.test/api/auth/oidc/callback"}); err != nil {
		t.Fatalf("an issuer that answered 503 stopped boot: %v", err)
	}
	if s.Auth.oidc() != nil {
		t.Fatal("a provider answered sign-ins while OIDC_ISSUER was down")
	}
	var v setupStateView
	if w := do(t, s, http.MethodGet, "/api/admin/setup", "", admin); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.EnvManaged {
		t.Fatalf("the setup page should still say OIDC_ISSUER manages sign-in: status %d, body %s", w.Code, w.Body)
	}
	if c := setupChecksFor(t, s, admin)["provider"]; c.OK || !strings.Contains(c.Detail, "503") {
		t.Fatalf("the provider check should fail with the status: %+v", c)
	}
	up.Store(true)
	eventually(t, "the OIDC provider going live", func() bool { return s.Auth.oidc() != nil })
	if _, ok := s.Auth.oidc().(fakeOIDC); ok {
		t.Fatal("the setup-page client went live in the place of OIDC_ISSUER")
	}
	if c := setupChecksFor(t, s, admin)["provider"]; !c.OK {
		t.Fatalf("the provider check once live: %+v", c)
	}
}

func TestSetupPageOIDCThatDoesNotAnswerAtBootGoesLiveLater(t *testing.T) {
	ctx := fastProviderRetry(t)
	s, as, _ := setupServer(t)
	admin := issueCookie(t, s, as, "admin@test")
	var up atomic.Bool
	idp := flakyIssuer(t, &up)
	if err := as.SaveInstanceOIDC(ctx, auth.InstanceOIDC{Issuer: idp.URL, ClientID: "dw-client", ClientSecret: "s"}); err != nil {
		t.Fatal(err)
	}
	saved, err := as.InstanceOIDC(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := as.RecordInstanceOIDCTest(ctx, saved.Fingerprint(), "carol@acme.co.uk", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := as.SetInstanceOIDCEnforced(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := s.StartInstanceOIDC(ctx); err != nil {
		t.Fatalf("an issuer that answered 503 failed the load: %v", err)
	}
	if c := setupChecksFor(t, s, admin)["provider"]; c.OK || !strings.Contains(c.Detail, "503") {
		t.Fatalf("the provider check should fail with the status: %+v", c)
	}
	up.Store(true)
	eventually(t, "the setup-page provider going live", func() bool { return s.Auth.oidc() != nil })
	if c := setupChecksFor(t, s, admin)["provider"]; !c.OK {
		t.Fatalf("the provider check once live: %+v", c)
	}
}
