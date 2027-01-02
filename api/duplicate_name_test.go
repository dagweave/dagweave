package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A copy of an imported workflow compiles under its own name; a CronWorkflow keeps the
// generateName, which names what is deployed.
func TestACopyDropsTheImportedGenerateName(t *testing.T) {
	for kind, want := range map[string]string{"Workflow": "", "CronWorkflow": "release-"} {
		mem := store.NewMemory()
		src, err := mem.Create([]byte(`{"kind":"`+kind+`","name":"release","generateName":"release-","nodes":[],"edges":[]}`), "release", "", "")
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		(&Server{Store: mem}).Handler().ServeHTTP(w, writeRequest(http.MethodPost, "/api/workflows/"+src+"/duplicate", ""))
		var res map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		out, err := mem.Get(res["id"], "")
		if err != nil {
			t.Fatalf("duplicate: %d %s: %v", w.Code, w.Body, err)
		}
		var doc struct{ Name, GenerateName string }
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Name != "release copy" || doc.GenerateName != want {
			t.Errorf("%s copy = %s, want generateName %q", kind, out, want)
		}
	}
}
