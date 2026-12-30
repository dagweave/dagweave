package api

import (
	"context"
	"errors"
	"log"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

var errLocalOwnerLeft = errors.New("This machine's owner is no longer in this team, so it can't connect. Run dagweave login to connect it to a team you're in.")

// localConnectGrace runs on every call on a connector's channel and every log push. A machine whose
// owner has left the team is refused outright, however they left: the People
// page, a group sync or anything added later. A store that cannot answer lets
// the machine in, so a blip never cuts one off.
func (s *Server) localConnectGrace(ctx context.Context, c store.Connector) error {
	if c.Kind != store.ConnectorKindLocal {
		return nil
	}
	if ts, ok := s.teamStore(); s.TeamsEnabled && ok {
		if _, err := ts.GetMembership(ctx, c.OwnerID, c.OwnerUserID); errors.Is(err, auth.ErrMemberNotFound) {
			return errLocalOwnerLeft
		} else if err != nil {
			log.Printf("local connect: membership check for machine %s: %v", c.ID, err)
		}
	}
	return nil
}
