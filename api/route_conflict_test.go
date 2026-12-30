package api

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// routeGateWaivers names each nil-able field of Server and Auth that mounts no
// routes, and why. Every field not listed here has to be set in
// productionConfigServer (TestEverySeamIsClassified checks this), so a new seam
// added to either struct fails that test until someone classifies it.
var routeGateWaivers = map[string]string{
	"Server.AllowedOrigins":   "the credentialed-CORS allowlist, read by the wrapper rather than gating a route",
	"Server.Directory":        "the Google group reader, consulted on the request path when a session goes stale; nil leaves the sync off and mounts nothing either way",
	"Server.TrustedProxies":   "client-IP extraction for rate limiting and audit, no route of its own",
	"Server.LogSource":        "nil is the ArtifactLogSource default; the logs route mounts either way",
	"Server.Archive":          "nil answers 501 on the archive sync route, which mounts either way",
	"Server.PodEvents":        "nil answers 501 on the step events route, which mounts either way",
	"Server.PodLogs":          "nil leaves the logs route on the artifact default; the route mounts either way",
	"Server.GitHubApp":        "a credential source for git routes that mount regardless",
	"Server.SNSHTTPClient":    "test seam for the SNS receiver's outbound GETs",
	"Server.githubRepos":      "test seam over the App-repo source",
	"Server.githubAppToken":   "test seam over the App install-token source",
	"Server.githubImport":     "test seam over the repo-contents source",
	"Server.githubLinks":      "test seam over what Git links read through",
	"Server.githubClaims":     "test seam over the GitHub-side proof that a caller administers an installation",
	"Server.githubInstallURL": "test seam over the App's own public install URL",
	"Server.authThrottle":     "built lazily on the first auth request",
	"Server.deviceThrottle":   "built lazily on the first dagweave login request",
	"Server.oidcThrottle":     "built lazily on the first GitHub token exchange",
	"Server.GitHubOIDC":       "which audience the GitHub exchange accepts; nil takes the default, and the route mounts with the trust rules either way",
	"Server.mfaThrottle":      "built lazily on the first step-up",
	"Server.mfaNotice":        "built lazily on the first step-up the account cap refuses",
	"Server.Updates":          "the update health route mounts either way; nil makes it say the watch is not running on this deployment",
	"Server.ConnectorHealth":  "the connector health route mounts either way; nil makes it say the counters are off on this deployment",
	"Server.ConnectorAlert":   "nil when no CONNECTOR_ALERT_EMAIL or OPERATOR_EMAIL is set; the test-alert route mounts either way and says so",
	"Server.Queue":            "changes what dispatch does with a run, not which routes exist; the cancel route mounts with the run surface",
	"Server.RunFailures":      "an outbound alerting channel shared with the connector service, no route of its own",
	"Server.RunChecks":        "the outbound report to GitHub, shared with the connector service; nothing inbound to mount",
	"Server.metricsState":     "built lazily on the first scrape or counted request",
	"Auth.oidcLive":           "the sign-in provider an instance admin saved in the app, swapped in at runtime; the setup routes mount on InstanceOIDC either way",
	"Auth.oidcLiveErr":        "why the saved provider is not live, read by the setup check only; nil means it loaded or was never enforced",
	"Server.APIUsage":         "the token routes mount either way; nil counts nothing and the history route reads an empty ledger",
	"Server.now":              "test clock for the single sign-on limit on machines; nil means time.Now, and no route depends on it",
}

// productionConfigServer is a Server with every seam that gates a route surface
// set. Only then can a route conflict surface: Handler panics on one, and a nil
// seam drops the routes it gates instead of registering them. The fakes are the
// ones the tests for those features already use.
func productionConfigServer(t *testing.T) *Server {
	t.Helper()
	st := store.NewMemory()
	as := auth.NewMemoryStore()
	wa, err := BuildWebAuthn("localhost", "dagweave", []string{"http://localhost"})
	if err != nil {
		t.Fatalf("BuildWebAuthn: %v", err)
	}
	return &Server{
		Store:               st,
		Publisher:           &fakePublisher{},
		Connectors:          st,
		Sources:             st,
		DispatchScopes:      st,
		SASpecs:             st,
		EphemeralNamespaces: st,
		Idempotency:         st,
		Runs:                st,
		Triggers:            st,
		Templates:           st,
		Schedules:           st,
		Installations:       st,
		Audit:               st,
		Dispatcher:          NewDispatcher(),
		Events:              NewRunEvents(),
		LogIngest:           NewLokiIngest("http://loki:3100", st),
		Auth: &Auth{
			Sessions:          auth.NewSessions(as, 0),
			Store:             as,
			GitHub:            fakeOAuth{},
			Google:            fakeOAuth{},
			OIDC:              fakeOIDC{},
			SAML:              fakeOIDC{},
			InstanceOIDC:      as,
			EmailVerification: true,
			Tokens:            as,
			Mailer:            &capturingMailer{},
			AdminEmails:       map[string]bool{"admin@test": true},
			MFA:               true,
			MFAStore:          as,
			WebAuthn:          wa,
		},
		Authz:               checkerFor("u1", authz.RoleOwner),
		GitHubWebhookSecret: "shhh",
		TeamsEnabled:        true,
		ArtifactTokens:      st,
		// The mint route needs an origin as well as a store, and one ALLOWED_ORIGINS does not name.
		ArtifactOrigin: "https://dagweaveusercontent.com",
		ArtifactBytes:  &fakeArtifactSource{},
		ArtifactLinks:  NewConnectorArtifactLinks(NewDispatcher()),
		// The upload route is mounted only where there is a key to sign a handle with.
		RunUploadSecret: "shhh-uploads",
	}
}

// TestHandlerBuildsUnderProductionConfig registers the whole route surface and
// fails if any pattern collides. OuterHandler is built too: the webhook, SNS and
// GitHub receivers mount on a different mux ahead of this one.
func TestHandlerBuildsUnderProductionConfig(t *testing.T) {
	s := productionConfigServer(t)

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("Handler panicked with every seam wired: %v", r)
		}
	}()
	if s.Handler() == nil {
		t.Fatal("Handler returned nil")
	}
	if s.OuterHandler(NewConnectorService(s.Connectors, s.Runs, s.Dispatcher, s.Events)) == nil {
		t.Fatal("OuterHandler returned nil")
	}
}

// TestEverySeamIsClassified fails when a nil-able field is added to Server or
// Auth, so the new seam gets classified when it lands.
func TestEverySeamIsClassified(t *testing.T) {
	s := productionConfigServer(t)
	assertSeamsClassified(t, "Server", reflect.ValueOf(s).Elem())
	assertSeamsClassified(t, "Auth", reflect.ValueOf(s.Auth).Elem())
}

// assertSeamsClassified requires every nil-able field of v to be either set or
// waived, and every waiver to still name a field that exists.
func assertSeamsClassified(t *testing.T, prefix string, v reflect.Value) {
	t.Helper()
	seen := map[string]bool{}
	for i := 0; i < v.NumField(); i++ {
		switch v.Field(i).Kind() {
		case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		default:
			continue // a bool or a string cannot be nil, so it cannot go silently absent
		}
		name := prefix + "." + v.Type().Field(i).Name
		seen[name] = true
		if _, waived := routeGateWaivers[name]; waived {
			continue
		}
		if v.Field(i).IsNil() {
			t.Errorf("%s is nil in productionConfigServer: set it if it gates a route surface, or add it to routeGateWaivers saying why it does not", name)
		}
	}
	for name := range routeGateWaivers {
		if strings.HasPrefix(name, prefix+".") && !seen[name] {
			t.Errorf("routeGateWaivers still names %s, which %s no longer has", name, prefix)
		}
	}
}
