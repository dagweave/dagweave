// The verify callback is derived from the login one by swapping the last path
// segment, so a redirect URL of any other shape leaves it empty and the SSO
// domain check dies at Google with nothing in our logs. Enforcement is gated on
// that check, so the feature stalls with no error anywhere.
package main

import (
	"strings"
	"testing"
)

func TestBootSaysWhenTheGoogleRedirectCannotDeriveAVerifyCallback(t *testing.T) {
	bin := buildServer(t)
	const warn = "does not end in google/callback"

	env := func(redirect string) []string {
		return []string{
			// Memory store: an unreachable database kills the boot before
			// it reaches the Google block, so the warning could never be observed.
			"AUTH_ENABLED=true",
			"ALLOWED_ORIGINS=https://app.dagweave.com",
			"GOOGLE_CLIENT_ID=id",
			"GOOGLE_CLIENT_SECRET=secret",
			"GOOGLE_OAUTH_REDIRECT_URL=" + redirect,
		}
	}

	t.Run("a redirect that cannot derive one is named", func(t *testing.T) {
		_, logged := boot(t, bin, env("https://app.dagweave.com/oauth2/google")...)
		if !strings.Contains(logged, warn) {
			t.Fatalf("a redirect URL the verify callback cannot be derived from started silently, so the "+
				"first sign is an admin watching the domain-check popup fail at Google\n%s", logged)
		}
	})

	t.Run("the right shape stays quiet", func(t *testing.T) {
		_, logged := boot(t, bin, env("https://app.dagweave.com/api/auth/google/callback")...)
		if strings.Contains(logged, warn) {
			t.Fatalf("the documented redirect URL was warned about, so the warning is noise\n%s", logged)
		}
	})
}
