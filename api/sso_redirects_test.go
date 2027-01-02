package api

import (
	"slices"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

type redirectingOIDC struct{ fakeOIDC }

func (redirectingOIDC) redirects() []string {
	return []string{"https://app.test/in", "https://app.test/test"}
}

// A chart-installed server builds its provider after boot, and its addresses still have to be listed.
func TestAProviderSetUpAtRuntimeListsItsRedirects(t *testing.T) {
	s, _, _ := setupServer(t)
	s.Auth.setLiveOIDC(redirectingOIDC{})
	s.Auth.samlBoot.p = redirectingOIDC{}
	want := []string{"https://app.test/in", "https://app.test/test"}
	got := map[string][]string{}
	for _, p := range s.ssoProviders() {
		got[p.ID] = p.Redirects
	}
	for _, id := range []string{auth.ProviderOIDC, auth.ProviderSAML} {
		if !slices.Equal(got[id], want) {
			t.Errorf("%s redirects = %q, want %q", id, got[id], want)
		}
	}
}
