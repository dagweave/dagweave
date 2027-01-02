package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

func TestConnectorUnresponsive(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name     string
		silent   time.Duration
		status   string
		enrolled bool
		want     bool
	}{
		{"just beat", 31 * time.Second, store.ConnectorStatusOnline, true, false},
		{"at the edge", connectorUnresponsiveAfter, store.ConnectorStatusOnline, true, false},
		{"past it", connectorUnresponsiveAfter + time.Second, store.ConnectorStatusOnline, true, true},
		{"last before offline", connectorOfflineThreshold, store.ConnectorStatusOnline, true, true},
		{"offline", connectorOfflineThreshold + time.Second, store.ConnectorStatusOnline, true, false},
		{"reaped", 2 * time.Minute, store.ConnectorStatusOffline, true, false},
		{"disconnected", 2 * time.Minute, store.ConnectorStatusDisconnected, true, false},
		{"pending", 2 * time.Minute, store.ConnectorStatusPending, false, false},
	} {
		seen := now.Add(-tc.silent)
		c := store.Connector{Status: tc.status, Enrolled: tc.enrolled, LastSeenAt: &seen}
		if got := connectorUnresponsive(c, now); got != tc.want {
			t.Errorf("%s: unresponsive = %v, want %v", tc.name, got, tc.want)
		}
	}
}
