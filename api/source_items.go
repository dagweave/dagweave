package api

import (
	"encoding/json"
	"errors"
	"net/http"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// Source-item read endpoints. These are
// the two read routes on the source registry that reach the user's data through
// the owning connector: enumerate a source's items (paged) and fetch one selected
// item. They wire the slice-c helpers (listSourceItems/getSourceItem) to a real,
// owner-scoped, audited Source.
//
// Every read here:
//   - is owner-scoped: the Source is resolved with GetSource(id, owner), so a
//     non-owner (or an unknown id) is a uniform 404 that does not leak existence;
//   - is audited via recordAudit: who read which source and its connector, never
//     the returned data.

// sourceItemView is one thin preview in the enumerated list: an opaque id (echoed
// back to fetch the full item) plus a few display columns. It never carries a full
// row; the preview is thin by construction.
type sourceItemView struct {
	ID      string            `json:"id"`
	Preview map[string]string `json:"preview"`
}

// sourceItemsResponse is the paged enumeration reply: a page of previews and an
// opaque next cursor ("" when exhausted).
type sourceItemsResponse struct {
	Items      []sourceItemView `json:"items"`
	NextCursor string           `json:"nextCursor"`
}

// sourceItemResponse carries one selected item's fields verbatim. The connector
// returns the item as JSON bytes; it is surfaced under "item" so the picker can
// map those fields into the param table exactly as a pasted sample.
type sourceItemResponse struct {
	Item json.RawMessage `json:"item"`
}

// sourceRefFor builds the SourceRef the connector resolves to a local Secret
// (Option A). It carries the dagweave source id and type only; the target is left
// empty because a source is reached by source_id → local Secret, not by
// argo-instance/namespace routing (a Source has no namespace). The command is
// enqueued to source.ConnectorID, which selects the one connector that serves it.
func sourceRefFor(src store.Source) *connectorv1.SourceRef {
	return &connectorv1.SourceRef{
		Target:     &connectorv1.ResourceTarget{},
		SourceId:   src.ID,
		SourceType: src.Type,
	}
}

// authorizeSourceRead gates a source read on RBAC (source:read) and resolves
// the Source owner-scoped. An unknown-or-not-yours source is a uniform 404. It writes the response on failure and returns a non-nil
// error so the caller stops.
func (s *Server) authorizeSourceRead(w http.ResponseWriter, r *http.Request, sourceID string) (store.Source, error) {
	src, obj, err := store.OwnedSource(s.Sources, sourceID, s.ownerID(r))
	if err != nil {
		writeError(w, http.StatusNotFound, errors.New("source not found"))
		return store.Source{}, err
	}
	if err := s.authorize(r, authz.ActionSourceRead, obj); err != nil {
		writeAuthzErr(w, err)
		return store.Source{}, err
	}
	return src, nil
}

// errSourceQueryUnsupported answers ?query= here and not three hops away. No
// driver implements the filter, so the round trip could only ever come back as a
// 502 naming neither which hop declined nor what the route does offer.
var errSourceQueryUnsupported = errors.New("this route does not filter: enumerate with ?cursor= and fetch one item by id")

// listSourceItemsHandler serves GET /api/sources/{id}/items?cursor=:
// enumerate a source's items (paged) through the owning connector, for the picker.
func (s *Server) listSourceItemsHandler(w http.ResponseWriter, r *http.Request) {
	src, err := s.authorizeSourceRead(w, r, r.PathValue("id"))
	if err != nil {
		return // response already written
	}
	q := r.URL.Query()
	// Refused before the command is built, so nothing is enqueued and no read is audited.
	if q.Get("query") != "" {
		writeError(w, http.StatusBadRequest, errSourceQueryUnsupported)
		return
	}
	res, err := s.listSourceItems(r.Context(), src.ConnectorID, sourceRefFor(src), q.Get("cursor"))
	// Audit the read regardless of outcome: the trail answers "who read which
	// source and when". Never record the returned data itself.
	outcome := store.AuditOutcomeSuccess
	if err != nil || res.GetError() != "" {
		outcome = store.AuditOutcomeFailure
	}
	s.recordAudit(r, s.ownerID(r), auditActionSourceList, outcome, "source", src.ID,
		map[string]string{"connectorId": src.ConnectorID})
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res.GetError() != "" {
		writeError(w, http.StatusBadGateway, errors.New(res.GetError()))
		return
	}
	items := make([]sourceItemView, 0, len(res.GetItems()))
	for _, it := range res.GetItems() {
		items = append(items, sourceItemView{ID: it.GetId(), Preview: it.GetPreview()})
	}
	writeJSON(w, http.StatusOK, sourceItemsResponse{Items: items, NextCursor: res.GetNextCursor()})
}

// getSourceItemHandler serves GET /api/sources/{id}/items/{itemId}: fetch one
// selected item's full field set through the owning connector. The returned fields
// are handled identically to a pasted sample downstream.
func (s *Server) getSourceItemHandler(w http.ResponseWriter, r *http.Request) {
	src, err := s.authorizeSourceRead(w, r, r.PathValue("id"))
	if err != nil {
		return // response already written
	}
	itemID := r.PathValue("itemId")
	res, err := s.getSourceItem(r.Context(), src.ConnectorID, sourceRefFor(src), itemID)
	outcome := store.AuditOutcomeSuccess
	if err != nil || res.GetError() != "" {
		outcome = store.AuditOutcomeFailure
	}
	s.recordAudit(r, s.ownerID(r), auditActionSourceItem, outcome, "source", src.ID,
		map[string]string{"connectorId": src.ConnectorID, "itemId": itemID})
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if res.GetError() != "" {
		writeError(w, http.StatusBadGateway, errors.New(res.GetError()))
		return
	}
	writeJSON(w, http.StatusOK, sourceItemResponse{Item: json.RawMessage(res.GetItemJson())})
}
