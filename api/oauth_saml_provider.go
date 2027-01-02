// Sign-in through the operator's own SAML 2.0 identity provider: Entra ID, Okta,
// ADFS, Keycloak, anything that publishes IdP metadata. One service provider per
// deployment, set from the environment the way the OpenID Connect client is, and
// the team setup is the same four steps. The XML signature checks are
// github.com/crewjam/saml's; nothing here reads a signature by hand.
//
// The identity provider POSTs the response to the assertion consumer service
// from its own origin, so the browser sends no SameSite=Lax cookie with it: not
// the state cookie, not the session the domain check needs. The ACS checks the
// response, seals what it proved for two minutes, and sends the browser on with
// a GET, which carries those cookies. The GET lands on the same callbacks every
// other provider uses, with the sealed claims as its code.
package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

// SAMLConfig is the operator's service provider, as the SAML_* variables give it.
type SAMLConfig struct {
	// MetadataURL is the identity provider's metadata, read once at boot.
	MetadataURL string
	// BaseURL is the public address of this deployment. The entity ID and the ACS hang off it.
	BaseURL string
	// CertificatePEM and KeyPEM sign the requests and are the service provider's half of the trust.
	CertificatePEM, KeyPEM string
	// GroupsAttribute names the attribute holding group names. Empty means groups.
	GroupsAttribute string
	// EmailAttribute names the attribute holding the address. Empty means email; a NameID that is an address also does.
	EmailAttribute string
	// Name is what the sign-in button says, such as Entra ID.
	Name string
}

type samlProvider struct {
	sp                          *saml.ServiceProvider
	aead                        cipher.AEAD
	idKey                       []byte
	groupsAttr, emailAttr, name string
}

// samlSealLife is how long the sealed claims last between the ACS and the callback, which the browser follows at once.
const samlSealLife = 2 * time.Minute

// The two flows the RelayState can start, and the callback each returns to.
var samlCallbacks = map[string]string{
	"l": "/api/auth/saml/callback",
	"v": "/api/auth/saml/verify/callback",
}

// NewSAML reads the identity provider's metadata and builds the service provider.
// A wrong URL or key stops the server at boot, not at somebody's first sign-in.
func NewSAML(ctx context.Context, c SAMLConfig) (OAuthProvider, error) {
	key, cert, err := samlKeyPair(c.CertificatePEM, c.KeyPEM)
	if err != nil {
		return nil, err
	}
	idp, err := fetchIDPMetadata(ctx, c.MetadataURL)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(strings.TrimRight(c.BaseURL, "/"))
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("saml: the base URL %q is not an absolute URL", c.BaseURL)
	}
	meta, acs := *base, *base
	meta.Path += "/api/auth/saml/metadata"
	acs.Path += "/api/auth/saml/acs"
	sp := &saml.ServiceProvider{
		EntityID:    meta.String(),
		Key:         key,
		Certificate: cert,
		MetadataURL: meta,
		AcsURL:      acs,
		IDPMetadata: idp,
		// Unspecified lets the identity provider send the NameID its client is set to, which is the one an operator can change.
		AuthnNameIDFormat: saml.UnspecifiedNameIDFormat,
		// Signed requests, since Keycloak and ADFS want them by default and the rest accept them.
		SignatureMethod: dsig.RSASHA256SignatureMethod,
	}
	if sp.GetSSOBindingLocation(saml.HTTPRedirectBinding) == "" {
		return nil, fmt.Errorf("saml: the metadata at %s has no HTTP-Redirect sign-on endpoint", c.MetadataURL)
	}
	// Every replica holds the same key from the same Secret, so whichever one serves the callback can open what another sealed.
	der := x509.MarshalPKCS1PrivateKey(key)
	block, err := aes.NewCipher(samlDerive(der, "dagweave saml seal"))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	p := &samlProvider{sp: sp, aead: aead, idKey: samlDerive(der, "dagweave saml request id"),
		groupsAttr: c.GroupsAttribute, emailAttr: c.EmailAttribute, name: c.Name}
	if p.groupsAttr == "" {
		p.groupsAttr = "groups"
	}
	if p.emailAttr == "" {
		p.emailAttr = "email"
	}
	if p.name == "" {
		p.name = "SSO"
	}
	return p, nil
}

func samlDerive(secret []byte, label string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(label))
	return m.Sum(nil)
}

// samlKeyPair reads an RSA key in PKCS #1 or PKCS #8 and the certificate that goes with it.
func samlKeyPair(certPEM, keyPEM string) (*rsa.PrivateKey, *x509.Certificate, error) {
	cb, _ := pem.Decode([]byte(certPEM))
	kb, _ := pem.Decode([]byte(keyPEM))
	if cb == nil || kb == nil {
		return nil, nil, errors.New("saml: the service provider certificate and key must both be PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the service provider certificate: %w", err)
	}
	if k, err := x509.ParsePKCS1PrivateKey(kb.Bytes); err == nil {
		return k, cert, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("saml: the service provider key: %w", err)
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, nil, errors.New("saml: the service provider key must be RSA")
	}
	return rk, cert, nil
}

// fetchIDPMetadata reads an EntityDescriptor, or the one identity provider in an EntitiesDescriptor.
func fetchIDPMetadata(ctx context.Context, metadataURL string) (*saml.EntityDescriptor, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return nil, fmt.Errorf("saml: the metadata URL %q: %w", metadataURL, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, unreachable(fmt.Errorf("saml: reading metadata from %s: %w", metadataURL, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, unreachable(fmt.Errorf("saml: metadata at %s returned %d", metadataURL, resp.StatusCode))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("saml: metadata at %s returned %d", metadataURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("saml: reading metadata from %s: %w", metadataURL, err)
	}
	var one saml.EntityDescriptor
	if err := xml.Unmarshal(body, &one); err == nil && len(one.IDPSSODescriptors) > 0 {
		return &one, nil
	}
	var many saml.EntitiesDescriptor
	if err := xml.Unmarshal(body, &many); err == nil {
		var found []saml.EntityDescriptor
		for _, e := range many.EntityDescriptors {
			if len(e.IDPSSODescriptors) > 0 {
				found = append(found, e)
			}
		}
		if len(found) == 1 {
			return &found[0], nil
		}
	}
	return nil, fmt.Errorf("saml: the metadata at %s does not describe exactly one identity provider", metadataURL)
}

func (p *samlProvider) displayName() string { return p.name }

func (p *samlProvider) issuerURL() string { return p.sp.IDPMetadata.EntityID }

func (p *samlProvider) AuthCodeURL(state string) string       { return p.redirect("l." + state) }
func (p *samlProvider) VerifyAuthCodeURL(state string) string { return p.redirect("v." + state) }

// requestID is derived from the RelayState, so the ACS knows which request a
// response must answer without keeping anything between the two.
func (p *samlProvider) requestID(relay string) string {
	m := hmac.New(sha256.New, p.idKey)
	m.Write([]byte(relay))
	return "id-" + hex.EncodeToString(m.Sum(nil))[:40]
}

func (p *samlProvider) redirect(relay string) string {
	req, err := p.sp.MakeAuthenticationRequest(p.sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err == nil {
		req.ID = p.requestID(relay)
		var u *url.URL
		if u, err = req.Redirect(relay, p.sp); err == nil {
			return u.String()
		}
	}
	log.Printf("saml: building the sign-in request: %v", err)
	return ""
}

// consume checks the identity provider's response and says where the browser goes next, carrying the sealed claims.
func (p *samlProvider) consume(r *http.Request) (string, error) {
	if err := r.ParseForm(); err != nil {
		return "", err
	}
	relay := r.PostForm.Get("RelayState")
	kind, state, _ := strings.Cut(relay, ".")
	callback := samlCallbacks[kind]
	if callback == "" || state == "" {
		return "", errors.New("the response answers no request this server made: its RelayState is not ours")
	}
	a, err := p.sp.ParseResponse(r, []string{p.requestID(relay)})
	if err != nil {
		var bad *saml.InvalidResponseError
		if errors.As(err, &bad) && bad.PrivateErr != nil {
			err = bad.PrivateErr
		}
		return "", err
	}
	c, err := p.assertionClaims(a)
	if err != nil {
		return "", err
	}
	code, err := p.seal(c)
	if err != nil {
		return "", err
	}
	return callback + "?state=" + url.QueryEscape(state) + "&code=" + url.QueryEscape(code), nil
}

// attrNamed matches the attribute by its Name or its FriendlyName, since identity providers fill one or the other.
func attrNamed(a saml.Attribute, name string) bool {
	return strings.EqualFold(a.Name, name) || strings.EqualFold(a.FriendlyName, name)
}

func (p *samlProvider) assertionClaims(a *saml.Assertion) (oidcClaims, error) {
	if a.Subject == nil || a.Subject.NameID == nil || a.Subject.NameID.Value == "" {
		return oidcClaims{}, errors.New("the assertion names nobody: it has no NameID")
	}
	id := a.Subject.NameID
	// A transient NameID changes at every sign-in, so the same person would link a new account each time.
	if id.Format == string(saml.TransientNameIDFormat) {
		return oidcClaims{}, errors.New("the identity provider sent a transient NameID; set the client's NameID format to persistent, email or username")
	}
	c := oidcClaims{Sub: id.Value}
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			switch {
			case attrNamed(at, p.groupsAttr):
				for _, v := range at.Values {
					if v.Value != "" {
						c.Groups = append(c.Groups, v.Value)
					}
				}
			case attrNamed(at, p.emailAttr) && c.Email == "" && len(at.Values) > 0:
				c.Email = strings.TrimSpace(at.Values[0].Value)
			}
		}
	}
	if c.Email == "" && strings.Contains(id.Value, "@") {
		c.Email = id.Value
	}
	if c.Email == "" {
		return oidcClaims{}, fmt.Errorf("the assertion carries no %s attribute and its NameID is not an address", p.emailAttr)
	}
	return c, nil
}

type samlSealed struct {
	Claims  oidcClaims `json:"c"`
	Expires int64      `json:"x"`
}

func (p *samlProvider) seal(c oidcClaims) (string, error) {
	body, err := json.Marshal(samlSealed{Claims: c, Expires: time.Now().Add(samlSealLife).Unix()})
	if err != nil {
		return "", err
	}
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(p.aead.Seal(nonce, nonce, body, nil)), nil
}

var errSAMLCode = errors.New("That sign-in didn't go through. Go back and sign in again.")

func (p *samlProvider) open(code string) (oidcClaims, error) {
	raw, err := base64.RawURLEncoding.DecodeString(code)
	n := p.aead.NonceSize()
	if err != nil || len(raw) < n {
		return oidcClaims{}, errSAMLCode
	}
	body, err := p.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return oidcClaims{}, errSAMLCode
	}
	var s samlSealed
	if err := json.Unmarshal(body, &s); err != nil || time.Now().Unix() > s.Expires {
		return oidcClaims{}, errSAMLCode
	}
	return s.Claims, nil
}

func (p *samlProvider) Identity(_ context.Context, code string) (string, string, error) {
	c, err := p.open(code)
	return c.Sub, c.Email, err
}

func (p *samlProvider) loginClaims(_ context.Context, code string) (oidcClaims, error) {
	return p.open(code)
}

func (p *samlProvider) verifyClaims(_ context.Context, code string) (oidcClaims, error) {
	return p.open(code)
}

// samlACS is where the identity provider posts. It sets no cookie and reads none, which is why it can sit outside the CSRF check.
func (s *Server) samlACS(w http.ResponseWriter, r *http.Request) {
	p, ok := s.Auth.saml().(*samlProvider)
	if !ok {
		writeSignInError(w, r, http.StatusNotFound, errors.New("This sign-in option isn't set up here."))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	next, err := p.consume(r)
	if err != nil {
		log.Printf("saml: refusing a response: %v", err)
		// A refused test goes on to its callback, which alone holds the cookie naming whose pane to tell: a Lax cookie doesn't come with this post.
		if state, ok := strings.CutPrefix(r.PostForm.Get("RelayState"), "v."); ok && state != "" {
			http.Redirect(w, r, samlCallbacks["v"]+"?refused=1&state="+url.QueryEscape(state), http.StatusSeeOther)
			return
		}
		writeSignInError(w, r, http.StatusBadRequest, errSAMLCode)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// samlMetadata is the service provider's half for the identity provider to import: entity ID, ACS and signing certificate.
func (s *Server) samlMetadata(w http.ResponseWriter, r *http.Request) {
	p, ok := s.Auth.saml().(*samlProvider)
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("This sign-in option isn't set up here."))
		return
	}
	body, err := xml.MarshalIndent(p.sp.Metadata(), "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write(body)
}

func (p *samlProvider) redirects() []string {
	return []string{p.sp.AcsURL.String(), p.sp.MetadataURL.String()}
}
