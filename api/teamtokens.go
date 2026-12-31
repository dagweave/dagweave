// Team tokens and GitHub trust rules: credentials the team owns, not a
// person. A team-owned token acts as a stand-in user, auth.TokenPrincipal, that
// holds Admin in its own team through membershipAdapter and nothing anywhere else,
// so every v1 handler runs unchanged and names the token in its trail. Owners and
// Admins manage both: this is access control decided by admins, and the
// attribution it buys is read in the audit log.
package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const (
	auditActionGitHubTrustCreate = "github_trust.create"
	auditActionGitHubTrustDelete = "github_trust.delete"
	auditActionGitHubTrustUpdate = "github_trust.update"
	// A GitHub Actions job swapping its ID token for a dwk_ token, or being refused one.
	auditActionAPITokenGitHub = "apitoken.github"

	teamTokenNameMax = 100
)

var (
	errTeamTokensOff     = errors.New("team tokens need teams to be switched on")
	errTeamTokenName     = errors.New("give the team token a name of up to 100 characters")
	errTeamTokensPlan    = errors.New("team tokens aren't switched on for this team")
	errTrustRuleNotFound = errors.New("trust rule not found")
)

// teamTokenIdentity is authentication for a token the team owns. There is no
// account to load and no membership to re-check: the token is the team's until an
// Owner or Admin revokes it.
func (s *Server) teamTokenIdentity(r *http.Request, tok auth.APIToken) (apiTokenIdentity, int, error) {
	if !s.TeamsEnabled || tok.TeamID == "" {
		return apiTokenIdentity{}, http.StatusUnauthorized, errAPITokenDenied
	}
	u := auth.User{ID: auth.TokenPrincipal(tok.ID), Email: tok.DisplayName(), EmailVerified: true}
	ctx := contextWithActiveTeam(contextWithAPIToken(contextWithUser(r.Context(), u), tok), tok.TeamID)
	id := apiTokenIdentity{token: tok, ctx: ctx, userID: u.ID, owner: tok.TeamID}
	return id, 0, nil
}

// tokenMemberships is the team store as the handlers that read membership
// themselves need to see it: a team-owned token's stand-in user is an Admin of its
// own team, the role membershipAdapter gives the checker, and in no other team.
// Without it those handlers found no row for the token and answered "team not found".
type tokenMemberships struct{ auth.TeamStore }

func (t tokenMemberships) GetMembership(ctx context.Context, teamID, userID string) (auth.TeamMember, error) {
	tokenID, ok := auth.TokenIDFromPrincipal(userID)
	if !ok {
		return t.TeamStore.GetMembership(ctx, teamID, userID)
	}
	role, err := membershipAdapter{teams: t.TeamStore}.tokenRole(ctx, teamID, tokenID)
	if err != nil {
		return auth.TeamMember{}, err
	}
	if role == authz.RoleNone {
		return auth.TeamMember{}, auth.ErrMemberNotFound
	}
	return auth.TeamMember{TeamID: teamID, UserID: userID, Role: role}, nil
}

func (t tokenMemberships) ListTeamsForUser(ctx context.Context, userID string) ([]auth.Team, error) {
	tokenID, ok := auth.TokenIDFromPrincipal(userID)
	if !ok {
		return t.TeamStore.ListTeamsForUser(ctx, userID)
	}
	tokens, ok := t.TeamStore.(auth.APITokenStore)
	if !ok {
		return nil, nil
	}
	tok, err := tokens.APITokenByID(ctx, tokenID)
	if errors.Is(err, auth.ErrAPITokenNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !tok.TeamOwned() {
		return nil, nil
	}
	team, err := t.GetTeam(ctx, tok.TeamID)
	if err != nil {
		return nil, err
	}
	return []auth.Team{team}, nil
}

// teamCredentialAdmin answers the active team when the caller may manage the
// credentials it owns: Owner or Admin. The role is read
// off the membership and not through authorize, so it holds with RBAC off.
func (s *Server) teamCredentialAdmin(w http.ResponseWriter, r *http.Request) (string, bool) {
	if !s.TeamsEnabled {
		writeError(w, http.StatusNotFound, errTeamTokensOff)
		return "", false
	}
	owner := s.ownerID(r)
	u, _ := userFromContext(r.Context())
	// A personal team has no membership row, and its person is its owner.
	if owner != u.ID {
		ts, ok := s.teamStore()
		if !ok {
			writeError(w, http.StatusNotFound, errTeamTokensOff)
			//failopen:allow teamCredentialAdmin open=false 0326-the-error-that-became-an-answer.md -- the 404 is already written, so false stops the change
			return "", false
		}
		if _, err := s.requireTeamManager(r, ts, owner); err != nil {
			writeAuthzErr(w, err)
			//failopen:allow teamCredentialAdmin open=false 0326-the-error-that-became-an-answer.md -- the refusal is already written, so false stops the change
			return "", false
		}
	}
	return owner, true
}

// teamTokenView is a team token on the wire, with the email of whoever made it
// while that account still exists.
type teamTokenView struct {
	apiTokenView
	CreatedByEmail string `json:"createdByEmail,omitempty"`
}

// listTeamTokens returns the active team's team tokens, revoked ones included.
func (s *Server) listTeamTokens(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	tokens, _ := s.apiTokenStore()
	list, err := tokens.ListTeamTokens(r.Context(), owner)
	if err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenList, store.AuditOutcomeFailure, "", "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	emails := map[string]string{}
	out := make([]teamTokenView, 0, len(list))
	for _, t := range list {
		email, seen := emails[t.CreatedBy]
		if !seen {
			email = s.actorEmail(r.Context(), t.CreatedBy)
			emails[t.CreatedBy] = email
		}
		out = append(out, teamTokenView{apiTokenView: toAPITokenView(t), CreatedByEmail: email})
	}
	s.recordSessionRead(r, owner, auditActionAPITokenList, "api_token", map[string]any{"count": len(out), "kind": auth.APITokenKindTeam})
	writeJSON(w, http.StatusOK, out)
}

// createTeamToken mints a token the team owns. The trail records the person who
// made it, and from then on the token acts under its own name.
func (s *Server) createTeamToken(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	tokens, _ := s.apiTokenStore()
	u, _ := userFromContext(r.Context())

	var req createAPITokenRequest
	if _, err := decodeStrict(r, &req); err != nil {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "malformed_request")
		writeError(w, http.StatusBadRequest, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > teamTokenNameMax {
		s.auditTokenRefusal(r, auditActionAPITokenCreate, store.AuditOutcomeDenied, "", "invalid_name")
		writeError(w, http.StatusBadRequest, errTeamTokenName)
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
		Kind:      auth.APITokenKindTeam,
		CreatedBy: u.ID,
		TeamID:    owner,
		Name:      name,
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
	s.recordAudit(r, owner, auditActionAPITokenCreate, store.AuditOutcomeSuccess, "api_token", id,
		map[string]any{"scopes": scopes, "name": name, "kind": auth.APITokenKindTeam})

	view := teamTokenView{apiTokenView: toAPITokenView(tok), CreatedByEmail: u.Email}
	view.Token = plaintext
	writeJSON(w, http.StatusCreated, view)
}

// revokeTeamToken kills a team token for every holder, on their next call.
func (s *Server) revokeTeamToken(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	tokens, _ := s.apiTokenStore()
	id := r.PathValue("id")
	before, beforeErr := tokens.APITokenByID(r.Context(), id)
	if err := tokens.RevokeTeamToken(r.Context(), id, owner, time.Now()); err != nil {
		if errors.Is(err, auth.ErrAPITokenNotFound) {
			s.auditTokenRefusal(r, auditActionAPITokenRevoke, store.AuditOutcomeDenied, id, "not_owned")
			writeError(w, http.StatusNotFound, err)
			return
		}
		s.auditTokenRefusal(r, auditActionAPITokenRevoke, store.AuditOutcomeFailure, id, "store_error")
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	details := map[string]string{"kind": auth.APITokenKindTeam}
	if beforeErr == nil {
		details["name"] = before.Name
	}
	s.recordAudit(r, owner, auditActionAPITokenRevoke, store.AuditOutcomeSuccess, "api_token", id, details)
	w.WriteHeader(http.StatusNoContent)
}

// updateTeamToken changes a team token's scopes for every holder, on their next call.
func (s *Server) updateTeamToken(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	tokens, _ := s.apiTokenStore()
	id := r.PathValue("id")
	scopes, ok := s.scopeEdit(w, r, id)
	if !ok {
		return
	}
	before, err := tokens.APITokenByID(r.Context(), id)
	if err == nil {
		err = tokens.UpdateTeamTokenScopes(r.Context(), id, owner, scopes)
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
	s.recordAudit(r, owner, auditActionAPITokenUpdate, store.AuditOutcomeSuccess, "api_token", id,
		map[string]any{"scopes": scopes, "previousScopes": before.Scopes, "kind": auth.APITokenKindTeam})
	before.Scopes = scopes
	writeJSON(w, http.StatusOK, teamTokenView{apiTokenView: toAPITokenView(before), CreatedByEmail: s.actorEmail(r.Context(), before.CreatedBy)})
}

// githubTrustStore returns the trust-rule seam when the configured auth store has it.
func (s *Server) githubTrustStore() (auth.GitHubTrustStore, bool) {
	if s.Auth == nil {
		return nil, false
	}
	gs, ok := s.Auth.Store.(auth.GitHubTrustStore)
	return gs, ok
}

type githubTrustRuleView struct {
	ID             string   `json:"id"`
	Repository     string   `json:"repository"`
	Ref            string   `json:"ref,omitempty"`
	Environment    string   `json:"environment,omitempty"`
	Scopes         []string `json:"scopes"`
	CreatedAt      string   `json:"createdAt"`
	CreatedByEmail string   `json:"createdByEmail,omitempty"`
}

// githubTrustView carries what a workflow file needs besides the rules: the team
// to name and the audience to ask GitHub for.
type githubTrustView struct {
	TeamID   string                `json:"teamId"`
	Audience string                `json:"audience"`
	Rules    []githubTrustRuleView `json:"rules"`
}

func (s *Server) toGitHubTrustRuleView(r *http.Request, rule auth.GitHubTrustRule) githubTrustRuleView {
	scopes := rule.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return githubTrustRuleView{
		ID: rule.ID, Repository: rule.Repository, Ref: rule.Ref, Environment: rule.Environment,
		Scopes: scopes, CreatedAt: rule.CreatedAt.UTC().Format(time.RFC3339),
		CreatedByEmail: s.actorEmail(r.Context(), rule.CreatedBy),
	}
}

func (s *Server) listGitHubTrust(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	gs, _ := s.githubTrustStore()
	rules, err := gs.ListGitHubTrustRules(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := githubTrustView{TeamID: owner, Audience: s.githubOIDC().audience, Rules: make([]githubTrustRuleView, 0, len(rules))}
	for _, rule := range rules {
		out.Rules = append(out.Rules, s.toGitHubTrustRuleView(r, rule))
	}
	writeJSON(w, http.StatusOK, out)
}

type createGitHubTrustRequest struct {
	Repository  string   `json:"repository"`
	Ref         string   `json:"ref"`
	Environment string   `json:"environment"`
	Scopes      []string `json:"scopes"`
}

func (s *Server) createGitHubTrust(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	gs, _ := s.githubTrustStore()
	u, _ := userFromContext(r.Context())
	refuse := func(status int, reason string, err error) {
		s.recordAudit(r, owner, auditActionGitHubTrustCreate, store.AuditOutcomeDenied, "github_trust_rule", "",
			map[string]string{"reason": reason})
		writeError(w, status, err)
	}

	var req createGitHubTrustRequest
	if _, err := decodeStrict(r, &req); err != nil {
		refuse(http.StatusBadRequest, "malformed_request", err)
		return
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_scope", err)
		return
	}
	rule, err := auth.NormalizeGitHubTrustRule(auth.GitHubTrustRule{
		TeamID: owner, Repository: req.Repository, Ref: req.Ref, Environment: req.Environment,
		Scopes: scopes, CreatedBy: u.ID, CreatedAt: time.Now(),
	})
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_rule", err)
		return
	}
	id, err := gs.CreateGitHubTrustRule(r.Context(), rule)
	if err != nil {
		s.recordAudit(r, owner, auditActionGitHubTrustCreate, store.AuditOutcomeFailure, "github_trust_rule", "",
			map[string]string{"reason": "store_error"})
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	rule.ID = id
	s.recordAudit(r, owner, auditActionGitHubTrustCreate, store.AuditOutcomeSuccess, "github_trust_rule", id,
		map[string]any{"repository": rule.Repository, "ref": rule.Ref, "environment": rule.Environment, "scopes": scopes})
	writeJSON(w, http.StatusCreated, s.toGitHubTrustRuleView(r, rule))
}

// updateGitHubTrust changes what a trusted repository's jobs may do, without the
// remove-and-add that would leave a gap where the workflow fails. Tokens already
// exchanged keep their scopes until they run out, within 15 minutes.
func (s *Server) updateGitHubTrust(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	gs, _ := s.githubTrustStore()
	id := r.PathValue("id")
	refuse := func(status int, reason string, err error) {
		s.recordAudit(r, owner, auditActionGitHubTrustUpdate, store.AuditOutcomeDenied, "github_trust_rule", id,
			map[string]string{"reason": reason})
		writeError(w, status, err)
	}
	var req updateAPITokenRequest
	if _, err := decodeStrict(r, &req); err != nil {
		refuse(http.StatusBadRequest, "malformed_request", err)
		return
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		refuse(http.StatusBadRequest, "invalid_scope", err)
		return
	}
	// Read first only for the audit's previous scopes and the reply. The team-scoped write decides.
	rules, err := gs.ListGitHubTrustRules(r.Context(), owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var before auth.GitHubTrustRule
	for _, rule := range rules {
		if rule.ID == id {
			before = rule
		}
	}
	if err := gs.UpdateGitHubTrustRuleScopes(r.Context(), id, owner, scopes); err != nil {
		if errors.Is(err, auth.ErrGitHubTrustRuleNotFound) {
			refuse(http.StatusNotFound, "not_owned", errTrustRuleNotFound)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, owner, auditActionGitHubTrustUpdate, store.AuditOutcomeSuccess, "github_trust_rule", id,
		map[string]any{"scopes": scopes, "previousScopes": before.Scopes, "repository": before.Repository})
	before.Scopes = scopes
	writeJSON(w, http.StatusOK, s.toGitHubTrustRuleView(r, before))
}

func (s *Server) deleteGitHubTrust(w http.ResponseWriter, r *http.Request) {
	owner, ok := s.teamCredentialAdmin(w, r)
	if !ok {
		return
	}
	gs, _ := s.githubTrustStore()
	id := r.PathValue("id")
	if err := gs.DeleteGitHubTrustRule(r.Context(), id, owner); err != nil {
		if errors.Is(err, auth.ErrGitHubTrustRuleNotFound) {
			s.recordAudit(r, owner, auditActionGitHubTrustDelete, store.AuditOutcomeDenied, "github_trust_rule", id,
				map[string]string{"reason": "not_owned"})
			writeError(w, http.StatusNotFound, errTrustRuleNotFound)
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, owner, auditActionGitHubTrustDelete, store.AuditOutcomeSuccess, "github_trust_rule", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
