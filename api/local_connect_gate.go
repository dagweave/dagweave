package api

import (
	"context"
	"errors"
	"log"

	"github.com/dagweave/dagweave/store"
)

var (
	errLocalOwnerLeft = errors.New("This machine's owner is no longer in this team, so it can't connect. Run dagweave login to connect it to a team you're in.")
	errLocalOwnerRole = errors.New("This machine's owner has a role in this team that can't run workflows, so it can't connect. Ask a team admin to change the role.")
)

// localOwner holds a connected machine to the rule for connecting one, answering
// errLocalOwnerLeft, errLocalOwnerRole or the error of a lookup that failed.
func (s *Server) localOwner(ctx context.Context, c store.Connector) error {
	err := s.machineMember(ctx, c.OwnerID, c.OwnerUserID)
	switch {
	case errors.Is(err, errMachineNotMember):
		return errLocalOwnerLeft
	case errors.Is(err, errMachineRole):
		return errLocalOwnerRole
	}
	return err
}

// localConnectGrace runs on every call on a connector's channel and every log push. A machine whose
// owner has left the team, or has a role there that can't run workflows, is refused
// outright, however that came about: the People page, a group sync or anything
// added later. It is let in again once the owner has such a role. A store that
// cannot answer lets the machine in, so a blip never cuts one off.
func (s *Server) localConnectGrace(ctx context.Context, c store.Connector) error {
	if c.Kind != store.ConnectorKindLocal {
		return nil
	}
	err := s.localOwner(ctx, c)
	if errors.Is(err, errLocalOwnerLeft) || errors.Is(err, errLocalOwnerRole) {
		return err
	}
	if err != nil {
		log.Printf("local connect: membership check for machine %s: %v", c.ID, err)
	}
	return nil
}
