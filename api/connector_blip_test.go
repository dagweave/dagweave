// The offline alert is edge triggered, so the threshold decides how many emails a
// flaky node sends, not whether a dead connector is noticed.
package api

import (
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// connectorHeartbeatInterval is the connector's own defaultHeartbeatInterval
// (internal/channel/channel.go in the connector repo). Nothing in charts/connector
// or its environment overrides it. This test fails when either side of the ratio
// moves.
const connectorHeartbeatInterval = 30 * time.Second

// minimumMissedBeats is how many heartbeats may go missing before a connector is
// called offline. Below about five, an eviction or a rollout is an outage.
const minimumMissedBeats = 5

func TestTheOfflineThresholdRidesOutABlip(t *testing.T) {
	beats := connectorOfflineThreshold / connectorHeartbeatInterval
	if beats < minimumMissedBeats {
		t.Errorf("connectorOfflineThreshold is %s, which is %d heartbeats of %s: any blip past that is a separate email, a separate Slack post and a re-arm",
			connectorOfflineThreshold, beats, connectorHeartbeatInterval)
	}

	now := time.Now()
	blip := now.Add(-3 * time.Minute)
	outage := now.Add(-10 * time.Minute)

	online := store.Connector{Enrolled: true, Status: store.ConnectorStatusOnline, LastSeenAt: &blip}
	if got := connectorStatus(online, now); got != store.ConnectorStatusOnline {
		t.Errorf("a connector three minutes quiet reads %q: six missed beats is a node under pressure, not an outage", got)
	}

	down := store.Connector{Enrolled: true, Status: store.ConnectorStatusOnline, LastSeenAt: &outage}
	if got := connectorStatus(down, now); got != store.ConnectorStatusOffline {
		t.Errorf("a connector ten minutes quiet reads %q, so a real outage would never be reported", got)
	}
}
