// POST /api/v1/oidc/github/token: a GitHub Actions job swaps the OIDC ID token
// GitHub hands it for a dwk_ token that lives fifteen minutes, so a pipeline
// calls Dagweave with no stored secret. The ID token is verified against GitHub's
// published keys, then matched against the named team's trust rules, and the
// token that comes back is team-owned and named after the job that asked.
package api

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/time/rate"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

const (
	GitHubOIDCIssuer          = "https://token.actions.githubusercontent.com"
	githubOIDCJWKSURL         = GitHubOIDCIssuer + "/.well-known/jwks"
	DefaultGitHubOIDCAudience = "dagweave"

	githubTokenTTL = 15 * time.Minute
	// GitHub rotates keys rarely and publishes the new one before signing with it.
	jwksRefresh = time.Hour
	// An unknown kid may send us back for fresh keys, but no more than this often,
	// so a stream of forged kids cannot turn into a stream of fetches.
	jwksMinRefetch = time.Minute
	// Keys that could not be refreshed are still GitHub's for a while.
	jwksStaleLimit = 24 * time.Hour
	jwksMaxBytes   = 1 << 20

	oidcRatePerSec = 1
	oidcBurst      = 20
	oidcLimiterMax = 8192
)

var (
	errGitHubTokenInvalid = errors.New("that GitHub ID token could not be verified. Request it with the audience Dagweave expects and send it straight away")
	errNoTrustRule        = errors.New("no trust rule on that team matches this repository, ref and environment")
	errGitHubKeys         = errors.New("couldn't read GitHub's signing keys to check the token. Try again shortly")
)

// GitHubOIDC verifies GitHub Actions ID tokens and caches the keys they are signed with.
type GitHubOIDC struct {
	audience string
	issuer   string
	jwksURL  string
	client   *http.Client
	now      func() time.Time

	mu          sync.Mutex
	keys        map[string]*rsa.PublicKey
	fetchedAt   time.Time
	lastAttempt time.Time
}

// NewGitHubOIDC verifies against GitHub itself; an empty audience takes the default.
func NewGitHubOIDC(audience string) *GitHubOIDC {
	if audience == "" {
		audience = DefaultGitHubOIDCAudience
	}
	return &GitHubOIDC{
		audience: audience,
		issuer:   GitHubOIDCIssuer,
		jwksURL:  githubOIDCJWKSURL,
		client:   &http.Client{Timeout: 5 * time.Second},
		now:      time.Now,
	}
}

func (s *Server) githubOIDC() *GitHubOIDC {
	s.githubOIDCOnce.Do(func() {
		if s.GitHubOIDC == nil {
			s.GitHubOIDC = NewGitHubOIDC("")
		}
	})
	return s.GitHubOIDC
}

func (s *Server) oidcLimit() *keyedLimiter {
	s.oidcThrottleOnce.Do(func() {
		s.oidcThrottle = newKeyedLimiter(rate.Limit(oidcRatePerSec), oidcBurst, oidcLimiterMax)
	})
	return s.oidcThrottle
}

// githubIDClaims are the parts of a GitHub Actions ID token this reads.
type githubIDClaims struct {
	jwt.RegisteredClaims
	Repository  string `json:"repository"`
	Ref         string `json:"ref"`
	Environment string `json:"environment"`
	RunID       string `json:"run_id"`
}

// Verify checks signature, issuer, audience and times, and returns the claims.
func (g *GitHubOIDC) Verify(ctx context.Context, raw string) (githubIDClaims, error) {
	var claims githubIDClaims
	_, err := jwt.ParseWithClaims(raw, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return g.key(ctx, kid)
	},
		// Only RS256 is accepted, so neither none nor an HMAC keyed with the public key can pass.
		jwt.WithValidMethods([]string{"RS256"}),
		jwt.WithIssuer(g.issuer),
		jwt.WithAudience(g.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second),
		jwt.WithTimeFunc(g.now),
	)
	if err != nil {
		return githubIDClaims{}, err
	}
	if claims.NotBefore == nil {
		return githubIDClaims{}, errors.New("github id token: no nbf")
	}
	if claims.Repository == "" || claims.Ref == "" || claims.RunID == "" {
		return githubIDClaims{}, errors.New("github id token: repository, ref or run_id missing")
	}
	return claims, nil
}

// key returns the signing key for kid, fetching GitHub's set when it is stale or
// does not know the kid, and no more often than jwksMinRefetch.
func (g *GitHubOIDC) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	k, known := g.keys[kid]
	fresh := now.Sub(g.fetchedAt) < jwksRefresh
	if known && fresh {
		return k, nil
	}
	if now.Sub(g.lastAttempt) >= jwksMinRefetch {
		g.lastAttempt = now
		keys, err := g.fetch(ctx)
		if err != nil {
			log.Printf("github oidc: fetching signing keys: %v", err)
		} else {
			g.keys, g.fetchedAt = keys, now
			k, known = keys[kid]
		}
	}
	if known && now.Sub(g.fetchedAt) < jwksStaleLimit {
		return k, nil
	}
	if g.keys == nil {
		return nil, errGitHubKeys
	}
	return nil, fmt.Errorf("github id token: unknown signing key %q", kid)
}

func (g *GitHubOIDC) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.jwksURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks answered %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, jwksMaxBytes)).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		exp := int(new(big.Int).SetBytes(e).Int64())
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks held no RSA keys")
	}
	return keys, nil
}

type githubExchangeRequest struct {
	IDToken string `json:"idToken"`
	TeamID  string `json:"teamId"`
}

// exchangeGitHubToken is the whole exchange. Nothing about the request is
// trusted until the ID token verifies; the team it names only decides which
// rules are read.
func (s *Server) exchangeGitHubToken(w http.ResponseWriter, r *http.Request) {
	tokens, okT := s.apiTokenStore()
	trust, okG := s.githubTrustStore()
	if !s.TeamsEnabled || !okT || !okG {
		writeError(w, http.StatusNotFound, errTeamTokensOff)
		return
	}
	if !s.oidcLimit().allow("exchange:" + s.rateLimitIP(r)) {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}
	var req githubExchangeRequest
	if _, err := decodeStrict(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	req.TeamID = strings.TrimSpace(req.TeamID)
	if req.TeamID == "" || req.IDToken == "" {
		writeError(w, http.StatusBadRequest, errors.New("idToken and teamId are both required"))
		return
	}

	claims, err := s.githubOIDC().Verify(r.Context(), req.IDToken)
	if errors.Is(err, errGitHubKeys) {
		writeError(w, http.StatusServiceUnavailable, errGitHubKeys)
		return
	}
	if err != nil {
		// The reason, never the token.
		log.Printf("github oidc: refused an id token: %v", err)
		writeError(w, http.StatusUnauthorized, errGitHubTokenInvalid)
		return
	}

	rules, err := trust.ListGitHubTrustRules(r.Context(), req.TeamID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("github oidc: reading trust rules", err))
		return
	}
	job := auth.GitHubClaims{Repository: claims.Repository, Ref: claims.Ref, Environment: claims.Environment}
	detail := map[string]string{
		"repository": claims.Repository, "ref": claims.Ref, "environment": claims.Environment,
		"runId": claims.RunID, "sub": claims.Subject,
	}
	var rule *auth.GitHubTrustRule
	for i := range rules {
		if rules[i].Matches(job) {
			rule = &rules[i]
			break
		}
	}
	if rule == nil {
		// A team with no rules has nobody to read the refusal, so only one that trusts something hears about it.
		if len(rules) > 0 {
			detail["reason"] = "no_matching_rule"
			s.auditEvent(r, req.TeamID, "", "", auditActionAPITokenGitHub, store.AuditOutcomeDenied, "api_token", "", detail)
		}
		writeError(w, http.StatusForbidden, errNoTrustRule)
		return
	}
	detail["ruleId"] = rule.ID

	now := time.Now()
	// Charged like any token call, against the team's ceiling and a per-rule budget.
	st, err := s.chargeAPIRate(r.Context(), "github:"+rule.ID, req.TeamID, now)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errRateBudgetUnavailable)
		return
	}
	writeRateLimitHeaders(w, st, now)
	if !st.allowed {
		writeError(w, http.StatusTooManyRequests, errTooManyAttempts)
		return
	}

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	exp := now.Add(githubTokenTTL)
	tok := auth.APIToken{
		Kind:      auth.APITokenKindGitHub,
		CreatedBy: rule.ID,
		TeamID:    req.TeamID,
		Name:      fmt.Sprintf("github: %s@%s (workflow run %s)", claims.Repository, claims.Ref, claims.RunID),
		TokenHash: hash,
		Scopes:    rule.Scopes,
		CreatedAt: now,
		ExpiresAt: &exp,
	}
	id, err := tokens.CreateAPIToken(r.Context(), tok)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tok.ID = id
	// Recorded as the new token, so the row reads as the job.
	principal := auth.User{ID: auth.TokenPrincipal(id), Email: tok.DisplayName()}
	as := r.WithContext(contextWithAPIToken(contextWithUser(r.Context(), principal), tok))
	s.recordAudit(as, req.TeamID, auditActionAPITokenGitHub, store.AuditOutcomeSuccess, "api_token", id, detail)

	view := toAPITokenView(tok)
	view.Token = plaintext
	writeJSON(w, http.StatusCreated, view)
}
