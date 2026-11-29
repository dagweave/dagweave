package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// installationClaimSource verifies that the caller can administer an
// installation, by exchanging the code GitHub handed them at the end of the
// install flow and asking GitHub what that user can see. *ghapp.Client satisfies
// it in production; a test double injects a fixed answer. It is the seam that
// makes a claim unforgeable: knowing an installation id proves nothing, holding a
// code GitHub only gives the installer proves everything.
type installationClaimSource interface {
	UserInstallations(ctx context.Context, code string) ([]ghapp.Installation, error)
	// OAuthConfigured is whether that exchange can happen at all. The App has one
	// registration for acting as itself and another for acting for a user, and the
	// deployment may have only the first, so this is the difference between a
	// claim that finishes and one refused after the user has already granted
	// access on GitHub.
	OAuthConfigured() bool
}

// installationClaims returns the claim verifier, or nil when the GitHub App is
// unconfigured. Prefers the test seam, then the real client, returning an untyped
// nil so callers avoid the typed-nil interface trap.
func (s *Server) installationClaims() installationClaimSource {
	if s.githubClaims != nil {
		return s.githubClaims
	}
	if s.GitHubApp != nil {
		return s.GitHubApp
	}
	return nil
}

// claimsCanFinish reports whether a claim started now could be completed here:
// there is an App, and it holds the user-to-server credentials the code exchange
// is authenticated with. False is a statement about this deployment's
// configuration and never about the caller, which is why nothing it gates is
// worded as their mistake.
func (s *Server) claimsCanFinish() bool {
	src := s.installationClaims()
	return src != nil && src.OAuthConfigured()
}

// errClaimNotConfigured is what somebody reads when they come back from GitHub
// having granted access and we cannot spend the code. It names no environment
// variable: the person holding this sentence cannot set one.
var errClaimNotConfigured = errors.New(
	"this server isn't set up to connect GitHub accounts yet")

// multiTenant reports whether this deployment has more than one team to keep
// apart. With auth off every request resolves to GlobalOwner and every row is the
// one team's, so the installation-to-team binding has nothing to decide. With auth
// on, ownership is real and unclaimed means nobody's.
func (s *Server) multiTenant() bool { return s.Auth != nil }

// githubDeliveryOwner resolves a delivery to the team allowed to act on it: the
// team that claimed the installation GitHub sent it through. ok is false for an
// installation nobody has claimed, and that is where an unattributed delivery
// stops: there is no fallback to matching on the repo name, which would let one
// team's trigger fire on another team's push.
func (s *Server) githubDeliveryOwner(installationID int64) (string, bool) {
	if !s.multiTenant() {
		return store.GlobalOwner, true
	}
	if s.Installations == nil || installationID == 0 {
		return "", false
	}
	owner, err := s.Installations.GitHubInstallationOwner(installationID)
	if err != nil {
		return "", false
	}
	return owner, true
}

// repoOwnerResolver answers "which team owns this repo?" from the claimed
// installations, for the authz layer. An installation covers exactly one GitHub
// account, and every repo it can reach is owned by that account, so the owner
// segment of a full name is enough to resolve the team without asking GitHub.
type repoOwnerResolver struct{ installations store.GitHubInstallationStore }

// RepoOwnerTeam returns the team that claimed the installation on the repo's
// account, or "" for a repo belonging to nobody here. Empty is the safe answer:
// both checkers treat an unowned object as read-only, so repo:write is refused.
func (rr repoOwnerResolver) RepoOwnerTeam(_ context.Context, fullName string) (string, error) {
	account, _, err := splitOwnerRepo(fullName)
	if err != nil {
		return "", nil
	}
	owner, err := rr.installations.GitHubAccountOwner(account)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return owner, nil
}

// callerOwnsRepo reports whether fullName belongs to the caller's team, by the
// same resolution the authz layer uses: the account the repo sits on, and the
// team that claimed the installation covering it. It answers the team-ownership
// half of "may I act on this repo through the App", which is a question RBAC does
// not ask: with RBAC off authorize() is a no-op, and a token minted for any repo
// the App can reach is a token on somebody else's repo. Unclaimed is nobody's here
// too, so a repo behind an installation no team has taken is refused to everyone.
//
// Single-team deployments pass: with auth off there is no second team to keep out
// and no claim flow to have run.
func (s *Server) callerOwnsRepo(r *http.Request, fullName string) (bool, error) {
	if !s.multiTenant() {
		return true, nil
	}
	if s.Installations == nil {
		return false, nil
	}
	owner, err := repoOwnerResolver{installations: s.Installations}.RepoOwnerTeam(r.Context(), fullName)
	if err != nil {
		return false, err
	}
	return owner != "" && owner == s.ownerID(r), nil
}

// reasonRepoNotInCallerInstallations is the reason all three repo gates record.
// It is worded like the 403 they return: a statement about our record of the
// caller's installations, true whether the repo is another team's or nobody's.
const reasonRepoNotInCallerInstallations = "repo_not_in_caller_installations"

// auditRepoRefusal records one team reaching for a repo outside its own
// installations. Everything else in the auth path leaves a refusal row, and
// these three gates are the ones worth knowing about, so their silence would
// read as "nobody tried" when it means "we never looked". act is the capability
// the gate stands in front of; the repo goes in the object id, exactly as an
// rbac_denied on repo:write already names it, and the row is the caller's own:
// they typed the name, so it tells them nothing they did not already supply.
//
// Single-team deployments write nothing. callerOwnsRepo short-circuits before its
// two callers reach a refusal, but callerRepoInScope does not: with auth off it
// can still answer no for a repo the App cannot see, which is not a boundary being
// crossed. The guard lives here so all three agree.
func (s *Server) auditRepoRefusal(r *http.Request, act authz.Action, fullName string) {
	if !s.multiTenant() {
		return
	}
	s.auditRefusal(r, act, authz.Object{Type: "repo", ID: fullName},
		store.AuditOutcomeDenied, reasonRepoNotInCallerInstallations, nil)
}

// installationAuditID renders an installation id as the audit trail's object id, which is a string for every resource.
func installationAuditID(id int64) string { return strconv.FormatInt(id, 10) }

// holdsInstallation reports whether id is among the installations a team already
// holds, which is what exempts a re-claim from the cap.
func holdsInstallation(held []store.GitHubInstallation, id int64) bool {
	for _, inst := range held {
		if inst.ID == id {
			return true
		}
	}
	return false
}

// claimInstallationRequest is the body of POST /api/git/installations/claim. Both
// fields come from the query string GitHub redirects the installer back with
// (?installation_id=…&code=…), so the browser hands them straight through.
type claimInstallationRequest struct {
	InstallationID int64  `json:"installationId"`
	Code           string `json:"code"`
}

// maxClaimedInstallations bounds how many GitHub accounts one team may connect.
// Every claimed installation costs one GET /installation/repositories on every
// repo-list load (the Publish dropdown, the Import modal, the Git-integration
// modal and the github-trigger gate all read that list), and callerRepos walks
// them one after another with no aggregate deadline over the loop. Ten holds the
// worst case near seven seconds at the measured round trip, and a team with ten
// GitHub accounts is unlikely. It is a backstop, not a tuned number.
const maxClaimedInstallations = 10

// errTooManyInstallations refuses the claim that would take a team past the cap.
// It names the number because the person reading it has to decide what to do
// instead, and there is still no way to disconnect one.
var errTooManyInstallations = fmt.Errorf(
	"this team already has %d GitHub accounts connected, which is the most it can have",
	maxClaimedInstallations)

// claimInstallation binds a GitHub App installation to the caller's team. The
// code is single-use evidence from GitHub that the caller is one of the people
// who can administer that installation; without it, or with an id GitHub does not
// list for them, the claim is refused. First claim wins: a second team asking for
// the same installation gets a 409 and does not take it over. A team already
// holding maxClaimedInstallations gets a 429, because every one of them is a
// GitHub round trip on every repo-list load.
//
// Until an installation is claimed it grants nobody anything: no repo appears in
// their dropdown, no trigger may bind to its repos, and its deliveries fire
// nothing.
func (s *Server) claimInstallation(w http.ResponseWriter, r *http.Request) {
	// Gated on member:manage, like dispatch scoping: whoever decides who is on the team
	// decides what the team is bound to. Asked through the role table and not
	// s.authorize, which skips Can() with RBAC off. The other two member:manage routes
	// can afford that, because their mounts sit behind s.Authz != nil and the flag that
	// drops the check drops the route with it. This one mounts unconditionally, so the
	// same flag would leave it with no gate at all.
	//
	// Teams off is different from RBAC off: with no team store there are no roles, the
	// owner id is the caller's own space, and there is no membership anybody can be
	// short of. So the gate applies wherever a team exists to hold roles, which is the
	// guard callerTeamIDs uses for the same reason.
	if s.TeamsEnabled {
		if ts, ok := s.teamStore(); ok {
			if _, err := s.requireTeamManager(r, ts, s.ownerID(r)); err != nil {
				writeAuthzErr(w, err)
				return
			}
		}
	}
	if s.Installations == nil {
		writeError(w, http.StatusNotImplemented, errors.New("this install has nowhere to record a GitHub installation"))
		return
	}
	src := s.installationClaims()
	if src == nil {
		writeError(w, http.StatusBadRequest, errors.New("the Dagweave GitHub App isn't set up on this server"))
		return
	}
	// A bad gateway would say GitHub failed, and it did its half.
	if !src.OAuthConfigured() {
		writeError(w, http.StatusServiceUnavailable, errClaimNotConfigured)
		return
	}

	var req claimInstallationRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if req.InstallationID == 0 || req.Code == "" {
		writeError(w, http.StatusBadRequest, errors.New("installationId and code are both required"))
		return
	}

	// Settled before the single-use code is spent, and one already held is exempt.
	held, err := s.Installations.GitHubInstallationsForOwner(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if len(held) >= maxClaimedInstallations && !holdsInstallation(held, req.InstallationID) {
		s.recordAudit(r, s.ownerID(r), auditActionInstallationClaim, store.AuditOutcomeDenied, "installation",
			installationAuditID(req.InstallationID), map[string]any{"reason": "installation_cap"})
		writeError(w, http.StatusTooManyRequests, errTooManyInstallations)
		return
	}

	// GitHub decides this and we do not: an id outside the list is somebody else's.
	insts, err := src.UserInstallations(r.Context(), req.Code)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	var claimed *ghapp.Installation
	for i := range insts {
		if insts[i].ID == req.InstallationID {
			claimed = &insts[i]
			break
		}
	}
	if claimed == nil {
		s.recordAudit(r, s.ownerID(r), auditActionInstallationClaim, store.AuditOutcomeDenied, "installation",
			installationAuditID(req.InstallationID), map[string]any{"reason": "not_administered_by_caller"})
		writeError(w, http.StatusForbidden, errors.New("GitHub doesn't show that installation on your account"))
		return
	}

	owner := s.ownerID(r)
	err = s.Installations.ClaimGitHubInstallation(store.GitHubInstallation{
		ID:           claimed.ID,
		OwnerID:      owner,
		AccountLogin: claimed.Account,
		ClaimedBy:    s.actorID(r),
	})
	if errors.Is(err, store.ErrAlreadyClaimed) {
		s.recordAudit(r, owner, auditActionInstallationClaim, store.AuditOutcomeDenied, "installation",
			installationAuditID(claimed.ID), map[string]any{"reason": "claimed_by_another_team"})
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	s.recordAudit(r, owner, auditActionInstallationClaim, store.AuditOutcomeSuccess, "installation",
		installationAuditID(claimed.ID), map[string]any{"account": claimed.Account})
	writeJSON(w, http.StatusOK, map[string]any{"installationId": claimed.ID, "account": claimed.Account})
}

// releaseInstallation serves DELETE /api/git/installations/{id}. The team gives up
// an installation it claimed so the right team can claim it. Only owners may,
// because every repository on that account leaves the team at once. Workflows
// linked to files there are unlinked first and stay as ordinary workflows; a link
// left behind would fail on every read. Refusals and releases are both audited.
func (s *Server) releaseInstallation(w http.ResponseWriter, r *http.Request) {
	if !s.multiTenant() || s.Installations == nil {
		writeError(w, http.StatusNotFound, errors.New("installations aren't claimed on this server"))
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, errors.New("installation id must be a number"))
		return
	}
	owner := s.ownerID(r)
	if s.TeamsEnabled {
		if ts, ok := s.teamStore(); ok {
			u, _ := userFromContext(r.Context())
			mem, err := ts.GetMembership(r.Context(), owner, u.ID)
			if err != nil && !errors.Is(err, auth.ErrMemberNotFound) {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if err != nil || mem.Role != auth.RoleOwner {
				s.recordAudit(r, owner, auditActionInstallationRelease, store.AuditOutcomeDenied, "installation",
					installationAuditID(id), map[string]any{"reason": "not_owner"})
				writeError(w, http.StatusForbidden, errors.New("only a team owner can disconnect a GitHub account"))
				return
			}
		}
	}
	held, err := s.Installations.GitHubInstallationsForOwner(owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var inst *store.GitHubInstallation
	sameAccount := false
	for i := range held {
		if held[i].ID == id {
			inst = &held[i]
		}
	}
	if inst == nil {
		writeError(w, http.StatusNotFound, errors.New("this team hasn't connected that installation"))
		return
	}
	for _, other := range held {
		// A second claim on the same account, from a reinstall, keeps those repositories with this team.
		if other.ID != id && strings.EqualFold(other.AccountLogin, inst.AccountLogin) {
			sameAccount = true
		}
	}
	unlinked := 0
	if gl := s.gitLinks(); gl != nil && !sameAccount {
		links, err := gl.GitLinksForOwner(owner)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, l := range links {
			account, _, _ := splitOwnerRepo(l.Repo)
			if !strings.EqualFold(account, inst.AccountLogin) {
				continue
			}
			if err := gl.DeleteGitLink(l.WorkflowID, owner); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			unlinked++
		}
	}
	if err := s.Installations.ReleaseGitHubInstallation(id, owner); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionInstallationRelease, store.AuditOutcomeSuccess, "installation",
		installationAuditID(id), map[string]any{"account": inst.AccountLogin, "unlinked": unlinked})
	writeJSON(w, http.StatusOK, map[string]int{"unlinked": unlinked})
}
