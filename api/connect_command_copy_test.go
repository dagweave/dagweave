package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// dagweave login is how a person signs a machine in, so a screen that sends
// somebody to dagweave connect sends them the wrong way.
func TestNoScreenSendsPeopleToDagweaveConnect(t *testing.T) {
	files, err := filepath.Glob("../web/src/*.tsx")
	if err != nil || len(files) == 0 {
		t.Fatalf("no web sources found: %v", err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "dagweave connect") {
			t.Errorf("%s names dagweave connect; machines sign in with dagweave login", f)
		}
	}
}
