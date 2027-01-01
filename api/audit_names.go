package api

// Names for the things the trail points at, resolved when it is read. Only the reader's own team is ever searched.

import (
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/dagweave/dagweave/store"
)

type auditName struct {
	name string
	// gone says the team's own list was read, the thing is not on it and the row recorded no name.
	gone bool
}

// auditNames answers for each of events, in order, with one list read per object type.
func (s *Server) auditNames(r *http.Request, events []store.AuditEvent) []auditName {
	owner := s.ownerID(r)
	wanted := map[string]map[string]bool{}
	for _, e := range events {
		if e.OwnerID == owner && e.ObjectID != "" {
			if wanted[e.ObjectType] == nil {
				wanted[e.ObjectType] = map[string]bool{}
			}
			wanted[e.ObjectType][e.ObjectID] = true
		}
	}
	found := s.auditObjectNames(r, owner, wanted)
	out := make([]auditName, len(events))
	// The rows left without a name, whose object an older or newer row may have named.
	nameless := map[int]string{}
	for i, e := range events {
		// The reader's own sign-ins sit under their user id and not the team's.
		if u, ok := userFromContext(r.Context()); ok && e.ObjectType == "user" && e.ObjectID == u.ID {
			out[i].name = u.Email
			continue
		}
		var names map[string]string
		if e.OwnerID == owner {
			names = found[e.ObjectType]
		}
		if name := names[e.ObjectID]; name != "" {
			out[i].name = name
			continue
		}
		out[i].name = recordedName(e)
		if out[i].name == "" && e.OwnerID == owner && e.ObjectID != "" && e.ObjectType != "user" {
			nameless[i] = e.ObjectID
		}
		if _, exists := names[e.ObjectID]; !exists && names != nil && out[i].name == "" &&
			e.ObjectID != "" && e.Outcome != store.AuditOutcomeDenied {
			// Users are left out: somebody who has left the team still has an account.
			out[i].gone = e.ObjectType != "user"
		}
	}
	if len(nameless) == 0 {
		return out
	}
	ids := make([]string, 0, len(nameless))
	for _, id := range nameless {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	recorded, err := s.Audit.ListAuditNames(owner, slices.Compact(ids))
	if err != nil {
		log.Printf("audit: naming from the trail: %v", err)
	}
	for i, id := range nameless {
		if err != nil {
			// Not looked up, so the row can't say the name is lost.
			out[i].gone = false
			continue
		}
		out[i].name = recorded[events[i].ObjectType][id]
	}
	return out
}

// auditObjectsNamed is the ids in the reader's trail whose name, as the list shows it now, holds part.
func (s *Server) auditObjectsNamed(r *http.Request, part string) ([]string, error) {
	owner := s.ownerID(r)
	wanted, err := s.Audit.ListAuditObjects(owner)
	if err != nil {
		return nil, err
	}
	part = strings.ToLower(part)
	ids := []string{}
	matches := func(id, name string) {
		if strings.Contains(strings.ToLower(name), part) {
			ids = append(ids, id)
		}
	}
	found := s.auditObjectNames(r, owner, wanted)
	for _, names := range found {
		for id, name := range names {
			matches(id, name)
		}
	}
	// An object with no present name goes by the one the trail recorded.
	unnamed := []string{}
	for kind, of := range wanted {
		for id := range of {
			if kind != "user" && found[kind][id] == "" {
				unnamed = append(unnamed, id)
			}
		}
	}
	recorded, err := s.Audit.ListAuditNames(owner, unnamed)
	if err != nil {
		return nil, err
	}
	for kind, names := range recorded {
		for id, name := range names {
			if wanted[kind][id] && found[kind][id] == "" {
				matches(id, name)
			}
		}
	}
	// The reader's own sign-ins are named by their address.
	if u, ok := userFromContext(r.Context()); ok && strings.Contains(strings.ToLower(u.Email), part) {
		ids = append(ids, u.ID)
	}
	return ids, nil
}

// recordedName is what the row itself said the thing was called.
func recordedName(e store.AuditEvent) string {
	var d map[string]any
	if json.Unmarshal(e.Details, &d) != nil {
		return ""
	}
	// forwardedDetails and impersonatedDetails each put the event's own details one level down.
	for d["unverifiedForwardedFor"] != nil || d["impersonatedUserId"] != nil {
		inner, ok := d["details"].(map[string]any)
		if !ok {
			break
		}
		d = inner
	}
	keys := []string{"name", "objectName"}
	if e.ObjectType == "user" {
		keys = []string{"email"}
	}
	for _, k := range keys {
		if v, ok := d[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// auditObjectNames is id -> name per type. A type is absent when its list could not be read, and an id
// is absent when owner has no such thing.
func (s *Server) auditObjectNames(r *http.Request, owner string, wanted map[string]map[string]bool) map[string]map[string]string {
	out := map[string]map[string]string{}
	failed := func(what string, err error) bool {
		if err != nil {
			log.Printf("audit: naming %s: %v", what, err)
		}
		return err != nil
	}
	// Runs and triggers are named after their workflow, so without that list all three are left out.
	var workflows map[string]string
	if (wanted["workflow"] != nil || wanted["run"] != nil || wanted["trigger"] != nil) && s.Store != nil {
		if names, err := s.workflowNames(owner); !failed("workflows", err) {
			workflows = names
		}
	}
	if wanted["workflow"] != nil && workflows != nil {
		out["workflow"] = workflows
	}
	if ids := wanted["run"]; ids != nil && s.Runs != nil && workflows != nil {
		list := make([]string, 0, len(ids))
		for id := range ids {
			list = append(list, id)
		}
		if of, err := s.Runs.RunWorkflowIDs(owner, list); !failed("runs", err) {
			names := map[string]string{}
			for id, workflowID := range of {
				names[id] = ""
				if n := workflows[workflowID]; n != "" {
					names[id] = n + " #" + shortID(id)
				}
			}
			out["run"] = names
		}
	}
	if wanted["trigger"] != nil && s.Triggers != nil && workflows != nil {
		if list, err := s.Triggers.ListTriggers(owner); !failed("triggers", err) {
			names := map[string]string{}
			for _, t := range list {
				names[t.ID] = ""
				if n := workflows[t.WorkflowID]; n != "" {
					names[t.ID] = t.Type + " on " + n
				}
			}
			out["trigger"] = names
		}
	}
	if (wanted["connector"] != nil || wanted["machine"] != nil) && s.Connectors != nil {
		if list, err := s.Connectors.ListConnectors(owner); !failed("clusters", err) {
			names := map[string]string{}
			for _, c := range list {
				names[c.ID] = c.Name
			}
			out["connector"] = names
		}
	}
	if gs, ok := s.groupStore(); ok && wanted["group"] != nil {
		if list, err := gs.ListGroups(r.Context(), owner); !failed("groups", err) {
			names := map[string]string{}
			for _, g := range list {
				names[g.ID] = g.Name
			}
			out["group"] = names
		}
	}
	// Revoked tokens stay on the list. No owner is the server without sign-in, which has none.
	if ts, ok := s.apiTokenStore(); ok && wanted["api_token"] != nil && owner != "" {
		if list, err := ts.ListOwnerAPITokens(r.Context(), owner); !failed("tokens", err) {
			names := map[string]string{}
			for _, t := range list {
				names[t.ID] = t.Name
			}
			out["api_token"] = names
		}
	}
	if ts, ok := s.teamStore(); ok && s.TeamsEnabled {
		if wanted["user"] != nil {
			if members, err := ts.ListMembers(r.Context(), owner); !failed("members", err) {
				names := map[string]string{}
				for _, m := range members {
					if wanted["user"][m.UserID] {
						names[m.UserID] = s.actorEmail(r.Context(), m.UserID)
					}
				}
				out["user"] = names
			}
		}
		if wanted["team"][owner] {
			if t, err := ts.GetTeam(r.Context(), owner); !failed("team", err) {
				out["team"] = map[string]string{owner: t.Name}
			}
		}
	}
	return out
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
