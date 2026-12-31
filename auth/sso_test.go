package auth

import (
	"strings"
	"testing"
)

// The shared SSO handlers return these for every provider.
func TestSharedSSOErrorsNameNoProvider(t *testing.T) {
	for _, err := range []error{ErrSSONotConfigured, ErrSSONotVerified} {
		for _, p := range []string{"Google", "GitHub", "SAML", "OpenID"} {
			if strings.Contains(err.Error(), p) {
				t.Errorf("%q names %s", err, p)
			}
		}
	}
}
