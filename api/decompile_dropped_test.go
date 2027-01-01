package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The editor asks which keys an import didn't keep. Nobody else gets the extra key, since a save would refuse it.
func TestDecompileNamesDroppedKeys(t *testing.T) {
	const good = "kind: WorkflowTemplate\n%metadata: {name: etl}\nspec:\n  entrypoint: main\n  templates:\n  - name: main\n    container: {image: alpine}\n"
	for name, tc := range map[string]struct{ query, yaml, want string }{
		"unknown key":       {"?dropped=1", strings.Replace(good, "%", "bad: [unclosed]\n", 1), `["bad"]`},
		"unknown, no name":  {"?dropped=1", "bad: false\nspec: {}\n", `["bad"]`},
		"nothing dropped":   {"?dropped=1", strings.Replace(good, "%", "", 1), `[]`},
		"can't be compared": {"?dropped=1", "kind: Pod\nmetadata: {name: x}\nbad: 1\n", `null`},
		"not asked for":     {"", strings.Replace(good, "%", "bad: 1\n", 1), ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			(&Server{}).decompile(w, httptest.NewRequest(http.MethodPost, "/api/decompile"+tc.query, strings.NewReader(tc.yaml)))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if string(got["droppedKeys"]) != tc.want {
				t.Errorf("droppedKeys = %s, want %s", got["droppedKeys"], tc.want)
			}
			if got["nodes"] == nil {
				t.Error("the workflow itself is missing")
			}
		})
	}
}
