// Package auth holds the user and session data model plus password hashing and
// opaque-token session management. It has no HTTP handlers.
package auth

import (
	"errors"
	"time"

	"github.com/dagweave/dagweave/authz"
)

// Sentinel errors returned by a Store.
var (
	ErrUserNotFound    = errors.New("user not found")
	ErrSessionNotFound = errors.New("session not found")
	ErrEmailTaken      = errors.New("email already registered")
	ErrTeamNotFound    = errors.New("team not found")
	ErrMemberNotFound  = errors.New("team membership not found")
	ErrGroupNotFound   = errors.New("group not found")
	// ErrGroupExists is the (team_id, name) uniqueness violation.
	ErrGroupExists = errors.New("a group with that name already exists")
	// ErrGroupNotEditable guards a directory-synced group against in-app edits.
	ErrGroupNotEditable = errors.New("Your identity provider manages this group, so change it there.")
	// ErrTokenNotFound is returned by TokenByHash for an unknown token, and
	// ErrTokenExpired/ErrTokenUsed for a token that exists but is no longer
	// valid. Kept distinct so a handler can reply with a clear reason.
	ErrTokenNotFound = errors.New("token not found")
	ErrTokenExpired  = errors.New("token expired")
	ErrTokenUsed     = errors.New("token already used")
)

// Token kinds for a UserToken. verify confirms email ownership; reset authorises
// a password change.
const (
	TokenKindVerify = "verify"
	TokenKindReset  = "reset"
)

// Sentinel errors returned by an MFAStore.
var (
	// ErrMFANotEnrolled is returned when no confirmed TOTP secret exists for a
	// user (they never enrolled, or disabled MFA).
	ErrMFANotEnrolled = errors.New("mfa not enrolled")
	// ErrMFAPendingNotFound is returned when there is no pending (unconfirmed)
	// enrollment secret for a user to confirm.
	ErrMFAPendingNotFound = errors.New("mfa enrollment not started")
	// ErrMFATokenNotFound is returned by MFATokenByHash for an unknown, expired,
	// or already-consumed pending step-up token.
	ErrMFATokenNotFound = errors.New("mfa token not found")
	// ErrWebAuthnSessionNotFound is returned when there is no live in-flight
	// WebAuthn ceremony session (the stored challenge) for a key: never begun,
	// already finished, or expired.
	ErrWebAuthnSessionNotFound = errors.New("webauthn session not found")
)

// Coarse team roles. The personal team's sole member is an
// owner; invited members default to viewer. The type and its parser live in
// authz, which this package already depends on for the tuple store.
const (
	RoleNone   = authz.RoleNone
	RoleOwner  = authz.RoleOwner
	RoleAdmin  = authz.RoleAdmin
	RoleEditor = authz.RoleEditor
	RoleViewer = authz.RoleViewer
)

// User is an authenticated account.
type User struct {
	ID           string
	Email        string
	PasswordHash string
	CreatedAt    time.Time
	// DefaultTeamID is the user's personal team (backfilled to the user's own id).
	// Nil until the teams backfill runs; the resolver falls back to the user id
	// when unset, which equals the personal team id by the id-aliasing trick.
	DefaultTeamID *string
	// EmailVerified reports whether the user has confirmed their email via a
	// verification link. Defaults false for password signups. The onboarding gate
	// (EMAIL_VERIFICATION_ENABLED) only restricts unverified users; with the flag
	// off it is never consulted. GitHub-OAuth accounts are minted verified because
	// GitHub already attests the email.
	EmailVerified bool
	// MFAEnabled reports whether the user has at least one confirmed second
	// factor: a confirmed authenticator-app (TOTP) secret or one or more
	// registered passkeys (WebAuthn credentials). Defaults false; flips true when
	// the first factor is added and back to false only once the last factor is
	// removed (the store recomputes it on every factor add/remove). The password
	// login step-up (MFA_ENABLED) only branches when it is true; with the flag off
	// it is never consulted. Mirrors EmailVerified.
	MFAEnabled bool
}

// UserToken is a single-use, expiring token for email verification or password
// reset. Like a session, only the SHA-256 hash of the opaque token is stored;
// the plaintext travels in the emailed link. UsedAt is set on redemption so a
// token cannot be replayed.
type UserToken struct {
	TokenHash string
	UserID    string
	Kind      string // TokenKindVerify | TokenKindReset
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// Session is an issued login session, keyed by the SHA-256 hash of the opaque
// token. Only the hash is ever stored; the plaintext token lives client-side.
type Session struct {
	TokenHash string
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	// LastSeenAt is the time of the most recent authenticated use, driving the
	// idle timeout that expires a session unused for DefaultIdleTTL even before
	// its absolute ExpiresAt. Updated on Verify, throttled to at most one write
	// per sessionTouchInterval so it is not a write on every request.
	LastSeenAt time.Time
	// ActiveTeamID pins the session to a specific team (the team switcher). Nil
	// means "use the user's default (personal) team".
	ActiveTeamID *string
	// ImpersonatorUserID, when non-nil, marks this as a superadmin impersonation
	// session: UserID is the effective (target) user the request acts as, and this is
	// the real admin who started it. Nil for an ordinary session.
	ImpersonatorUserID *string
	// ImpersonationExpiresAt is the hard, short cap (30 min) on an impersonation
	// session; past it the session no longer acts as the target. Nil for ordinary
	// sessions.
	ImpersonationExpiresAt *time.Time
	// When this session last had its directory group membership reconciled. Nil means never.
	GroupsCheckedAt *time.Time
	// The OAuth provider that issued this session, blank for a password, a link or a passkey.
	SignInProvider string
	// The refresh token an OpenID Connect sign-in was given, so its groups can be read again. Blank otherwise.
	OIDCRefreshToken string `json:"-"`
}

// Team owns resources. The personal team
// minted per user has ID == User.ID (the id-aliasing trick) so owner_id already
// means "personal team" for every existing row.
type Team struct {
	ID        string
	Name      string
	Slug      *string // nullable; personal teams have none
	Personal  bool
	CreatedAt time.Time

	// Run-failure notification settings. NotifyOnFailure
	// is the on/off master switch; NotifyEmail overrides the recipient (empty defaults
	// to the team owner's email); SlackWebhookURL, when set, also posts to a Slack
	// incoming webhook. All live on the team.
	NotifyOnFailure bool
	// NotifyOnApproval alerts when a run starts waiting for an approval.
	NotifyOnApproval bool
	NotifyEmail      *string
	SlackWebhookURL  *string

	// True silences the connector-offline alert on both channels. It is the mute and
	// not the subscription because a switch that defaults to on has to survive the Go
	// zero value and an unset column alike.
	MuteConnectorOffline bool

	// DispatchScopingOff or DispatchScopingEnforce.
	DispatchScoping string

	// True lets a submitted run-identity spec skip review. Stored inverted so the zero
	// value and the column default both mean a person has to approve.
	SAAutoApprove bool

	// OrganisationID is the organisation the team is in, nil for none.
	OrganisationID *string
}

// A team opts into dispatch scoping explicitly. Off is the default.
const (
	DispatchScopingOff     = "off"
	DispatchScopingEnforce = "enforce"
)

// NotificationSettings is the projectable alert config for a team, used by the
// get/set store methods and the settings API. The pointers on Team are flattened
// to plain strings here ("" == unset) for a simpler JSON surface. MuteConnectorOffline
// keeps Team's negative sense all the way out to the JSON, so a caller that leaves
// the field out of a PUT does not silently switch the alert off.
type NotificationSettings struct {
	NotifyOnFailure      bool
	NotifyOnApproval     bool
	NotifyEmail          string
	SlackWebhookURL      string
	MuteConnectorOffline bool
}

// TeamMember grants one user a coarse role on one team. PK is (TeamID, UserID).
type TeamMember struct {
	TeamID    string
	UserID    string
	Role      authz.Role
	CreatedAt time.Time
	// MuteAlerts leaves this member out of the team's alert emails.
	MuteAlerts bool
	// SSOSignedInAt is when the member last signed in through the team's single sign-on, or when their clock last started.
	SSOSignedInAt time.Time
}

// Where a group's membership comes from. Both kinds look identical downstream.
const (
	GroupSourceManual = "manual"
	GroupSourceIDP    = "idp"
)

// Group is a named set of users in one team, usable as a relation-tuple subject.
type Group struct {
	ID     string
	TeamID string
	Name   string
	// GroupSourceIDP membership is owned by a directory sync and refuses in-app edits.
	Source string
	// The directory's own id for the group; empty for a manual one.
	IDPGroupID string
	// The team role a directory-synced member gets; RoleNone on a manual group.
	SSORole   authz.Role
	CreatedAt time.Time
	// OrganisationID is the organisation whose connection the mapping is for; empty for the team's own.
	OrganisationID string
}

// GroupMember puts one user in one group. PK is (GroupID, UserID).
type GroupMember struct {
	GroupID   string
	UserID    string
	CreatedAt time.Time
}
