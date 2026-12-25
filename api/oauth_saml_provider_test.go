// SAML 2.0 sign-in against a real identity provider in process: crewjam's own
// IdP signs the responses, so the signature, audience and InResponseTo checks
// all run. The team path is the OIDC one: save, prove the domain with a test
// sign-in that leaves its groups, map one, enforce, and a mapped group lets
// somebody in on a closed deployment.
package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"html"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"

	"github.com/dagweave/dagweave/auth"
)

func samlTestKeys(t *testing.T) (*rsa.PrivateKey, *x509.Certificate, string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return key, cert, string(certPEM), string(keyPEM)
}

// samlTestSessions is the identity provider's state: who is signed in there, and whether it encrypts.
type samlTestSessions struct {
	session *saml.Session
	// plaintext leaves the assertion unencrypted, so a test can edit what the signature covers.
	plaintext bool
	// noIssuer signs an assertion with an empty Issuer, which crewjam v0.5.1 and older dereferenced without a check.
	noIssuer bool
}

func (s *samlTestSessions) GetSession(http.ResponseWriter, *http.Request, *saml.IdpAuthnRequest) *saml.Session {
	return s.session
}

type samlTestSP struct {
	md       *saml.EntityDescriptor
	sessions *samlTestSessions
}

// GetServiceProvider hands the identity provider our metadata, without the encryption key when the test wants plaintext.
func (s samlTestSP) GetServiceProvider(*http.Request, string) (*saml.EntityDescriptor, error) {
	if !s.sessions.plaintext {
		return s.md, nil
	}
	md := *s.md
	sp := md.SPSSODescriptors[0]
	var keys []saml.KeyDescriptor
	for _, k := range sp.KeyDescriptors {
		if k.Use != "encryption" {
			keys = append(keys, k)
		}
	}
	sp.KeyDescriptors = keys
	md.SPSSODescriptors = []saml.SPSSODescriptor{sp}
	return &md, nil
}

// samlTestAssertions is the stock assertion, less its Issuer when the test asks.
type samlTestAssertions struct{ sessions *samlTestSessions }

func (m samlTestAssertions) MakeAssertion(req *saml.IdpAuthnRequest, session *saml.Session) error {
	if err := (saml.DefaultAssertionMaker{}).MakeAssertion(req, session); err != nil {
		return err
	}
	if m.sessions.noIssuer {
		req.Assertion.Issuer = saml.Issuer{}
	}
	return nil
}

func samlAttr(name string, values ...string) saml.Attribute {
	a := saml.Attribute{Name: name, NameFormat: "urn:oasis:names:tc:SAML:2.0:attrname-format:basic"}
	for _, v := range values {
		a.Values = append(a.Values, saml.AttributeValue{Type: "xs:string", Value: v})
	}
	return a
}

// samlPerson is who the identity provider says signed in.
func samlPerson(nameID, email string, groups ...string) *saml.Session {
	attrs := []saml.Attribute{samlAttr("email", email)}
	if len(groups) > 0 {
		attrs = append(attrs, samlAttr("groups", groups...))
	}
	return &saml.Session{ID: "s", CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour), Index: "1",
		NameID: nameID, NameIDFormat: string(saml.PersistentNameIDFormat), CustomAttributes: attrs}
}

var (
	samlResponseField = regexp.MustCompile(`name="SAMLResponse" value="([^"]*)"`)
	samlRelayField    = regexp.MustCompile(`name="RelayState" value="([^"]*)"`)
)

// newSAMLTest runs an identity provider on httptest and points the server's SAML provider at its metadata.
func newSAMLTest(t *testing.T, s *Server) (*samlTestSessions, func(location string) url.Values) {
	t.Helper()
	idpKey, idpCert, _, _ := samlTestKeys(t)
	_, _, certPEM, keyPEM := samlTestKeys(t)
	sessions := &samlTestSessions{}
	idp := &saml.IdentityProvider{Key: idpKey, Signer: idpKey, Certificate: idpCert, SessionProvider: sessions,
		NameIDFormats: []saml.NameIDFormat{saml.PersistentNameIDFormat}, AssertionMaker: samlTestAssertions{sessions}}
	mux := http.NewServeMux()
	mux.HandleFunc("/metadata", func(w http.ResponseWriter, r *http.Request) {
		b, _ := xml.Marshal(idp.Metadata())
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/sso", idp.ServeSSO)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	md, _ := url.Parse(srv.URL + "/metadata")
	sso, _ := url.Parse(srv.URL + "/sso")
	idp.MetadataURL, idp.SSOURL = *md, *sso
	p, err := NewSAML(context.Background(), SAMLConfig{MetadataURL: md.String(), BaseURL: "https://app.test",
		CertificatePEM: certPEM, KeyPEM: keyPEM, Name: "Keycloak"})
	if err != nil {
		t.Fatalf("NewSAML: %v", err)
	}
	s.Auth.SAML = p
	idp.ServiceProviderProvider = samlTestSP{md: p.(*samlProvider).sp.Metadata(), sessions: sessions}
	// The browser's trip: follow the redirect to the identity provider and read the form it would auto-post.
	return sessions, func(location string) url.Values {
		t.Helper()
		resp, err := http.Get(location)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b strings.Builder
		buf := make([]byte, 64<<10)
		for {
			n, err := resp.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		resM, relM := samlResponseField.FindStringSubmatch(b.String()), samlRelayField.FindStringSubmatch(b.String())
		if resM == nil || relM == nil {
			t.Fatalf("the identity provider answered %d without a response form: %s", resp.StatusCode, b.String())
		}
		return url.Values{"SAMLResponse": {html.UnescapeString(resM[1])}, "RelayState": {html.UnescapeString(relM[1])}}
	}
}

// postACS is the identity provider's cross-site form post: no CSRF header and no cookies.
func postACS(s *Server, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/auth/saml/acs", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// crewjam/saml 0.6.5 checks the assertion's SubjectConfirmationData Address against the client; the test IdP is reached from 127.0.0.1.
	r.RemoteAddr = "127.0.0.1:1234"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestSAMLTeamSetupThroughEnforcement(t *testing.T) {
	s, as, _ := auditedAdminServer(t)
	ctx := context.Background()
	s.Auth.SignupClosed = true
	alice, err := as.UserByEmail(ctx, "alice@test")
	if err != nil {
		t.Fatal(err)
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "alice@test", UserID: alice.ID, Role: auth.RoleOwner}); err != nil {
		t.Fatal(err)
	}
	owner := issueCookie(t, s, as, "alice@test")
	sessions, idpTrip := newSAMLTest(t, s)

	// The identity provider imports this, so it has to name the ACS and carry the signing certificate.
	w := do(t, s, http.MethodGet, "/api/auth/saml/metadata", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "https://app.test/api/auth/saml/acs") || !strings.Contains(w.Body.String(), "X509Certificate") {
		t.Fatalf("metadata: status %d, body %s", w.Code, w.Body)
	}

	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"saml","domain":"acme.co.uk","adminSubject":"it@acme.co.uk"}`, owner); w.Code != http.StatusBadRequest {
		t.Fatalf("an admin subject on a SAML connection: status %d", w.Code)
	}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso", `{"provider":"saml","domain":"acme.co.uk"}`, owner); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"Keycloak"`) {
		t.Fatalf("save: status %d, body %s", w.Code, w.Body)
	}

	// The domain check: out to the identity provider and back through the ACS to the verify callback.
	verify := func(person *saml.Session) *httptest.ResponseRecorder {
		t.Helper()
		sessions.session = person
		w := do(t, s, http.MethodGet, "/api/teams/alice@test/sso/verify", "", owner)
		if w.Code != http.StatusFound {
			t.Fatalf("start verify: status %d, body %s", w.Code, w.Body)
		}
		var vc *http.Cookie
		for _, c := range w.Result().Cookies() {
			if strings.HasSuffix(c.Name, ssoVerifyCookie) {
				vc = c
			}
		}
		acs := postACS(s, idpTrip(w.Header().Get("Location")))
		next := acs.Header().Get("Location")
		if acs.Code != http.StatusSeeOther || !strings.HasPrefix(next, "/api/auth/saml/verify/callback?") {
			t.Fatalf("verify ACS: status %d, location %q, body %s", acs.Code, next, acs.Body)
		}
		return doWith(t, s, next, owner, vc)
	}
	if w := verify(samlPerson("it", "it@globex.example", "Engineers")); w.Code != http.StatusBadRequest {
		t.Fatalf("another domain verified the team: status %d", w.Code)
	}
	w = verify(samlPerson("it", "it@acme.co.uk", "Engineers", "Sales"))
	if w.Code != http.StatusOK {
		t.Fatalf("the matching domain was refused: status %d", w.Code)
	}
	// The popup closes itself only if its CSP lets that one script run.
	sum := sha256.Sum256([]byte("window.close()"))
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(w.Body.String(), "<script>window.close()</script>") || !strings.Contains(csp, "script-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") || !strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("the verified page cannot close itself: CSP %q", csp)
	}
	conn, _ := as.SSOConnectionByTeam(ctx, "alice@test")
	if conn.VerifiedAt == nil || strings.Join(conn.TestGroups, ",") != "Engineers,Sales" {
		t.Fatalf("after the test sign-in: %+v", conn)
	}
	if w := do(t, s, http.MethodPost, "/api/teams/alice@test/groups", `{"name":"Engineering","idpGroupId":"Engineers","ssoRole":"editor"}`, owner); w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("map a group: status %d, body %s", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPut, "/api/teams/alice@test/sso/enforced", `{"enforced":true}`, owner); w.Code != http.StatusOK {
		t.Fatalf("enforce: status %d, body %s", w.Code, w.Body)
	}

	// A sign-in: start, the identity provider, the ACS, then the callback with the state cookie the start set.
	signIn := func(person *saml.Session, tamper func(url.Values)) *httptest.ResponseRecorder {
		t.Helper()
		sessions.session = person
		w := do(t, s, http.MethodGet, "/api/auth/saml", "", nil)
		var state *http.Cookie
		for _, c := range w.Result().Cookies() {
			if c.Name == s.oauthStateCookieName(auth.ProviderSAML) {
				state = c
			}
		}
		if w.Code != http.StatusFound || state == nil {
			t.Fatalf("start: status %d", w.Code)
		}
		form := idpTrip(w.Header().Get("Location"))
		if tamper != nil {
			tamper(form)
		}
		acs := postACS(s, form)
		if acs.Code != http.StatusSeeOther {
			return acs
		}
		return doWith(t, s, acs.Header().Get("Location"), state)
	}
	if w := signIn(samlPerson("carol", "carol@acme.co.uk", "engineers"), nil); w.Code != http.StatusFound {
		t.Fatalf("a mapped group was refused: status %d, body %s", w.Code, w.Body)
	}
	carol, err := as.UserByEmail(ctx, "carol@acme.co.uk")
	if err != nil {
		t.Fatalf("no account for carol: %v", err)
	}
	members, _ := as.ListMembers(ctx, "alice@test")
	joined := false
	for _, m := range members {
		joined = joined || (m.UserID == carol.ID && m.Role == auth.RoleEditor)
	}
	if !joined {
		t.Fatalf("carol is not an editor of the team: %+v", members)
	}
	if w := signIn(samlPerson("dave", "dave@acme.co.uk", "Sales"), nil); w.Code != http.StatusForbidden {
		t.Fatalf("an unmapped group got in: status %d", w.Code)
	}

	// What the ACS refuses: a response edited after signing, one answering another request, and a NameID that changes every time.
	edited := func(f url.Values) {
		raw, _ := base64.StdEncoding.DecodeString(f.Get("SAMLResponse"))
		if !strings.Contains(string(raw), "carol@acme.co.uk") {
			t.Fatalf("the plaintext assertion does not carry the address to edit")
		}
		f.Set("SAMLResponse", base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(string(raw), "carol@acme.co.uk", "admin@acme.co.uk"))))
	}
	// Unedited, the same plaintext response goes through, so the refusal below is the edit's.
	sessions.plaintext = true
	if w := signIn(samlPerson("carol", "carol@acme.co.uk", "Engineers"), nil); w.Code != http.StatusFound {
		t.Fatalf("a plaintext assertion was refused: status %d, body %s", w.Code, w.Body)
	}
	if w := signIn(samlPerson("carol", "carol@acme.co.uk", "Engineers"), edited); w.Code != http.StatusBadRequest {
		t.Fatalf("an edited response was taken: status %d", w.Code)
	}
	sessions.plaintext = false
	rerouted := func(f url.Values) { f.Set("RelayState", "l.somebody-else") }
	if w := signIn(samlPerson("carol", "carol@acme.co.uk", "Engineers"), rerouted); w.Code != http.StatusBadRequest {
		t.Fatalf("a response for another request was taken: status %d", w.Code)
	}
	transient := samlPerson("carol", "carol@acme.co.uk", "Engineers")
	transient.NameIDFormat = string(saml.TransientNameIDFormat)
	if w := signIn(transient, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("a transient NameID was taken: status %d", w.Code)
	}
	sessions.noIssuer = true
	if w := signIn(samlPerson("carol", "carol@acme.co.uk", "Engineers"), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("a signed assertion with no Issuer was taken: status %d", w.Code)
	}
	sessions.noIssuer = false
	// A code the ACS did not seal opens nothing.
	if w := doWith(t, s, "/api/auth/saml/callback?state=st&code=bm90LWEtc2VhbA", &http.Cookie{Name: s.oauthStateCookieName(auth.ProviderSAML), Value: "st"}); w.Code == http.StatusFound {
		t.Fatalf("a forged code signed somebody in")
	}

	// Leaving the group at the identity provider takes carol out at her next sign-in.
	if w := signIn(samlPerson("carol", "carol@acme.co.uk"), nil); w.Code != http.StatusFound {
		t.Fatalf("carol's second sign-in: status %d, body %s", w.Code, w.Body)
	}
	members, _ = as.ListMembers(ctx, "alice@test")
	for _, m := range members {
		if m.UserID == carol.ID {
			t.Fatalf("carol left Engineers and is still a %s", m.Role)
		}
	}
}
