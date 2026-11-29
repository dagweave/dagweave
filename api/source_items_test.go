package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// sourceItemsServer wires a server whose Memory store backs the Store, Connectors,
// Sources and Audit seams, plus a real Dispatcher so the read helpers can
// round-trip to a stub connector.
func sourceItemsServer() (*Server, *store.Memory) {
	mem := store.NewMemory()
	s := &Server{
		Store:      mem,
		Connectors: mem,
		Sources:    mem,
		Audit:      mem,
		Dispatcher: NewDispatcher(),
	}
	return s, mem
}

// seedSource registers an owned connector + a postgres source for uid and returns
// the source. It writes directly to the store (the CRUD path is covered elsewhere).
func seedSource(t *testing.T, mem *store.Memory, uid string) store.Source {
	t.Helper()
	connID, _, err := mem.CreateConnector(uid, "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	id, err := mem.CreateSource(store.Source{
		OwnerID: uid, ConnectorID: connID, Name: "orders",
		Type: store.SourceTypePostgres,
	})
	if err != nil {
		t.Fatalf("CreateSource: %v", err)
	}
	src, err := mem.GetSourceByID(id)
	if err != nil {
		t.Fatalf("GetSourceByID: %v", err)
	}
	return src
}

func listItemsReq(s *Server, uid, sourceID string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", uid)
	r.SetPathValue("id", sourceID)
	s.listSourceItemsHandler(w, r)
	return w
}

func getItemReq(s *Server, uid, sourceID, itemID string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", uid)
	r.SetPathValue("id", sourceID)
	r.SetPathValue("itemId", itemID)
	s.getSourceItemHandler(w, r)
	return w
}

// TestSourceItemsRoundTrip: an owner enumerates a source's items and fetches one
// through a STUB connector, and every read is audited.
func TestSourceItemsRoundTrip(t *testing.T) {
	s, mem := sourceItemsServer()
	src := seedSource(t, mem, "u1")

	playSourceConnector(s.Dispatcher, src.ConnectorID, &connectorv1.ListSourceItemsResult{
		Items: []*connectorv1.ListSourceItemsResult_Item{
			{Id: "1", Preview: map[string]string{"name": "ada"}},
			{Id: "2", Preview: map[string]string{"name": "grace"}},
		},
		NextCursor: "page-2",
	}, nil)

	w := listItemsReq(s, "u1", src.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("list items: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var list sourceItemsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Items) != 2 || list.Items[0].ID != "1" || list.Items[1].Preview["name"] != "grace" {
		t.Fatalf("unexpected items: %+v", list.Items)
	}
	if list.NextCursor != "page-2" {
		t.Fatalf("next cursor = %q, want page-2", list.NextCursor)
	}

	// Fetch one selected item; its fields come back verbatim under "item".
	playSourceConnector(s.Dispatcher, src.ConnectorID, nil, &connectorv1.GetSourceItemResult{
		ItemJson: []byte(`{"id":"1","name":"ada"}`),
	})
	w = getItemReq(s, "u1", src.ID, "1")
	if w.Code != http.StatusOK {
		t.Fatalf("get item: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var got sourceItemResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode item: %v", err)
	}
	var fields map[string]string
	if err := json.Unmarshal(got.Item, &fields); err != nil {
		t.Fatalf("decode item fields: %v", err)
	}
	if fields["name"] != "ada" {
		t.Fatalf("unexpected item fields: %+v", fields)
	}

	// Both reads were audited: source.list and source.item, attributed to u1,
	// carrying the connector id but NOT the returned data.
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "u1"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	seen := map[string]store.AuditEvent{}
	for _, e := range events {
		seen[e.Action] = e
	}
	le, ok := seen[auditActionSourceList]
	if !ok {
		t.Fatalf("no %s audit event; got %+v", auditActionSourceList, events)
	}
	if le.ObjectID != src.ID || le.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("list audit: object=%q outcome=%q", le.ObjectID, le.Outcome)
	}
	if _, ok := seen[auditActionSourceItem]; !ok {
		t.Fatalf("no %s audit event; got %+v", auditActionSourceItem, events)
	}
	// The audit detail must not leak the returned data.
	for _, e := range events {
		if len(e.Details) > 0 {
			var d map[string]any
			_ = json.Unmarshal(e.Details, &d)
			if _, bad := d["name"]; bad {
				t.Fatalf("audit detail leaked returned data: %s", e.Details)
			}
		}
	}
}

// TestSourceItemsQueryRefused: ?query= is refused here, with a message naming what
// the route does support. The Dispatcher has no stub connector playing, so a
// forwarded query would block until the read timeout instead of answering 400, and
// nothing is audited because nothing was read.
func TestSourceItemsQueryRefused(t *testing.T) {
	s, mem := sourceItemsServer()
	src := seedSource(t, mem, "u1")

	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", "u1")
	r.URL.RawQuery = "query=ada"
	r.SetPathValue("id", src.ID)
	s.listSourceItemsHandler(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("filtered list: status %d, want 400: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "?cursor=") {
		t.Fatalf("refusal does not name what is supported: %s", w.Body.String())
	}
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "u1"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("a refused read was audited as one: %+v", events)
	}
}

// TestSourceItemsOwnerScoped: a different owner cannot read someone else's
// source. It gets a uniform 404.
func TestSourceItemsOwnerScoped(t *testing.T) {
	s, mem := sourceItemsServer()
	src := seedSource(t, mem, "u1")

	if w := listItemsReq(s, "u2", src.ID); w.Code != http.StatusNotFound {
		t.Fatalf("cross-owner list: status %d, want 404: %s", w.Code, w.Body.String())
	}
	if w := getItemReq(s, "u2", src.ID, "1"); w.Code != http.StatusNotFound {
		t.Fatalf("cross-owner get: status %d, want 404", w.Code)
	}
}
