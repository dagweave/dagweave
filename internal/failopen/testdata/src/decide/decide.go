package decide

import (
	"errors"
	"strconv"

	"example.com/seam"
)

type Server struct {
	Teams  seam.TeamStore
	Runs   seam.RunStore
	Config seam.Config
}

func (s *Server) teamStore() (seam.TeamStore, bool) {
	if s.Teams == nil {
		return nil, false // want `teamStore answers nil, false on a missing seam from seam.TeamStore`
	}
	return s.Teams, true
}

// The shape of granteeInOwningTeam: no roster, so the check is skipped.
func (s *Server) granteeInOwningTeam(team, user string) bool {
	ts, ok := s.teamStore()
	if !ok {
		return true // want `granteeInOwningTeam answers true on a missing seam from seam.TeamStore`
	}
	if _, err := ts.Membership(team, user); err != nil {
		return false // want `granteeInOwningTeam answers false on a store error from seam.TeamStore`
	}
	return true
}

// The shape of dispatchScopingEnforced: false is the permissive side here.
func (s *Server) scopingEnforced(owner string) bool {
	ts, ok := s.teamStore()
	if !ok {
		return false // want `scopingEnforced answers false on a missing seam from seam.TeamStore`
	}
	t, err := ts.Team(owner)
	if err != nil {
		return false // want `scopingEnforced answers false on a store error from seam.TeamStore`
	}
	return t.Scoping == "enforce"
}

// The shape of stepUpCapped: the error test is one disjunct of a compound guard.
func (s *Server) stepUpCapped(owner string) bool {
	n, err := s.Runs.Count(owner)
	if err != nil || n < 5 {
		return false // want `stepUpCapped answers false on a store error from seam.RunStore`
	}
	return true
}

// The shape of activeTeamID: a pin returned without the read that verifies it.
func (s *Server) activeTeamID(pinned, user string) string {
	if pinned == "" {
		return ""
	}
	ts, ok := s.teamStore()
	if !ok {
		return pinned // want `activeTeamID answers pinned on a missing seam from seam.TeamStore`
	}
	if _, err := ts.Membership(pinned, user); err != nil {
		return "" // want `activeTeamID answers "" on a store error from seam.TeamStore`
	}
	return pinned
}

// The shape of clusterFullFor: the fault arrives through a helper of this package.
func (s *Server) capReached(owner string) bool {
	n, err := s.countFor(owner)
	if err != nil || n < 0 {
		return false // want `capReached answers false on a store error from seam.RunStore`
	}
	return true
}

func (s *Server) countFor(owner string) (int, error) { return s.Runs.Count(owner) }

// An error result means the function can say it could not tell, so it is not this shape.
func (s *Server) holdsWithError(owner string) (bool, error) {
	n, err := s.Runs.Count(owner)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// err == nil is the branch success takes. verifyStepUpCode reaches its true through one.
func (s *Server) verifyCode(owner, code string) bool {
	n, err := s.Runs.Count(owner)
	if err == nil && strconv.Itoa(n) == code {
		return true
	}
	return false
}

// A struct field that is absent is data, not a fault: registry.Matches reads 16 of these.
func (s *Server) named() bool {
	if s.Config.Name == "" {
		return false
	}
	return true
}

// A stdlib error is not a seam of this system.
func parsed(v string) bool {
	if _, err := strconv.Atoi(v); err != nil {
		return false
	}
	return true
}

// Neither a verdict nor an identity, so it is building a value rather than deciding.
func (s *Server) member(team, user string) seam.Member {
	m, err := s.Teams.Membership(team, user)
	if err != nil {
		return seam.Member{}
	}
	return m
}

var errNoTeam = errors.New("no team")

// The error test is the right-hand disjunct here, and the branch is still the one
// the fault takes. Reading only the left operand walks straight past this.
func (s *Server) capRight(owner string) bool {
	n, err := s.Runs.Count(owner)
	if n < 0 || err != nil {
		return false // want `capRight answers false on a store error from seam.RunStore`
	}
	return true
}

// error need not come last. What exempts this is that it has one at all.
func (s *Server) oddOrder(owner string) (error, bool) {
	n, err := s.Runs.Count(owner)
	if err != nil {
		return err, false
	}
	return nil, n > 0
}

// The registry.Matches shape: an absent field on a foreign struct is data, not a
// fault, and there are 16 of these one package over.
func matchesTemplate(t seam.Template) (int, bool) {
	if t.Suspend == nil {
		return 0, false
	}
	return 1, true
}
