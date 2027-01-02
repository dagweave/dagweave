// Package api exposes the compiler, node registry, workflow store, and git
// publish path over HTTP.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/corpus"
	"github.com/dagweave/dagweave/decompiler"
	"github.com/dagweave/dagweave/fidelity"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/marketplace"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// Server holds the API's dependencies. Publisher may be nil (publishing then
// returns 501 until a GITHUB_TOKEN is configured). Auth is nil unless
// AUTH_ENABLED is set; a nil Auth leaves every route public and the store
// single-owner.
type Server struct {
	// twinMu serialises a GitHub delivery's twin check with its dispatch.
	twinMu    sync.Mutex
	Store     store.Store
	Publisher git.Publisher
	Auth      *Auth
	// AllowedOrigins is the credentialed-CORS allowlist (from ALLOWED_ORIGINS),
	// applied regardless of whether auth is enabled. It is decoupled from Auth so
	// the self-host / auth-off cross-origin case (e.g. vite :5173 to api :8080)
	// works in a browser: a listed Origin is echoed back with
	// Access-Control-Allow-Credentials: true instead of the "*" wildcard, which
	// browsers reject on credentialed requests. Empty keeps the "*"
	// no-credentials behaviour.
	AllowedOrigins []string
	// TrustedProxies is the set of reverse-proxy CIDRs whose X-Forwarded-For the
	// server honours when extracting the client IP for per-IP rate limiting and
	// audit (see sourceIP). It is read from TRUSTED_PROXIES (comma-separated CIDRs).
	// Empty, the default, means XFF is never trusted and the transport peer
	// (RemoteAddr) is used, so a directly-exposed api cannot be IP-spoofed by a
	// forged header. Behind a proxy, name the private address that proxy reaches
	// us on and nothing wider; ParseTrustedProxies refuses the rest.
	TrustedProxies []*net.IPNet
	// Connectors is the connector registration store backing the /api/connectors
	// REST surface (create/list/delete). Set in main from the same database URL as
	// Store: Memory when no DATABASE_URL, Postgres otherwise.
	Connectors store.ConnectorStore
	// Sources is the data-source registry store backing the /api/sources REST
	// surface. A source names a readable DB/bucket the owning
	// connector may enumerate; dagweave stores only a reference to the read
	// credential (a k8s Secret name), never the material. Set in main
	// from the same backend as Store; routes only mount when it and Connectors are
	// both non-nil (a source needs its connector's ownership gate).
	Sources store.SourceStore
	// Nil, or a team left on the default 'off', leaves dispatchRun deciding as it did before scoping existed.
	DispatchScopes store.DispatchScopeStore
	// Nil leaves the run-identity builder unmounted, which is every install until run identity is wired.
	SASpecs store.SASpecStore
	// The ledger of namespaces dagweave asked a connector to create. Nil leaves
	// every dispatch targeting the namespace it was given, which is every install
	// until somebody asks for a namespace of their own.
	EphemeralNamespaces store.EphemeralNamespaceStore

	// Idempotency holds what an /api/v1 write replied, keyed by the Idempotency-Key
	// the caller claimed it under, so a retried POST replays instead of dispatching
	// a second run. Nil leaves the write routes unmounted: a write with nowhere to
	// record its key is not a write this server offers.
	Idempotency store.IdempotencyStore
	// Runs is the dispatched-run store backing the /api/runs surface and the run
	// dispatch (POST /api/workflows/{id}/run). Set in main from the same backend as
	// Store. Run routes only mount when both Runs and Dispatcher are set.
	Runs store.RunStore
	// Dispatcher fans dispatched commands out to the connectors' live Commands
	// streams. Shared with the ConnectorService so a run enqueued over REST is
	// delivered down the connector's stream.
	Dispatcher *Dispatcher
	// Queue holds a run at dagweave while no cluster it ranked can take it, and
	// releases it when one frees up. Nil dispatches every run the moment it is
	// accepted, exactly as before the queue existed.
	Queue *RunQueue
	// templateListings is what placement last read of the WorkflowTemplates in each
	// namespace. The zero value is ready to use.
	templateListings templateListings
	// RunFailures fires the out-of-band alert on a run's first failure. main sets
	// it from the same notifier the connector service and the stuck-run reaper use,
	// so a run that dies on its way out of the queue alerts like any other. Nil
	// leaves the alert unsent and everything else unchanged.
	RunFailures RunFailureNotifier
	// RunChecks reports a finished run back to the commit that started it, shared
	// with the connector service and the stuck-run reaper, so a github-triggered run
	// that dies on its way out of the queue still answers the push. Nil reports
	// nothing and changes nothing else.
	RunChecks RunCheckReporter
	// Events is the in-process run-status fan-out hub backing
	// the SSE endpoints. Shared with the ConnectorService so a status report the
	// connector sends is broadcast to any browser watching that run or workflow.
	// The SSE routes only mount when it is set (main sets it alongside Dispatcher).
	Events *RunEvents
	// ConnectorChart and DagweaveEndpoint parameterise the enrollment helm command
	// returned by POST /api/connectors. Empty falls back to the public defaults.
	ConnectorChart   string
	DagweaveEndpoint string
	// BundledConnector is whether the server chart's own connector is turned on.
	BundledConnector bool
	// Triggers is the trigger store backing the /api/triggers REST surface (CRUD +
	// manual fire) and the webhook receiver + cron scheduler. Set in main from the
	// same backend as Store. Trigger routes only mount when it is non-nil (and, for
	// firing, they rely on Runs + Dispatcher being set alongside it, as main does).
	Triggers store.TriggerStore
	// Templates is the WorkflowTemplate registry (WFT Phase B). It is opt-in: nil
	// leaves the compile path exactly as Phase A: the monolith default and the
	// content-hash ?mode=decomposed path are both unchanged. When set, the
	// ?mode=registry compile path resolves each decomposed child through it to a
	// vN name with cross-workflow dedup. It may be a Memory registry in dev (no
	// database) or Postgres in production.
	Templates store.TemplateStore
	// Schedules records the standing CronWorkflows deploy-schedule has applied, so
	// dagweave can say what a team has installed and what the next one would cost.
	// Set in main from the same backend as Store. Nil leaves nothing recorded and
	// the install-time cadence gate then checks each schedule on its own, which is
	// weaker than the sum but still refuses one that cannot fit by itself.
	Schedules store.ScheduleStore
	// TeamsEnabled turns on the team substrate. Off by default,
	// which keeps ownerID returning user.ID (the personal team id by aliasing) so
	// behaviour is byte-identical to the pre-teams store. When on, ownerID prefers
	// the request's active team. Set in main from TEAMS_ENABLED.
	// The commit this binary was built from, set by the build via -ldflags and
	// served on /api/version. Empty in any build that did not set it.
	BuildSHA string

	TeamsEnabled bool
	// LogSource resolves a run node's logs behind GET /api/runs/{id}/nodes/
	// {nodeId}/logs. Nil defaults to ArtifactLogSource, which
	// returns the stored LogRef pointer (dagweave does not proxy the user's
	// artifact bytes). main swaps in a
	// LokiLogSource only when LOKI_URL is configured, at which point the same
	// endpoint returns inline content with the team and selector injected
	// server-side. The client never controls the selector.
	LogSource LogSource

	// Archive and PodEvents are nil until a connector can read Argo's archive and
	// pod events; the routes then answer 501.
	Archive   ArchiveSource
	PodEvents PodEventSource
	// PodLogs reads a step's pod log through the cluster's connector. With no
	// LogSource set (no Loki) it is what answers a step's logs, so a default
	// install shows them. Nil falls back to the stored artifact reference.
	PodLogs PodLogReader
	// LogIngest is the write half of the same Loki, and the only way a user's
	// cluster is meant to reach it once dagweave has a public address. Nil, the
	// default, mounts no ingest route at all and leaves shipping to whatever
	// reaches Loki directly, such as a LAN. main sets it from LOKI_URL beside
	// the LokiLogSource.
	LogIngest *LokiIngest
	// Authz is the relationship-based authorization seam. It
	// is nil unless RBAC_ENABLED is set; every wired handler gates through
	// s.authorize, which skips the Can() check when Authz is nil, so the default
	// (nil) is a byte-identical no-op: no 403 anywhere and the store's owner_id
	// scoping remains the sole gate. When set (EmbeddedChecker by
	// default), Can() is an additional gate on top of that scoping.
	Authz authz.Checker
	// GitHubApp is the outbound GitHub App client (ghapp phase G1): short-lived
	// installation tokens + installation/repo enumeration, the credential source
	// for Publish-via-app, the repo dropdown, and git-import. It is nil unless the
	// dagweave GitHub App is configured (GITHUB_APP_ID + private key); nil means
	// the App surface is disabled, mirroring the other opt-in seams. No handler
	// consumes it yet in G1.
	GitHubApp *ghapp.Client
	// Updates is the daily look at whether dependency updates are still landing.
	// Nil leaves GET /api/admin/health/updates answering 503, not 404.
	Updates *UpdateWatch
	// ConnectorHealth and ConnectorAlert serve the connector counters and send the operator mail. Nil serves nothing.
	ConnectorHealth *ConnectorHealth
	ConnectorAlert  func(ctx context.Context, subject, body string) error
	// githubRepos overrides the App-repo source for GET /api/git/repos in tests;
	// production leaves it nil and the handler falls back to GitHubApp. (test seam)
	githubRepos githubRepoSource
	// githubAppToken overrides the App install-token source the publish handler
	// prefers over a personal access token; production leaves it nil and falls back to
	// GitHubApp. (test seam)
	githubAppToken gitAppTokenSource
	// githubImport overrides the repo-contents source POST /api/git/import reads
	// (token mint + list/fetch YAML); production leaves it nil and falls back to
	// GitHubApp. (test seam)
	githubImport gitImportSource
	// githubLinks overrides what Git links read through. (test seam)
	githubLinks gitLinkSource
	// Installations records which team owns which GitHub App installation, which is
	// the only thing that says whose a delivery, or a repo, is. Nil leaves the claim
	// route answering 501 and every installation unclaimed, so with auth on no
	// github trigger can be bound or fired at all.
	Installations store.GitHubInstallationStore
	// githubClaims overrides the installation-claim verifier (the GitHub-side proof
	// that the caller administers an installation); production leaves it nil and
	// falls back to GitHubApp. (test seam)
	githubClaims installationClaimSource
	// githubInstallURL overrides where GET /api/git/status sends somebody to install
	// or reconfigure the App; production leaves it nil and falls back to GitHubApp,
	// which asks GitHub. (test seam)
	githubInstallURL gitInstallURLSource
	// GitHubWebhookSecret is the shared secret the GitHub App signs its webhook
	// deliveries with (HMAC-SHA256 over the raw body). Empty leaves the
	// POST /api/webhooks/github receiver unmounted (there is nothing to verify
	// against). Set in main from GITHUB_WEBHOOK_SECRET.
	GitHubWebhookSecret string

	// SNSHTTPClient performs the SNS trigger receiver's outbound GETs: confirming a
	// SubscriptionConfirmation (fetching the SubscribeURL) and fetching the message
	// signing certificate. Nil defaults to a bounded http.Client (production); tests
	// inject a fake so signature verification and confirmation run entirely against
	// fixtures, with no live AWS or network. (test seam)
	SNSHTTPClient snsGetter

	// authThrottle throttles /api/auth/login + /api/auth/signup per source IP and
	// (login only) per account. Lazily built on first auth request so the Server
	// zero value stays valid; see authLimit.
	authThrottleOnce sync.Once
	authThrottle     *authLimiter
	// deviceThrottle bounds the two dagweave login routes a CLI calls with no session, per source IP.
	deviceThrottleOnce sync.Once
	deviceThrottle     *keyedLimiter

	// GitHubOIDC verifies GitHub Actions ID tokens; nil takes GitHub's issuer and the default audience.
	GitHubOIDC *GitHubOIDC
	// LokiURL is the log store's base URL, which the setup page's Loki check probes.
	LokiURL        string
	githubOIDCOnce sync.Once
	metricsOnce    sync.Once
	metricsState   *serverMetrics
	// oidcThrottle bounds the unauthenticated token exchange, per source IP.
	oidcThrottleOnce sync.Once
	oidcThrottle     *keyedLimiter

	// mfaThrottle throttles POST /api/auth/login/mfa per pending step-up token, so
	// a 6-digit TOTP cannot be brute-forced across many requests before the token's
	// hard attempt cap kills it. Lazily built; see mfaLimit.
	mfaThrottleOnce sync.Once
	mfaThrottle     *keyedLimiter

	// mfaNotice bounds the "someone is guessing your second factor" mail to one per
	// account per auth.MFAAccountWindow, so an attack that meets the cap over and
	// over for an hour is one email and not one per refusal. Lazily built; see
	// mfaNoticeLimit.
	mfaNoticeOnce sync.Once
	mfaNotice     *keyedLimiter

	// APIUsage counts public-API calls per token, per hour, and persists them, so
	// the token screen can show more than the limiter's one minute of process
	// memory. Nil counts nothing and leaves the history endpoint answering empty,
	// which is every install whose auth store keeps no ledger.
	APIUsage *APIUsageRecorder

	// readFold keeps an open log view from writing a read row on every poll.
	readFold readFold

	// now is the clock for the single sign-on limit on machines; injectable for tests, nil means time.Now.
	now func() time.Time

	// Audit is the append-only audit trail. Nil unless audit
	// logging is configured, and every recordAudit call site is guarded on
	// non-nil, so the default (nil) is a byte-identical no-op: no events written.
	// When set (memory in dev, postgres in production) it captures who did what to
	// which resource.
	Audit store.AuditStore

	// ArtifactTokens records the short-lived capability an artifact URL carries,
	// since the origin those URLs live on sends no session cookie. Nil, the
	// default, leaves the mint route unmounted and every artifact a download link.
	ArtifactTokens store.ArtifactTokenStore
	// ArtifactOrigin is the scheme+host artifact bytes are served from, from
	// ARTIFACT_ORIGIN, and it must be a registrable domain of its own and not
	// a subdomain of the app's. Empty leaves the mint route unmounted: a
	// capability URL with nowhere safe to point is worse than no viewer.
	ArtifactOrigin string
	// ArtifactBytes fetches one object's bytes for the render path. Nil, the
	// default, leaves the redeem route unmounted, so a capability minted by an
	// install without it resolves to nothing.
	ArtifactBytes ArtifactSource

	// ArtifactLinks signs a fresh download link for the run detail's Renew control. Nil leaves the route unmounted.
	ArtifactLinks ArtifactLinkSource

	// RunUploadSecret signs the handle POST /api/workflows/{id}/inputs hands back
	// for a file put straight into the cluster's object store, from
	// RUN_UPLOAD_SECRET. Empty leaves that route unmounted and every attached file
	// on the 512 KiB inline path. It has to be the same value on
	// every replica: a handle minted by one is presented to whichever the load
	// balancer picks next.
	RunUploadSecret string

	// Directory reads a team's Google groups. Nil leaves the group sync off, which is the default and the self-host case.
	Directory auth.GroupDirectory
}

// Handler builds the routed, CORS-wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	// CSRF enforcement runs only when auth is enabled, so the auth-off default is
	// unchanged. cors stays outermost so preflight (OPTIONS) is answered before
	// the CSRF check ever sees the request.
	var h http.Handler = s.browserMux()
	if s.Auth != nil {
		h = s.csrf(h)
	}
	return s.cors(gzipJSON(h))
}

// browserMux is every route behind the session and CSRF gates, separate from
// the wrappers above so a test can read what was registered and drive each one
// holding nothing.
func (s *Server) browserMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/node-types", s.nodeTypes)
	mux.HandleFunc("GET /api/ir-schema", s.irSchema)
	mux.HandleFunc("GET /api/schedule-preview", s.schedulePreview)
	mux.HandleFunc("POST /api/compile", boundPublicCompute(s.compile))
	mux.HandleFunc("POST /api/decompile", boundPublicCompute(s.decompile))
	mux.HandleFunc("POST /api/expressions/check", boundPublicCompute(s.checkExpression))
	mux.HandleFunc("GET /api/expressions/vocabulary", s.expressionWords)
	mux.HandleFunc("GET /api/examples", s.listExamples)
	mux.HandleFunc("GET /api/blueprints", s.listBlueprints)
	mux.HandleFunc("GET /api/catalog", s.listCatalog)
	mux.HandleFunc("GET /api/config", s.config)
	mux.HandleFunc("GET "+versionPath, s.version)

	// When auth is disabled, protect is the identity wrapper: workflow routes are
	// registered exactly as before and no auth routes exist. When enabled, the
	// auth routes are added (themselves public) and workflow CRUD is gated.
	protect := func(h http.HandlerFunc) http.HandlerFunc { return h }
	if s.Auth != nil {
		if !s.Auth.SignupClosed {
			mux.HandleFunc("POST /api/auth/signup", s.signup)
		}
		mux.HandleFunc("POST /api/auth/login", s.login)
		mux.HandleFunc("POST /api/auth/logout", s.logout)
		mux.HandleFunc("GET /api/auth/me", s.me)
		mux.HandleFunc("POST /api/auth/discover", s.discoverLoginMethod)
		if _, ok := s.Auth.Store.(auth.VerificationStore); ok {
			mux.HandleFunc("POST /api/auth/password", s.requireAuth(s.requireNotImpersonating(s.changePassword)))
		}
		if s.Auth.GitHub != nil {
			mux.HandleFunc("GET /api/auth/github", s.oauthLogin(auth.ProviderGitHub))
		}
		// The App's install comes back here too, so a box with the App and no GitHub sign-in still needs it.
		if s.Auth.GitHub != nil || s.installationClaims() != nil {
			mux.HandleFunc("GET /api/auth/github/callback", s.oauthCallback(auth.ProviderGitHub))
		}
		if s.Auth.Google != nil {
			mux.HandleFunc("GET /api/auth/google", s.oauthLogin(auth.ProviderGoogle))
			mux.HandleFunc("GET /api/auth/google/callback", s.oauthCallback(auth.ProviderGoogle))
		}
		// Mounted whenever a client could appear later, so setting one up in the app needs no restart.
		if s.Auth.oidcFromEnv() || s.Auth.oidc() != nil || s.Auth.InstanceOIDC != nil {
			mux.HandleFunc("GET /api/auth/oidc", s.oauthLogin(auth.ProviderOIDC))
			mux.HandleFunc("GET /api/auth/oidc/callback", s.oauthCallback(auth.ProviderOIDC))
		}
		if s.Auth.samlWanted() {
			mux.HandleFunc("GET /api/auth/saml", s.oauthLogin(auth.ProviderSAML))
			mux.HandleFunc("POST /api/auth/saml/acs", s.samlACS)
			mux.HandleFunc("GET /api/auth/saml/callback", s.oauthCallback(auth.ProviderSAML))
			mux.HandleFunc("GET /api/auth/saml/metadata", s.samlMetadata)
		}
		// Email verification + password reset. Both share the
		// token store + mailer, which are only wired when EMAIL_VERIFICATION_ENABLED
		// is on, so all these routes mount together under that flag; off leaves them
		// unregistered (byte-identical to today). resend is authed (requireAuth) so
		// only the signed-in unverified user can trigger it.
		if s.verificationOn() {
			mux.HandleFunc("GET /api/auth/verify", s.verifyEmail)
			mux.HandleFunc("POST /api/auth/verify", s.verifyEmail)
			mux.HandleFunc("POST /api/auth/verify/resend", s.requireAuth(s.resendVerification))
			mux.HandleFunc("POST /api/auth/verify/resend-request", s.requireNotImpersonating(s.verificationResendRequest))
			mux.HandleFunc("POST /api/auth/password/reset-request", s.requireNotImpersonating(s.passwordResetRequest))
			mux.HandleFunc("POST /api/auth/password/reset", s.requireNotImpersonating(s.passwordResetConfirm))
		}
		// App-based MFA. Mounted only when MFA_ENABLED is on,
		// so off leaves them unregistered (byte-identical to today). enroll/confirm/
		// disable are authed (a signed-in user manages their own factor); login/mfa is
		// public because it completes a login: its authority is the pending step-up
		// token, not a session. v1 covers the password login path only.
		if s.mfaOn() {
			mux.HandleFunc("POST /api/auth/mfa/totp/enroll", s.requireAuth(s.requireNotImpersonating(s.enrollTOTP)))
			mux.HandleFunc("POST /api/auth/mfa/totp/confirm", s.requireAuth(s.requireNotImpersonating(s.confirmTOTP)))
			mux.HandleFunc("POST /api/auth/mfa/disable", s.requireAuth(s.requireNotImpersonating(s.disableMFA)))
			mux.HandleFunc("POST /api/auth/login/mfa", s.loginMFA)
			// Passkeys / WebAuthn, a second factor reusing the
			// step-up flow. Mounted only when an RP is configured (webauthnOn); with
			// MFA on but no RP config these stay unregistered and answer 404 (main warns), and
			// the handlers themselves re-check webauthnOn as a belt-and-braces guard.
			// register/list/remove are authed (managing your own factor); the login
			// begin/finish are public because they complete a login, keyed on the
			// pending-MFA token like /api/auth/login/mfa.
			if s.webauthnOn() {
				mux.HandleFunc("POST /api/auth/mfa/webauthn/register/begin", s.requireAuth(s.requireNotImpersonating(s.webauthnRegisterBegin)))
				mux.HandleFunc("POST /api/auth/mfa/webauthn/register/finish", s.requireAuth(s.requireNotImpersonating(s.webauthnRegisterFinish)))
				mux.HandleFunc("GET /api/auth/mfa/webauthn/credentials", s.requireAuth(s.webauthnListCredentials))
				mux.HandleFunc("DELETE /api/auth/mfa/webauthn/credentials/{credId}", s.requireAuth(s.requireNotImpersonating(s.webauthnDeleteCredential)))
				mux.HandleFunc("POST /api/auth/login/mfa/webauthn/begin", s.webauthnLoginBegin)
				mux.HandleFunc("POST /api/auth/login/mfa/webauthn/finish", s.webauthnLoginFinish)
			}
		}
		protect = s.requireAuth
		// The browser half of dagweave login. The CLI's half is on outerMux, since it holds no session.
		mux.HandleFunc("GET /api/device", s.requireAuth(s.lookupDeviceLogin))
		mux.HandleFunc("POST /api/device/approve", s.requireAuth(s.requireNotImpersonating(s.approveDeviceLogin)))
		mux.HandleFunc("POST /api/device/deny", s.requireAuth(s.requireNotImpersonating(s.denyDeviceLogin)))
	}

	mux.HandleFunc("GET /api/templates", protect(s.listTemplates))
	mux.HandleFunc("POST /api/templates/publish", protect(s.publishTemplate))
	mux.HandleFunc("GET /api/templates/{name}", protect(s.getTemplate))
	mux.HandleFunc("PUT /api/templates/{name}/vetted", protect(s.vetTemplate))
	mux.HandleFunc("PUT /api/templates/{name}/published", protect(s.setPublished))
	// Marketplace browse + install, both scoped in the handler.
	mux.HandleFunc("GET /api/marketplace/listings", protect(s.marketplaceListings))
	mux.HandleFunc("GET /api/marketplace/listings/{name}", protect(s.marketplaceListing))
	mux.HandleFunc("POST /api/marketplace/install", protect(s.marketplaceInstall))
	mux.HandleFunc("GET /api/workflows", protect(s.listWorkflows))
	mux.HandleFunc("POST /api/workflows", protect(s.createWorkflow))
	mux.HandleFunc("POST /api/import/bulk", protect(s.importBulk))
	mux.HandleFunc("GET /api/workflows/{id}", protect(s.getWorkflow))
	mux.HandleFunc("PUT /api/workflows/{id}", protect(s.updateWorkflow))
	mux.HandleFunc("PUT /api/workflows/{id}/labels", protect(s.setWorkflowLabels))
	mux.HandleFunc("DELETE /api/workflows/{id}", protect(s.deleteWorkflow))
	mux.HandleFunc("POST /api/workflows/{id}/duplicate", protect(s.duplicateWorkflow))
	mux.HandleFunc("POST /api/workflows/{id}/upgrade", protect(s.upgradeWorkflow))
	mux.HandleFunc("POST /api/workflows/{id}/resources", protect(s.rightsizeWorkflow))
	// publish reaches authorize only on the GitHub App branch, so the impersonation block stays explicit here.
	mux.HandleFunc("POST /api/workflows/{id}/publish", protect(s.requireNotImpersonating(s.publish)))
	// A workflow whose source is a file in Git.
	mux.HandleFunc("GET /api/workflows/{id}/git", protect(s.getWorkflowGitLink))
	mux.HandleFunc("POST /api/workflows/{id}/git/sync", protect(s.syncWorkflowGitLink))
	mux.HandleFunc("GET /api/workflows/{id}/git/file", protect(s.getWorkflowGitFile))
	mux.HandleFunc("PUT /api/workflows/{id}/git", protect(s.requireNotImpersonating(s.linkWorkflow)))
	mux.HandleFunc("DELETE /api/workflows/{id}/git", protect(s.requireNotImpersonating(s.unlinkWorkflow)))
	mux.HandleFunc("POST /api/git/link", protect(s.requireNotImpersonating(s.linkFolder)))

	// What the team has sent to the log ledger, owner-scoped and free to ask for like /api/tokens/usage.
	mux.HandleFunc("GET /api/usage", protect(s.logUsage))

	// Try it runs code somebody typed, so it wants a session.
	mux.HandleFunc("POST /api/expressions/evaluate", protect(boundPublicCompute(s.evaluateExpression)))

	// Audit trail read + export. Mounted only when auditing
	// is on and auth is on: it must require a session so an unauthenticated caller
	// can never read the systemic/global-scoped events (failed logins, etc.).
	// Team-scoped by ownerID inside the handler.
	if s.Audit != nil && s.Auth != nil {
		mux.HandleFunc("GET /api/audit", s.requireAuth(s.listAudit))
		mux.HandleFunc("GET /api/audit/actions", s.requireAuth(s.listAuditActions))
	}

	// Superadmin cross-team stats dashboard. Mounted only
	// when auth is on, and gated by requireSuperadmin, which returns a bare 404 to
	// anyone who is not a configured ADMIN_EMAILS superadmin, so the route's existence
	// is never revealed. With ADMIN_EMAILS unset nobody qualifies, so it always 404s.
	if s.Auth != nil {
		mux.HandleFunc("GET /api/admin/stats", s.requireSuperadmin(s.adminStats))
		// The setup page. An instance admin is a superadmin or the seeded first account.
		if s.Auth.InstanceOIDC != nil {
			mux.HandleFunc("GET /api/admin/setup", s.requireInstanceAdmin(s.getSetup))
			mux.HandleFunc("GET /api/admin/setup/checks", s.requireInstanceAdmin(s.getSetupChecks))
			mux.HandleFunc("POST /api/admin/setup/oidc/discover", s.requireInstanceAdmin(s.setupDiscover))
			mux.HandleFunc("PUT /api/admin/setup/oidc", s.requireInstanceAdmin(s.requireNotImpersonating(s.putSetupOIDC)))
			mux.HandleFunc("GET /api/admin/setup/oidc/test", s.requireInstanceAdmin(s.requireNotImpersonating(s.startSetupTest)))
			mux.HandleFunc("PUT /api/admin/setup/oidc/enforced", s.requireInstanceAdmin(s.requireNotImpersonating(s.putSetupEnforced)))
		}
		// What a scheduled agent reads to find the updates that stopped landing.
		mux.HandleFunc("GET /api/admin/health/updates", s.requireSuperadmin(s.adminUpdateHealth))
		mux.HandleFunc("POST /api/admin/health/updates/refresh", s.requireSuperadmin(s.adminUpdateRefresh))
		mux.HandleFunc("GET /api/admin/health/connectors", s.requireSuperadmin(s.adminConnectorHealth))
		mux.HandleFunc("POST /api/admin/health/connectors/test-alert", s.requireSuperadmin(s.adminConnectorTestAlert))
		// Mounted with auth, so a box that cannot send the link says why instead of 404ing like a lost session.
		mux.HandleFunc("POST /api/admin/accounts", s.requireSuperadmin(s.adminLetIn))
		// Superadmin user impersonation. start is gated by
		// requireSuperadmin (only a configured admin may begin one) and demands a fresh
		// MFA step-up inside the handler. stop is gated by requireAuth (not
		// requireSuperadmin, because the effective user during impersonation is the non-admin
		// target, which would 404) and self-validates the impersonation, restoring the
		// admin's own session.
		mux.HandleFunc("POST /api/admin/impersonate", s.requireSuperadmin(s.startImpersonation))
		mux.HandleFunc("POST /api/admin/impersonate/stop", s.requireAuth(s.stopImpersonation))
		// Its own begin/finish pair, not a branch in start.
		if s.webauthnOn() {
			mux.HandleFunc("POST /api/admin/impersonate/passkey/begin", s.requireSuperadmin(s.impersonatePasskeyBegin))
			mux.HandleFunc("POST /api/admin/impersonate/passkey/finish", s.requireSuperadmin(s.impersonatePasskeyFinish))
		}
		if _, ok := s.teamStore(); ok {
			mux.HandleFunc("GET /api/admin/teams", s.requireSuperadmin(s.adminFindTeams))
			mux.HandleFunc("GET /api/admin/teams/{id}", s.requireSuperadmin(s.adminGetTeam))
			mux.HandleFunc("DELETE /api/admin/teams/{id}/sso", s.requireSuperadmin(s.deleteTeamSSOOverride))
			mux.HandleFunc("DELETE /api/admin/organisations/{id}/sso", s.requireSuperadmin(s.deleteOrganisationSSOOverride))
		}
		// The only thing that ends a dispatched run nothing will ever report on again.
		if s.Runs != nil {
			mux.HandleFunc("POST /api/admin/teams/{id}/runs/{runId}/end", s.requireSuperadmin(s.endRunOverride))
		}
	}

	// Team management: create/list teams, member CRUD, and
	// the active-team switcher. Mounts only when auth is on and the store is a
	// TeamStore (both concrete stores are). Each handler is member/role-gated.
	if _, ok := s.teamStore(); ok {
		// The team/member/invite mutations do not flow through authorize(), so each is
		// wrapped in requireNotImpersonating: an impersonator may not create/switch
		// teams, change membership or roles, or manage invites for the victim. Reads
		// (list) stay open.
		mux.HandleFunc("GET /api/teams", s.requireAuth(s.listTeams))
		mux.HandleFunc("POST /api/teams", s.requireAuth(s.requireNotImpersonating(s.createTeam)))
		mux.HandleFunc("POST /api/teams/switch", s.requireAuth(s.requireNotImpersonating(s.switchTeam)))
		mux.HandleFunc("PATCH /api/teams/{id}", s.requireAuth(s.requireNotImpersonating(s.renameTeam)))
		mux.HandleFunc("GET /api/removal-notices", s.requireAuth(s.listRemovalNotices))
		mux.HandleFunc("DELETE /api/removal-notices/{id}", s.requireAuth(s.requireNotImpersonating(s.dismissRemovalNotice)))
		mux.HandleFunc("GET /api/teams/{id}/members", s.requireAuth(s.listMembers))
		mux.HandleFunc("POST /api/teams/{id}/members", s.requireAuth(s.requireNotImpersonating(s.addMember)))
		mux.HandleFunc("PATCH /api/teams/{id}/members/{userId}", s.requireAuth(s.requireNotImpersonating(s.updateMemberRole)))
		mux.HandleFunc("GET /api/teams/{id}/members/{userId}/removal", s.requireAuth(s.getMemberRemoval))
		mux.HandleFunc("DELETE /api/teams/{id}/members/{userId}", s.requireAuth(s.requireNotImpersonating(s.removeMember)))
		mux.HandleFunc("GET /api/teams/{id}/waiting-permissions", s.requireAuth(s.listWaitingPermissions))
		mux.HandleFunc("POST /api/teams/{id}/waiting-permissions/hand-over", s.requireAuth(s.requireNotImpersonating(s.handOverWaitingPermission)))
		if _, ok := s.groupStore(); ok {
			mux.HandleFunc("GET /api/teams/{id}/groups", s.requireAuth(s.listGroups))
			mux.HandleFunc("POST /api/teams/{id}/groups", s.requireAuth(s.requireNotImpersonating(s.createGroup)))
			mux.HandleFunc("PATCH /api/teams/{id}/groups/{groupId}", s.requireAuth(s.requireNotImpersonating(s.updateGroup)))
			mux.HandleFunc("DELETE /api/teams/{id}/groups/{groupId}", s.requireAuth(s.requireNotImpersonating(s.deleteGroup)))
			mux.HandleFunc("GET /api/teams/{id}/groups/{groupId}/access", s.requireAuth(s.getGroupAccess))
			mux.HandleFunc("GET /api/teams/{id}/groups/{groupId}/members", s.requireAuth(s.listGroupMembers))
			mux.HandleFunc("POST /api/teams/{id}/groups/{groupId}/members", s.requireAuth(s.requireNotImpersonating(s.addGroupMember)))
			mux.HandleFunc("DELETE /api/teams/{id}/groups/{groupId}/members/{userId}", s.requireAuth(s.requireNotImpersonating(s.removeGroupMember)))
			if _, ok := s.inviteStore(); ok {
				mux.HandleFunc("DELETE /api/teams/{id}/groups/{groupId}/invites/{inviteId}", s.requireAuth(s.requireNotImpersonating(s.removeGroupInvite)))
			}
		}
		// Run-failure notification settings (backlog item 6 fast-follow). Owner/admin
		// gated inside the handlers. Reads stay open of impersonation; the write is
		// wrapped so an impersonator cannot change the victim's alert routing.
		if s.ssoRoutesOn() {
			mux.HandleFunc("GET /api/teams/{id}/sso", s.requireAuth(s.getSSOConnection))
			mux.HandleFunc("PUT /api/teams/{id}/sso", s.requireAuth(s.requireNotImpersonating(s.putSSOConnection)))
			mux.HandleFunc("PUT /api/teams/{id}/sso/enforced", s.requireAuth(s.requireNotImpersonating(s.putSSOEnforced)))
			mux.HandleFunc("PUT /api/teams/{id}/sso/machine-sign-in", s.requireAuth(s.requireNotImpersonating(s.putSSOMachineSignIn)))
			mux.HandleFunc("DELETE /api/teams/{id}/sso", s.requireAuth(s.requireNotImpersonating(s.deleteSSOConnection)))
			mux.HandleFunc("GET /api/teams/{id}/sso/verify", s.requireAuth(s.requireNotImpersonating(s.startSSOVerify)))
			mux.HandleFunc("GET /api/auth/sso/verify/callback", s.requireAuth(s.requireNotImpersonating(s.finishSSOVerify)))
			mux.HandleFunc("GET /api/auth/oidc/verify/callback", s.requireAuth(s.requireNotImpersonating(s.finishSSOVerify)))
			mux.HandleFunc("GET /api/auth/saml/verify/callback", s.requireAuth(s.requireNotImpersonating(s.finishSSOVerify)))
			mux.HandleFunc("GET /api/auth/github/callback/verify", s.requireAuth(s.requireNotImpersonating(s.finishSSOVerify)))
		}
		if _, ok := s.orgStore(); ok {
			mux.HandleFunc("GET /api/organisation", s.requireAuth(s.getOrganisation))
			mux.HandleFunc("POST /api/organisation", s.requireAuth(s.requireNotImpersonating(s.createOrganisation)))
			mux.HandleFunc("DELETE /api/organisation", s.requireAuth(s.requireNotImpersonating(s.leaveOrganisation)))
			mux.HandleFunc("POST /api/organisation/invites", s.requireAuth(s.requireNotImpersonating(s.inviteTeam)))
			mux.HandleFunc("POST /api/organisation/accept", s.requireAuth(s.requireNotImpersonating(s.acceptOrganisation)))
			if s.ssoRoutesOn() {
				mux.HandleFunc("GET /api/organisation/sso", s.requireAuth(s.getOrganisationSSO))
				mux.HandleFunc("PUT /api/organisation/sso", s.requireAuth(s.requireNotImpersonating(s.putOrganisationSSO)))
				mux.HandleFunc("PUT /api/organisation/sso/enforced", s.requireAuth(s.requireNotImpersonating(s.putOrganisationSSOEnforced)))
				mux.HandleFunc("PUT /api/organisation/sso/machine-sign-in", s.requireAuth(s.requireNotImpersonating(s.putOrganisationSSOMachineSignIn)))
				mux.HandleFunc("DELETE /api/organisation/sso", s.requireAuth(s.requireNotImpersonating(s.deleteOrganisationSSO)))
				mux.HandleFunc("GET /api/organisation/sso/verify", s.requireAuth(s.requireNotImpersonating(s.startOrganisationSSOVerify)))
			}
		}
		mux.HandleFunc("GET /api/teams/{id}/notifications", s.requireAuth(s.getNotificationSettings))
		mux.HandleFunc("PUT /api/teams/{id}/notifications", s.requireAuth(s.requireNotImpersonating(s.updateNotificationSettings)))
		mux.HandleFunc("GET /api/teams/{id}/notifications/summary", s.requireAuth(s.getNotificationSummary))
		// The caller's own mute, for every role: neither route takes a user id.
		mux.HandleFunc("GET /api/teams/{id}/notifications/mute", s.requireAuth(s.getAlertMute))
		mux.HandleFunc("PUT /api/teams/{id}/notifications/mute", s.requireAuth(s.requireNotImpersonating(s.putAlertMute)))
		// Invites: invite a not-yet-member by email, list/revoke
		// pending invites, and accept a link.
		if _, ok := s.inviteStore(); ok {
			mux.HandleFunc("POST /api/teams/{id}/invites", s.requireAuth(s.requireNotImpersonating(s.createInvite)))
			mux.HandleFunc("GET /api/teams/{id}/invites", s.requireAuth(s.listInvites))
			mux.HandleFunc("DELETE /api/teams/{id}/invites/{inviteId}", s.requireAuth(s.requireNotImpersonating(s.revokeInvite)))
			mux.HandleFunc("POST /api/teams/{id}/invites/{inviteId}/resend", s.requireAuth(s.requireNotImpersonating(s.resendInvite)))
			mux.HandleFunc("POST /api/invites/accept", s.requireAuth(s.requireNotImpersonating(s.acceptInvite)))
			// Before any session, which is who needs it: the invited address may have no account yet.
			mux.HandleFunc("POST /api/invites/signup", s.requireNotImpersonating(s.inviteSignup))
			mux.HandleFunc("POST /api/invites/lookup", s.requireNotImpersonating(s.lookupInvite))
		}
	}

	// Fine-grained resource grants: share a single workflow,
	// connector, or template with a teammate as viewer/editor. Mounts only when the
	// RBAC seam is on (Authz != nil); each handler requires write on the object
	// inside grantTarget, so RBAC off leaves the
	// share surface unmounted (byte-identical to today).
	if s.Authz != nil && s.Auth != nil {
		// A {objType} wildcard here collides with GET /api/v1/runs/{id} and ServeMux panics rather than pick one.
		for objType := range grantableTypes {
			typed := func(h http.HandlerFunc) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					r.SetPathValue("objType", objType)
					h(w, r)
				}
			}
			mux.HandleFunc("GET /api/"+objType+"/{id}/grants", s.requireAuth(typed(s.listGrants)))
			mux.HandleFunc("POST /api/"+objType+"/{id}/grants", s.requireAuth(typed(s.createGrant)))
			mux.HandleFunc("DELETE /api/"+objType+"/{id}/grants/{userId}", s.requireAuth(typed(s.revokeGrant)))
			mux.HandleFunc("DELETE /api/"+objType+"/{id}/grants/groups/{groupId}", s.requireAuth(typed(s.revokeGroupGrant)))
		}
	}

	// The run-identity builder.
	// Nothing here reaches a cluster: an approved spec is a reviewed intention that
	// the dispatch path later asks the connector to build.
	if s.Authz != nil && s.Auth != nil && s.SASpecs != nil {
		mux.HandleFunc("GET /api/sa-specs", s.requireAuth(s.listSASpecs))
		mux.HandleFunc("POST /api/sa-specs", s.requireAuth(s.requireNotImpersonating(s.createSASpec)))
		mux.HandleFunc("GET /api/sa-specs/{specId}", s.requireAuth(s.getSASpec))
		mux.HandleFunc("PUT /api/sa-specs/{specId}", s.requireAuth(s.requireNotImpersonating(s.updateSASpec)))
		mux.HandleFunc("DELETE /api/sa-specs/{specId}", s.requireAuth(s.requireNotImpersonating(s.deleteSASpec)))
		mux.HandleFunc("POST /api/sa-specs/{specId}/submit", s.requireAuth(s.requireNotImpersonating(s.submitSASpec)))
		mux.HandleFunc("POST /api/sa-specs/{specId}/approve", s.requireAuth(s.requireNotImpersonating(s.approveSASpec)))
		mux.HandleFunc("POST /api/sa-specs/{specId}/reject", s.requireAuth(s.requireNotImpersonating(s.rejectSASpec)))
		mux.HandleFunc("POST /api/sa-specs/{specId}/revoke", s.requireAuth(s.requireNotImpersonating(s.revokeSASpec)))
		mux.HandleFunc("POST /api/sa-specs/{specId}/fork", s.requireAuth(s.requireNotImpersonating(s.forkSASpec)))
		mux.HandleFunc("GET /api/sa-approval", s.requireAuth(s.getSAApproval))
		mux.HandleFunc("PUT /api/sa-approval", s.requireAuth(s.requireNotImpersonating(s.setSAApproval)))
		mux.HandleFunc("GET /api/run-identity-templates", s.requireAuth(s.listRunIdentityTemplates))
	}

	// Only the admin surface is here; the check itself is in dispatchRun, which cron and webhook fires reach without a route.
	if s.Authz != nil && s.Auth != nil && s.DispatchScopes != nil {
		mux.HandleFunc("GET /api/dispatch-scopes", s.requireAuth(s.listDispatchScopes))
		mux.HandleFunc("POST /api/dispatch-scopes/grants", s.requireAuth(s.requireNotImpersonating(s.grantDispatchScope)))
		mux.HandleFunc("DELETE /api/dispatch-scopes/{scopeId}/grants/{userId}", s.requireAuth(s.requireNotImpersonating(s.revokeDispatchScope)))
		mux.HandleFunc("DELETE /api/dispatch-scopes/{scopeId}/grants/groups/{groupId}", s.requireAuth(s.requireNotImpersonating(s.revokeDispatchScope)))
		mux.HandleFunc("DELETE /api/dispatch-scopes/{scopeId}/grants/roles/{role}", s.requireAuth(s.requireNotImpersonating(s.revokeDispatchScope)))
		mux.HandleFunc("DELETE /api/dispatch-scopes/{scopeId}", s.requireAuth(s.requireNotImpersonating(s.deleteDispatchScope)))
		mux.HandleFunc("GET /api/dispatch-scoping", s.requireAuth(s.getDispatchScoping))
		mux.HandleFunc("PUT /api/dispatch-scoping", s.requireAuth(s.requireNotImpersonating(s.setDispatchScoping)))
		// A namespace dagweave owns is a scope with a lifecycle, so it hangs off the scope it belongs to.
		mux.HandleFunc("POST /api/dispatch-scopes/ephemeral", s.requireAuth(s.requireNotImpersonating(s.createEphemeralScope)))
		mux.HandleFunc("DELETE /api/dispatch-scopes/{scopeId}/ephemeral", s.requireAuth(s.requireNotImpersonating(s.deleteEphemeralScope)))
	}

	// Repo enumeration for the Publish dropdown.
	// Always mounted: with the GitHub App unconfigured it returns an empty array
	// (never 404/500), and with RBAC off it returns the full App-accessible list.
	mux.HandleFunc("GET /api/git/repos", protect(s.listGitRepos))
	// Git-integration status for the settings modal: whether the dagweave GitHub
	// App is configured on this server. Inert-safe: false when unconfigured.
	mux.HandleFunc("GET /api/git/status", protect(s.gitStatus))
	// Until a team claims an installation its repos are nobody's and its deliveries fire nothing.
	mux.HandleFunc("POST /api/git/installations/claim", protect(s.requireNotImpersonating(s.claimInstallation)))
	mux.HandleFunc("DELETE /api/git/installations/{id}", protect(s.requireNotImpersonating(s.releaseInstallation)))
	// Import every Argo manifest from a GitHub repo:
	// mints the repo install token, decompiles the repo's YAML, and creates each
	// through the shared gated create path. Inert-safe: a clean 400 when the App
	// is unconfigured, never a 500.
	// git/import creates workflows via the shared create path but its own authorize()
	// gate is only repo:read (a read verb), so the impersonation read-mostly gate
	// would let it through; block it explicitly.
	mux.HandleFunc("POST /api/git/import", protect(s.requireNotImpersonating(s.gitImport)))

	// Connector registration surface (D1a): session-authed and owner-scoped exactly
	// like workflows. Only mounted when a connector store is configured.
	if s.Connectors != nil {
		mux.HandleFunc("POST /api/connectors", protect(s.createConnector))
		mux.HandleFunc("GET /api/connectors", protect(s.listConnectors))
		mux.HandleFunc("DELETE /api/connectors/{id}", protect(s.deleteConnector))
		mux.HandleFunc("GET /api/machines", protect(s.listMachines))
		mux.HandleFunc("DELETE /api/machines/{id}", protect(s.requireNotImpersonating(s.deleteMachine)))

		// Data-source registry. Owner-scoped like
		// the connector it binds to. create/delete
		// are operator mutations, so they carry the requireNotImpersonating guard the
		// cluster-import mutation carries; list is the author's picker (read).
		if s.Sources != nil {
			mux.HandleFunc("POST /api/sources", protect(s.requireNotImpersonating(s.createSource)))
			mux.HandleFunc("GET /api/sources", protect(s.listSources))
			mux.HandleFunc("DELETE /api/sources/{id}", protect(s.requireNotImpersonating(s.deleteSource)))
		}
	}

	// Run dispatch + status surface (D1b): dispatch a stored workflow to a
	// connector and read back run status. Mounted only when the run store and the
	// command dispatcher are configured (both set together in main).
	if s.Runs != nil && s.Dispatcher != nil {
		mux.HandleFunc("POST /api/workflows/{id}/run", protect(s.idempotentWhenKeyed(s.runWorkflow)))

		// No secret to sign a handle with leaves this unmounted and the inline path.
		if s.RunUploadSecret != "" {
			mux.HandleFunc("POST /api/workflows/{id}/inputs", protect(s.uploadRunInput))
		} else {
			// Logged so the omission is visible, for the reason the artifact mount below gives about
			// itself: a route that silently does not exist is a long debugging session.
			// The cost is concrete, so it names the numbers.
			log.Print(errRunUploadUnsigned)
		}

		// What the run picker ranks, unavailable clusters and their reasons included.
		mux.HandleFunc("GET /api/workflows/{id}/clusters", protect(s.listRunClusters))

		mux.HandleFunc("GET /api/runs", protect(s.listRuns))

		// More specific than /api/runs/{id}, so ServeMux never reads "adopted" as an id.
		mux.HandleFunc("GET /api/runs/adopted", protect(s.listAdoptedRuns))
		mux.HandleFunc("POST /api/runs/archived/sync", protect(s.syncArchive))
		mux.HandleFunc("GET /api/runs/{id}", protect(s.getRun))

		// Re-run a past run: re-dispatch the same workflow with
		// the run's own connector/namespace/params so a fixed failure can be retried
		// from the run view. A POST, so it never collides with GET /api/runs/{id}.
		mux.HandleFunc("POST /api/runs/{id}/rerun", protect(s.rerunRun))

		// Give up on a run still waiting in the queue; a dispatched one is its cluster's business.
		mux.HandleFunc("POST /api/runs/{id}/cancel", protect(s.cancelRun))
		mux.HandleFunc("POST /api/runs/{id}/stop", protect(s.stopRun))
		mux.HandleFunc("POST /api/runs/{id}/terminate", protect(s.terminateRun))
		mux.HandleFunc("POST /api/runs/{id}/suspend", protect(s.suspendRun))
		mux.HandleFunc("POST /api/runs/{id}/retry", protect(s.retryRun))
		mux.HandleFunc("POST /api/runs/{id}/nodes/{nodeId}/retry", protect(s.retryRunNode))
		mux.HandleFunc("GET /api/runs/{id}/nodes/{nodeId}/events", protect(s.getNodeEvents))
		mux.HandleFunc("GET /api/runs/{id}/tree", protect(s.runTree))
		mux.HandleFunc("POST /api/runs/{id}/resume", protect(s.resumeRun))
		mux.HandleFunc("POST /api/runs/{id}/end", protect(s.endOwnRun))
		mux.HandleFunc("POST /api/runs/{id}/share", protect(s.shareRun))
		mux.HandleFunc("DELETE /api/runs/{id}/share", protect(s.unshareRun))

		// Single owner-scoped log-fetch endpoint the UI always calls, regardless of
		// backend (design section 6). ArtifactLogSource (pointer) by default; a
		// LokiLogSource takes over when LOKI_URL is set. More specific than
		// /api/runs/{id}, so Go's ServeMux prefers it for the logs path.
		mux.HandleFunc("GET /api/runs/{id}/nodes/{nodeId}/logs", protect(s.sessionLogRead(s.getNodeLogs)))
		mux.HandleFunc("GET /api/runs/{id}/nodes/{nodeId}/log-range", protect(s.sessionLogRead(s.getNodeLogRange)))

		// Execution-UX surface: per-workflow history + metrics.
		mux.HandleFunc("GET /api/workflows/{id}/runs", protect(s.listWorkflowRuns))
		mux.HandleFunc("GET /api/workflows/{id}/metrics", protect(s.workflowMetrics))

		// Owner-scoped aggregate metrics across all the caller's workflows, backing
		// the global Executions summary. Same RunMetrics shape + authz as
		// the per-workflow metrics route.
		mux.HandleFunc("GET /api/metrics", protect(s.metrics))

		// A row per workflow: one blend across unlike workflows describes neither.
		mux.HandleFunc("GET /api/metrics/workflows", protect(s.workflowsHealth))

		// Slowest and flaky steps, failure clusters, p95 regressions and the runs-by-steps grid.
		mux.HandleFunc("GET /api/analysis", protect(s.analysis))

		// What changed since the last successful run of the same workflow.
		mux.HandleFunc("GET /api/runs/{id}/diff", protect(s.runDiffHandler))

		// A new download link for an artifact whose signed one has run out; the connector signs it, so it needs no artifact origin.
		if s.ArtifactLinks != nil {
			mux.HandleFunc("POST /api/runs/{id}/artifacts/link", protect(s.requireNotImpersonating(s.renewArtifactLink)))
		}

		// The authority an artifact URL carries, minted behind the same run-read gates as everything above; unmounted until the artifact domain exists.
		// requireNotImpersonating because a capability is not a read: it needs no session, leaves our origin, and outlives the impersonation that asked for it.
		if s.ArtifactTokens != nil && s.ArtifactOrigin != "" {
			if s.artifactOriginUsable() {
				mux.HandleFunc("POST /api/runs/{id}/artifacts/token", protect(s.requireNotImpersonating(s.mintArtifactToken)))
			} else {
				log.Print(errArtifactOriginAllowlisted)
			}
		}

		// Cluster import (efh Path 3 / w5s north-star): enumerate + import existing
		// Argo definitions from a live cluster through the owning connector's channel.
		// Needs the connector store for the ownership gate.
		if s.Connectors != nil {
			mux.HandleFunc("POST /api/cluster/list", protect(s.clusterList))
			// cluster/import creates workflows but authorizes only connector:read (a
			// read verb), so it bypasses the impersonation read-mostly gate, so it is blocked.
			mux.HandleFunc("POST /api/cluster/import", protect(s.requireNotImpersonating(s.clusterImport)))

			// The live Argo objects on a served target: list, read, edit, delete, and
			// suspend or resume a CronWorkflow. Reads need connector:read; edit and
			// suspend need connector:write and delete needs connector:delete.
			mux.HandleFunc("POST /api/cluster/resources", protect(s.listLiveResources))
			mux.HandleFunc("POST /api/cluster/resources/get", protect(s.getLiveResource))
			mux.HandleFunc("PUT /api/cluster/resources", protect(s.updateLiveResource))
			mux.HandleFunc("DELETE /api/cluster/resources", protect(s.deleteLiveResource))
			mux.HandleFunc("POST /api/cluster/resources/suspend", protect(s.suspendLiveResource))
			// Put a catalogue item's WorkflowTemplate on a served target, as an edit would.
			mux.HandleFunc("POST /api/catalog/{id}/install", protect(s.installCatalogItem))

			// Deploy a saved CronWorkflow document to a connector-served cluster:
			// apply its backing WorkflowTemplates then ApplyCronWorkflow the schedule.
			// Needs the connector store for the ownership gate.
			mux.HandleFunc("POST /api/workflows/{id}/deploy-schedule", protect(s.deploySchedule))
			if s.Schedules != nil {
				mux.HandleFunc("GET /api/workflows/{id}/deploy-schedule", protect(s.listWorkflowSchedules))
				mux.HandleFunc("DELETE /api/workflows/{id}/deploy-schedule", protect(s.removeSchedule))
			}

			// Source-registry read surface:
			// enumerate a source's items (paged) and fetch one selected item through
			// the owning connector, for the test-run picker. Registered here (not with
			// the source CRUD) because the read path needs the command dispatcher, which
			// this block already guarantees. Owner-scoped and audited in the
			// handlers. Wrapped in requireNotImpersonating: a source read pulls real
			// user data across the perimeter, so an impersonating admin must not be
			// able to read a user's live database rows as them.
			if s.Sources != nil {
				mux.HandleFunc("GET /api/sources/{id}/items", protect(s.requireNotImpersonating(s.listSourceItemsHandler)))
				mux.HandleFunc("GET /api/sources/{id}/items/{itemId}", protect(s.requireNotImpersonating(s.getSourceItemHandler)))
			}

			// A connector's own pod logs, over the channel it already holds; see connector_logs.go.
			mux.HandleFunc("GET /api/connectors/{id}/logs", protect(s.requireNotImpersonating(s.connectorLogsHandler)))
		}

		// Live SSE streaming. Mounted only when the fan-out hub is wired
		// (main sets it alongside the run store). More specific than the plain run
		// and per-workflow-runs routes, so Go's ServeMux prefers these for /events.
		if s.Events != nil {
			mux.HandleFunc("GET /api/runs/{id}/events", protect(s.runEventsStream))
			mux.HandleFunc("GET /api/workflows/{id}/runs/events", protect(s.workflowRunEventsStream))
		}
	}

	// Trigger CRUD + manual fire (session-authed, owner-scoped, CSRF-guarded). The
	// webhook receiver is mounted separately in OuterHandler so it bypasses the
	// browser CSRF/session gates. Mounted only when a trigger store is configured.
	if s.Triggers != nil {
		mux.HandleFunc("GET /api/triggers", protect(s.listTriggers))
		mux.HandleFunc("GET /api/workflows/{id}/triggers", protect(s.listWorkflowTriggers))
		mux.HandleFunc("POST /api/triggers", protect(s.createTrigger))
		mux.HandleFunc("PUT /api/triggers/{id}", protect(s.updateTrigger))
		mux.HandleFunc("DELETE /api/triggers/{id}", protect(s.deleteTrigger))
		mux.HandleFunc("POST /api/triggers/{id}/fire", protect(s.fireTrigger))
	}

	s.mountTokenAPI(mux)

	return mux
}

// nodeTypes serves the palette node types, carrying alongside each one the vN a
// registry export has minted for the caller. Those are WorkflowTemplate
// versions and ride in their own field: they count from 1 per owner and name a
// stored body, while a node's nodeVersion names a node type version, which is the
// only namespace registry.Resolve accepts. The Inspector shows them as the export
// history they are.
//
// A node type's WFT base equals its typeId (the content-hash suffix is stripped
// on compile), so the registry's typeIds are the bases asked for.
//
// The caller is whoever ?mode=registry would mint under, since the palette is
// re-pulled straight after that export: the signed-in user, or GlobalOwner with
// auth off. With auth on and no session there is no owner, so none are answered.
func (s *Server) nodeTypes(w http.ResponseWriter, r *http.Request) {
	types := registry.NodeTypes()
	if s.Templates != nil {
		bases := make([]string, len(types))
		for i := range types {
			bases[i] = types[i].TypeID
		}
		// The route stays open, so a session is read where there is one and never demanded.
		owner, known := s.ownerID(r), true
		if s.Auth != nil {
			u, ok, err := s.currentUser(r)
			// Only the template versions below depend on the caller, and they are best-effort already.
			if err != nil {
				log.Printf("node types: reading the session: %v", err)
			}
			owner, known = u.ID, ok
		}
		if !known {
			writeJSON(w, http.StatusOK, types)
			return
		}
		// One read for the whole registry; the per-type loop asked fifteen times.
		minted, err := s.Templates.ListVersionsForBases(owner, bases)
		if err == nil {
			byBase := make(map[string][]int, len(minted))
			for _, m := range minted {
				byBase[m.Base] = append(byBase[m.Base], m.Version)
			}
			for i := range types {
				types[i].TemplateVersions = byBase[types[i].TypeID]
			}
		}
	}
	writeJSON(w, http.StatusOK, types)
}

// irSchema serves the embedded IR JSON Schema so the Inspector's forms and the
// server's validation share one source of truth (field shape, titles, enums).
func (s *Server) irSchema(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(ir.SchemaJSON())
}

// compile emits the Argo manifest YAML for the posted IR. The ?mode query param
// selects the assembly:
//   - absent / "monolith": single-doc megaworkflow (the default).
//   - "decomposed": Phase A split, one content-hash-named child WFT per distinct
//     leaf body, root referencing them via templateRef.
//   - "registry": Phase B, like decomposed, but each child is resolved through
//     the WorkflowTemplate registry to a vN name with cross-workflow dedup. Only
//     available when a Templates registry is configured; otherwise it falls back
//     to the plain decomposed bundle so callers still get a valid split.
//
// The response shape is the same ({yaml: ...}) for every mode.
func (s *Server) compile(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	mode := r.URL.Query().Get("mode")
	decompose := mode == "decomposed" || mode == "registry"
	bundle, err := compiler.CompileBundle(body, compiler.Options{Decompose: decompose})
	if err != nil {
		writeError(w, http.StatusBadRequest, compileRefusal(err, body))
		return
	}

	// Registry path (opt-in): resolve each content-hash child to a vN name. Left
	// untouched when no registry is configured, so the default and Phase A paths
	// are byte-for-byte unchanged.
	if mode == "registry" && s.Templates != nil {
		// The registry path performs owner-scoped writes: it mints templates and
		// rewrites the workflow_template_refs reverse index (a DELETE keyed on an
		// attacker-controlled workflow id). compile is otherwise an unauthenticated
		// read path, so gate the write specifically: when auth is enabled the caller
		// must be a logged-in user and the writes are scoped to that user's id. An
		// anonymous caller cannot mint or delete against another owner's
		// workflow id. With auth off the store is single-owner (GlobalOwner).
		// Mounted bare, so the context the gates below read is this route's to attach.
		owner := s.ownerID(r)
		if s.Auth != nil {
			if r, err = s.sessionRequest(r); err != nil {
				writeError(w, http.StatusServiceUnavailable, signInUnavailable("compile: resolving the session", err))
				return
			}
			u, ok := userFromContext(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, errUnauthorized)
				return
			}
			owner = u.ID
		}
		// Signed in is not the same as allowed to write, and a dropped ref lets the GC delete the cluster's copy.
		if err := s.authorize(r, authz.ActionTemplateWrite, authz.Object{Type: "template"}); err != nil {
			writeAuthzErr(w, err)
			return
		}
		teamIDs, err := s.callerTeamIDs(r)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		bundle, err = s.resolveRegistry(owner, body, bundle, teamIDs)
		if err != nil {
			writeMintErr(w, err)
			return
		}
	}

	out := bundle.Root
	if decompose {
		out = bundle.Combined
	}
	writeJSON(w, http.StatusOK, map[string]string{"yaml": string(out)})
}

// resolveRegistry rewrites a decomposed bundle's content-hash child names to
// registry vN names. For each child it derives the version-free base, computes
// the canonical content hash, and calls ResolveOrMint, which dedups identical
// bodies across workflows to one vN name and mints a fresh version otherwise. The
// resulting old-to-new mapping is applied to the children and the root's
// templateRefs via compiler.RenameChildren. When the posted IR carries a
// workflowId, the resolved child names are recorded in the reverse index so
// UsedBy can answer which workflows reference a template.
//
// A bundle with no children comes back unchanged, since RenameChildren is a no-op
// on an empty rename. It still walks the root, though: a canvas made only of
// catalog-ref nodes has no children at all, and the templates it needs are root
// templateRefs, so an early return would record nothing for it and the GC would read
// every one of them as unreferenced.
//
// A child whose base cannot carry its version suffix inside a label refuses the
// whole bundle before anything is minted.
func (s *Server) resolveRegistry(owner string, ir []byte, bundle *compiler.Bundle, teamIDs []string) (*compiler.Bundle, error) {
	if err := checkChildBases(bundle.Children); err != nil {
		return nil, err
	}
	rename := make(map[string]string, len(bundle.Children))
	names := make([]string, 0, len(bundle.Children))
	for _, ch := range bundle.Children {
		base := compiler.ChildBase(ch.Name)
		hash, err := compiler.ChildContentHash(ch.YAML)
		if err != nil {
			return nil, err
		}
		name, _, err := s.Templates.ResolveOrMint(owner, base, hash, json.RawMessage(ch.YAML), nil)
		if err != nil {
			return nil, err
		}
		rename[ch.Name] = name
		names = append(names, name)
	}
	out, err := compiler.RenameChildren(bundle, rename)
	if err != nil {
		return nil, err
	}
	// Catalog-ref nodes reference a foreign WorkflowTemplate via templateRef but emit
	// no child body, so their names are absent from bundle.Children and thus from
	// `names`. Record them too, or the GC's UsedBy would not count this workflow as a
	// user of that WFT and could sweep a template a catalog-ref node still needs.
	// referencedTemplateNames walks the renamed root for every templateRef; the child
	// vN names are already in `names`, so dedup before appending.
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		seen[n] = true
	}
	for _, n := range referencedTemplateNames(out.Root) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	// Persist the reverse index when the posted IR identifies a stored workflow.
	if wfID := workflowIDOf(ir); wfID != "" {
		if err := s.Templates.RecordRefs(wfID, owner, names); err != nil {
			return nil, err
		}
		// A save that rewrites this workflow's template refs can drop a backing WFT
		// to zero references; sweep the now-unreferenced installs.
		// Best-effort: GC of an inert leaked template must never fail the save.
		if err := s.gcInstalledTemplates(owner, teamIDs); err != nil {
			log.Printf("catalog GC after refs update for %s: %v", wfID, err)
		}
	}
	return out, nil
}

// decompile takes a WorkflowTemplate YAML (as the raw request body) and returns
// the reconstructed graph IR JSON, ready to load onto the canvas. With ?dropped=1
// the answer also carries droppedKeys, the manifest paths the IR doesn't keep, or
// null when that can't be told. It is asked for, because a save refuses an unknown key.
func (s *Server) decompile(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	wf, err := decompiler.Decompile(body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if r.URL.Query().Get("dropped") == "" {
		writeJSON(w, http.StatusOK, wf)
		return
	}
	dropped, err := fidelity.Dropped(body, wf)
	if err == nil && dropped == nil {
		dropped = []string{}
	}
	writeJSON(w, http.StatusOK, struct {
		*ir.Workflow
		DroppedKeys []string `json:"droppedKeys"`
	}{wf, dropped})
}

type example struct {
	Name        string `json:"name"`
	Filename    string `json:"filename"`
	YAML        string `json:"yaml"`
	Description string `json:"description,omitempty"`
	Featured    bool   `json:"featured,omitempty"`
	Category    string `json:"category,omitempty"`
}

// listExamples returns the bundled Argo upstream examples. Each carries a curated
// title + one-line description (from corpus/examples.json); an example without a
// metadata entry falls back to a filename-derived title. The corpus is test material,
// and the Playwright suite loads it from here
// so each manifest reaches the canvas through the real app. Same embedded copy the
// decompiler round-trip test reads.
func (s *Server) listExamples(w http.ResponseWriter, _ *http.Request) {
	entries, err := corpus.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	examples := make([]example, 0, len(entries))
	for _, e := range entries {
		name := e.Title
		if name == "" {
			name = titleFromFilename(e.Filename)
		}
		examples = append(examples, example{
			Name:        name,
			Filename:    e.Filename,
			YAML:        string(e.YAML),
			Description: e.Description,
			Featured:    e.Featured,
			Category:    e.Category,
		})
	}
	sort.Slice(examples, func(i, j int) bool {
		if examples[i].Featured != examples[j].Featured {
			return examples[i].Featured // featured first
		}
		return examples[i].Name < examples[j].Name
	})
	writeJSON(w, http.StatusOK, examples)
}

type blueprintEntry struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Category    string          `json:"category,omitempty"`
	Featured    bool            `json:"featured,omitempty"`
	IR          json.RawMessage `json:"ir"`
}

// listBlueprints returns the curated, native-IR workflow blueprints for the
// browsable gallery. Each carries a curated title, one-line description, and
// an 8hz category (from marketplace/catalog.json); a blueprint without a metadata
// entry falls back to its id as the title. Featured blueprints sort first so the
// gallery leads with a clean onboarding set. The marketplace package is the
// single embedded source of truth shared with the Load-menu demo seeding.
func (s *Server) listBlueprints(w http.ResponseWriter, _ *http.Request) {
	entries, err := marketplace.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]blueprintEntry, 0, len(entries))
	for _, e := range entries {
		title := e.Title
		if title == "" {
			title = e.ID
		}
		out = append(out, blueprintEntry{
			ID:          e.ID,
			Title:       title,
			Description: e.Description,
			Category:    e.Category,
			Featured:    e.Featured,
			IR:          e.IR,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Featured != out[j].Featured {
			return out[i].Featured // featured first
		}
		return out[i].Title < out[j].Title
	})
	writeJSON(w, http.StatusOK, out)
}

// shadowedByBlueprint reports whether a catalog item id also names a registry
// blueprint. When it does the picker shows the same block twice under one label,
// and the catalog row is the dud: a catalog item has output ports at most (see
// listCatalog), so nothing can be wired into it. Those rows are marked
// PaletteHidden and not dropped, so a workflow already built on one still finds
// its WFT. Asking the registry beats keeping a list of ids, because
// `make sync-catalog` rewrites bundle.json and nothing else: a re-vendored
// duplicate stays hidden, and an item the registry stops covering comes back.
func shadowedByBlueprint(itemID string) bool {
	_, err := registry.Get(itemID)
	return err == nil
}

// listCatalog serves the vendored dagweave-catalog items (build-time-embedded via
// the catalog package, pinned by commit SHA) as registry.NodeTypeInfo, shaped so a
// future node picker can offer them alongside core node types and group them by the
// catalog:true marker. Each item's typeId is its catalog id, so a later slice can map
// a picked item to a catalog-ref node. Read-only: this endpoint only serves the loaded
// catalog and creates no nodes and compiles nothing (that seam is the
// catalog-ref compile). Version is the catalog semver from the item's metadata.
func (s *Server) listCatalog(w http.ResponseWriter, r *http.Request) {
	items := catalog.List()
	out := make([]registry.NodeTypeInfo, 0, len(items))
	for _, it := range items {
		out = append(out, registry.NodeTypeInfo{
			TypeID:       it.ID,
			Label:        it.Title,
			Description:  it.Description,
			Version:      it.Version,
			Versions:     []string{it.Version},
			Core:         false,
			Catalog:      true,
			Wft:          it.WFT,
			ConfigSchema: it.ConfigSchema,
			Changelog:    catalogChangelog(it.Changelog),
			// Inputs are the item's params, set in the Inspector, so only outputs are
			// ports. Arrays are never null, to match the /api/node-types contract.
			Ports:         registry.Ports{Inputs: []registry.Port{}, Outputs: catalogOutputPorts(it.WFT)},
			PaletteHidden: shadowedByBlueprint(it.ID),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeID < out[j].TypeID })
	writeJSON(w, http.StatusOK, out)
}

// catalogChangelog turns an item's release notes into the Markdown the Info tab renders, in bundle order.
func catalogChangelog(entries []catalog.ChangelogEntry) string {
	var b strings.Builder
	for i, e := range entries {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## " + e.Version)
		if e.Date != "" {
			b.WriteString(" · " + e.Date)
		}
		b.WriteString("\n- " + e.Notes + "\n")
	}
	return b.String()
}

// titleFromFilename turns "dag-diamond.yaml" into "Dag Diamond".
func titleFromFilename(filename string) string {
	base := strings.TrimSuffix(filename, ".yaml")
	words := strings.FieldsFunc(base, func(r rune) bool { return r == '-' || r == '_' })
	for i, wd := range words {
		words[i] = strings.ToUpper(wd[:1]) + wd[1:]
	}
	return strings.Join(words, " ")
}

// config exposes the small set of runtime flags the frontend needs to render
// correctly: whether auth is on, and whether "Sign in with GitHub" is available.
func (s *Server) config(w http.ResponseWriter, _ *http.Request) {
	cfg := map[string]any{
		"authEnabled": s.Auth != nil,
		"githubOAuth": s.Auth != nil && s.Auth.GitHub != nil,
		"googleOAuth": s.Auth != nil && s.Auth.Google != nil,
		// The OpenID Connect button's label, empty when there is none.
		"oidcName":          s.oidcButton(),
		"samlName":          s.samlButton(),
		"emailVerification": s.verificationOn(),
		// Whether a reset link would reach anybody, so Forgot password doesn't promise one.
		"emailSetUp": s.verificationOn() && mailer.Delivers(s.Auth.Mailer),
		"mfaEnabled": s.mfaOn(),
		// Whether passkeys are available as a factor, so the security panel shows
		// the "Add a passkey" section and the login step-up offers "Use a passkey".
		"webauthnEnabled": s.webauthnOn(),
		// Whether the login screen offers a Sign up tab or says to ask for an invite instead.
		"signupOpen": s.Auth != nil && !s.Auth.SignupClosed,
		// Whether an attached file may go to the cluster's store on its own route, so the attach dialog knows which limit to hold people to.
		"runUploadRoute": s.RunUploadSecret != "",
	}
	writeJSON(w, http.StatusOK, cfg)
}

// listWorkflows returns the owner's workflows, optionally narrowed by the
// workspace filter facets. All four params are optional and
// additive (AND-combined); an absent/empty param is not a constraint:
//   - ?label=     exact match against one of the workflow's labels
//   - ?namespace= exact match against the workflow's target k8s namespace
//   - ?folder=    exact match against the workflow's folder
//   - ?q=         case-insensitive substring match against the name
//
// Filtering runs over the already owner-scoped list, so it is a post-filter with
// identical semantics for the Memory and Postgres backends.
//
// Pagination is opt-in and backward-compatible: ?limit=&offset=
// page the (already filtered) list. When neither is present the full list is
// returned. Pagination is applied after filtering, because the
// facet filters are Go-side post-filters, so a page is a correct slice of the
// matched set and not of the raw table. X-Total-Count always carries the filtered
// total so a client can size its pager without changing the JSON array shape.
func (s *Server) listWorkflows(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionWorkflowRead, authz.Object{Type: "workflow"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	q := r.URL.Query()
	all, err := s.Store.List(s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("workflows: the list", err))
		return
	}
	list := filterWorkflows(all,
		q.Get("label"), q.Get("namespace"), q.Get("folder"), q.Get("q"))
	w.Header().Set("X-Total-Count", strconv.Itoa(len(list)))
	if q.Has("limit") || q.Has("offset") {
		list = pageSummaries(list, atoiOr(q.Get("limit"), 0), atoiOr(q.Get("offset"), 0))
	}
	s.markGitLinked(s.ownerID(r), list)
	s.markCan(r, list)
	writeJSON(w, http.StatusOK, list)
}

// pageSummaries returns the [offset, offset+limit) window of a summary list. A
// non-positive limit means "no upper bound" (offset to end); a negative offset is
// clamped to 0; an offset past the end yields an empty (non-nil) slice so the JSON
// stays an array. Callers only invoke it when limit/offset were supplied, so the
// no-param path never slices and stays byte-identical to the unpaginated list.
func pageSummaries(list []store.Summary, limit, offset int) []store.Summary {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(list) {
		return []store.Summary{}
	}
	list = list[offset:]
	if limit > 0 && limit < len(list) {
		list = list[:limit]
	}
	return list
}

// filterWorkflows applies the optional workspace facets to a summary list. Empty
// filters are ignored, so the no-param call returns the list unchanged.
func filterWorkflows(list []store.Summary, label, namespace, folder, query string) []store.Summary {
	query = strings.ToLower(strings.TrimSpace(query))
	out := make([]store.Summary, 0, len(list))
	for _, s := range list {
		if label != "" && !containsString(s.Labels, label) {
			continue
		}
		if namespace != "" && s.Namespace != namespace {
			continue
		}
		if folder != "" && s.Folder != folder {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(s.Name), query) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func containsString(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

// setWorkflowLabels replaces a saved workflow's labels. Body
// is {"labels": [...]}; owner-scoped exactly like update/delete.
func (s *Server) setWorkflowLabels(w http.ResponseWriter, r *http.Request) {
	_, obj, err := store.OwnedWorkflow(s.Store, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowWrite, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req struct {
		Labels []string `json:"labels"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Store.SetLabels(r.PathValue("id"), s.ownerID(r), req.Labels); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// How many, never which: a label is the user's own text.
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowLabels, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"),
		map[string]int{"labels": len(req.Labels)})
	w.WriteHeader(http.StatusOK)
}

// upgradeWorkflow moves the steps of a saved workflow that call an older version
// of one of the team's WorkflowTemplates onto its latest published version, by
// rewriting config.wftName. nodeVersion pins the step type, not a template, so it
// is left alone. {"base": "x"} limits it to one WorkflowTemplate.
// Fields the Go IR type does not model are kept. Returns how many steps moved.
func (s *Server) upgradeWorkflow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	owner := s.ownerID(r)
	body, obj, err := store.OwnedWorkflow(s.Store, id, owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowWrite, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if _, linked, err := s.linkOf(id, owner); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	} else if linked {
		writeJSON(w, http.StatusConflict, map[string]string{"error": errGitLinked.Error(), "code": gitLinkedCode})
		return
	}
	var req struct {
		Base string `json:"base"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	upgraded := 0
	if s.Templates != nil {
		moves, err := s.templateMoves(owner, body, req.Base)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(body, &doc); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if len(moves) > 0 && doc["nodes"] != nil {
			doc["nodes"], upgraded, err = moveTemplateRefs(doc["nodes"], moves)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
		}
		// Don't rewrite the row when nothing moved, or an open canvas can't save.
		if upgraded > 0 {
			out, err := json.Marshal(doc)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			if err := s.Store.Update(id, owner, out, nameOf(out), folderOf(out)); err != nil {
				writeSentinelErr(w, err)
				return
			}
			s.recordTemplateRefs(id, owner, out)
		}
	}
	s.recordAudit(r, owner, auditActionWorkflowUpgrade, store.AuditOutcomeSuccess, "workflow", id,
		map[string]int{"upgraded": upgraded})
	writeJSON(w, http.StatusOK, map[string]int{"upgraded": upgraded})
}

// templateEntry is one WorkflowTemplate in the workspace view: a base name, every
// version of it, and the ids of workflows that reference any of those versions.
// Owner is the owning team id; Shared is true for a team-visible template owned by
// another team the caller belongs to; the picker groups
// those under "Team Templates" and not "My Templates".
type templateEntry struct {
	Base     string                  `json:"base"`
	Versions []store.TemplateSummary `json:"versions"`
	UsedBy   []string                `json:"usedBy"`
	// Behind is the part of UsedBy not yet on the newest published version.
	Behind []string `json:"behind"`
	Owner  string   `json:"owner,omitempty"`
	Shared bool     `json:"shared,omitempty"`
}

// listTemplates backs the WFT workspace view (the workspace view): the owner's templates,
// their versions, and what uses them. Returns an empty list when no registry is
// configured (auth-off / in-memory with nothing published yet).
func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTemplateRead, authz.Object{Type: "template"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	out := []templateEntry{}
	if s.Templates == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	owner := s.ownerID(r)
	q := r.URL.Query()
	// Bound the listing (a page of bases) and, per base, resolve usage in one query
	// via UsedByBase instead of a per-version UsedBy fan-out.
	bases, err := s.Templates.ListBasesPaged(owner, atoiOr(q.Get("limit"), 0), atoiOr(q.Get("offset"), 0))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, base := range bases {
		versions, err := s.Templates.ListVersions(owner, base)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		used, err := s.Templates.UsedByBase(owner, base)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		behind, err := s.behindNewest(owner, versions, used)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		out = append(out, templateEntry{Base: base, Versions: versions, UsedBy: used, Behind: behind, Owner: owner})
	}
	// Widen with team-visible templates owned by other teams the caller belongs to.
	// Gated on TEAMS_ENABLED via callerTeamIDs (nil when off).
	// The caller's active owner is already covered by the owner-scoped pass above, so
	// skip it here to avoid listing the same template twice.
	shared, err := s.sharedTemplateEntries(r, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	out = append(out, shared...)
	writeJSON(w, http.StatusOK, out)
}

// sharedTemplateEntries returns the team-visible templates the caller may reference
// from other teams it belongs to (not its active owner, which the owner-scoped list
// already covers). Grouped by (owner, base) with a Shared flag so the picker files
// them under "Team Templates". Empty when teams are off or the caller shares no
// team-visible WFT. A failed team or template lookup is an
// error, not an empty group: either would otherwise read as "nothing is shared with
// you" and the listing would look complete.
func (s *Server) sharedTemplateEntries(r *http.Request, activeOwner string) ([]templateEntry, error) {
	teamIDs, err := s.callerTeamIDs(r)
	if err != nil {
		return nil, err
	}
	if len(teamIDs) == 0 {
		return nil, nil
	}
	shared, err := s.Templates.ListTeamTemplates(teamIDs)
	if err != nil {
		return nil, err
	}
	// Preserve the store's (owner, base, version) order while grouping into one entry
	// per (owner, base). A map plus a separate key list keeps the output stable.
	byKey := map[string]*templateEntry{}
	var order []string
	for _, t := range shared {
		if t.Owner == activeOwner {
			continue // already in My Templates via the owner-scoped pass
		}
		key := t.Owner + "\x00" + t.Base
		e, ok := byKey[key]
		if !ok {
			e = &templateEntry{Base: t.Base, Owner: t.Owner, Shared: true, UsedBy: []string{}, Behind: []string{}}
			byKey[key] = e
			order = append(order, key)
		}
		e.Versions = append(e.Versions, t.TemplateSummary)
	}
	out := make([]templateEntry, 0, len(order))
	for _, key := range order {
		out = append(out, *byKey[key])
	}
	return out, nil
}

// vetTemplate promotes (or demotes) one minted WorkflowTemplate version to
// vetted. The version is addressed by its minted name (the
// {name} path value, e.g. run-container-v2); the body is {"vetted": bool}.
// Owner-scoped: only the owner's own templates can be vetted. A nil registry
// (auth-off / no database) has no templates, so this 404s.
func (s *Server) vetTemplate(w http.ResponseWriter, r *http.Request) {
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	_, obj, err := store.OwnedTemplate(s.Templates, r.PathValue("name"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionTemplateWrite, "template", r.PathValue("name"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTemplateWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req struct {
		Vetted bool `json:"vetted"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Templates.SetVetted(s.ownerID(r), r.PathValue("name"), req.Vetted); err != nil {
		writeSentinelErr(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// setPublished flips one minted WorkflowTemplate version's published flag:
// {"published": bool}. Publishing makes it referenceable in
// My Templates; setting false is "unpublish", removing it from the picker and its
// GC protection. The version is addressed by its minted {name}. Owner-scoped: only
// the owner's own templates. A nil registry (auth-off / no database) 404s.
func (s *Server) setPublished(w http.ResponseWriter, r *http.Request) {
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	_, obj, err := store.OwnedTemplate(s.Templates, r.PathValue("name"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionTemplateWrite, "template", r.PathValue("name"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTemplateWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	var req struct {
		Published bool `json:"published"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Templates.SetPublished(s.ownerID(r), r.PathValue("name"), req.Published); err != nil {
		writeSentinelErr(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// templateBody is the GET /api/templates/{name} response: the WFT manifest plus the
// three things the reference-node UI derives from it: the templateRef entrypoint,
// the entrypoint's declared input parameters (the params form), and the manifest
// kind, which decides whether a reference to it is cluster-scoped. Body is the
// verbatim YAML the node's YAML tab shows.
type templateBody struct {
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Body       string          `json:"body"`
	Entrypoint string          `json:"entrypoint"`
	Parameters []templateParam `json:"parameters"`
}

// templateParam is one declared input parameter of a WFT's entrypoint template: the
// argument name a reference node binds under config.params, and its optional default.
type templateParam struct {
	Name    string `json:"name"`
	Default string `json:"default,omitempty"`
}

// getTemplate returns one WorkflowTemplate body by its minted name (base-vN),
// owner-scoped via the registry. It backs the "My Templates"
// reference node: the picker derives the templateRef entrypoint + params form from
// the parsed fields, and the node's YAML tab shows Body verbatim, the same way a
// catalog node reveals its authored WFT. A nil registry (auth-off / no database) has
// no templates, so this 404s.
func (s *Server) getTemplate(w http.ResponseWriter, r *http.Request) {
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	name := r.PathValue("name")
	body, obj, err := store.OwnedTemplate(s.Templates, name, s.ownerID(r))
	// Fall back to a team-visible template owned by another team the caller belongs
	// to, so a referenced teammate WFT resolves. Gated on
	// TEAMS_ENABLED via callerTeamIDs (nil when off), keeping this owner-exact
	// otherwise. Either read is an ownership proof, so either mints the object.
	if errors.Is(err, store.ErrNotFound) {
		teamIDs, terr := s.callerTeamIDs(r)
		if terr != nil {
			writeError(w, http.StatusInternalServerError, terr)
			return
		}
		if len(teamIDs) > 0 {
			body, obj, err = store.OwnedTeamTemplate(s.Templates, name, teamIDs)
		}
	}
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionTemplateRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// A well-formed WFT always has an entrypoint; tolerate a body that somehow lacks
	// one by returning empty derived fields instead of failing the read.
	entrypoint, _ := wftEntrypoint(body)
	params, _ := wftInputParameters(body, entrypoint)
	kind, _ := manifestKind(body)
	writeJSON(w, http.StatusOK, templateBody{
		Name:       name,
		Kind:       kind,
		Body:       string(body),
		Entrypoint: entrypoint,
		Parameters: params,
	})
}

// publishTemplate compiles the posted canvas IR to a WorkflowTemplate and registers
// it as a referenceable, reusable template in the owner's registry.
// It mints a base-vN via ResolveOrMint under the caller's
// chosen name and marks it published (author intent: referenceable in the "My
// Templates" picker, and what unpublish clears). Published is
// distinct from vetted (dagweave curation); the GC sweep protects either. The mint
// dedups on content hash, so re-publishing an unchanged canvas is idempotent (no v2).
// Body: {name, ir, visibility}, where visibility is one of store's four scopes and
// defaults to private; "marketplace" is a listing for the publishing team only, and
// "organisation" one for every team in its organisation.
// Response: {name, base, version}.
func (s *Server) publishTemplate(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTemplateWrite, authz.Object{Type: "template"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	var req struct {
		Name       string          `json:"name"`
		IR         json.RawMessage `json:"ir"`
		Visibility string          `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Refused instead of read as private, so a caller that wanted every team learns it got nobody.
	if req.Visibility == removedVisibilityDeployment {
		writeError(w, http.StatusBadRequest, errDeploymentListing)
		return
	}
	base := sanitizeTemplateName(req.Name)
	if base == "" {
		writeError(w, http.StatusBadRequest, errors.New("Give the WorkflowTemplate a name. Use letters, digits and dashes."))
		return
	}
	if err := checkTemplateBaseLen(base); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if len(req.IR) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("workflow IR is required"))
		return
	}
	owner := s.ownerID(r)
	if req.Visibility == store.VisibilityOrganisation {
		if ok, err := s.inOrganisation(r, owner); err != nil {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("templates: reading the team's organisation", err))
			return
		} else if !ok {
			writeError(w, http.StatusBadRequest, errNoOrganisation)
			return
		}
	}
	bundle, err := compiler.CompileBundle(req.IR, compiler.Options{})
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	body := bundle.Root
	// Only a WorkflowTemplate (with a spec.entrypoint) is referenceable; a canvas
	// that compiled to a CronWorkflow/Workflow has none, so reject it clearly rather
	// than minting something the reference node cannot templateRef.
	if _, err := wftEntrypoint(body); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("This workflow can't be published as a WorkflowTemplate: %w", err))
		return
	}
	hash, err := compiler.ChildContentHash(body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	name, version, err := s.Templates.ResolveOrMint(owner, base, hash, json.RawMessage(body), nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Not 404 like the unpublish route: this name came out of ResolveOrMint above, so a miss is our row going, not the caller's name.
	if err := s.Templates.SetPublished(owner, name, true); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Unrecognised (and absent) stays private; only an exact match widens anything.
	visibility := store.VisibilityPrivate
	switch req.Visibility {
	case store.VisibilityTeam:
		visibility = store.VisibilityTeam
	case store.VisibilityMarketplace:
		visibility = store.VisibilityMarketplace
	case store.VisibilityOrganisation:
		visibility = store.VisibilityOrganisation
	}
	// Same row, and the SetPublished above has just written to it, so a miss here is ours twice over.
	if err := s.Templates.SetVisibility(owner, name, visibility); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "base": base, "version": version})
}

// removedVisibilityDeployment listed a template to every team on the deployment.
// The marketplace is for teams inside one organisation, so it is gone.
const removedVisibilityDeployment = "marketplace-deployment"

var errDeploymentListing = errors.New(`the "marketplace-deployment" visibility is gone. A marketplace listing reaches only your own team's members, so publish with "marketplace" instead`)

// sanitizeTemplateName lowercases a user-chosen template name and reduces it to a
// DNS-label-ish base: runs of non-alphanumeric characters collapse to a single dash,
// and leading/trailing dashes are trimmed. It is the base ResolveOrMint versions into
// base-vN, so it must be a valid Kubernetes name fragment.
func sanitizeTemplateName(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// maxLabelValue is what Kubernetes takes for a label value. Argo 4.1 stamps the
// referenced template's name into one on a run's first reconcile, so a longer
// name is not a lost label: the API server rejects every status write for that
// Workflow and the run sits at PENDING while its pod runs to completion.
// Measured on 4.1.0-rc2: 63 works, 64 does not.
const maxLabelValue = 63

// maxTemplateVersionSuffix reserves the "-vN" ResolveOrMint appends. N is read
// from an INT column, so ten digits is every version the store can hold rather
// than a guess at how many a template will see, and a name accepted today still
// fits at the last one it could ever mint.
const maxTemplateVersionSuffix = len("-v") + len("2147483647")

// maxTemplateBase is what is left over for the name a person chooses.
const maxTemplateBase = maxLabelValue - maxTemplateVersionSuffix

// checkTemplateBaseLen refuses a template base that cannot carry its version
// suffix inside a label. Truncating here would mint
// a name the author never chose, and two names differing only past the cut would
// land on one template, which correlates one team's runs to another team's work.
// An existing over-length name is left where it is and not renamed.
func checkTemplateBaseLen(base string) error {
	if len(base) <= maxTemplateBase {
		return nil
	}
	return fmt.Errorf("The WorkflowTemplate name %q is %d characters. Shorten it to %d or fewer and publish again.",
		base, len(base), maxTemplateBase)
}

// checkChildBases refuses a decomposed bundle carrying a child whose base cannot
// fit in a label once ResolveOrMint has versioned it. Same cap as publishTemplate,
// because both mint into one registry under one -vN scheme; what differs is the
// remedy, since this base is a node's own template name and not something typed
// into a dialog. Truncating would land two nodes that agree up to the cut on one
// template, so refusing is the only safe choice.
func checkChildBases(children []compiler.ChildManifest) error {
	for _, ch := range children {
		base := compiler.ChildBase(ch.Name)
		if len(base) <= maxTemplateBase {
			continue
		}
		return nameTooLongError{fmt.Errorf("The step template %q is %d characters. Nothing was saved. "+
			"Rename it (its name: field) to %d characters or fewer and try again.",
			base, len(base), maxTemplateBase)}
	}
	return nil
}

// nameTooLongError marks the one resolveRegistry failure that is the caller's IR
// to fix, so both mint paths answer 400 and do not blame the server for it.
type nameTooLongError struct{ error }

// writeMintErr answers a resolveRegistry failure on the side it belongs to.
func writeMintErr(w http.ResponseWriter, err error) {
	var tooLong nameTooLongError
	if errors.As(err, &tooLong) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	writeError(w, http.StatusInternalServerError, err)
}

func (s *Server) createWorkflow(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowCreate, authz.Object{Type: "workflow"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	id, err := s.createOwnedWorkflow(r, s.ownerID(r), body, nameOf(body))
	if err != nil {
		writeCreateErr(w, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowCreate, store.AuditOutcomeSuccess, "workflow", id, map[string]string{"name": nameOf(body)})
	setWorkflowETag(w, s.Store, id, s.ownerID(r))
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// writeCreateErr replies to a createOwnedWorkflow failure. A 403 is the
// onboarding gate: it carries the machine-readable code so the SPA can surface
// the resend-verification prompt. Everything else (a 400 for the document)
// keeps its plain {error} shape, and anything that is not an
// admission stop is a 500.
func writeCreateErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errStoreUnavailable) {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	var blocked *createBlockedError
	if !errors.As(err, &blocked) {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if blocked.status == http.StatusForbidden {
		writeGateErr(w, blocked.err)
		return
	}
	writeError(w, blocked.status, blocked.err)
}

// createBlockedError marks a create that was stopped by the onboarding gate or the
// document itself and not by a store/engine failure. status carries
// the HTTP code the single-create path replies with (403 gate, 400
// document); code is the machine-readable tag surfaced on the bulk-import per-item
// result. perItem says whether the denial is about this document alone. An
// account-wide stop is true of every item still to come, so a batch stops instead of
// collecting the same denial forty times; a bad field or an unresolvable catalog ref is
// true of one document, so a batch skips it and carries on.
type createBlockedError struct {
	status  int
	code    string
	perItem bool
	err     error
}

func (e *createBlockedError) Error() string { return e.err.Error() }
func (e *createBlockedError) Unwrap() error { return e.err }

// createOwnedWorkflow is the single owner-scoped creation path shared by the
// createWorkflow handler and the bulk importer. It runs the admission checks in
// the same order before persisting, so any caller (single POST or a batch item)
// is held to the same limits:
//   - the onboarding verification gate: an unverified user
//     may own exactly one workflow of at most ten nodes -> *createBlockedError
//     with status 403 and the verifiedGateCode.
//
// The gate is a no-op unless verification is on, so with it off this is just
// validation, catalog resolution and Store.Create. A store/engine failure is returned as a plain error
// (not a *createBlockedError) so callers can tell an infra failure from an
// admission stop.
//
// name is the workflow's row name. Every caller but duplicateWorkflow passes the
// body's own; a copy lists under "<source> copy" while its IR keeps the
// name it was copied from.
func (s *Server) createOwnedWorkflow(r *http.Request, owner string, body []byte, name string) (string, error) {
	if err := ir.Validate(body); err != nil {
		return "", &createBlockedError{status: http.StatusBadRequest, code: invalidIRCode, perItem: true, err: schemaRefusal(err, body)}
	}
	if err := s.enforceVerificationGate(r, body, true); errors.Is(err, errStoreUnavailable) {
		return "", err
	} else if err != nil {
		return "", &createBlockedError{status: http.StatusForbidden, code: verifiedGateCode, err: err}
	}
	// Resolve seam: rewrite catalog-ref nodes authored from
	// the catalog into minted base-vN templateRefs before persisting the IR.
	resolved, err := s.resolveCatalogRefs(owner, body)
	if err != nil {
		var cre *catalogRefError
		if errors.As(err, &cre) {
			return "", &createBlockedError{status: http.StatusBadRequest, code: "unknown_catalog_item", perItem: true, err: err}
		}
		return "", err
	}
	body = resolved
	id, err := s.Store.Create(body, name, folderOf(body), owner)
	if err != nil {
		return "", err
	}
	s.recordTemplateRefs(id, owner, body)
	return id, nil
}

func (s *Server) getWorkflow(w http.ResponseWriter, r *http.Request) {
	ir, obj, err := store.OwnedWorkflow(s.Store, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowRead, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", strconv.Quote(workflowVersion(ir)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(ir)
}

// setWorkflowETag hands back the version a save landed as, so the canvas can quote
// it on its next save. A failed read just leaves the header off.
func setWorkflowETag(w http.ResponseWriter, st store.Store, id, owner string) {
	if stored, err := st.Get(id, owner); err == nil {
		w.Header().Set("ETag", strconv.Quote(workflowVersion(stored)))
	}
}

func (s *Server) updateWorkflow(w http.ResponseWriter, r *http.Request) {
	current, obj, err := store.OwnedWorkflow(s.Store, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowWrite, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowWrite, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	// The canvas quotes the version it loaded, so a change made over the API since is not written over.
	if m := r.Header.Get("If-Match"); m != "" && strings.Trim(m, `"`) != workflowVersion(current) {
		writeError(w, http.StatusConflict, errors.New("This workflow changed since you opened it."))
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	// Git owns a linked workflow's body; the folder is the one thing filed here.
	if _, linked, err := s.linkOf(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	} else if linked {
		if !onlyFolderChanged(current, body) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": errGitLinked.Error(), "code": gitLinkedCode})
			return
		}
		if err := s.Store.Update(r.PathValue("id"), s.ownerID(r), body, nameOf(current), folderOf(body)); err != nil {
			writeSentinelErr(w, err)
			return
		}
		s.recordAudit(r, s.ownerID(r), auditActionWorkflowUpdate, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"), workflowChangeDetails(current, body, nameOf(current)))
		setWorkflowETag(w, s.Store, r.PathValue("id"), s.ownerID(r))
		w.WriteHeader(http.StatusOK)
		return
	}
	// Ahead of the gates below, so a document nobody can draw never reaches the store.
	if err := ir.Validate(body); err != nil {
		writeError(w, http.StatusBadRequest, schemaRefusal(err, body))
		return
	}
	// Onboarding gate: an unverified user's save may carry at
	// most ten nodes; the 11th forces verification. No-op unless the feature is on
	// and the caller is unverified.
	if err := s.enforceVerificationGate(r, body, false); err != nil {
		writeGateErr(w, err)
		return
	}
	// Resolve seam: rewrite catalog-ref nodes authored from
	// the catalog into minted base-vN templateRefs before persisting the IR.
	body, err = s.resolveCatalogRefs(s.ownerID(r), body)
	if err != nil {
		var cre *catalogRefError
		if errors.As(err, &cre) {
			writeError(w, http.StatusBadRequest, err)
		} else {
			writeError(w, http.StatusInternalServerError, err)
		}
		return
	}
	if err := s.Store.Update(r.PathValue("id"), s.ownerID(r), body, nameOf(body), folderOf(body)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	s.recordTemplateRefs(r.PathValue("id"), s.ownerID(r), body)
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowUpdate, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"), workflowChangeDetails(current, body, nameOf(body)))
	setWorkflowETag(w, s.Store, r.PathValue("id"), s.ownerID(r))
	w.WriteHeader(http.StatusOK)
}

func (s *Server) deleteWorkflow(w http.ResponseWriter, r *http.Request) {
	current, obj, err := store.OwnedWorkflow(s.Store, r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowDelete, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if err := s.authorize(r, authz.ActionWorkflowDelete, obj); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if err := s.Store.Delete(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeSentinelErr(w, err)
		return
	}
	// A deleted workflow references nothing, so clear its reverse-index entries and
	// GC any backing WFT that just dropped to zero references.
	// Best-effort: cleanup of an inert leaked template must never fail the delete.
	if s.Templates != nil {
		owner := s.ownerID(r)
		if err := s.Templates.RecordRefs(r.PathValue("id"), owner, nil); err != nil {
			log.Printf("catalog GC clear refs for %s: %v", r.PathValue("id"), err)
		} else if teamIDs, err := s.callerTeamIDs(r); err != nil {
			// Skipped and not swept owner-exact, which would resolve fewer bodies and leak them.
			log.Printf("catalog GC after delete of %s: caller teams: %v", r.PathValue("id"), err)
		} else if err := s.gcInstalledTemplates(owner, teamIDs); err != nil {
			log.Printf("catalog GC after delete of %s: %v", r.PathValue("id"), err)
		}
	}
	// The name is the only thing left that says which workflow this was.
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowDelete, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"), map[string]string{"name": nameOf(current)})
	w.WriteHeader(http.StatusNoContent)
}

// duplicateWorkflow copies a source workflow (owner-scoped, so an example owned
// by GlobalOwner is readable) into a new record owned by the caller, with the
// name suffixed " copy". It returns the same {"id": ...} shape as createWorkflow.
//
// A copy is a create, so it takes the same route as POST /api/workflows:
// workflow:create at the gate, then createOwnedWorkflow for the onboarding gate.
func (s *Server) duplicateWorkflow(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionWorkflowCreate, authz.Object{Type: "workflow"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	owner := s.ownerID(r)
	ir, err := s.Store.Get(r.PathValue("id"), owner)
	if err != nil {
		s.refuseUnread(r, authz.ActionWorkflowCreate, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	// The name the list shows, which for a workflow with only a generateName is not the document's.
	name := nameOf(ir)
	rows, err := s.Store.List(owner)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("duplicating a workflow: the list", err))
		return
	}
	for _, row := range rows {
		if row.ID == r.PathValue("id") {
			name = row.Name
		}
	}
	name = strings.TrimSpace(name + " copy")
	// In the document too: every save names the row from it, so a copy saved unchanged would lose " copy".
	ir, err = withOwnName(ir, name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	id, err := s.createOwnedWorkflow(r, owner, ir, name)
	if err != nil {
		writeCreateErr(w, err)
		return
	}
	s.recordAudit(r, owner, auditActionWorkflowCreate, store.AuditOutcomeSuccess, "workflow", id, map[string]string{"name": name})
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

type publishRequest struct {
	Repo      string `json:"repo"`
	Path      string `json:"path"`
	Branch    string `json:"branch"`
	Mode      string `json:"mode"`
	Token     string `json:"token"`
	Decompose bool   `json:"decompose"`
	// A linked workflow's edit travels in the request, since its stored copy is Git's,
	// with the hash of the file the canvas opened.
	IR          json.RawMessage `json:"ir,omitempty"`
	ContentHash string          `json:"contentHash,omitempty"`
	// Open the pull request even though the file changed since the canvas opened it.
	Overwrite bool `json:"overwrite,omitempty"`
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	var req publishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	ir, err := s.Store.Get(r.PathValue("id"), s.ownerID(r))
	if err != nil {
		s.refuseUnread(r, authz.ActionRepoWrite, "workflow", r.PathValue("id"), err)
		writeSentinelErr(w, err)
		return
	}
	if l, linked, err := s.linkOf(r.PathValue("id"), s.ownerID(r)); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	} else if linked {
		s.publishLinked(w, r, req, l, ir)
		return
	}

	// Prefer the GitHub App: when it is configured and installed on the target
	// repo, publish with a short-lived installation token so the user never
	// pastes a PAT. When the App is unconfigured, cannot reach the repo, or the
	// repo is not this team's, fall back to the request's PAT,
	// so req.Token is optional only on the App path.
	token := req.Token
	if src := s.gitAppTokenSource(); src != nil {
		if owner, name, err := splitOwnerRepo(req.Repo); err == nil {
			mine, err := s.callerOwnsRepo(r, req.Repo)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			// Not this team's installation: no mint; the PAT fallback carries it as if unreachable.
			if mine {
				appToken, ok, err := src.RepoInstallationToken(r.Context(), owner, name)
				if err != nil {
					writeError(w, http.StatusBadGateway, err)
					return
				}
				if ok {
					// The App can reach this repo: require repo:write before we act on
					// the installation's behalf (RBAC seam, a no-op when RBAC is off).
					if err := s.authorize(r, authz.ActionRepoWrite, authz.Object{Type: "repo", ID: req.Repo}); err != nil {
						writeAuthzErr(w, err)
						return
					}
					token = appToken
				}
			} else {
				// The publish may still go through on a PAT; what is refused here is the App path.
				s.auditRepoRefusal(r, authz.ActionRepoWrite, req.Repo)
			}
		}
	}
	if token == "" {
		writeError(w, http.StatusBadRequest, errors.New("Connect GitHub to this repo, or add a GitHub token, before you push to Git."))
		return
	}
	gitReq := git.Request{
		Repo:   req.Repo,
		Path:   req.Path,
		Branch: req.Branch,
		Mode:   git.Mode(req.Mode),
		Token:  token,
	}

	// Decomposed publish: the root workflow at req.Path, each versioned (vN)
	// WorkflowTemplate as its own file in a sibling folder, all in one commit.
	if req.Decompose {
		bundle, err := compiler.CompileBundle(ir, compiler.Options{Decompose: true})
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if s.Templates != nil {
			teamIDs, err := s.callerTeamIDs(r)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			bundle, err = s.resolveRegistry(s.ownerID(r), ir, bundle, teamIDs)
			if err != nil {
				writeMintErr(w, err)
				return
			}
		}
		res, err := s.Publisher.PublishFiles(r.Context(), gitReq, bundleFiles(req.Path, bundle))
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		s.recordAudit(r, s.ownerID(r), auditActionWorkflowPublish, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"),
			map[string]string{"repo": req.Repo, "path": req.Path})
		writeJSON(w, http.StatusOK, res)
		return
	}

	yamlOut, err := compiler.Compile(ir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Publisher.Publish(r.Context(), gitReq, yamlOut)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	s.recordAudit(r, s.ownerID(r), auditActionWorkflowPublish, store.AuditOutcomeSuccess, "workflow", r.PathValue("id"),
		map[string]string{"repo": req.Repo, "path": req.Path})
	writeJSON(w, http.StatusOK, res)
}

// bundleFiles lays out a decomposed bundle for a repo: the root workflow stays
// at the path the user chose, and each child WorkflowTemplate goes in a sibling
// folder named after that path's stem (workflows/hello.yaml -> the WFTs land in
// workflows/hello/<name>.yaml). A childless bundle is just the root at its path.
func bundleFiles(rootPath string, bundle *compiler.Bundle) []git.File {
	files := []git.File{{Path: rootPath, Content: bundle.Root}}
	if len(bundle.Children) == 0 {
		return files
	}
	stem := strings.TrimSuffix(path.Base(rootPath), path.Ext(rootPath))
	childDir := path.Join(path.Dir(rootPath), stem)
	for _, ch := range bundle.Children {
		files = append(files, git.File{
			Path:    path.Join(childDir, ch.Name+".yaml"),
			Content: ch.YAML,
		})
	}
	return files
}
