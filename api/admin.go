package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// impersonationTTL caps a superadmin impersonation session. A support tool is for a
// brief look, so the window is tight and enforced both as the session's absolute expiry
// and by the impersonation_expires_at overlay checked on every request.
const impersonationTTL = 30 * time.Minute

// Impersonation denials. Kept distinct so the admin UI can explain a refusal.
var (
	errImpersonateMFARequired = errors.New("multi-factor authentication is required to impersonate a user")
	errImpersonateNeedsTOTP   = errors.New("you haven't set up an authenticator app. Use a passkey, or add an authenticator app under Security")
	errNoNestedImpersonation  = errors.New("already impersonating. Stop the current session first")
	errCannotImpersonateAdmin = errors.New("cannot impersonate another administrator")
	errNotImpersonating       = errors.New("you're not impersonating anyone")
)

// startImpersonation begins a superadmin impersonation of a target user. It is
// mounted under requireSuperadmin, so the caller is already a verified superadmin.
// It then demands a fresh MFA step-up (the admin must have an enrolled authenticator
// app and prove a live code), refuses to impersonate another admin or to nest, and
// mints a short impersonation session on the same session cookie. Its user_id is the
// target, so the existing owner resolver scopes to them; the real admin is recorded
// for audit. Audited as the admin with the target as the object.
func (s *Server) startImpersonation(w http.ResponseWriter, r *http.Request) {
	admin, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	// No nesting: an impersonation session may not launch another.
	_, nested, err := s.impersonationContext(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the session", err))
		return
	}
	if nested {
		writeError(w, http.StatusForbidden, errNoNestedImpersonation)
		return
	}
	var body struct {
		TargetUserID string `json:"targetUserId"`
		MFACode      string `json:"mfaCode"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid request body"))
		return
	}
	// MFA is required to impersonate: the admin must have a confirmed second factor
	// and prove a fresh code right now. An admin with no MFA cannot impersonate.
	if !s.mfaOn() || !admin.MFAEnabled {
		writeError(w, http.StatusForbidden, errImpersonateMFARequired)
		return
	}
	// A passkey sets MFAEnabled too, and no confirmed secret means no code this route could accept.
	_, err = s.Auth.MFAStore.TOTPSecret(r.Context(), admin.ID)
	// A failed read isn't an admin without an authenticator app, so it files no no_totp_enrolled row.
	if failedToAsk(err, auth.ErrMFANotEnrolled) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the TOTP secret", err))
		return
	}
	if err != nil {
		s.auditEvent(r, admin.ID, admin.ID, admin.Email, auditActionImpersonateStart,
			store.AuditOutcomeFailure, "user", body.TargetUserID, map[string]string{"reason": "no_totp_enrolled"})
		writeError(w, http.StatusForbidden, errImpersonateNeedsTOTP)
		return
	}
	// The prize here is somebody else's session, so it charges the login step-up budget before the check.
	if !s.spendStepUp(w, r, admin) {
		return
	}
	verified, err := s.verifyStepUpCode(r, admin.ID, body.MFACode)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the second factor", err))
		return
	}
	if !verified {
		s.auditEvent(r, admin.ID, admin.ID, admin.Email, auditActionImpersonateStart,
			store.AuditOutcomeFailure, "user", body.TargetUserID, map[string]string{"reason": "bad_mfa"})
		writeError(w, http.StatusForbidden, errMFABadCode)
		return
	}
	s.impersonateTarget(w, r, admin, body.TargetUserID)
}

// impersonateTarget hands over the session once a step-up has passed: it refunds the
// charge the step-up spent, resolves the target, refuses another admin or yourself,
// and mints the short session on the same cookie. A TOTP code and a passkey assertion
// both end here, so the checks below cannot drift apart between the two.
func (s *Server) impersonateTarget(w http.ResponseWriter, r *http.Request, admin auth.User, targetUserID string) {
	_ = s.Auth.MFAStore.RefundFailedStepUp(r.Context(), admin.ID)
	target, err := s.Auth.Store.UserByID(r.Context(), targetUserID)
	if failedToAsk(err, auth.ErrUserNotFound) {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the target", err))
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("user not found"))
		return
	}
	// Cannot impersonate another superadmin, and cannot impersonate yourself.
	if s.isSuperadmin(target) {
		writeError(w, http.StatusForbidden, errCannotImpersonateAdmin)
		return
	}
	if target.ID == admin.ID {
		writeError(w, http.StatusForbidden, errCannotImpersonateAdmin)
		return
	}
	token, err := s.Auth.Sessions.IssueImpersonation(r.Context(), target.ID, admin.ID, impersonationTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	http.SetCookie(w, s.sessionCookieForImpersonation(token))
	// Scope the event to the target's team so it also surfaces in that team's
	// audit trail; the actor is the real admin.
	s.auditEvent(r, target.ID, admin.ID, admin.Email, auditActionImpersonateStart,
		store.AuditOutcomeSuccess, "user", target.ID, map[string]string{"email": target.Email})
	writeJSON(w, http.StatusOK, s.userResponse(target))
}

// stopImpersonation ends the current impersonation and returns the admin to their
// own authenticated session with no re-login: it revokes the impersonation session
// and mints a fresh ordinary session for the real admin on the same cookie. It is
// mounted under requireAuth (not requireSuperadmin, which would 404 because the
// effective user is the non-admin target) and checks itself that the session is an
// impersonation. Audited as the admin with the target as the object.
func (s *Server) stopImpersonation(w http.ResponseWriter, r *http.Request) {
	imp, ok, err := s.impersonationContext(r)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, signInUnavailable("impersonation: reading the session", err))
		return
	}
	if !ok {
		writeError(w, http.StatusBadRequest, errNotImpersonating)
		return
	}
	target, _ := userFromContext(r.Context()) // effective user == the impersonated target
	if c, err := r.Cookie(s.sessionCookieName()); err == nil && c.Value != "" {
		_ = s.Auth.Sessions.Revoke(r.Context(), c.Value)
	}
	s.auditEvent(r, target.ID, imp.realAdminID, imp.realAdminEmail, auditActionImpersonateStop,
		store.AuditOutcomeSuccess, "user", target.ID, map[string]string{"email": target.Email})
	// The id comes from the session, so a miss is an inconsistency on our side.
	admin, err := s.Auth.Store.UserByID(r.Context(), imp.realAdminID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	token, err := s.Auth.Sessions.Issue(r.Context(), admin.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	http.SetCookie(w, s.sessionCookieFor(token))
	writeJSON(w, http.StatusOK, s.userResponse(admin))
}

// adminTopTeamsCap bounds the per-team rollup table so the response does not grow
// with the number of teams. The counts above it still cover every team; only this
// leaderboard is truncated.
const adminTopTeamsCap = 25

// adminStats is the read-only cross-team summary for the superadmin dashboard.
// It is mounted behind requireSuperadmin, so the caller is already a verified
// superadmin. It aggregates counts, a signups-over-time series and a capped
// per-team workflow/run leaderboard. It returns aggregates only, never workflow
// bodies, run logs, or user secrets. Every access is audited.
func (s *Server) adminStats(w http.ResponseWriter, r *http.Request) {
	// Audit the access up front: the endpoint bypasses owner isolation, so the fact
	// that a superadmin looked is itself the event worth recording, independent of
	// whether the aggregation below succeeds. Owner is the actor's own id.
	actorID := ""
	if u, ok := userFromContext(r.Context()); ok {
		actorID = u.ID
	}
	s.recordAudit(r, actorID, auditActionAdminStatsView, store.AuditOutcomeSuccess, "admin_stats", "", nil)

	authAdmin, ok := s.Auth.Store.(auth.AdminStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, errAdminUnavailable)
		return
	}
	wfAdmin, ok := s.Store.(store.AdminStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, errAdminUnavailable)
		return
	}

	ctx := r.Context()
	totalUsers, err := authAdmin.CountUsers(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	signups, err := authAdmin.UserSignupsByDay(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	briefs, err := authAdmin.ListTeamBriefs(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	wfCounts, err := wfAdmin.WorkflowCountsByOwner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	runCounts, err := wfAdmin.RunCountsByOwner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	activity, err := wfAdmin.AdminActivity(now.Add(-connectorOfflineThreshold), now.Add(-adminRecentRunsWindow))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	logBytes, err := wfAdmin.LogBytesByTeam(monthStart(now))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, buildAdminStats(totalUsers, signups, briefs, wfCounts, runCounts, logBytes, activity))
}

// adminRecentRunsWindow is how far back "runs recently" looks. A week is long
// enough to survive a quiet weekend and short enough that a dead instance reads as
// zero instead of coasting on last month's numbers.
const adminRecentRunsWindow = 7 * 24 * time.Hour

// errAdminUnavailable is returned when the configured stores do not implement the
// cross-team aggregate seam (e.g. a store backend without AdminStore). It is a
// 501, distinct from the 404 the middleware returns to non-superadmins.
var errAdminUnavailable = adminError("admin stats unavailable for this store backend")

type adminError string

func (e adminError) Error() string { return string(e) }

// adminStatsResponse is the single JSON summary object GET /api/admin/stats
// returns. Money is whole US dollars.
type adminStatsResponse struct {
	TotalTeams     int             `json:"totalTeams"`
	TotalUsers     int             `json:"totalUsers"`
	TotalWorkflows int             `json:"totalWorkflows"`
	TotalRuns      int             `json:"totalRuns"`
	Signups        []adminDayCount `json:"signups"`
	TopTeams       []adminTeamRow  `json:"topTeams"`
	TopTeamsCap    int             `json:"topTeamsCap"`
	// UnattributedLogTenants is this month's metered ingest that belongs to no
	// team, biggest first and cut off at TopTeamsCap like the leaderboard above.
	// Empty on a healthy instance.
	UnattributedLogTenants []adminLogTenant `json:"unattributedLogTenants"`
	// The three numbers that say whether anything is happening, as opposed to how
	// much has ever happened. RecentRunDays names the window so the label cannot
	// drift from the query behind it.
	ConnectorsEnrolled int `json:"connectorsEnrolled"`
	ConnectorsLive     int `json:"connectorsLive"`
	RecentRuns         int `json:"recentRuns"`
	RecentRunDays      int `json:"recentRunDays"`
}

// adminDayCount is one UTC day's signup count, the day as an ISO date (YYYY-MM-DD).
type adminDayCount struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

// adminTeamRow is one team in the capped workflow/run leaderboard.
type adminTeamRow struct {
	TeamID    string `json:"teamId"`
	Name      string `json:"name"`
	Personal  bool   `json:"personal"`
	Workflows int    `json:"workflows"`
	Runs      int    `json:"runs"`
	// LogBytes is what this team pushed into Loki this month, or absent when the
	// meter has nothing for them. A pointer because zero and unmetered are
	// different answers, and the console must not print the first for the second.
	LogBytes *uint64 `json:"logBytes"`
}

// adminLogTenant is one Loki tenant the meter has bytes for that no team answers
// to. The per-team rollup can only report tenants it can name, so this row is the
// only place those bytes are visible.
//
// It means something is pushing to Loki under a tenant that is not one of the
// teams. A connector shipping to the endpoint without dagweave's own labels is the
// case worth chasing, since those bytes sit on disk until retention removes them.
// Tenant is the raw label off the metric, because the string itself is the
// diagnosis.
type adminLogTenant struct {
	Tenant string `json:"tenant"`
	Bytes  uint64 `json:"bytes"`
}

// buildAdminStats assembles the summary from the raw aggregates. It is split out
// from the handler so it is unit-testable without HTTP plumbing. The totals are
// summed over every brief; only the team leaderboard is capped.
//
// logBytes comes in as its own map because the meter and the teams table are
// different stores: auth owns teams, store owns the ledger, and only one of the two
// backends could join them. The handler merges them here, as it does the workflow
// and run counts.
func buildAdminStats(totalUsers int, signups []auth.DayCount, briefs []auth.TeamBrief, wfCounts, runCounts map[string]int, logBytes map[string]uint64, activity store.AdminActivity) adminStatsResponse {
	resp := adminStatsResponse{
		TotalTeams:             len(briefs),
		TotalUsers:             totalUsers,
		TopTeamsCap:            adminTopTeamsCap,
		Signups:                make([]adminDayCount, 0, len(signups)),
		TopTeams:               []adminTeamRow{},
		UnattributedLogTenants: []adminLogTenant{},
		ConnectorsEnrolled:     activity.ConnectorsEnrolled,
		ConnectorsLive:         activity.ConnectorsLive,
		RecentRuns:             activity.RunsRecent,
		RecentRunDays:          int(adminRecentRunsWindow / (24 * time.Hour)),
	}

	for _, d := range signups {
		resp.Signups = append(resp.Signups, adminDayCount{Day: d.Day.Format("2006-01-02"), Count: d.Count})
	}

	// Per-team workflow/run rollup, joined by owner id (== team id). Totals are over
	// every team; the row list is sorted by activity and capped.
	rows := make([]adminTeamRow, 0, len(briefs))
	teamIDs := make(map[string]bool, len(briefs))
	for _, b := range briefs {
		teamIDs[b.ID] = true
		wf := wfCounts[b.ID]
		runs := runCounts[b.ID]
		resp.TotalWorkflows += wf
		resp.TotalRuns += runs
		row := adminTeamRow{
			TeamID: b.ID, Name: b.Name, Personal: b.Personal,
			Workflows: wf, Runs: runs,
		}
		if bytes, metered := logBytes[b.ID]; metered {
			row.LogBytes = &bytes
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		ai, aj := rows[i].Workflows+rows[i].Runs, rows[j].Workflows+rows[j].Runs
		if ai != aj {
			return ai > aj
		}
		return rows[i].TeamID < rows[j].TeamID
	})
	if len(rows) > adminTopTeamsCap {
		rows = rows[:adminTopTeamsCap]
	}
	resp.TopTeams = rows

	// Everything the meter saw that the join above could not place. See adminLogTenant.
	for tenant, sent := range logBytes {
		if !teamIDs[tenant] {
			resp.UnattributedLogTenants = append(resp.UnattributedLogTenants, adminLogTenant{Tenant: tenant, Bytes: sent})
		}
	}
	sort.Slice(resp.UnattributedLogTenants, func(i, j int) bool {
		a, b := resp.UnattributedLogTenants[i], resp.UnattributedLogTenants[j]
		if a.Bytes != b.Bytes {
			return a.Bytes > b.Bytes
		}
		return a.Tenant < b.Tenant
	})
	if len(resp.UnattributedLogTenants) > adminTopTeamsCap {
		resp.UnattributedLogTenants = resp.UnattributedLogTenants[:adminTopTeamsCap]
	}

	return resp
}
