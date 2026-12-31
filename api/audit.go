package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// Audit action verbs. Kept as constants so a typo is a compile error and not a
// mis-keyed event.
const (
	auditActionLogin            = "auth.login"
	auditActionSignup           = "auth.signup"
	auditActionLogout           = "auth.logout"
	auditActionOAuthGitHub      = "auth.oauth.github"
	auditActionOAuthGoogle      = "auth.oauth.google"
	auditActionOAuthOIDC        = "auth.oauth.oidc"
	auditActionOAuthSAML        = "auth.oauth.saml"
	auditActionAdminSSOOverride = "admin.sso.override"
	auditActionSetupOIDCSave    = "admin.setup.oidc.save"
	auditActionSetupOIDCTest    = "admin.setup.oidc.test"
	auditActionSetupOIDCEnforce = "admin.setup.oidc.enforce"
	auditActionSSORemove        = "team.sso.remove"
	auditActionSSOMachineLimit  = "team.sso.machine_limit"
	auditActionResetRequest     = "auth.password_reset.request"
	auditActionResetComplete    = "auth.password_reset.complete"
	auditActionPasswordChange   = "auth.password.change"

	// App-based MFA. enroll starts an enrollment; confirm
	// flips MFAEnabled on; disable turns it off; the two step-up outcomes record a
	// completed / failed second factor at login.
	auditActionMFAEnroll  = "auth.mfa.enroll"
	auditActionMFAConfirm = "auth.mfa.confirm"
	auditActionMFADisable = "auth.mfa.disable"
	auditActionMFAStepUp  = "auth.mfa.stepup"

	// Passkeys / WebAuthn: registering and removing a
	// passkey. A passkey step-up reuses auditActionMFAStepUp, like TOTP.
	auditActionWebAuthnRegister = "auth.mfa.webauthn.register"
	auditActionWebAuthnRemove   = "auth.mfa.webauthn.remove"

	// Source-registry reads. Every read of a connected source is a read of user
	// data across the perimeter and is audited: who read which source (and its
	// connector), never the returned data.
	auditActionSourceList = "source.list"
	auditActionSourceItem = "source.item"

	// The reads above log who looked at a source; these log who registered one.
	auditActionSourceCreate = "source.create"
	auditActionSourceDelete = "source.delete"

	// enroll is the cluster spending the token that create minted for it.
	auditActionConnectorCreate = "connector.create"
	auditActionConnectorEnroll = "connector.enroll"
	auditActionConnectorDelete = "connector.delete"

	// A machine signed in with dagweave login: somebody approving or denying it in the
	// browser, the CLI collecting it, and its removal when its owner leaves the team.
	auditActionMachineApprove = "machine.approve"
	auditActionMachineDeny    = "machine.deny"
	auditActionMachineEnrol   = "machine.enrol"
	auditActionMachineRevoke  = "machine.revoke"

	// fire is a manual run; the run it dispatches is audited on its own.
	auditActionTriggerCreate = "trigger.create"
	auditActionTriggerUpdate = "trigger.update"
	auditActionTriggerDelete = "trigger.delete"
	auditActionTriggerFire   = "trigger.fire"

	// Which team took responsibility for a GitHub App installation, and every refusal to let them.
	auditActionInstallationClaim   = "installation.claim"
	auditActionInstallationRelease = "installation.release"

	// Who was given, or lost, access to one workflow/connector/template.
	auditActionGrantCreate = "grant.create"
	auditActionGrantRevoke = "grant.revoke"

	// Who may send a run where, and whether the team checks at all.
	auditActionScopeGrant  = "scope.grant"
	auditActionScopeRevoke = "scope.revoke"
	// Its holder left the team, and a trigger still needs it.
	auditActionScopeKeep   = "scope.keep"
	auditActionScopeMode   = "scope.mode"
	auditActionScopeDelete = "scope.delete"

	// Every step of a run identity's review, including the refused ones. mode is the
	// team switch that decides whether a submitted spec still needs a second person.
	auditActionSASpecCreate  = "saspec.create"
	auditActionSASpecUpdate  = "saspec.update"
	auditActionSASpecDelete  = "saspec.delete"
	auditActionSASpecSubmit  = "saspec.submit"
	auditActionSASpecApprove = "saspec.approve"
	auditActionSASpecReject  = "saspec.reject"
	auditActionSASpecRevoke  = "saspec.revoke"
	auditActionSASpecMode    = "saspec.mode"

	// What the connector reports it actually created in the cluster, and its removal.
	auditActionRunIdentityProvision = "runidentity.provision"
	auditActionRunIdentityRelease   = "runidentity.release"

	// Where a file somebody attached to a run was put, since nothing ever reaps it.
	auditActionRunArtifactUpload = "runartifact.upload"

	// A namespace appearing in someone's cluster, and a delete that takes everything in it.
	auditActionNamespaceCreate = "namespace.create"
	auditActionNamespaceDelete = "namespace.delete"

	// Who was handed a capability for one artifact, since the read it buys happens on an origin with no session behind it.
	auditActionArtifactToken = "artifact.token"

	// Who is in a group decides what a group grant reaches, so membership is audited alongside the group itself.
	auditActionGroupCreate       = "group.create"
	auditActionGroupUpdate       = "group.update"
	auditActionGroupDelete       = "group.delete"
	auditActionGroupMemberAdd    = "group.member.add"
	auditActionGroupMemberRemove = "group.member.remove"

	// A connector pod-log read that got past the gate; never the lines. Refusals are recorded by authorize as connector.logs.
	auditActionConnectorLogs = "connector.logs.read"

	// Another team's published template landing in this team's registry. The details
	// name who published it, which the copy itself does not say.
	auditActionMarketplaceInstall = "marketplace.install"

	auditActionWorkflowCreate = "workflow.create"
	auditActionWorkflowUpdate = "workflow.update"
	auditActionWorkflowDelete = "workflow.delete"
	// Its own verb instead of workflow.update, so a relabelling never reads as a document being replaced.
	auditActionWorkflowLabels = "workflow.labels"
	// Unpinning every node from its template version, also its own verb: nobody
	// typed this change, and the count is the only part worth keeping.
	auditActionWorkflowUpgrade = "workflow.upgrade"
	auditActionWorkflowPublish = "workflow.publish"
	// Every one-click resize, whichever way it landed.
	auditActionWorkflowRightsize = "workflow.rightsize"
	// Every dispatch off a row, including the ones nobody asked for.
	auditActionWorkflowRun = "workflow.run"
	// The only record that a queued run existed, since cancelling takes the row away.
	auditActionRunCancel = "run.cancel"
	// A dispatched run asked to stop on its cluster; the row stays, because the run did execute.
	auditActionRunStop = "run.stop"
	// Terminate ends the run without its exit handlers; suspend holds it where it is. Own verbs, so the trail says which.
	auditActionRunTerminate = "run.terminate"
	auditActionRunSuspend   = "run.suspend"
	// Retry puts a finished run's failed steps back to work on the same run; resume lets a suspended one go.
	auditActionRunRetry  = "run.retry"
	auditActionRunResume = "run.resume"
	// Somebody letting the team see a run from their own machine, and taking it back.
	auditActionRunShare   = "run.share"
	auditActionRunUnshare = "run.unshare"

	// The organisation's single sign-on, which decides how everybody in its teams gets in.
	auditActionOrganisationSSOUpdate       = "organisation.sso.update"
	auditActionOrganisationSSOEnforce      = "organisation.sso.enforce"
	auditActionOrganisationSSOMachineLimit = "organisation.sso.machine_limit"
	auditActionOrganisationSSORemove       = "organisation.sso.remove"

	auditActionTeamCreate = "team.create"
	// Which organisation a team is in decides who sees its organisation listings.
	auditActionOrganisationCreate = "organisation.create"
	auditActionOrganisationInvite = "organisation.invite"
	auditActionOrganisationJoin   = "organisation.join"
	auditActionOrganisationLeave  = "organisation.leave"
	auditActionTeamRename         = "team.rename"
	auditActionTeamMemberAdd      = "team.member.add"
	auditActionTeamMemberRole     = "team.member.role"
	auditActionTeamMemberRemove   = "team.member.remove"
	auditActionTeamInvite         = "team.invite"
	auditActionTeamInviteResend   = "team.invite.resend"
	auditActionTeamNotifyUpdate   = "team.notify.update"
	auditActionTeamAlertMute      = "team.notify.mute"

	// auditActionAdminStatsView records a superadmin reading the cross-team stats
	// dashboard. Every access is audited because the endpoint bypasses owner isolation.
	auditActionAdminStatsView = "admin.stats.view"

	// Superadmin impersonation. start records an admin assuming a target's identity
	// (with a fresh MFA step-up); stop records the return. Both are recorded with the
	// real admin as the actor and the target as the object.
	auditActionImpersonateStart = "admin.impersonate.start"
	auditActionImpersonateStop  = "admin.impersonate.stop"

	// auditActionAdminLetIn records a superadmin giving an address an account. The account's own auth.signup row says one exists; this one says who
	// decided it should, which nothing else on that row can.
	auditActionAdminLetIn = "admin.account.let_in"

	// auditActionAdminRunEnd records a superadmin ending a dispatched run by hand.
	// It has its own action because run.cancel is the owner taking a run out of the
	// queue before it ran; this is somebody else reaching into a team's execution
	// history and writing a verdict a cluster never sent.
	auditActionAdminRunEnd = "admin.run.end"

	// auditActionRunEnd records a run's owner ending a run by deleting its Workflow.
	auditActionRunEnd = "run.end"

	// auditActionUsageView records a team reading its own log storage. What we told
	// them it held is worth having when somebody disputes a deletion later.
	auditActionUsageView = "usage.view"
)

// auditEvent appends an audit event with an explicit actor, for handlers where
// the user is not (yet) in the request context, such as the auth surface, where
// login itself resolves the user. It is a no-op when the audit store is not
// configured, so a call site is a guard-free one-liner, and best-effort: a store
// failure is logged and never returned, so recording an event cannot break the
// request it describes. details may be nil; anything non-nil is marshalled to JSON
// and must never contain secrets (passwords, tokens, secret hashes).
func (s *Server) auditEvent(r *http.Request, owner, actorID, actorEmail, action, outcome, objectType, objectID string, details any) {
	s.writeAudit(r, false, owner, actorID, actorEmail, action, outcome, objectType, objectID, details)
}

// writeAudit is auditEvent with the read flag, which only recordRead sets.
func (s *Server) writeAudit(r *http.Request, read bool, owner, actorID, actorEmail, action, outcome, objectType, objectID string, details any) {
	if s.Audit == nil {
		return
	}
	e := store.AuditEvent{
		Read:        read,
		OwnerID:     owner,
		ActorUserID: actorID,
		ActorEmail:  actorEmail,
		ActorIP:     s.sourceIP(r),
		Action:      action,
		Outcome:     outcome,
		ObjectType:  objectType,
		ObjectID:    objectID,
	}
	e.ActorCredential, e.ActorTokenID, e.ActorTokenName = auditCredential(r, actorID)
	// A row that cannot name the caller should say so rather than read as if it did.
	if xff := s.unverifiedForwardedFor(r); xff != "" {
		details = forwardedDetails(details, xff)
	}
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			e.Details = b
		}
	}
	if _, err := s.Audit.AppendAudit(e); err != nil {
		log.Printf("audit: record %s %s: %v", action, outcome, err)
	}
}

// auditCredential says how the actor got in, which is the only thing separating
// an assistant from the same person clicking: both resolve to the token owner's
// email. A resolved user with no token came through the app, and a row with
// neither was raised by no credential at all, which is a cluster enrolling, a
// cron tick, a login that matched nobody, a group sync removing somebody with
// their machines and shares, or the server cleaning up shares as it starts.
// It is decided here at write time and
// never at read time, so the rows written before this stay silent instead of
// being read as browser clicks.
func auditCredential(r *http.Request, actorID string) (credential, tokenID, tokenName string) {
	if tok, ok := apiTokenFromRequest(r); ok {
		return store.AuditCredentialToken, tok.ID, tok.Name
	}
	if actorID != "" {
		return store.AuditCredentialSession, "", ""
	}
	return "", "", ""
}

// recordAudit appends an event for an authenticated request, deriving the actor
// from the session context. The auth handlers use auditEvent with an explicit
// actor instead.
func (s *Server) recordAudit(r *http.Request, owner, action, outcome, objectType, objectID string, details any) {
	s.recordAuditRow(r, false, owner, action, outcome, objectType, objectID, details)
}

func (s *Server) recordAuditRow(r *http.Request, read bool, owner, action, outcome, objectType, objectID string, details any) {
	var actorID, actorEmail string
	if u, ok := userFromContext(r.Context()); ok {
		actorID, actorEmail = u.ID, u.Email
	}
	// Under a superadmin impersonation the context user is the target (the effective
	// identity). Attribute the event to the real admin so an impersonated action is
	// never recorded as the target's own, and note which user was being impersonated
	// in the details.
	if imp, ok := impersonationFromContext(r.Context()); ok {
		details = impersonatedDetails(details, actorID, actorEmail)
		actorID, actorEmail = imp.realAdminID, imp.realAdminEmail
	}
	s.writeAudit(r, read, owner, actorID, actorEmail, action, outcome, objectType, objectID, details)
}

// signupPathPassword names the password form in an account-created record. The
// other paths are the OAuth provider names, so the field reads as the door the
// account came in by.
const signupPathPassword = "password"

// recordAccountCreated records that an account came into existence: an audit row
// for the team, and one line on the process log. The line is not a duplicate of
// the row. The row lives in the database and is only readable by the account it
// belongs to, so an operator working an incident cannot reach it when the
// database itself is unreachable. The line carries the address because an id
// answers "who" only via the users table, which would be unreachable too.
//
// path is signupPathPassword or the OAuth provider name.
func (s *Server) recordAccountCreated(r *http.Request, u auth.User, path string) {
	s.auditEvent(r, u.ID, u.ID, u.Email, auditActionSignup, store.AuditOutcomeSuccess, "user", u.ID,
		map[string]string{"path": path})
	// The verb is the audit action, so whoever found the event on one side knows
	// the string to search for on the other, and a grep for "signup" hits.
	line := fmt.Sprintf("account created (%s): user=%s email=%s path=%s ip=%s",
		auditActionSignup, u.ID, u.Email, path, s.sourceIP(r))
	// Without this the ip field is the ingress on every line when TRUSTED_PROXIES is unset and nginx is one hop in front.
	if xff := s.unverifiedForwardedFor(r); xff != "" {
		line += " unverifiedForwardedFor=" + truncateForwardedFor(xff)
	}
	log.Print(line)
}

// auditDispatch records a run nobody clicked: the four event receivers and the cron
// scheduler. Same verb and object as the interactive run, so one filter answers "did
// anything dispatch off this row"; a verb of its own would leave that question silent
// in a new way. The actor is the source that fired it and never a user, because nobody
// was there. r is the delivery's request where a receiver has one in hand, nil for a
// cron tick; event carries the delivery envelope, never the payload.
func (s *Server) auditDispatch(r *http.Request, ownerID, workflowID, triggerID, source, runID string, dispatchErr error, event map[string]string) {
	outcome := store.AuditOutcomeSuccess
	details := map[string]string{"source": source, "triggerId": triggerID, "runId": runID}
	if dispatchErr != nil {
		outcome = store.AuditOutcomeFailure
		details = map[string]string{"source": source, "triggerId": triggerID, "error": dispatchErr.Error()}
	}
	for k, v := range event {
		details[k] = v
	}
	s.auditEvent(r, ownerID, "", source, auditActionWorkflowRun, outcome, "workflow", workflowID, details)
}

// auditPathSkip records a delivery that started nothing because the trigger's
// path filter matched none of the files the push touched. It uses the same verb and
// object as a dispatch, so the one filter a person already uses to ask "what did
// this row do with that push" answers; the outcome is distinct, because nothing
// ran and a reader must be able to see that without reading the details.
// last_fired_at is left where it was: this trigger did not fire.
func (s *Server) auditPathSkip(r *http.Request, t store.Trigger, changedFiles int, event map[string]string) {
	details := map[string]string{
		"source":       runSourceGitHub,
		"triggerId":    t.ID,
		"reason":       "no file this push touched matched the trigger's path filter",
		"changedFiles": strconv.Itoa(changedFiles),
	}
	for k, v := range event {
		details[k] = v
	}
	s.auditEvent(r, t.OwnerID, "", runSourceGitHub, auditActionWorkflowRun, store.AuditOutcomeSkipped,
		"workflow", t.WorkflowID, details)
}

// auditCronFire is the scheduler's way in: a cron tick has no request behind it.
func (s *Server) auditCronFire(t store.Trigger, runID string, dispatchErr error) {
	s.auditDispatch(nil, t.OwnerID, t.WorkflowID, t.ID, "cron", runID, dispatchErr, nil)
}

// A header field runs to a megabyte and every refused login writes one of these.
const maxForwardedFor = 256

// Shared by the audit row and the account-created line so one cap cannot outgrow the other.
func truncateForwardedFor(xff string) string {
	if len(xff) > maxForwardedFor {
		return xff[:maxForwardedFor] + " (truncated)"
	}
	return xff
}

// forwardedDetails says that ActorIP is the hop the request terminated on rather than
// the caller, and keeps what that hop claimed as a claim. sourceIP is right not to
// resolve it: TRUSTED_PROXIES does not name this peer, so nothing vouches for the chain.
func forwardedDetails(details any, xff string) map[string]any {
	m := map[string]any{"unverifiedForwardedFor": truncateForwardedFor(xff)}
	if details != nil {
		m["details"] = details
	}
	return m
}

// impersonatedDetails wraps an event's details with the impersonated target so an
// action taken while impersonating carries "admin X acting as target Y". The
// actor is rewritten to the admin by recordAudit; this preserves who the target was
// without dropping the original object or details.
func impersonatedDetails(details any, targetID, targetEmail string) map[string]any {
	m := map[string]any{"impersonatedUserId": targetID, "impersonatedEmail": targetEmail}
	if details != nil {
		m["details"] = details
	}
	return m
}
