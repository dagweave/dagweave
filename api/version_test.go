package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A build that set the stamp reports it, and one that did not says so, since
// an empty string reads as "no answer".
func TestVersionReportsTheBuildStampOrSaysUnknown(t *testing.T) {
	for _, c := range []struct{ set, want string }{
		{"0a7b26f7c0ffee", "0a7b26f7c0ffee"},
		{"", "unknown"},
	} {
		w := httptest.NewRecorder()
		(&Server{BuildSHA: c.set}).version(w, httptest.NewRequest(http.MethodGet, versionPath, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("BuildSHA %q: status %d", c.set, w.Code)
		}
		var got struct {
			SHA string `json:"sha"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("BuildSHA %q: %v", c.set, err)
		}
		if got.SHA != c.want {
			t.Errorf("BuildSHA %q reported %q, want %q", c.set, got.SHA, c.want)
		}
	}
}
