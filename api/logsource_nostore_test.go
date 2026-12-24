package api

import (
	"context"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// With no log store a step has nothing to show, and the answer has to name the setting
// that turns one on, so a reader is not left with a bare "no logs".
func TestArtifactLogSourceNamesTheSettingWhenNothingIsStored(t *testing.T) {
	res, err := ArtifactLogSource{}.Fetch(context.Background(), store.Run{}, "pod-1", LogFetchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Kind != LogResultNone || !strings.Contains(res.Message, "LOKI_URL") {
		t.Fatalf("got kind %q message %q, want none naming LOKI_URL", res.Kind, res.Message)
	}
}
