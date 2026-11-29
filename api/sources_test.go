package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// sourcesServer wires a server whose store backs Store, Connectors and Sources
// (Memory implements all three).
func sourcesServer() (*Server, *store.Memory) {
	mem := store.NewMemory()
	s := &Server{
		Store:      mem,
		Connectors: mem,
		Sources:    mem,
	}
	return s, mem
}

// createSourceReq posts a source-create body as uid and returns the recorder.
func createSourceReq(s *Server, uid, connectorID, name, typ string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(sourceCreateRequest{
		ConnectorID: connectorID,
		Name:        name,
		Type:        typ,
	})
	w := httptest.NewRecorder()
	s.createSource(w, reqAs(http.MethodPost, string(body), uid))
	return w
}

// TestSourceCRUDOwnerScoped: an owner registers a source through an owned
// connector, sees it in their list, and a different owner can neither see nor
// delete it (a uniform 404 that does not leak existence).
func TestSourceCRUDOwnerScoped(t *testing.T) {
	s, mem := sourcesServer()
	connID, _, _ := mem.CreateConnector("u1", "prod")

	w := createSourceReq(s, "u1", connID, "orders", store.SourceTypePostgres)
	if w.Code != http.StatusOK {
		t.Fatalf("create: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var created sourceView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ID == "" || created.ConnectorID != connID {
		t.Fatalf("unexpected create response: %+v", created)
	}
	if strings.Contains(strings.ToLower(w.Body.String()), "password") {
		t.Fatalf("create response must not carry credential material: %s", w.Body.String())
	}

	// u1 sees their source; u2 does not (owner-scoped list).
	if got := listSourcesFor(t, s, "u1"); len(got) != 1 {
		t.Fatalf("u1 list: want 1, got %d", len(got))
	}
	if got := listSourcesFor(t, s, "u2"); len(got) != 0 {
		t.Fatalf("u2 list: want 0 (owner-scoped), got %d", len(got))
	}

	// u2 cannot delete u1's source: a uniform 404.
	if code := deleteSourceAs(s, "u2", created.ID); code != http.StatusNotFound {
		t.Fatalf("cross-owner delete: status %d, want 404", code)
	}
	// u1 deletes it.
	if code := deleteSourceAs(s, "u1", created.ID); code != http.StatusNoContent {
		t.Fatalf("owner delete: status %d, want 204", code)
	}
	if got := listSourcesFor(t, s, "u1"); len(got) != 0 {
		t.Fatalf("u1 list after delete: want 0, got %d", len(got))
	}
}

// TestSourceCreateValidation covers the input guards and the connector-ownership
// gate: a bad type, a missing name, and an unowned connector are each rejected
// before a source is stored.
func TestSourceCreateValidation(t *testing.T) {
	s, mem := sourcesServer()
	connID, _, _ := mem.CreateConnector("u1", "prod")

	if w := createSourceReq(s, "u1", connID, "db", "mysql"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid type: status %d, want 400", w.Code)
	}
	if w := createSourceReq(s, "u1", connID, "", store.SourceTypePostgres); w.Code != http.StatusBadRequest {
		t.Fatalf("missing name: status %d, want 400", w.Code)
	}
	// A connector the caller does not own (here, one owned by u2) is a uniform 404,
	// so a source can never be bound to someone else's connector.
	otherConn, _, _ := mem.CreateConnector("u2", "theirs")
	if w := createSourceReq(s, "u1", otherConn, "db", store.SourceTypePostgres); w.Code != http.StatusNotFound {
		t.Fatalf("unowned connector: status %d, want 404: %s", w.Code, w.Body.String())
	}
}

// TestSourceRegistrationNamesNoSecret is the boundary at the REST edge. The connector resolves a
// source's Secret by an operator-applied label carrying the source id, so a secretRef from dagweave
// would select nothing. A caller that still sends one gets a 200 with the field ignored, and no
// response may name a Secret: which Secret answers is the operator's call.
func TestSourceRegistrationNamesNoSecret(t *testing.T) {
	s, mem := sourcesServer()
	connID, _, _ := mem.CreateConnector("u1", "prod")

	body := `{"connectorId":"` + connID + `","name":"orders","type":"postgres","secretRef":"orders-ro"}`
	w := httptest.NewRecorder()
	s.createSource(w, reqAs(http.MethodPost, body, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("a create still carrying secretRef: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "orders-ro") {
		t.Fatalf("create response gives back the Secret name it was sent; the operator's label is the only binding: %s", w.Body.String())
	}

	var created sourceView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	// The id is what the operator labels the Secret with, so it has to come back.
	if created.ID == "" {
		t.Fatal("create returned no id, leaving the operator nothing to label the Secret with")
	}
	got := listSourcesFor(t, s, "u1")
	if len(got) != 1 || got[0].ID != created.ID {
		t.Fatalf("list after create: %+v", got)
	}
	stored, err := mem.GetSourceByID(created.ID)
	if err != nil {
		t.Fatalf("GetSourceByID: %v", err)
	}
	if stored.Name != "orders" || stored.Type != store.SourceTypePostgres {
		t.Fatalf("stored source: %+v", stored)
	}
}

// TestSourceViewSaysWhatTheIDIsFor: every response that hands out a source id also hands out the
// label to put it on, because nothing in the web app shows a source id and an operator reading one
// back would not otherwise know a Secret is involved.
func TestSourceViewSaysWhatTheIDIsFor(t *testing.T) {
	s, mem := sourcesServer()
	connID, _, _ := mem.CreateConnector("u1", "prod")

	w := createSourceReq(s, "u1", connID, "orders", store.SourceTypePostgres)
	if w.Code != http.StatusOK {
		t.Fatalf("create: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var created sourceView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	// The whole label, id included: the operator pastes it, they do not assemble it.
	want := "sources.connector.dagweave.io/id=" + created.ID
	if created.SecretLabel != want {
		t.Fatalf("create secretLabel = %q, want %q", created.SecretLabel, want)
	}

	// The list carries it too: an old source is the one whose label gets checked.
	got := listSourcesFor(t, s, "u1")
	if len(got) != 1 || got[0].SecretLabel != want {
		t.Fatalf("list: %+v, want one source labelled %q", got, want)
	}
}

func listSourcesFor(t *testing.T, s *Server, uid string) []sourceView {
	t.Helper()
	w := httptest.NewRecorder()
	s.listSources(w, reqAs(http.MethodGet, "", uid))
	if w.Code != http.StatusOK {
		t.Fatalf("list as %s: status %d, want 200: %s", uid, w.Code, w.Body.String())
	}
	var out []sourceView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	return out
}

func deleteSourceAs(s *Server, uid, id string) int {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodDelete, "", uid)
	r.SetPathValue("id", id)
	s.deleteSource(w, r)
	return w.Code
}
