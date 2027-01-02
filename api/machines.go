// A machine is one person's Dagweave Local, stored as a kind=local connector.
// Everyone sees their own machines. Owners and admins also see everyone's, so
// they can revoke one, but nothing here reaches the runs on a machine.
package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const auditActionMachineRemove = "machine.remove"

// machineView is one machine as Settings shows it, never with the runs on it.
type machineView struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Status      string     `json:"status"`
	Version     string     `json:"version"`
	LastSeenAt  *time.Time `json:"lastSeenAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	OwnerUserID string     `json:"ownerUserId"`
	// Filled in the everyone list only.
	OwnerEmail string `json:"ownerEmail,omitempty"`
}

// machinesResponse is GET /api/machines. Everyone is absent for a caller who may not manage the team.
type machinesResponse struct {
	Mine     []machineView  `json:"mine"`
	Everyone *[]machineView `json:"everyone,omitempty"`
}

func toMachineView(c store.Connector) machineView {
	return machineView{
		ID:          c.ID,
		Name:        c.Name,
		Status:      connectorStatus(c, time.Now()),
		Version:     c.ConnectorVersion,
		LastSeenAt:  c.LastSeenAt,
		CreatedAt:   c.CreatedAt,
		OwnerUserID: c.OwnerUserID,
	}
}

// managesMachines reports whether the caller may see and revoke every machine in
// teamID. In a personal team of one there are no machines but the caller's own.
func (s *Server) managesMachines(r *http.Request, teamID, userID string) (bool, error) {
	ts, ok := s.teamStore()
	if !ok {
		return false, nil
	}
	mem, err := ts.GetMembership(r.Context(), teamID, userID)
	if errors.Is(err, auth.ErrMemberNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !authz.RoleAllows(mem.Role, authz.ActionMemberManage) {
		return false, nil
	}
	team, err := ts.GetTeam(r.Context(), teamID)
	if err != nil {
		return false, err
	}
	if !team.Personal {
		return true, nil
	}
	members, err := ts.ListMembers(r.Context(), teamID)
	if err != nil {
		return false, err
	}
	return len(members) > 1, nil
}

func (s *Server) listMachines(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusOK, machinesResponse{Mine: []machineView{}})
		return
	}
	teamID := s.ownerID(r)
	cs, err := s.Connectors.ListConnectors(teamID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("machines: the list", err))
		return
	}
	manages, err := s.managesMachines(r, teamID, u.ID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, storeUnavailable("machines: the caller's role", err))
		return
	}
	out := machinesResponse{Mine: []machineView{}}
	var everyone []machineView
	emails := map[string]string{}
	for _, c := range cs {
		if c.Kind != store.ConnectorKindLocal {
			continue
		}
		v := toMachineView(c)
		if c.OwnerUserID == u.ID {
			out.Mine = append(out.Mine, v)
		}
		if !manages {
			continue
		}
		email, seen := emails[c.OwnerUserID]
		if !seen {
			if owner, err := s.Auth.Store.UserByID(r.Context(), c.OwnerUserID); err == nil {
				email = owner.Email
			}
			emails[c.OwnerUserID] = email
		}
		v.OwnerEmail = email
		everyone = append(everyone, v)
	}
	if manages {
		if everyone == nil {
			everyone = []machineView{}
		}
		out.Everyone = &everyone
	}
	writeJSON(w, http.StatusOK, out)
}

var errMachineNotFound = errors.New("machine not found")

// writeMachineErr is writeSentinelErr for a machine, whose absence is not a workflow's.
func writeMachineErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, errMachineNotFound)
		return
	}
	writeSentinelErr(w, err)
}

// deleteMachine removes a machine: its owner may, and so may an owner or admin
// of the team. Anyone else is told it does not exist, as the list told them.
func (s *Server) deleteMachine(w http.ResponseWriter, r *http.Request) {
	u, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, errUnauthorized)
		return
	}
	teamID, id := s.ownerID(r), r.PathValue("id")
	c, err := s.Connectors.GetConnector(id, teamID)
	if err == nil && c.Kind != store.ConnectorKindLocal {
		err = store.ErrNotFound
	}
	if err != nil {
		s.refuseUnread(r, authz.ActionConnectorDelete, "connector", id, err)
		writeMachineErr(w, err)
		return
	}
	if c.OwnerUserID != u.ID {
		manages, err := s.managesMachines(r, teamID, u.ID)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, storeUnavailable("machines: the caller's role", err))
			return
		}
		if !manages {
			s.refuseUnread(r, authz.ActionConnectorDelete, "connector", id, store.ErrNotFound)
			writeMachineErr(w, store.ErrNotFound)
			return
		}
	}
	if err := s.Connectors.DeleteConnector(id, teamID); err != nil {
		writeMachineErr(w, err)
		return
	}
	if s.Dispatcher != nil {
		s.Dispatcher.Revoke(id)
	}
	s.recordAudit(r, teamID, auditActionMachineRemove, store.AuditOutcomeSuccess, "connector", id,
		map[string]string{"name": c.Name, "ownerUserId": c.OwnerUserID})
	w.WriteHeader(http.StatusNoContent)
}
