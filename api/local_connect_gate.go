package api

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

var (
	errLocalOwnerLeft = errors.New("This machine's owner is no longer in this team, so it can't connect. Run dagweave login to connect it to a team you're in.")
	errLocalOwnerRole = errors.New("This machine's owner has a role in this team that can't run workflows, so it can't connect. Ask a team admin to change the role.")
)

var errLocalSignInTooOld = errors.New("This machine's owner hasn't signed in to dagweave through the team's single sign-on recently enough, so it can't connect. Sign in that way, then start the machine again.")

// localConnectGrace runs on every call on a connector's channel and every log push. A machine whose
// owner has left the team, or has a role there that can't run workflows, is refused
// outright, however that came about: the People page, a group sync or anything
// added later. So is one whose owner has gone past the team's single sign-on limit.
// It is let in again once the owner has such a role and a recent enough sign-in. A
// store that cannot answer lets the machine in, so a blip never cuts one off.
func (s *Server) localConnectGrace(ctx context.Context, c store.Connector) error {
	refusal, err := s.machineRefusal(ctx, c)
	if err != nil {
		log.Printf("local connect: checking machine %s: %v", c.ID, err)
	}
	return refusal
}

// machineRefusal says why a machine is turned away, and separately whether a
// read failed, which each caller answers its own way.
func (s *Server) machineRefusal(ctx context.Context, c store.Connector) (refusal, err error) {
	if _, ok := s.teamStore(); !isMachine(c) || !s.TeamsEnabled || !ok {
		return nil, nil
	}
	m, err := s.machineMember(ctx, c.OwnerID, c.OwnerUserID)
	switch {
	case errors.Is(err, errMachineNotMember):
		return errLocalOwnerLeft, nil
	case errors.Is(err, errMachineRole):
		return errLocalOwnerRole, nil
	case err != nil:
		return nil, err
	}
	st, ok := s.ssoStore()
	if !ok {
		return nil, nil
	}
	// This team's own connection: another team the person is on has no say over this machine.
	conn, err := st.SSOConnectionByTeam(ctx, c.OwnerID)
	if errors.Is(err, auth.ErrSSONotConfigured) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !conn.Enforced || conn.VerifiedAt == nil || conn.SignInLimitDays == 0 || m.Role == auth.RoleOwner {
		return nil, nil
	}
	if s.clock().Sub(m.SSOSignedInAt) <= time.Duration(conn.SignInLimitDays)*24*time.Hour {
		return nil, nil
	}
	u, err := s.Auth.Store.UserByID(ctx, c.OwnerUserID)
	if err != nil {
		return nil, err
	}
	bound := inSSODomain(u.Email, conn)
	if !bound {
		if bound, err = s.githubTeamBinds(ctx, u, conn); err != nil {
			return nil, err
		}
	}
	if !bound {
		return nil, nil
	}
	return errLocalSignInTooOld, nil
}

// clock is the time the single sign-on limit is measured by; nil now means time.Now.
func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
