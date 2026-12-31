package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dagweave/dagweave/store"
)

// auditEventView is the JSON shape of an audit event: times as RFC3339 to the
// fraction, since the next page's ?before= cursor is the last row's time and a
// token polling every second puts several rows in one second. Details are
// inlined as raw JSON. The internal actor user id and owner are not exposed: a
// caller only ever sees their own team's events, keyed by the human-readable
// actor email. The credential is exposed because the email alone cannot say
// whether a person clicked or an assistant called.
type auditEventView struct {
	ID         string `json:"id"`
	OccurredAt string `json:"occurredAt"`
	ActorEmail string `json:"actorEmail,omitempty"`
	ActorIP    string `json:"actorIp,omitempty"`
	// Empty on a row written before the trail recorded it; the viewer must not read that as a click.
	ActorCredential string          `json:"actorCredential,omitempty"`
	ActorTokenID    string          `json:"actorTokenId,omitempty"`
	ActorTokenName  string          `json:"actorTokenName,omitempty"`
	Action          string          `json:"action"`
	ObjectType      string          `json:"objectType,omitempty"`
	ObjectID        string          `json:"objectId,omitempty"`
	Outcome         string          `json:"outcome"`
	Details         json.RawMessage `json:"details,omitempty"`
	Read            bool            `json:"read,omitempty"`
	// Resolved as the trail is read, from the reader's own team only.
	ObjectName    string `json:"objectName,omitempty"`
	ObjectDeleted bool   `json:"objectDeleted,omitempty"`
}

// auditSelfOwner is the second owner a trail read reaches: the session's own user
// id. Auth events are written against the user (api/auth.go), because login runs
// before there is a session and so before there is an active team to resolve, and
// listAudit reads whatever ownerID resolves, which prefers a pinned team. Moving
// the write would put logout on the team and login on the user, splitting one
// session's two ends across two trails, so the read is the side that moves.
//
// Two consequences. A caller reading a team trail also gets their own
// personal-scope rows, so the page is a superset of the team's; every extra row is
// one about the caller, because the id comes from the session and is never a
// parameter, so it cannot reach a teammate. And store.GlobalOwner rows stay
// unreadable by every session, which is where a failed login against an address
// matching no account goes: it belongs to no team, and handing it to one tells
// that team which addresses strangers have been trying. Those rows are the
// operator's, read from the database.
func (s *Server) auditSelfOwner(r *http.Request) string {
	u, ok := userFromContext(r.Context())
	if !ok {
		return ""
	}
	return u.ID
}

// requireAuditReader lets owners and admins read the trail: it holds every
// member's email, address and token names. It asks the role table through
// requireTeamManager and not authorize, so it holds with RBAC off too. An API
// token is held to its owner's role as well as the audit scope.
func (s *Server) requireAuditReader(w http.ResponseWriter, r *http.Request) bool {
	ts, ok := s.teamStore()
	// With teams off an account's scope is its own and it is the only member.
	if !ok || !s.TeamsEnabled {
		//failopen:allow requireAuditReader open=true 0326-the-error-that-became-an-answer.md -- no team seam or teams off means an account is the only member of its own scope, so there is no one to refuse
		return true
	}
	if _, err := s.requireTeamManager(r, ts, s.ownerID(r)); err != nil {
		writeAuthzErr(w, err)
		//failopen:allow requireAuditReader open=false 0326-the-error-that-became-an-answer.md -- the refusal is already written, so false stops the handler
		return false
	}
	return true
}

// auditOwners is the owner half of both trail reads. A personal team's id is its
// account's id, so somebody else reading that team would otherwise be handed the
// account's sign-ins along with the team's work.
func (s *Server) auditOwners(r *http.Request) store.AuditFilter {
	owner, self := s.ownerID(r), s.auditSelfOwner(r)
	return store.AuditFilter{OwnerID: owner, AlsoOwnerID: self, OwnerAuthRowsHidden: owner != self}
}

// listAudit serves the caller's team audit trail, newest first. It is
// team-scoped by ownerID (a caller only ever sees their own team's events),
// filterable by ?action=, ?actor= (user id, email, token id or token name), ?outcome=,
// ?objectType=, ?objectId=, ?object= (any part of
// the name or id of what was acted on), ?reads=hide|only, an
// ?from=/?to= RFC3339 occurrence window, and a ?before= RFC3339 cursor for
// pagination, bounded by ?limit=, and exported as CSV with ?format=csv (JSON
// otherwise). The CSV is every matching row, not one page: ?limit= and ?before= do not apply. The route only mounts when auditing is on.
func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuditReader(w, r) {
		return
	}

	f := s.auditOwners(r)
	f.Action = r.URL.Query().Get("action")
	f.Actor = r.URL.Query().Get("actor")
	f.Outcome = r.URL.Query().Get("outcome")
	f.ObjectType = r.URL.Query().Get("objectType")
	f.ObjectID = r.URL.Query().Get("objectId")
	switch f.Reads = r.URL.Query().Get("reads"); f.Reads {
	case "", store.AuditReadsHide, store.AuditReadsOnly:
	default:
		writeError(w, http.StatusBadRequest, errors.New("reads must be hide or only"))
		return
	}
	if f.Object = r.URL.Query().Get("object"); f.Object != "" {
		ids, err := s.auditObjectsNamed(r, f.Object)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		f.ObjectIDs = ids
	}
	if b := r.URL.Query().Get("before"); b != "" {
		t, err := time.Parse(time.RFC3339, b)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("before must be an RFC3339 timestamp"))
			return
		}
		f.Before = t
	}
	if v := r.URL.Query().Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("from must be an RFC3339 timestamp"))
			return
		}
		f.From = t
	}
	if v := r.URL.Query().Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("to must be an RFC3339 timestamp"))
			return
		}
		f.To = t
	}
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil {
			f.Limit = n
		}
	}

	if r.URL.Query().Get("format") == "csv" {
		f.Before, f.Limit = time.Time{}, 0
		if err := s.writeAuditCSV(w, r, f); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		// A token's export is already recorded as its read of /api/v1/audit.
		if _, viaToken := apiTokenFromRequest(r); !viaToken {
			s.recordRead(r, f.OwnerID, auditRead{action: auditActionAuditExport})
		}
		return
	}

	events, err := s.Audit.ListAudit(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	names := s.auditNames(r, events)
	views := make([]auditEventView, len(events))
	for i, e := range events {
		views[i] = auditEventView{
			ID:              e.ID,
			OccurredAt:      e.OccurredAt.UTC().Format(time.RFC3339Nano),
			ActorEmail:      e.ActorEmail,
			ActorIP:         e.ActorIP,
			ActorCredential: e.ActorCredential,
			ActorTokenID:    e.ActorTokenID,
			ActorTokenName:  e.ActorTokenName,
			Action:          e.Action,
			ObjectType:      e.ObjectType,
			ObjectID:        e.ObjectID,
			Outcome:         e.Outcome,
			Details:         e.Details,
			Read:            e.Read,
			ObjectName:      names[i].name,
			ObjectDeleted:   names[i].gone,
		}
	}
	writeJSON(w, http.StatusOK, views)
}

// listAuditActions serves the distinct action names in the caller's own trail,
// for the viewer's action filter. They are derived from the recorded events, not
// from a list of constants, so refusal actions (named after the authz capability
// that was denied, and not declared anywhere) are filterable too.
func (s *Server) listAuditActions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuditReader(w, r) {
		return
	}
	actions, err := s.Audit.ListAuditActions(s.auditOwners(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, actions)
}

// auditExportPage is one read of the export's walk down the trail; the store caps a page at 500.
var auditExportPage = 500

// csvText makes an exported cell open as plain text in a spreadsheet, by putting an
// apostrophe in front of one that starts with a character it would read otherwise.
func csvText(s string) string {
	if s != "" && strings.IndexByte("=+-@\t\r\n", s[0]) >= 0 {
		return "'" + s
	}
	return s
}

// writeAuditCSV streams every row f matches, a page at a time. Details gets its own
// column as raw JSON, so the export is not poorer than the API. A read that fails
// before the first row returns the error; one that fails later aborts the response,
// so a cut-short file never downloads as though it were the whole trail.
func (s *Server) writeAuditCSV(w http.ResponseWriter, r *http.Request, f store.AuditFilter) error {
	f.Limit = auditExportPage
	events, err := s.Audit.ListAudit(f)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"occurred_at", "actor_email", "actor_credential", "actor_token_id", "actor_token_name",
		"actor_ip", "action", "object_type", "object_id", "outcome", "details", "read", "object_name"})
	written := map[string]bool{}
	for {
		fresh := 0
		names := s.auditNames(r, events)
		for i, e := range events {
			if written[e.ID] {
				continue
			}
			fresh++
			_ = cw.Write([]string{
				e.OccurredAt.UTC().Format(time.RFC3339),
				csvText(e.ActorEmail), csvText(e.ActorCredential), csvText(e.ActorTokenID), csvText(e.ActorTokenName),
				csvText(e.ActorIP), csvText(e.Action), csvText(e.ObjectType), csvText(e.ObjectID), csvText(e.Outcome), csvText(string(e.Details)),
				strconv.FormatBool(e.Read), csvText(names[i].name),
			})
		}
		if len(events) < f.Limit {
			break
		}
		// Before is strictly-earlier, so rows sharing the last row's instant would be
		// skipped. Re-read that instant and drop what is already written; a page that
		// is all one instant steps past it.
		last := events[len(events)-1].OccurredAt
		written = map[string]bool{}
		if fresh > 0 {
			f.Before = last.Add(time.Microsecond)
			for _, e := range events {
				if !e.OccurredAt.Before(last) && e.OccurredAt.Before(f.Before) {
					written[e.ID] = true
				}
			}
		} else {
			f.Before = last
		}
		if events, err = s.Audit.ListAudit(f); err != nil {
			cw.Flush()
			log.Printf("audit export: page before %s: %v", f.Before.Format(time.RFC3339Nano), err)
			panic(http.ErrAbortHandler)
		}
	}
	cw.Flush()
	return nil
}
