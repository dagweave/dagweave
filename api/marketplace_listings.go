package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/store"
)

// listingView is one marketplace listing in the gallery: the publishing team (owner,
// for attribution), the base family name (the gallery title), and the latest
// published version by its minted name. A team installs a listing by POSTing its
// name to /api/marketplace/install.
type listingView struct {
	Owner string `json:"owner"`
	// The publishing team's name. Owner stays the id because installs key on it.
	// Empty with no team store or a deleted team; the gallery then drops the
	// byline instead of printing 32 hex characters.
	OwnerName string `json:"ownerName,omitempty"`
	Base      string `json:"base"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	// Own is the caller's own team's listing, which can't be installed back into it.
	Own bool `json:"own,omitempty"`
	// Organisation marks a listing published to the whole organisation, not just the team's own members.
	Organisation bool `json:"organisation,omitempty"`
}

// listingViewerIDs is the owner set a marketplace read is scoped to: the caller's own
// owner (its active team, or the user id when teams are off) plus every team it
// belongs to. A listing goes back only to these. A team-store failure is refused,
// not folded into an empty set, which would read as "this caller is in no teams".
func (s *Server) listingViewerIDs(r *http.Request) ([]string, error) {
	teams, err := s.callerTeamIDs(r)
	if err != nil {
		return nil, err
	}
	owner := s.ownerID(r)
	ids := []string{owner}
	for _, t := range teams {
		if t != owner {
			ids = append(ids, t)
		}
	}
	return ids, nil
}

// listingScope is who a marketplace read answers for: the owner set
// listingViewerIDs gives, and every team in an organisation with one of those.
func (s *Server) listingScope(r *http.Request) (viewers, orgTeams []string, err error) {
	if viewers, err = s.listingViewerIDs(r); err != nil {
		return nil, nil, err
	}
	if orgTeams, err = s.organisationTeamIDs(r, viewers); err != nil {
		return nil, nil, err
	}
	return viewers, orgTeams, nil
}

// marketplaceListings serves the marketplace gallery: the caller's own team-private
// listings, those of every other team it is in, and the organisation listings of
// every team in an organisation with one of those, latest version per base, with
// publishing-team attribution. Another team's private listing is not in the result
// and its name does not resolve, so the scoping is a boundary and not a filter.
// ?limit and ?offset paginate; the store applies a default page size and caps any
// limit so the gallery can never be an unbounded full scan.
func (s *Server) marketplaceListings(w http.ResponseWriter, r *http.Request) {
	out := []listingView{}
	if s.Templates == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	viewers, orgTeams, err := s.listingScope(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	q := r.URL.Query()
	listings, err := s.Templates.ListMarketplaceListings(viewers, orgTeams, atoiOr(q.Get("limit"), 0), atoiOr(q.Get("offset"), 0))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	names := s.publisherNames(r, listings)
	for _, l := range listings {
		out = append(out, listingView{
			Owner: l.Owner, OwnerName: names[l.Owner],
			Base: l.Base, Name: l.Name, Version: l.Version,
			Own:          l.Owner == s.ownerID(r),
			Organisation: l.Visibility == store.VisibilityOrganisation,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// listingBody is a listing's body in the template view's shape, plus who published it.
type listingBody struct {
	templateBody
	Owner     string `json:"owner"`
	OwnerName string `json:"ownerName,omitempty"`
	Own       bool   `json:"own,omitempty"`
}

// marketplaceListing serves GET /api/marketplace/listings/{name}, one listing's
// WorkflowTemplate, so a team can look inside before installing. Scoped like
// install: a name another team can't see is a 404 here too.
func (s *Server) marketplaceListing(w http.ResponseWriter, r *http.Request) {
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	viewers, orgTeams, err := s.listingScope(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	name := r.PathValue("name")
	owner, _, body, err := s.Templates.GetMarketplaceTemplate(name, viewers, orgTeams)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	entrypoint, _ := wftEntrypoint(body)
	params, _ := wftInputParameters(body, entrypoint)
	kind, _ := manifestKind(body)
	names := s.publisherNames(r, []store.MarketplaceListing{{Owner: owner}})
	writeJSON(w, http.StatusOK, listingBody{
		templateBody: templateBody{Name: name, Kind: kind, Body: string(body), Entrypoint: entrypoint, Parameters: params},
		Owner:        owner, OwnerName: names[owner], Own: owner == s.ownerID(r),
	})
}

// marketplaceInstall copies a marketplace listing into the caller's own registry.
// Body: {name}. It fetches the listing body under the same scope the gallery uses, so
// a name only another team can see is a 404, then re-hashes it
// and ResolveOrMints it under the caller's owner as an editable,
// referenceable base-vN (marked vetted, exactly like the catalog install path),
// dedup-idempotent so re-installing is a no-op that returns the same version. A team
// cannot install its own listing back into itself (400 with a clear message); another
// team can install what it can see. Minting into the caller's registry is a write
// on the team's templates, so it gates on template:write, the action publishTemplate
// uses. A refusal is then recorded once, by authorize.
// Response: {name, base, version}.
func (s *Server) marketplaceInstall(w http.ResponseWriter, r *http.Request) {
	if err := s.authorize(r, authz.ActionTemplateWrite, authz.Object{Type: "template"}); err != nil {
		writeAuthzErr(w, err)
		return
	}
	if s.Templates == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, errors.New("a listing name is required"))
		return
	}
	viewers, orgTeams, err := s.listingScope(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	listingOwner, base, body, err := s.Templates.GetMarketplaceTemplate(req.Name, viewers, orgTeams)
	if err != nil {
		writeSentinelErr(w, err)
		return
	}
	owner := s.ownerID(r)
	// Installing your own listing back into your own registry is a no-op: it already
	// lives there under My Templates. Reject it; minting would duplicate it.
	if listingOwner == owner {
		writeError(w, http.StatusBadRequest, errors.New("this is your team's own listing, so it's already in My WorkflowTemplates"))
		return
	}
	// An install re-mints under the listing's base, spreading a pre-cap name to a second cluster.
	if err := checkTemplateBaseLen(base); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("couldn't install this listing: %w", err))
		return
	}
	hash, err := compiler.ChildContentHash(body)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	name, version, err := s.Templates.ResolveOrMint(owner, base, hash, body, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Mark the installed copy published: author intent, the referenceable marker the
	// "My Templates" picker uses. Distinct from vetted (dagweave
	// curation); the installing user "has" this template, so it is theirs to unpublish.
	// The caller gets no 404 here as on the listing read above: that name is the caller's, this one is the copy ResolveOrMint just minted.
	if err := s.Templates.SetPublished(owner, name, true); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.recordAudit(r, owner, auditActionMarketplaceInstall, store.AuditOutcomeSuccess, "template", name,
		map[string]string{"from": listingOwner, "listing": req.Name})
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "base": base, "version": version})
}

// publisherNames maps each publishing owner id to its team name, looked up once
// per team because several listings usually share a publisher. A miss is not an
// error: an unnamed listing is still worth showing.
func (s *Server) publisherNames(r *http.Request, listings []store.MarketplaceListing) map[string]string {
	names := map[string]string{}
	ts, ok := s.teamStore()
	if !ok {
		return names
	}
	for _, l := range listings {
		if _, seen := names[l.Owner]; seen || l.Owner == "" {
			continue
		}
		t, err := ts.GetTeam(r.Context(), l.Owner)
		if err != nil {
			names[l.Owner] = ""
			continue
		}
		names[l.Owner] = t.Name
	}
	return names
}
