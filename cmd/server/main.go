// Command server runs the workflow-builder API.
package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dagweave/dagweave/api"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/mailer"
	"github.com/dagweave/dagweave/notify"
	"github.com/dagweave/dagweave/store"
)

// openAuthStore selects an auth Store, mirroring store.Open: an empty url yields
// the in-memory store, otherwise Postgres on the workflow store's own pool.
func openAuthStore(ctx context.Context, databaseURL string, st store.Store) (auth.Store, error) {
	if databaseURL == "" {
		return auth.NewMemoryStore(), nil
	}
	if pg, ok := st.(*store.Postgres); ok {
		return auth.NewPostgresStoreOnPool(pg.Pool()), nil
	}
	return auth.NewPostgresStore(ctx, databaseURL)
}

// warnIfEnrolledWithMFAOff says so at boot when MFA_ENABLED is off while accounts hold a second factor, because those users now sign in on a password alone.
func warnIfEnrolledWithMFAOff(ctx context.Context, s auth.Store) {
	ms, ok := s.(auth.MFAStore)
	if !ok {
		return
	}
	n, err := ms.CountMFAEnrolledUsers(ctx)
	if err != nil {
		log.Printf("could not count users enrolled in MFA: %v", err)
		return
	}
	if n > 0 {
		log.Printf("WARNING: MFA_ENABLED is off but %d user(s) have a second factor enrolled; they sign in on a password alone until it is turned back on", n)
	}
}

// splitEnv parses a comma-separated env var into a trimmed, non-empty slice.
// An unset or blank var yields nil.
func splitEnv(key string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// first returns the first element of a slice, or "" when empty. Used to derive a
// default WebAuthn RP id from the first configured origin.
func first(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return ss[0]
}

// hostOf extracts the bare host (no scheme, no port) from a URL, for deriving a
// default WebAuthn RP id from APP_BASE_URL / an origin. Returns "" for a blank or
// unparseable input.
func hostOf(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// trustedProxiesEnv parses TRUSTED_PROXIES and refuses to start on a value that
// would let a caller name its own client IP. Unset yields nil, which trusts no proxy.
// The variable decides whether X-Forwarded-For is believed and nothing checks it
// again after boot, so a bad value must stop the server: skipping it would leave a
// rate limit that never fires and an audit trail of addresses the attacker chose.
func trustedProxiesEnv() []*net.IPNet {
	nets, err := api.ParseTrustedProxies(splitEnv("TRUSTED_PROXIES"))
	if err != nil {
		log.Fatalf("TRUSTED_PROXIES: %v", err)
	}
	for _, n := range nets {
		log.Printf("trusting X-Forwarded-For from %s", n)
	}
	return nets
}

// requireAllowedOrigins refuses to start an auth deployment that keeps its users
// in a database and names no origins. ALLOWED_ORIGINS is the only place this
// process learns its own public origin, because browsers arrive through the Next
// rewrite and r.Host is an internal service name by then. Unset, originPermitted
// waves through every cross-site write and baseURL builds emailed links from
// whatever Host the caller wrote. Auth with no DATABASE_URL loses its users on
// restart, so it is a laptop rather than a deployment and still starts.
func requireAllowedOrigins() {
	if !boolEnv("AUTH_ENABLED") || os.Getenv("DATABASE_URL") == "" {
		return
	}
	if len(splitEnv("ALLOWED_ORIGINS")) > 0 {
		return
	}
	log.Fatal("AUTH_ENABLED with a DATABASE_URL but no ALLOWED_ORIGINS: the Origin check on every write " +
		"would permit any site, and an emailed link would point wherever the requesting client's Host header says; " +
		"set ALLOWED_ORIGINS to this app's public origin")
}

// durationEnv parses a Go duration env var, yielding 0 when it is unset, unparseable or not positive, which callers read as "keep the built-in default".
func durationEnv(key string) time.Duration {
	d, err := time.ParseDuration(os.Getenv(key))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// boolEnv reports whether an env var is set to a truthy value (default false).
func boolEnv(key string) bool { return boolEnvDefault(key, false) }

// boolEnvDefault parses a boolean env var, falling back to def when unset or
// unparseable. Accepts 1/t/true/etc. via strconv.ParseBool.
func boolEnvDefault(key string, def bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// buildSHA is set by the build: -ldflags "-X main.buildSHA=$(git rev-parse HEAD)".
// A developer's own `go build` leaves it empty, and /api/version says unknown rather
// than guessing. It is compiled in rather than read from the env, so it cannot drift from the binary.
var buildSHA string

// storeOpenWait is how long the server waits for its database at boot. The chart's
// startupProbe allows the same five minutes.
var storeOpenWait = 5 * time.Minute

// openStore retries while the database cannot be reached, so a server that starts
// before Postgres waits for it in place of exiting and restarting.
func openStore(databaseURL string) (store.Store, error) {
	deadline := time.Now().Add(storeOpenWait)
	for {
		st, err := store.Open(context.Background(), databaseURL)
		if err == nil || time.Now().After(deadline) {
			return st, err
		}
		log.Printf("database not ready, retrying in 2s: %v", err)
		time.Sleep(2 * time.Second)
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "selftest" {
		os.Exit(selftest())
	}
	// Before the first dial, so the answer does not depend on the database being up.
	requireAllowedOrigins()

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	// Default (no DATABASE_URL): in-memory store, no database required. A
	// DATABASE_URL selects the optional Postgres store instead.
	st, err := openStore(os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	// CONNECTOR_ENROLLMENT_TOKEN_TTL moves how long a freshly minted enrollment token stays redeemable; 0 keeps store.DefaultEnrollmentTokenTTL.
	enrollTTL := durationEnv("CONNECTOR_ENROLLMENT_TOKEN_TTL")
	// Examples stay out of the store; the Library reads them from the embed.
	switch s := st.(type) {
	case *store.Memory:
		s.EnrollmentTokenTTL = enrollTTL
		s.RequireOwner = boolEnv("AUTH_ENABLED")
	case *store.Postgres:
		s.EnrollmentTokenTTL = enrollTTL
		s.RequireOwner = boolEnv("AUTH_ENABLED")
	}
	// Connector + run stores share the workflow store's backend: Memory when no
	// DATABASE_URL, Postgres otherwise. Both concrete stores implement every store
	// interface, so a single type assertion covers all three. A store that somehow
	// does not (there is none today) leaves the connector surface unmounted.
	connectors, _ := st.(store.ConnectorStore)
	runs, _ := st.(store.RunStore)
	triggers, _ := st.(store.TriggerStore)
	sources, _ := st.(store.SourceStore)
	commands, _ := st.(store.CommandStore)
	dispatchScopes, _ := st.(store.DispatchScopeStore)
	saSpecs, _ := st.(store.SASpecStore)
	idempotency, _ := st.(store.IdempotencyStore)
	ephemeralNamespaces, _ := st.(store.EphemeralNamespaceStore)
	schedules, _ := st.(store.ScheduleStore)
	installations, _ := st.(store.GitHubInstallationStore)
	artifactTokens, _ := st.(store.ArtifactTokenStore)

	// Command fan-out between the run REST surface and the connector's Commands stream.
	dispatcher := api.NewDispatcher()
	// The queue a restart redelivers from, and that a second replica claims through.
	dispatcher.Store = commands
	if err := dispatcher.Restore(); err != nil {
		log.Printf("clear stale connector commands: %v", err)
	}
	// Picks up commands other replicas enqueued, and replies they hold for waiters here.
	go dispatcher.Run(context.Background())

	// Run-status fan-out: the connector reports to one replica, browsers watch all.
	runEvents := api.NewRunEvents()
	if bus, ok := st.(store.RunEventBus); ok && runs != nil {
		runEvents.Bus = bus
		// A failure here costs live frames across replicas, not correctness: poll repairs it.
		if err := runEvents.Start(context.Background(), runs); err != nil {
			log.Printf("run events: cross-replica fan-out unavailable: %v", err)
		}
	}

	srv := &api.Server{
		BuildSHA:  buildSHA,
		Store:     st,
		Publisher: git.NewGitHub(),
		// Credentialed-CORS allowlist, honoured regardless of AUTH_ENABLED so the
		// self-host / auth-off cross-origin case (vite :5173 -> api :8080) works in
		// a browser. Empty keeps the historical wide-open "*" (no credentials).
		AllowedOrigins: splitEnv("ALLOWED_ORIGINS"),
		// Reverse-proxy CIDRs whose X-Forwarded-For is honoured for client-IP
		// extraction. Empty (the default) trusts no proxy, so XFF is ignored and the
		// transport peer is used. Set it to the private address the proxy reaches us on.
		TrustedProxies:      trustedProxiesEnv(),
		Connectors:          connectors,
		Sources:             sources,
		DispatchScopes:      dispatchScopes,
		SASpecs:             saSpecs,
		EphemeralNamespaces: ephemeralNamespaces,
		Idempotency:         idempotency,
		Runs:                runs,
		Schedules:           schedules,
		Installations:       installations,
		Triggers:            triggers,
		Dispatcher:          dispatcher,
		Events:              runEvents,
		// Enrollment helm command parameters. Empty falls back to public defaults.
		ConnectorChart:   os.Getenv("CONNECTOR_CHART"),
		DagweaveEndpoint: os.Getenv("PUBLIC_DAGWEAVE_ENDPOINT"),
		// Shared GitHub App webhook secret. Empty leaves the github push receiver
		// unmounted; set it (and point the App's webhook at /api/webhooks/github) to
		// enable push triggers.
		GitHubWebhookSecret: os.Getenv("GITHUB_WEBHOOK_SECRET"),
		ArtifactTokens:      artifactTokens,
		// A registrable domain of its own, never a subdomain of the app's; empty mints nothing and leaves every artifact the download link it is today.
		ArtifactOrigin: strings.TrimRight(os.Getenv("ARTIFACT_ORIGIN"), "/"),
		ArtifactBytes:  api.NewConnectorArtifactSource(dispatcher),
		ArtifactLinks:  api.NewConnectorArtifactLinks(dispatcher),
		// The same value on every replica, or a handle one signed is refused by the next.
		RunUploadSecret: os.Getenv("RUN_UPLOAD_SECRET"),
		// The aud a GitHub Actions job must request its ID token for: this install's own APP_BASE_URL unless set, and the plain string dagweave with neither.
		GitHubOIDC: api.NewGitHubOIDC(cmp.Or(os.Getenv("GITHUB_OIDC_AUDIENCE"), strings.TrimRight(os.Getenv("APP_BASE_URL"), "/"))),
	}

	// WFT registry (Phase B). Both Memory and Postgres stores implement
	// TemplateStore, so the ?mode=registry compile path works with or without a
	// database. It stays opt-in per request (mode=registry); the default and Phase
	// A content-hash decomposed paths are unaffected.
	if ts, ok := st.(store.TemplateStore); ok {
		srv.Templates = ts
	}

	// Audit trail, gated by AUDIT_ENABLED. Off by default, so no events are recorded.
	// Both stores implement AuditStore, so it works with or without a database.
	if boolEnv("AUDIT_ENABLED") {
		if a, ok := st.(store.AuditStore); ok {
			srv.Audit = a
			go srv.RunAuditReadSweep(context.Background())
		}
	}

	// Auth is opt-in. Unset leaves every route public and the store single-tenant.
	//
	// To enable auth in production an operator sets, all at once:
	//   AUTH_ENABLED=true
	//   DATABASE_URL=postgres://...            (session + user storage; required)
	//   ALLOWED_ORIGINS=https://your-server.dagweave.com   (credentialed-CORS allowlist)
	//   COOKIE_SECURE=true                     (default; only lower for http dev)
	// No signing secret is needed: session tokens are opaque 256-bit random
	// values, stored only as SHA-256 hashes, and passwords are argon2id with a
	// per-hash salt. Nothing is HMAC-signed, so there is no SESSION_SECRET to
	// set.
	if boolEnv("AUTH_ENABLED") {
		authStore, err := openAuthStore(context.Background(), os.Getenv("DATABASE_URL"), st)
		if err != nil {
			log.Fatal(err)
		}
		srv.Auth = &api.Auth{
			Sessions: auth.NewSessions(authStore, 0),
			Store:    authStore,
			// Secure cookies by default; set COOKIE_SECURE=false for local http dev.
			SecureCookie: boolEnvDefault("COOKIE_SECURE", true),
		}
		log.Print("auth enabled")
		// Open unless said otherwise, so a self-hosted box keeps its Sign up tab.
		if !boolEnvDefault("PUBLIC_SIGNUP_ENABLED", true) {
			srv.Auth.SignupClosed = true
			log.Print("public signup closed: accounts come from a superadmin letting an address in, or a team invite")
		}
		// Nothing else knows this deployment's public origin, so say at boot whether the write-time Origin check has anything to work with.
		if len(srv.AllowedOrigins) == 0 {
			log.Print("WARNING: ALLOWED_ORIGINS is unset, so a cross-site write is refused by the X-Requested-With header alone; set it to the app's public origin")
		} else {
			log.Printf("csrf: a write must carry one of these origins, or none at all: %s", strings.Join(srv.AllowedOrigins, ", "))
		}
		// Superadmin allowlist: ADMIN_EMAILS is a comma-separated list of emails that may
		// reach the cross-team admin stats surface. Normalised (trimmed, lowercased) into a
		// set so the request-time check is a map lookup. Unset means no superadmins, and the
		// /api/admin/* routes 404 for everyone. Env-based, mirroring the ADMIN_EMAIL seed; no
		// DB column.
		if emails := splitEnv("ADMIN_EMAILS"); len(emails) > 0 {
			set := make(map[string]bool, len(emails))
			for _, e := range emails {
				set[auth.NormalizeEmail(e)] = true
			}
			srv.Auth.AdminEmails = set
			log.Printf("superadmin stats enabled for %d email(s)", len(set))
		}
		// Superadmin logins can include a bot's test account, which is nobody to mail an ask to.
		srv.Auth.OperatorEmail = strings.TrimSpace(os.Getenv("OPERATOR_EMAIL"))
		// Email verification and password reset, gated by EMAIL_VERIFICATION_ENABLED. Off by
		// default: no verification email on signup, no onboarding gate, and /api/auth/me
		// reports emailVerified untouched. When on, an unverified user may own exactly one
		// workflow of at most ten nodes (enforced server-side at create/update). The mailer is
		// pluggable: ConsoleMailer (default) logs the link so dev works end to end; ResendMailer
		// is selected only when RESEND_API_KEY is set. APP_BASE_URL is the origin used to build
		// emailed links (falls back to the request origin). Invites build links from it too, so
		// it is read whether or not verification is on.
		srv.Auth.BaseURL = os.Getenv("APP_BASE_URL")
		if boolEnv("EMAIL_VERIFICATION_ENABLED") {
			if tokens, ok := authStore.(auth.VerificationStore); ok {
				srv.Auth.EmailVerification = true
				srv.Auth.Tokens = tokens
				srv.Auth.Mailer = mailer.New(os.Getenv("RESEND_API_KEY"), os.Getenv("MAIL_FROM"))
				log.Print("email verification enabled")
				// mailer.New falls back to ConsoleMailer on an empty key, which is right
				// for dev and silent in production: verification stays required and every
				// link goes to this log instead of to the person who just signed up. The
				// line above says "enabled" either way, so this one says which mailer it got.
				if os.Getenv("RESEND_API_KEY") == "" {
					log.Print("RESEND_API_KEY is unset, so verification mail is only logged here and never sent: " +
						"anyone signing up is asked to verify and cannot, because the link reaches nobody")
				}
			}
		}
		// With neither of these the reset link is built from the caller's Host header, and that link is the account.
		if srv.Auth.EmailVerification && srv.Auth.BaseURL == "" && len(srv.AllowedOrigins) == 0 {
			log.Fatal("email verification is on but neither APP_BASE_URL nor ALLOWED_ORIGINS is set, " +
				"so a password-reset link would point wherever the requesting client's Host header says; " +
				"set APP_BASE_URL to this app's public origin")
		}
		// App-based MFA, gated by MFA_ENABLED. Off by default: the enroll/confirm/disable
		// routes stay unregistered, login never steps up, and /api/auth/me reports mfaEnabled
		// untouched. When on, each user may opt in to a TOTP second factor confirmed with a
		// code; a password login for an enrolled user then requires a TOTP or recovery code
		// before a session is issued. MFA_ISSUER labels the account in the authenticator app
		// (defaults to "dagweave"). Only password login is covered; the GitHub OAuth path
		// issues a session directly.
		if !boolEnv("MFA_ENABLED") {
			warnIfEnrolledWithMFAOff(context.Background(), authStore)
		}
		if boolEnv("MFA_ENABLED") {
			if mfaStore, ok := authStore.(auth.MFAStore); ok {
				srv.Auth.MFA = true
				srv.Auth.MFAStore = mfaStore
				srv.Auth.Issuer = os.Getenv("MFA_ISSUER")
				log.Print("app-based mfa enabled")
				// Passkeys / WebAuthn, a second factor reusing the same step-up. The Relying Party
				// needs a registrable domain (WEBAUTHN_RP_ID, e.g. dagweave.com) and its permitted
				// origins (WEBAUTHN_RP_ORIGINS). When unset, defaults are derived from the existing
				// base-URL / CORS wiring so dev works with no extra config. If nothing can be
				// derived the passkey routes stay disabled (a 404) and we warn; TOTP still works.
				rpID := os.Getenv("WEBAUTHN_RP_ID")
				if rpID == "" {
					rpID = hostOf(os.Getenv("APP_BASE_URL"))
				}
				if rpID == "" {
					rpID = hostOf(first(splitEnv("ALLOWED_ORIGINS")))
				}
				rpOrigins := splitEnv("WEBAUTHN_RP_ORIGINS")
				if len(rpOrigins) == 0 && os.Getenv("APP_BASE_URL") != "" {
					rpOrigins = []string{strings.TrimRight(os.Getenv("APP_BASE_URL"), "/")}
				}
				if len(rpOrigins) == 0 {
					rpOrigins = splitEnv("ALLOWED_ORIGINS")
				}
				if wa, err := api.BuildWebAuthn(rpID, srv.Auth.Issuer, rpOrigins); err != nil {
					log.Printf("WARNING: MFA is on but passkey (WebAuthn) support is disabled: %v; set WEBAUTHN_RP_ID and WEBAUTHN_RP_ORIGINS to enable it", err)
				} else {
					srv.Auth.WebAuthn = wa
					log.Printf("passkey (webauthn) mfa enabled (rp id %q)", rpID)
				}
			}
		}
		// Optional single admin for a self-host deploy with no open signup; the allowlist goes in so a seeded superadmin password fails the boot.
		created, err := auth.SeedAdmin(context.Background(), authStore,
			os.Getenv("ADMIN_EMAIL"), os.Getenv("ADMIN_PASSWORD"), srv.Auth.AdminEmails)
		if err != nil {
			log.Fatal(err)
		}
		if created {
			log.Print("seeded admin user from ADMIN_EMAIL")
		}
		// A self-hosted install's own connector enrols with the token the chart put in a Secret both sides read, so nobody pastes one. The row is the first seeded admin's, whose personal team shares the user's id, and installTeam is that team for an admin named later.
		installTeam := ""
		if token := os.Getenv("CONNECTOR_ENROLMENT_TOKEN"); token != "" {
			seeder, ok := connectors.(store.ConnectorSeeder)
			if !ok {
				log.Fatal("CONNECTOR_ENROLMENT_TOKEN is set but this store cannot seed a connector")
			}
			admin, err := authStore.UserByEmail(context.Background(), os.Getenv("ADMIN_EMAIL"))
			if err != nil {
				log.Fatalf("CONNECTOR_ENROLMENT_TOKEN needs ADMIN_EMAIL to name the account that owns the connector: %v", err)
			}
			id, owner, created, err := seeder.SeedConnector(admin.ID, api.BundledConnectorName, token)
			if err != nil {
				log.Fatal(err)
			}
			installTeam = owner
			srv.BundledConnector = true
			if created {
				log.Printf("seeded connector %s from CONNECTOR_ENROLMENT_TOKEN", id)
			}
		}
		// The same loop writes the counters and cuts their retention, so a store with a ledger gets both or neither.
		if usage, ok := authStore.(auth.APIUsageStore); ok {
			srv.APIUsage = api.NewAPIUsageRecorder(usage)
			go srv.APIUsage.Run(context.Background())
			log.Print("per-token api usage counters enabled")
		}
		// Team substrate, gated by TEAMS_ENABLED. Off by default, in which case ownerID
		// stays user.ID. When on, every user gets a personal team (id = user.id) so owner_id
		// already means "personal team" with no row rewrite, and the resolver prefers the
		// session's active team.
		if boolEnv("TEAMS_ENABLED") {
			srv.TeamsEnabled = true
			if ts, ok := authStore.(auth.TeamStore); ok {
				n, err := auth.SeedTeams(context.Background(), ts)
				if err != nil {
					log.Fatal(err)
				}
				log.Printf("teams enabled; backfilled %d personal team(s)", n)
			}
		}
		// The chart's first team name and team API token, so an install can be driven without a browser.
		if err := srv.SeedInstallTeam(context.Background(), os.Getenv("ADMIN_EMAIL"), installTeam, os.Getenv("TEAM_NAME"), os.Getenv("TEAM_API_TOKEN")); err != nil {
			log.Fatal(err)
		}
		// Authorization seam, gated by RBAC_ENABLED. Off by default: srv.Authz stays nil and
		// every handler's authorize() call skips the Can() check, so the store's owner_id
		// scoping is the sole gate. When on, the default EmbeddedChecker resolves each request
		// against relation_tuples plus the caller's coarse team role. OpenFGA (FGAChecker)
		// swaps in behind the same seam when RBAC_BACKEND=fga.
		if boolEnv("RBAC_ENABLED") {
			switch os.Getenv("RBAC_BACKEND") {
			case "fga":
				fgaToken := os.Getenv("OPENFGA_API_TOKEN")
				checker, err := api.BuildFGAChecker(authStore, srv.TeamsEnabled, installations,
					os.Getenv("OPENFGA_API_URL"), os.Getenv("OPENFGA_STORE_ID"), os.Getenv("OPENFGA_MODEL_ID"), fgaToken)
				if err != nil {
					log.Fatal(err)
				}
				srv.Authz = checker
				if fgaToken == "" {
					// Not fatal: OpenFGA's own default is no auth, and refusing would be inventing a policy for a backend nothing deploys yet.
					log.Print("WARNING: OPENFGA_API_TOKEN is unset, so every authorization call goes out unauthenticated and the store is open to anything that can reach it")
				}
				log.Print("rbac enabled (openfga backend)")
			default:
				srv.Authz = api.BuildEmbeddedChecker(authStore, srv.TeamsEnabled, installations)
				log.Print("rbac enabled (embedded backend)")
			}
			// The trail is read even with AUDIT_ENABLED off, since it may hold rows from when it was on.
			trail, _ := st.(store.AuditStore)
			srv.MoveTemplateShares(context.Background(), trail)
			// In the background, since it reads who holds every shared thing in every team.
			go srv.CleanUpShares(context.Background())
		}
		// Optional "Sign in with GitHub". Needs the OAuth app credentials and the
		// callback URL registered on that app.
		if id, secret := os.Getenv("GITHUB_CLIENT_ID"), os.Getenv("GITHUB_CLIENT_SECRET"); id != "" && secret != "" {
			srv.Auth.GitHub = api.NewGitHubOAuth(id, secret, os.Getenv("GITHUB_OAUTH_REDIRECT_URL"))
			log.Print("github oauth login enabled")
		}
		// The same for Google, and this client is also the one a team's SSO connection runs through.
		if id, secret := os.Getenv("GOOGLE_CLIENT_ID"), os.Getenv("GOOGLE_CLIENT_SECRET"); id != "" && secret != "" {
			redirect := os.Getenv("GOOGLE_OAUTH_REDIRECT_URL")
			srv.Auth.Google = api.NewGoogleOAuth(id, secret, redirect)
			// The verify callback is derived from this one by swapping the last path
			// segment, so any other shape yields an empty second redirect and the
			// domain-check popup dies at Google with nothing in our logs. Enforcement
			// is gated on that check passing, so the whole feature stalls there.
			if !strings.HasSuffix(redirect, "google/callback") {
				log.Printf("WARNING: GOOGLE_OAUTH_REDIRECT_URL is %q, which does not end in google/callback, so the SSO domain check has no callback to return to and no team can finish enabling SSO", redirect)
			}
			log.Print("google oauth login enabled")
		}
		// The operator's own OpenID Connect provider. Discovery is read here, so a wrong issuer
		// stops the server at boot rather than at somebody's first sign-in. An issuer
		// that does not answer leaves its button off and is tried again in the background.
		if issuer := os.Getenv("OIDC_ISSUER"); issuer != "" {
			redirect := os.Getenv("OIDC_REDIRECT_URL")
			err := srv.Auth.StartOIDC(context.Background(), api.OIDCConfig{
				Issuer:       issuer,
				ClientID:     os.Getenv("OIDC_CLIENT_ID"),
				ClientSecret: os.Getenv("OIDC_CLIENT_SECRET"),
				RedirectURL:  redirect,
				Scopes:       strings.Fields(os.Getenv("OIDC_SCOPES")),
				GroupsClaim:  os.Getenv("OIDC_GROUPS_CLAIM"),
				Name:         os.Getenv("OIDC_NAME"),
			})
			if err != nil {
				log.Fatal(err)
			}
			if !strings.HasSuffix(redirect, "oidc/callback") {
				log.Printf("WARNING: OIDC_REDIRECT_URL is %q, which does not end in oidc/callback, so the SSO domain check has no callback to return to", redirect)
			}
			log.Printf("oidc login configured for %s", issuer)
		}
		// The client an instance admin sets up in the app. It goes live here when it was enforced, and on enforcing without a restart.
		srv.Auth.InstanceAdminEmail = os.Getenv("ADMIN_EMAIL")
		if is, ok := authStore.(auth.InstanceOIDCStore); ok {
			srv.Auth.InstanceOIDC = is
			if err := srv.StartInstanceOIDC(context.Background()); err != nil {
				log.Printf("WARNING: the sign-in provider saved on the setup page did not load: %v", err)
			} else if os.Getenv("OIDC_ISSUER") == "" {
				log.Print("setup-page oidc settings loaded")
			}
		}
		// The operator's own SAML 2.0 identity provider, read here for the same reasons.
		if metadata := os.Getenv("SAML_IDP_METADATA_URL"); metadata != "" {
			err := srv.Auth.StartSAML(context.Background(), api.SAMLConfig{
				MetadataURL:     metadata,
				BaseURL:         os.Getenv("APP_BASE_URL"),
				CertificatePEM:  os.Getenv("SAML_SP_CERT"),
				KeyPEM:          os.Getenv("SAML_SP_KEY"),
				GroupsAttribute: os.Getenv("SAML_GROUPS_ATTRIBUTE"),
				EmailAttribute:  os.Getenv("SAML_EMAIL_ATTRIBUTE"),
				Name:            os.Getenv("SAML_NAME"),
			})
			if err != nil {
				log.Fatal(err)
			}
			log.Printf("saml login configured for %s", metadata)
		}
		// The group sync needs a service account on top, plus domain-wide delegation the domain's super admin grants.
		if sa, key := os.Getenv("GOOGLE_SA_EMAIL"), os.Getenv("GOOGLE_SA_PRIVATE_KEY"); sa != "" && key != "" {
			srv.Directory = api.NewGoogleDirectory(sa, key)
			log.Print("google group sync enabled")
		}
	}

	// GitHub App outbound client. Independent of AUTH_ENABLED: it is the App-identity
	// credential source (short-lived installation tokens and installation/repo enumeration)
	// behind Publish-via-app, the repo dropdown and git-import. Disabled by default:
	// NewFromEnv returns a nil Client unless GITHUB_APP_ID and the App private key
	// (GITHUB_APP_PRIVATE_KEY inline PEM, or GITHUB_APP_PRIVATE_KEY_PATH) are set, and
	// then srv.GitHubApp stays nil and the App surface is inert. A bad key is fatal so
	// misconfiguration surfaces at boot rather than on first use.
	ghApp, err := ghapp.NewFromEnv()
	if err != nil {
		log.Fatal(err)
	}
	if ghApp != nil {
		srv.GitHubApp = ghApp
		log.Print("github app client enabled")
		// The refusal a user meets names no variable, so this is the only place the two are said.
		if !ghApp.OAuthConfigured() {
			log.Print("WARNING: GITHUB_APP_CLIENT_ID and GITHUB_APP_CLIENT_SECRET are unset, so nobody can connect a GitHub account here; " +
				"these are the App's own OAuth pair from its settings page, not GITHUB_CLIENT_ID/GITHUB_CLIENT_SECRET, which belong to Sign in with GitHub")
		}
	}

	// The archive and pod-event reads travel the connector command stream, which
	// embedded and remote connectors share.
	srv.Archive = api.ConnectorSources{Dispatcher: dispatcher}
	srv.PodEvents = api.ConnectorSources{Dispatcher: dispatcher}
	srv.PodLogs = api.ConnectorSources{Dispatcher: dispatcher}

	// Log source selection. The default is ArtifactLogSource, so
	// GET /api/runs/{id}/nodes/{nodeId}/logs serves the stored LogRef pointer. When
	// LOKI_URL is set, a LokiLogSource takes over: it injects the tenant (X-Scope-OrgID = the
	// caller's owning team) and the workflow + node labels server-side, so the client never
	// controls the selector.
	if lokiURL := os.Getenv("LOKI_URL"); lokiURL != "" {
		srv.LokiURL = lokiURL
		srv.LogSource = api.NewLokiLogSource(lokiURL)
		log.Print("loki log source enabled")

		// The write half, so Loki itself never has to be reachable from a user's cluster.
		srv.LogIngest = api.NewLokiIngest(lokiURL, connectors)
		log.Print("connector log ingest enabled")

		// Meters what each team logs, off the same URL: no logs hosted here, no meter.
		if usage, ok := st.(store.LogUsageStore); ok {
			sampler := api.NewLogUsageSampler(lokiURL, usage)
			sampler.Interval = durationEnv("LOG_USAGE_POLL_INTERVAL")
			go sampler.Run(context.Background())
			log.Print("log usage sampler enabled")
		} else {
			log.Print("log usage sampler off (store keeps no usage ledger)")
		}
	}

	// Cron scheduler: fires enabled cron triggers whose persisted NextFireAt has
	// come due. Only started when a trigger store is configured; a 30s poll sits
	// well under cron's 1-minute granularity. Restart-safe via ClaimCronFire CAS.
	if triggers != nil {
		go srv.NewScheduler(30 * time.Second).Run(context.Background())
	}

	// Connector contract server: the in-cluster connector dials dagweave outbound over
	// ConnectRPC. OuterHandler mounts those endpoints alongside the /api surface and wraps
	// the whole thing in h2c so the command server-stream can use plaintext HTTP/2. The stub
	// is always mounted and returns Unimplemented until the RPCs are filled in.
	connector := api.NewConnectorService(connectors, runs, dispatcher, runEvents)
	// CONNECTOR_TARGET_VERSION pins the self-update target. Pin a version nobody published and the connectors go offline.
	connector.TargetVersion = strings.TrimSpace(os.Getenv("CONNECTOR_TARGET_VERSION"))
	connector.Audit = srv.Audit
	// A per-run namespace goes when its run does; nothing in Kubernetes does this for us.
	connector.Namespaces = srv
	// Otherwise the target follows the connector's newest release, so shipping one stops meaning restart this server.
	if connector.TargetVersion == "" && connectors != nil {
		apiBase, releaseRepo := api.DefaultGitHubAPIBase, api.DefaultConnectorReleaseRepo
		if v := strings.TrimSpace(os.Getenv("GITHUB_API_URL")); v != "" {
			apiBase = v
		}
		if v := strings.TrimSpace(os.Getenv("CONNECTOR_RELEASE_REPO")); v != "" {
			releaseRepo = v
		}
		// ghApp is nil when the App is unconfigured, and a nil *ghapp.Client in an
		// interface is not a nil interface: the poll's own nil check would pass and
		// then call a method on nothing. Hand it the interface only when there is one.
		var relTok api.ReleaseTokenSource
		if ghApp != nil {
			relTok = ghApp
		}
		go connector.PollReleaseTarget(context.Background(), apiBase, releaseRepo, api.ConnectorReleasePoll, relTok)
	}

	// Run-failure notifications. Wired only when the auth store is a TeamStore (the
	// settings live on the team). The mailer defaults to the console transport (logs the
	// alert, works with no provider); Slack posts to each team's configured incoming
	// webhook. A team with the toggle off or no channel configured makes NotifyRunFailed a
	// no-op. Every send is best-effort and never blocks a connector status update.
	// offlineNotifier is the same notifier hoisted for the connector reaper below,
	// which needs its NotifyConnectorOffline method (a wider interface than the
	// RunFailureNotifier field on ConnectorService). Nil when notifications are off.
	var offlineNotifier api.ConnectorOfflineNotifier
	if srv.Auth != nil {
		if ts, ok := srv.Auth.Store.(auth.TeamStore); ok {
			notifyMailer := mailer.New(os.Getenv("RESEND_API_KEY"), os.Getenv("MAIL_FROM"))
			nf := api.NewRunNotifier(ts, srv.Auth.Store, st,
				notifyMailer, &notify.SlackNotifier{HTTP: http.DefaultClient}, os.Getenv("APP_BASE_URL"))
			connector.Notifier = nf
			offlineNotifier = nf
			log.Print("run-failure notifications enabled")
		}
	}

	// Report a github-triggered run's result back to the commit that started it, as
	// a check run. Needs the App (GITHUB_APP_ID + private key) and the checks:write
	// permission accepted on each installation; without the App this stays nil and
	// nothing is posted. It reports only runs the webhook dispatched.
	var runChecks api.RunCheckReporter
	if srv.GitHubApp != nil {
		runChecks = api.NewGitHubChecks(srv.GitHubApp, st, os.Getenv("APP_BASE_URL"))
		connector.Checks = runChecks
		log.Print("github check runs enabled")
	}

	// Stuck-run reaper: a run dispatched to an offline or absent connector sits at
	// PENDING forever (nothing acks it, the command buffer is lost on restart, and
	// the failure alert only fires on a real terminal FAILED). The reaper sweeps
	// every minute and moves any unacked run at PENDING past 15 minutes to
	// FAILED with a clear message, through the same status path a connector
	// report uses, so it fires the run-failure notifier (shared with the connector
	// service) and updates any live viewer. Started only when a run store exists.
	if runs != nil {
		// The day is the second bound, over the acked runs the fifteen minutes spares; the number is argued on RunReaper.AbandonedTimeout.
		reaper := srv.NewRunReaper(time.Minute, 15*time.Minute, 24*time.Hour)
		reaper.Notifier = connector.Notifier
		reaper.Checks = runChecks
		go reaper.Run(context.Background())
	}

	// Adopted runs past retention: a week once they succeeded, a month once they failed.
	if p, ok := st.(store.AdoptedRunPruner); ok && runs != nil {
		go api.RunAdoptedRunSweep(context.Background(), p)
	}

	// Five seconds because the wait is somebody staring at a run that has not started, not a background chore.
	if runs != nil {
		srv.RunFailures = connector.Notifier
		srv.RunChecks = runChecks
		srv.Queue = srv.NewRunQueue(5 * time.Second)
		go srv.Queue.Run(context.Background())
	}

	// Namespace reconcile: the third and slowest of the three things that delete an
	// ephemeral namespace, after the run's own terminal transition and the
	// connector's in-cluster sweep. It survives a connector being offline for a week,
	// because the delete waits on the durable command queue until the connector
	// reconnects. Started only when the store keeps the ledger.
	if ephemeralNamespaces != nil {
		go srv.NewNamespaceReaper(0).Run(context.Background())
	}

	// Connector-offline reaper: nothing pushes an alert when a connector stops
	// heart-beating (offline is only derived at read time). This sweep flips a
	// connector to offline past the staleness threshold and alerts its owner once
	// per outage over the shared notify channels. Started when a connector store
	// exists; a nil notifier still lets it persist the offline transition.
	if connectors != nil {
		creaper := srv.NewConnectorReaper(time.Minute)
		creaper.Notifier = offlineNotifier
		go creaper.Run(context.Background())
	}

	// Connector health counters and their alert. CONNECTOR_ALERT_EMAIL is its own
	// address so an ask to the operator (OPERATOR_EMAIL) can stay quiet while this one reaches somebody.
	srv.ConnectorHealth = connector.Health
	go connector.Health.Run(context.Background())
	alertTo := strings.TrimSpace(os.Getenv("CONNECTOR_ALERT_EMAIL"))
	if alertTo == "" {
		alertTo = strings.TrimSpace(os.Getenv("OPERATOR_EMAIL"))
	}
	if to := alertTo; to != "" && srv.Auth != nil && srv.Auth.Mailer != nil {
		srv.ConnectorAlert = func(ctx context.Context, subject, body string) error {
			return srv.Auth.Mailer.SendOperatorNotice(ctx, to, "", subject, body)
		}
		go srv.NewConnectorHealthWatcher().Run(context.Background())
	} else {
		log.Print("connector health alerts off (set CONNECTOR_ALERT_EMAIL; needs auth and a mailer)")
	}

	// Dependency updates that stop landing. Needs the App to see
	// the pull requests and the store's own rows to see whether CI started anything.
	// A nil *ghapp.Client in an interface is not a nil interface, so it is handed
	// over only when the App is configured, as PollReleaseTarget's is.
	owners := splitEnv("UPDATE_WATCH_OWNERS")
	if srv.GitHubApp != nil && len(owners) == 0 {
		log.Print("update watch off: UPDATE_WATCH_OWNERS names no account, and the App also reaches every account that installed it")
	}
	if srv.GitHubApp != nil && len(owners) > 0 {
		watch := &api.UpdateWatch{
			GitHub:  srv.GitHubApp,
			Owners:  owners,
			PingURL: strings.TrimSpace(os.Getenv("UPDATE_WATCH_PING_URL")),
		}
		if starts, ok := st.(store.GitHubRunStarts); ok {
			watch.Runs = starts
		}
		if srv.Auth != nil {
			watch.Mailer = srv.Auth.Mailer
			// Opt-in and its own address: this report is an operator's to act on, and
			// mailing it to a person who cannot fix it is noise they did not ask for.
			watch.To = strings.TrimSpace(os.Getenv("UPDATE_WATCH_EMAIL"))
			watch.AdminLink = strings.TrimRight(os.Getenv("APP_BASE_URL"), "/") + "/api/admin/health/updates"
		}
		srv.Updates = watch
		go watch.Run(context.Background())
		log.Print("update watch enabled")
	}

	log.Printf("listening on %s", addr)
	startEmbeddedConnector(addr)
	hs := api.NewHTTPServer(addr, srv.OuterHandler(connector))
	// A listener of its own, so no Ingress, Gateway or Host header can put the counts in front of the public. Unset serves none.
	if maddr := os.Getenv("METRICS_ADDR"); maddr != "" {
		log.Printf("metrics on %s", maddr)
		go func() {
			if err := api.NewHTTPServer(maddr, srv.MetricsHandler()).ListenAndServe(); err != nil {
				log.Printf("metrics listener: %v", err)
			}
		}()
	}
	drained := make(chan struct{})
	go func() {
		drainOnTerm(hs)
		close(drained)
	}()
	if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-drained
}

// drainOnTerm stops hs gracefully at SIGTERM. The ingress keeps sending new
// requests to a pod for a few seconds after Kubernetes starts stopping it, and a
// server that exits at once leaves those hanging until the gateway answers 504.
// So it serves on for 10 seconds, then gives the requests in flight 15 more,
// inside the default 30 second grace period.
func drainOnTerm(hs *http.Server) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	<-ctx.Done()
	stop()
	log.Print("SIGTERM: serving 10s more while the endpoint is removed")
	time.Sleep(10 * time.Second)
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
