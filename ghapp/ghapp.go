// Package ghapp is the outbound GitHub App auth layer for dagweave: it mints the
// short-lived App JWT, exchanges it for per-installation access tokens (cached
// and refreshed before expiry), and enumerates the App's installations and their
// accessible repositories. It is the credential source for Publish-via-app, the
// repo dropdown and git-import.
//
// There are no HTTP handlers or UI here. The package is inert until the GitHub
// App's credentials are set and the App is installed on at least one account:
// NewFromEnv returns a nil Client when GITHUB_APP_ID is unset, like the
// AUTH_ENABLED/TEAMS_ENABLED switches.
//
// Nothing here logs or stores a token or private key: keys come from env only,
// tokens live in memory, and errors never include a bearer value. The one thing
// this package does log is a repo fan-out that ran out of time, which carries
// account counts and no credential.
package ghapp

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// defaultBaseURL is the public GitHub REST API root. GITHUB_API_URL overrides it
// (GitHub Enterprise Server, or a test server).
const defaultBaseURL = "https://api.github.com"

// userAgent is sent on every request; GitHub rejects requests without one.
const userAgent = "dagweave-ghapp"

const (
	// jwtLifetime is how long an App JWT is valid. GitHub caps the App JWT at
	// 10 minutes; 8 gives headroom.
	jwtLifetime = 8 * time.Minute
	// jwtBackdate shifts iat into the past to tolerate clock skew between this
	// host and GitHub, as recommended by the GitHub docs. Combined with
	// jwtLifetime the total exp-iat window is 9 minutes, still under the 10-minute
	// ceiling.
	jwtBackdate = 60 * time.Second
	// tokenRefreshWindow re-mints an installation token this long before it
	// actually expires, so an in-flight request never carries a token that lapses
	// mid-call. Installation tokens live one hour.
	tokenRefreshWindow = time.Minute
	// httpTimeout bounds every outbound call to GitHub.
	httpTimeout = 30 * time.Second
)

// Config configures a Client. AppID is the numeric GitHub App id used as the JWT
// issuer; PrivateKey is the App's PEM-encoded RSA private key (PKCS1 or PKCS8);
// BaseURL defaults to https://api.github.com.
type Config struct {
	AppID      string
	PrivateKey []byte
	BaseURL    string
	// ClientID/ClientSecret are the App's OAuth credentials, used only to exchange
	// an install-flow code for a user access token when somebody claims an
	// installation (see user.go). Empty leaves claiming refused and everything else
	// working.
	ClientID     string
	ClientSecret string
	// OAuthBaseURL is where that exchange is posted; empty defaults to
	// https://github.com, which is a different host from the REST API.
	OAuthBaseURL string
}

// Installation is one place the App is installed (an org or user account).
type Installation struct {
	ID      int64
	Account string // the account login the App is installed on
}

// Repo is a repository the App can access, as owner/name. This is what the
// Publish repo dropdown and git-import consume. DefaultBranch is the repo's
// default branch (e.g. "main"); it may be empty when GitHub omits it.
type Repo struct {
	Owner         string
	Name          string
	DefaultBranch string
}

// FullName returns the "owner/name" form GitHub uses.
func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

// installToken is a cached installation access token with its expiry.
type installToken struct {
	token   string
	expires time.Time
}

// Client authenticates to GitHub as the App. It is safe for concurrent use.
type Client struct {
	appID        string
	privateKey   *rsa.PrivateKey
	baseURL      string
	clientID     string
	clientSecret string
	oauthURL     string
	http         *http.Client
	now          func() time.Time // injectable clock; time.Now in production

	mu     sync.Mutex
	tokens map[int64]installToken // installation id -> cached token
	// installURL is GET /app's answer, which is fixed for the life of the App.
	installURL string
}

// NewFromEnv builds a Client from the environment, or returns (nil, nil) when the
// App is unconfigured (GITHUB_APP_ID unset): the disabled state, like the
// other opt-in features. It reads:
//
//	GITHUB_APP_ID                 the numeric App id (required to enable)
//	GITHUB_APP_PRIVATE_KEY        the App private key as inline PEM, or
//	GITHUB_APP_PRIVATE_KEY_PATH   a path to the App private key PEM file
//	GITHUB_API_URL                API root override (default https://api.github.com)
//	GITHUB_APP_CLIENT_ID          the App's OAuth client id, and
//	GITHUB_APP_CLIENT_SECRET      its secret: needed only to claim an installation
//	GITHUB_OAUTH_URL              code-exchange root override (default https://github.com)
//
// GITHUB_CLIENT_ID / GITHUB_CLIENT_SECRET are the "Sign in with GitHub" pair.
// Whether they are the same registration as the App's own OAuth credentials is a
// deployment fact this file cannot assert. If they are, set GITHUB_APP_CLIENT_* to
// the same values: claiming an installation answers ErrOAuthUnconfigured while
// those are unset.
// GITHUB_WEBHOOK_SECRET is the receiver's.
func NewFromEnv() (*Client, error) {
	appID := strings.TrimSpace(os.Getenv("GITHUB_APP_ID"))
	if appID == "" {
		return nil, nil // unconfigured: disabled
	}
	key, err := privateKeyPEMFromEnv()
	if err != nil {
		return nil, err
	}
	return New(Config{
		AppID:        appID,
		PrivateKey:   key,
		BaseURL:      os.Getenv("GITHUB_API_URL"),
		ClientID:     os.Getenv("GITHUB_APP_CLIENT_ID"),
		ClientSecret: os.Getenv("GITHUB_APP_CLIENT_SECRET"),
		OAuthBaseURL: os.Getenv("GITHUB_OAUTH_URL"),
	})
}

// privateKeyPEMFromEnv reads the App private key PEM from inline env or a file.
func privateKeyPEMFromEnv() ([]byte, error) {
	if inline := os.Getenv("GITHUB_APP_PRIVATE_KEY"); strings.TrimSpace(inline) != "" {
		return []byte(inline), nil
	}
	if path := strings.TrimSpace(os.Getenv("GITHUB_APP_PRIVATE_KEY_PATH")); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("ghapp: read private key file: %w", err)
		}
		return b, nil
	}
	return nil, errors.New("ghapp: GITHUB_APP_ID set but no private key; set GITHUB_APP_PRIVATE_KEY or GITHUB_APP_PRIVATE_KEY_PATH")
}

// New builds a Client from an explicit Config, parsing and validating the private
// key up front so a bad key fails at startup, not on first use.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.AppID) == "" {
		return nil, errors.New("ghapp: empty App id")
	}
	key, err := parsePrivateKey(cfg.PrivateKey)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	oauth := strings.TrimRight(strings.TrimSpace(cfg.OAuthBaseURL), "/")
	if oauth == "" {
		oauth = defaultOAuthURL
	}
	return &Client{
		appID:        strings.TrimSpace(cfg.AppID),
		privateKey:   key,
		baseURL:      base,
		clientID:     strings.TrimSpace(cfg.ClientID),
		clientSecret: strings.TrimSpace(cfg.ClientSecret),
		oauthURL:     oauth,
		http:         &http.Client{Timeout: httpTimeout, Transport: githubTransport()},
		now:          time.Now,
		tokens:       make(map[int64]installToken),
	}, nil
}

// githubTransport is the standard library's transport with one idle connection
// per fan-out slot instead of its default two, so a repo-list load that opens
// sixteen connections keeps them for the next load.
//
// Against api.github.com it changes nothing: the endpoint negotiates HTTP/2, so a
// sixteen-wide fan-out rides one connection. It matters for an endpoint speaking
// HTTP/1.1, which GITHUB_API_URL can point at, where the pool saves opening
// fourteen fresh connections on every load after the first.
func githubTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConnsPerHost = RepoFanoutConcurrency
	return tr
}

// parsePrivateKey decodes a PEM-encoded RSA private key, accepting both the
// PKCS1 ("RSA PRIVATE KEY") form GitHub hands out and the PKCS8 ("PRIVATE KEY")
// form some tooling re-encodes it to.
func parsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("ghapp: no PEM block found in private key")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("ghapp: parse PKCS8 key: %w", err)
		}
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("ghapp: PKCS8 key is %T, want *rsa.PrivateKey", key)
		}
		return rsaKey, nil
	default:
		return nil, fmt.Errorf("ghapp: unsupported PEM block type %q", block.Type)
	}
}

// appJWT mints a short-lived RS256 JWT identifying the App (iss = App id),
// signed with the App private key. It is the credential for the App-level
// endpoints (/app/installations and installation-token minting).
func (c *Client) appJWT(now time.Time) (string, error) {
	claims := jwt.RegisteredClaims{
		Issuer:    c.appID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-jwtBackdate)),
		ExpiresAt: jwt.NewNumericDate(now.Add(jwtLifetime)),
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	return tok.SignedString(c.privateKey)
}
