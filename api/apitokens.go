package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// One scope per public endpoint. runs:write starts a run and nothing else: it
// does not imply runs:read, so a token that fires a workflow cannot read the
// history of what anyone else fired. workflows:delete is separate from
// workflows:write for the same reason.
//
// runs:logs holds that line. Nothing here implies anything, so the node-log route
// asks for its own scope and a token carrying runs:read is refused at it; migration
// 0063 keeps the tokens people already hold working. runs:artifacts matches
// run:artifacts, and the artifact routes are the only ones that ask for it.
const (
	scopeRunsRead        = "runs:read"
	scopeRunsLogs        = "runs:logs"
	scopeRunsWrite       = "runs:write"
	scopeWorkflowsRead   = "workflows:read"
	scopeWorkflowsWrite  = "workflows:write"
	scopeWorkflowsDelete = "workflows:delete"
	scopeAuditRead       = "audit:read"
	// Triggers and clusters have scopes of their own.
	scopeTriggersRead  = "triggers:read"
	scopeTriggersWrite = "triggers:write"
	scopeClustersRead  = "clusters:read"
	// Removing connectors, machines and data sources. Adding a connector stays in the app.
	scopeClustersWrite = "clusters:write"
	// Opens a run's artifacts: the download links and the bytes themselves.
	scopeRunsArtifacts = "runs:artifacts"
	// Git links and Push to Git read and write the team's repos.
	scopeGitRead  = "git:read"
	scopeGitWrite = "git:write"
	// Published WorkflowTemplates and the marketplace.
	scopeTemplatesRead  = "templates:read"
	scopeTemplatesWrite = "templates:write"
	// The Team settings screens: members, invites, groups, alerts, SSO, sharing,
	// dispatch scopes and run identities. The handlers still ask for Owner or Admin.
	scopeTeamRead  = "team:read"
	scopeTeamWrite = "team:write"
)

// apiScopeList is the whole vocabulary, in the order a refusal lists it.
var apiScopeList = []string{
	scopeRunsRead,
	scopeRunsLogs,
	scopeRunsWrite,
	scopeWorkflowsRead,
	scopeWorkflowsWrite,
	scopeWorkflowsDelete,
	scopeAuditRead,
	scopeTriggersRead,
	scopeTriggersWrite,
	scopeClustersRead,
	scopeGitRead,
	scopeGitWrite,
	scopeRunsArtifacts,
	scopeTemplatesRead,
	scopeTemplatesWrite,
	scopeClustersWrite,
	scopeTeamRead,
	scopeTeamWrite,
}

// apiScopeLabels are the names the token screens give each scope, copied from
// web/src/tokenParts.tsx so a refusal names the box to tick.
var apiScopeLabels = map[string]string{
	scopeRunsRead:        "Read runs",
	scopeRunsLogs:        "Read step logs",
	scopeRunsWrite:       "Start and stop runs",
	scopeRunsArtifacts:   "Open run artifacts",
	scopeWorkflowsRead:   "Read workflows",
	scopeWorkflowsWrite:  "Save workflows",
	scopeWorkflowsDelete: "Delete workflows",
	scopeAuditRead:       "Read the audit log",
	scopeTriggersRead:    "Read triggers",
	scopeTriggersWrite:   "Create, edit and delete triggers",
	scopeClustersRead:    "Read clusters",
	scopeClustersWrite:   "Remove connectors, machines and data sources",
	scopeGitRead:         "Read Git links",
	scopeGitWrite:        "Link, sync and push to Git",
	scopeTemplatesRead:   "Read WorkflowTemplates and the marketplace",
	scopeTemplatesWrite:  "Publish and install WorkflowTemplates",
	scopeTeamRead:        "Read team settings",
	scopeTeamWrite:       "Manage members, groups, sharing and team settings",
}

// scopeNamed is a scope's id with its label beside it, as a refusal quotes it.
func scopeNamed(scope string) string {
	if label, ok := apiScopeLabels[scope]; ok {
		return fmt.Sprintf("%s (%q)", scope, label)
	}
	return scope
}

// errScopeMissing names the scope a token lacks and where it gets added. A
// GitHub token's scopes come from its trust rule, so it is sent there instead.
func errScopeMissing(tok auth.APIToken, scope string) error {
	if tok.Kind == auth.APITokenKindGitHub {
		return fmt.Errorf("this token doesn't have the %s scope, which this endpoint needs. It came from a GitHub trust rule, "+
			"so a team owner has to trust the repository with that scope under API tokens, GitHub Actions. The next run's token carries it", scopeNamed(scope))
	}
	return fmt.Errorf("this token doesn't have the %s scope, which this endpoint needs. Add it under API tokens, Edit scopes, "+
		"and the same token works here", scopeNamed(scope))
}

// apiScopes is that vocabulary as a set; anything else is rejected at mint time.
var apiScopes = func() map[string]bool {
	set := map[string]bool{}
	for _, s := range apiScopeList {
		set[s] = true
	}
	return set
}()

// Audit verbs for the token lifecycle. A token's USE is recorded as last_used_at.
const (
	auditActionAPITokenCreate = "apitoken.create"
	auditActionAPITokenRevoke = "apitoken.revoke"
	auditActionAPITokenUpdate = "apitoken.update"
	auditActionAPITokenList   = "apitoken.list"
	auditActionAPITokenUsage  = "apitoken.usage"
	// A live token turned away at an endpoint whose scope it does not carry.
	auditActionAPITokenScope = "apitoken.scope"
	// A live token pinned to a team whose roster does not hold its owner.
	auditActionAPITokenTeam = "apitoken.team"
)

// apiTokenCtxKey is the context key under which the authenticating token is stored.
type apiTokenCtxKey struct{}

func contextWithAPIToken(ctx context.Context, t auth.APIToken) context.Context {
	if e := accessEntryFrom(ctx); e != nil {
		e.tokenID = t.ID
	}
	return context.WithValue(ctx, apiTokenCtxKey{}, t)
}

// apiTokenFromContext returns the token requireAPIToken placed; absent behind a session cookie.
func apiTokenFromContext(ctx context.Context) (auth.APIToken, bool) {
	t, ok := ctx.Value(apiTokenCtxKey{}).(auth.APIToken)
	return t, ok
}

// apiTokenFromRequest is the same read for the audit path, which is handed a nil
// request by the cron tick and by anything else nobody sent.
func apiTokenFromRequest(r *http.Request) (auth.APIToken, bool) {
	if r == nil {
		return auth.APIToken{}, false
	}
	return apiTokenFromContext(r.Context())
}

// apiTokenMaxTTLDays caps an explicit expiry request at two years.
const apiTokenMaxTTLDays = 730

var (
	errBadScope       = errors.New("unknown scope. Valid scopes are " + strings.Join(apiScopeList, ", "))
	errNoScopes       = errors.New("a token needs at least one scope")
	errBadTokenExpiry = errors.New("expiresInDays must be between 1 and 730")
	errBadUsageWindow = errors.New("days must be between 1 and " + strconv.Itoa(apiUsageHistoryMaxDays))
	errAPITokenDenied = errors.New("invalid or revoked API token")
)

// apiTokenStore returns the API-token seam when the configured auth store has it.
func (s *Server) apiTokenStore() (auth.APITokenStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	ts, ok := s.Auth.Store.(auth.APITokenStore)
	return ts, ok
}

// apiUsageStore returns the counter seam when the configured auth store has it.
func (s *Server) apiUsageStore() (auth.APIUsageStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	us, ok := s.Auth.Store.(auth.APIUsageStore)
	return us, ok
}

// auditTokenRefusal records a token action that never took effect, so the trail
// holds the attempt as well as the outcome. reason follows the house snake_case.
func (s *Server) auditTokenRefusal(r *http.Request, action, outcome, objectID, reason string) {
	s.recordAudit(r, s.ownerID(r), action, outcome, "api_token", objectID, map[string]string{"reason": reason})
}

// apiTokenView is the JSON shape of a token; the hash never leaves the server.
type apiTokenView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	TeamID    string   `json:"teamId,omitempty"`
	Scopes    []string `json:"scopes"`
	CreatedAt string   `json:"createdAt"`
	// ExpiresAt, LastUsedAt and RevokedAt are omitted while still null.
	ExpiresAt  string `json:"expiresAt,omitempty"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
	RevokedAt  string `json:"revokedAt,omitempty"`
	// Token is the plaintext, present ONLY in the create response.
	Token string `json:"token,omitempty"`
}

func toAPITokenView(t auth.APIToken) apiTokenView {
	v := apiTokenView{
		ID:        t.ID,
		Name:      t.Name,
		Kind:      t.Kind,
		TeamID:    t.TeamID,
		Scopes:    t.Scopes,
		CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339),
	}
	if v.Scopes == nil {
		v.Scopes = []string{}
	}
	if t.ExpiresAt != nil {
		v.ExpiresAt = t.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if t.LastUsedAt != nil {
		v.LastUsedAt = t.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if t.RevokedAt != nil {
		v.RevokedAt = t.RevokedAt.UTC().Format(time.RFC3339)
	}
	return v
}

type createAPITokenRequest struct {
	Name          string   `json:"name"`
	Scopes        []string `json:"scopes"`
	ExpiresInDays int      `json:"expiresInDays"`
}

// createAPIToken mints a token for the session's user, pinned to their active team.
func (s *Server) createAPIToken(w http.ResponseWriter, r *http.Request) {
	tokens, ok := s.apiTokenStore()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("API tokens aren't available on this server"))
		return
	}
	u, _ := userFromContext(r.Context())

	var req createAPITokenRequest
	body, err := readBody(r)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "malformed_request")
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "malformed_request")
		writeError(w, http.StatusBadRequest, err)
		return
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "invalid_scope")
		writeError(w, http.StatusBadRequest, err)
		return
	}
	var expiresAt *time.Time
	if req.ExpiresInDays != 0 {
		if req.ExpiresInDays < 0 || req.ExpiresInDays > apiTokenMaxTTLDays {
			s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "invalid_expiry")
			writeError(w, http.StatusBadRequest, errBadTokenExpiry)
			return
		}
		exp := time.Now().Add(time.Duration(req.ExpiresInDays) * 24 * time.Hour)
		expiresAt = &exp
	}

	plaintext, hash, err := auth.NewAPIToken()
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeFailure, "", "mint_failed")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tok := auth.APIToken{
		UserID:    u.ID,
		Kind:      auth.APITokenKindPersonal,
		TeamID:    s.ownerID(r),
		Name:      strings.TrimSpace(req.Name),
		TokenHash: hash,
		Scopes:    scopes,
		CreatedAt: time.Now(),
		ExpiresAt: expiresAt,
	}
	id, err := tokens.CreateAPIToken(r.Context(), tok)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeFailure, "", "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	tok.ID = id

	s.recordAudit(r, s.ownerID(r), auditActionAPITokenCreate, store.AuditOutcomeSuccess,
		"api_token", id, map[string]any{"scopes": scopes, "name": tok.Name})

	view := toAPITokenView(tok)
	// The only moment the plaintext exists outside the caller's hands.
	view.Token = plaintext
	writeJSON(w, http.StatusCreated, view)
}

// listAPITokens returns the session user's tokens, revoked ones included.
func (s *Server) listAPITokens(w http.ResponseWriter, r *http.Request) {
	tokens, ok := s.apiTokenStore()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("API tokens aren't available on this server"))
		return
	}
	u, _ := userFromContext(r.Context())
	list, err := tokens.ListAPITokens(r.Context(), u.ID)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenList, store.AuditOutcomeFailure, "", "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]apiTokenView, 0, len(list))
	for _, t := range list {
		out = append(out, toAPITokenView(t))
	}
	// Reading the list is an action too; record the count, never the rows.
	s.recordSessionRead(r, s.ownerID(r), auditActionAPITokenList, "api_token", map[string]int{"count": len(out)})
	writeJSON(w, http.StatusOK, out)
}

// apiRateView is one level of the public-API budget for the current window.
type apiRateView struct {
	Limit     int    `json:"limit"`
	Remaining int    `json:"remaining"`
	Reset     string `json:"reset"`
}

// apiUsageView is the caller's live budget: their own cap and the team ceiling above it.
type apiUsageView struct {
	WindowSeconds int         `json:"windowSeconds"`
	User          apiRateView `json:"user"`
	Team          apiRateView `json:"team"`
}

func toAPIRateView(st limitState) apiRateView {
	return apiRateView{Limit: st.limit, Remaining: st.remaining, Reset: st.reset.UTC().Format(time.RFC3339)}
}

// apiTokenUsage reports what the public API would allow the caller right now. It
// peeks the very counters /api/v1 charges, so asking never spends a request.
func (s *Server) apiTokenUsage(w http.ResponseWriter, r *http.Request) {
	u, _ := userFromContext(r.Context())
	owner := s.ownerID(r)
	now := time.Now()
	user, team, err := s.apiRateUsage(r.Context(), u.ID, owner, now)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, errRateBudgetUnavailable)
		return
	}
	s.recordSessionRead(r, owner, auditActionAPITokenUsage, "api_token", nil)
	writeJSON(w, http.StatusOK, apiUsageView{
		WindowSeconds: int(apiRateWindow / time.Second),
		User:          toAPIRateView(user),
		Team:          toAPIRateView(team),
	})
}

// The history window, in days: what the screen gets when it asks for nothing, and
// the most it may ask for. The ceiling is the retention window, since asking for
// more only ever returns the same rows.
const (
	apiUsageHistoryDefaultDays = 7
	apiUsageHistoryMaxDays     = int(apiUsageRetention / (24 * time.Hour))
)

// apiUsageBucketView is one stored counter row.
type apiUsageBucketView struct {
	TokenID  string `json:"tokenId"`
	Start    string `json:"start"`
	Endpoint string `json:"endpoint"`
	Outcome  string `json:"outcome"`
	Requests int64  `json:"requests"`
}

// apiUsageHistoryView is the caller's counters exactly as stored. Rolling them up
// per token, per day or per outcome is left to the screen, because which of those
// it wants is the screen's question and not this endpoint's.
type apiUsageHistoryView struct {
	Since         string               `json:"since"`
	BucketSeconds int                  `json:"bucketSeconds"`
	Buckets       []apiUsageBucketView `json:"buckets"`
}

// apiTokenUsageHistory serves what the live gauge cannot: per token, over days
// instead of a minute, split by endpoint and by outcome.
func (s *Server) apiTokenUsageHistory(w http.ResponseWriter, r *http.Request) {
	usage, ok := s.apiUsageStore()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("API token usage isn't available on this server"))
		return
	}
	u, _ := userFromContext(r.Context())
	days := apiUsageHistoryDefaultDays
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > apiUsageHistoryMaxDays {
			writeError(w, http.StatusBadRequest, errBadUsageWindow)
			return
		}
		days = n
	}

	// Truncated to the bucket, or a window of whole days would cut its oldest hour in half.
	since := auth.APIUsageBucketStart(time.Now().Add(-time.Duration(days) * 24 * time.Hour))
	rows, err := usage.APIUsageSince(r.Context(), u.ID, since)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenUsage, store.AuditOutcomeFailure, "", "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]apiUsageBucketView, 0, len(rows))
	for _, b := range rows {
		out = append(out, apiUsageBucketView{
			TokenID:  b.TokenID,
			Start:    b.BucketStart.UTC().Format(time.RFC3339),
			Endpoint: b.Endpoint,
			Outcome:  b.Outcome,
			Requests: b.Requests,
		})
	}
	s.recordSessionRead(r, s.ownerID(r), auditActionAPITokenUsage, "api_token", map[string]int{"days": days, "buckets": len(out)})
	writeJSON(w, http.StatusOK, apiUsageHistoryView{
		Since:         since.Format(time.RFC3339),
		BucketSeconds: int(auth.APIUsageBucketWindow / time.Second),
		Buckets:       out,
	})
}

// revokeAPIToken kills a token now: the next request re-reads the row and fails.
func (s *Server) revokeAPIToken(w http.ResponseWriter, r *http.Request) {
	tokens, ok := s.apiTokenStore()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("API tokens aren't available on this server"))
		return
	}
	u, _ := userFromContext(r.Context())
	id := r.PathValue("id")
	// Read first: the revoke row is the last place the name is shown.
	before, beforeErr := tokens.APITokenByID(r.Context(), id)
	if err := tokens.RevokeAPIToken(r.Context(), id, u.ID, time.Now()); err != nil {
		if errors.Is(err, auth.ErrAPITokenNotFound) {
			// Owner-scoped, so a stranger's token lands here like an unknown id.
			s.auditTokenRefusal(r, auditActionAPITokenRevoke, store.AuditOutcomeDenied, id, "not_owned")
			writeError(w, http.StatusNotFound, err)
			return
		}
		s.auditTokenRefusal(r, auditActionAPITokenRevoke, store.AuditOutcomeFailure, id, "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var details any
	if beforeErr == nil {
		details = map[string]string{"name": before.Name}
	}
	s.recordAudit(r, s.ownerID(r), auditActionAPITokenRevoke, store.AuditOutcomeSuccess, "api_token", id, details)
	w.WriteHeader(http.StatusNoContent)
}

type updateAPITokenRequest struct {
	Scopes []string `json:"scopes"`
}

// scopeEdit reads a scope change and validates it the way a mint does.
func (s *Server) scopeEdit(w http.ResponseWriter, r *http.Request, id string) ([]string, bool) {
	var req updateAPITokenRequest
	if _, err := decodeStrict(r, &req); err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenUpdate, store.AuditOutcomeDenied, id, "malformed_request")
		writeError(w, http.StatusBadRequest, err)
		return nil, false
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenUpdate, store.AuditOutcomeDenied, id, "invalid_scope")
		writeError(w, http.StatusBadRequest, err)
		return nil, false
	}
	return scopes, true
}

// updateAPIToken changes a token's scopes in place, so whatever holds it keeps the
// same secret. The next request re-reads the row and gets the new set.
func (s *Server) updateAPIToken(w http.ResponseWriter, r *http.Request) {
	tokens, ok := s.apiTokenStore()
	if !ok {
		writeError(w, http.StatusNotFound, errors.New("API tokens aren't available on this server"))
		return
	}
	u, _ := userFromContext(r.Context())
	id := r.PathValue("id")
	scopes, ok := s.scopeEdit(w, r, id)
	if !ok {
		return
	}
	// Read first only for the audit's previous scopes. The owner-scoped write decides.
	before, err := tokens.APITokenByID(r.Context(), id)
	if err == nil {
		err = tokens.UpdateAPITokenScopes(r.Context(), id, u.ID, scopes)
	}
	if err != nil {
		if errors.Is(err, auth.ErrAPITokenNotFound) {
			s.auditTokenRefusal(r, auditActionAPITokenUpdate, store.AuditOutcomeDenied, id, "not_owned")
			writeError(w, http.StatusNotFound, auth.ErrAPITokenNotFound)
			return
		}
		s.auditTokenRefusal(r, auditActionAPITokenUpdate, store.AuditOutcomeFailure, id, "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionAPITokenUpdate, store.AuditOutcomeSuccess, "api_token", id,
		map[string]any{"scopes": scopes, "previousScopes": before.Scopes})
	before.Scopes = scopes
	writeJSON(w, http.StatusOK, toAPITokenView(before))
}

// normalizeScopes lowercases, de-duplicates and validates a requested scope set.
func normalizeScopes(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if !apiScopes[s] {
			return nil, errBadScope
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errNoScopes
	}
	return out, nil
}

// bearerToken pulls the credential out of an Authorization header.
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(tok)
}
