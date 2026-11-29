package api

import (
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// An alert naming only the connector cannot be answered without opening the app,
// so the alert also names the machine the connector reported.
func TestTheOfflineAlertNamesTheMachine(t *testing.T) {
	at := time.Date(2026, 9, 10, 13, 23, 0, 0, time.UTC)
	c := store.Connector{Name: "tim-laptop-local", ClusterID: "development"}

	for _, tc := range []struct {
		what string
		got  string
	}{
		{"email", connectorOfflineEmailBody(c, at, "https://app.dagweave.com/")},
		{"slack", connectorOfflineSlackText(c, at, "https://app.dagweave.com/")},
	} {
		if !strings.Contains(tc.got, "development") {
			t.Errorf("the %s alert does not name the machine the connector reported:\n%s", tc.what, tc.got)
		}
		if !strings.Contains(tc.got, "tim-laptop-local") {
			t.Errorf("the %s alert dropped the name somebody chose:\n%s", tc.what, tc.got)
		}
	}
}

// A connector that reported no cluster id reads without a cluster phrase, so the
// message does not end in a dangling preposition.
func TestAnUnreportedMachineChangesNothing(t *testing.T) {
	at := time.Date(2026, 9, 10, 13, 23, 0, 0, time.UTC)
	c := store.Connector{Name: "prod-eu"}

	for _, tc := range []struct {
		what string
		got  string
	}{
		{"email", connectorOfflineEmailBody(c, at, "https://app.dagweave.com/")},
		{"slack", connectorOfflineSlackText(c, at, "https://app.dagweave.com/")},
	} {
		if strings.Contains(tc.got, " on ") {
			t.Errorf("the %s alert claims a machine for a connector that reported none:\n%s", tc.what, tc.got)
		}
	}
}
