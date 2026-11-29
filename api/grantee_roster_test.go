package api

import (
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

// With no roster to look the grantee up in, nobody is on the owning team.
func TestAGranteeIsNotOnATeamNobodyCanList(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("POST", "/api/grants", nil)
	if s.granteeInOwningTeam(r, authz.Subject{UserID: "stranger"}) {
		t.Fatal("with no team store, a stranger was accepted as a teammate of the owning team")
	}
}
