package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A workflow with only Argo's generateName lists under its prefix, so its copy has to as well.
func TestDuplicateTakesTheListedName(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem}
	src, err := mem.Create([]byte(`{"name":"","generateName":"cache-warmer-","nodes":[],"edges":[]}`), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, writeRequest(http.MethodPost, "/api/workflows/"+src+"/duplicate", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	for _, row := range mustList(t, mem, "") {
		if row.ID == res["id"] && row.Name != "cache-warmer copy" {
			t.Fatalf("copy lists as %q, want %q", row.Name, "cache-warmer copy")
		}
	}
}

// The canvas saves what it opened, and the save names the row from the document.
func TestDuplicateKeepsItsNameThroughASave(t *testing.T) {
	for doc, want := range map[string]string{
		`{"name":"nightly","nodes":[],"edges":[]}`:                         "nightly copy",
		`{"name":"","generateName":"cache-warmer-","nodes":[],"edges":[]}`: "cache-warmer copy",
	} {
		mem := store.NewMemory()
		s := &Server{Store: mem}
		src, err := mem.Create([]byte(doc), nameOf([]byte(doc)), "", "")
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, writeRequest(http.MethodPost, "/api/workflows/"+src+"/duplicate", ""))
		var res map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		opened, err := mem.Get(res["id"], "")
		if err != nil {
			t.Fatalf("duplicate: %d %s: %v", w.Code, w.Body, err)
		}
		saved := httptest.NewRecorder()
		s.Handler().ServeHTTP(saved, writeRequest(http.MethodPut, "/api/workflows/"+res["id"], string(opened)))
		if saved.Code != http.StatusOK {
			t.Fatalf("save: %d %s", saved.Code, saved.Body)
		}
		for _, row := range mustList(t, mem, "") {
			if row.ID == res["id"] && row.Name != want {
				t.Errorf("after a save the copy lists as %q, want %q", row.Name, want)
			}
		}
	}
}
