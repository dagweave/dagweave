// Helpers other tests in this package use: membershipOutage, a team store whose
// membership read fails on demand, and teamSession, which pins a session to a
// team. A guard must not fold a failed membership read into a 403, which a client
// never retries.
package api

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

// membershipOutage is teamsOnServer's store with GetMembership answering err
// instead of reading. Everything else delegates, so the route still works and
// only the one call the guard makes is standing in for a store in trouble.
type membershipOutage struct {
	*auth.MemoryStore
	err error
}

func (m membershipOutage) GetMembership(ctx context.Context, teamID, userID string) (auth.TeamMember, error) {
	// The session gate reads a pinned team before any user is in the context, so only the guard behind it sees the outage.
	if _, behindTheGate := userFromContext(ctx); m.err != nil && behindTheGate {
		return auth.TeamMember{}, m.err
	}
	return m.MemoryStore.GetMembership(ctx, teamID, userID)
}

// teamSession pins a cookie to teamID, which is what s.ownerID reads and so
// which team the handlers act on.
func teamSession(t *testing.T, s *Server, as *auth.MemoryStore, u auth.User, teamID string) string {
	t.Helper()
	token, err := s.Auth.Sessions.Issue(t.Context(), u.ID)
	if err != nil {
		t.Fatalf("Issue %s: %v", u.ID, err)
	}
	if err := as.SetActiveTeam(t.Context(), auth.HashToken(token), teamID); err != nil {
		t.Fatalf("SetActiveTeam %s: %v", teamID, err)
	}
	return token
}
