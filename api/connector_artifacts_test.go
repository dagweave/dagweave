// The fetch-artifact round trip, driven through RouteReply rather than through
// ResolveFetchArtifact directly. Going the short way would pass with the arms in
// isReply and resolveLocal missing, and a missing arm there is not a failure: the
// reply is dropped and every fetch sits until the timeout, which is the one
// symptom that looks like a broken connector rather than a broken dagweave.
package api

import (
	"context"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

// answerFetches stands in for a connector: it drains commands and answers every
// FetchArtifact with reply, routed the way ReportStatus routes a real one.
func answerFetches(t *testing.T, d *Dispatcher, connID string, serves bool, reply func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult) chan *connectorv1.FetchArtifact {
	t.Helper()
	sub := d.Subscribe(connID)
	d.MarkServesArtifactBytes(connID, sub, serves)
	seen := make(chan *connectorv1.FetchArtifact, 4)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range d.drain(connID) {
				m := cmd.GetFetchArtifact()
				if m == nil {
					continue
				}
				seen <- m
				d.RouteReply(connID, &connectorv1.StatusUpdate{
					CommandId:           cmd.GetCommandId(),
					FetchArtifactResult: reply(m),
				})
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		d.Unsubscribe(connID, sub)
	})
	return seen
}

func TestFetchArtifactReturnsTheBytesAndAddressesTheRun(t *testing.T) {
	d := NewDispatcher()
	want := []byte("<html>report</html>")
	seen := answerFetches(t, d, "conn-1", true, func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult {
		return &connectorv1.FetchArtifactResult{Ok: true, Content: want}
	})

	src := NewConnectorArtifactSource(d)
	got, err := src.FetchArtifact(context.Background(), ArtifactRequest{
		ConnectorID: "conn-1", Namespace: "argo", ArgoInstanceID: "inst-1",
		Bucket: "artifacts", Key: "run/report.html",
	})
	if err != nil {
		t.Fatalf("FetchArtifact: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("body = %q, want %q", got, want)
	}

	cmd := <-seen
	if cmd.GetTarget().GetNamespace() != "argo" || cmd.GetTarget().GetArgoInstanceId() != "inst-1" {
		t.Errorf("target = %v, want the run row's namespace and instance", cmd.GetTarget())
	}
	if cmd.GetS3Bucket() != "artifacts" || cmd.GetS3Key() != "run/report.html" {
		t.Errorf("object = %s/%s", cmd.GetS3Bucket(), cmd.GetS3Key())
	}
	// Without this the connector reads before it checks and an oversized object breaks the status stream.
	if cmd.GetMaxBytes() != artifactRenderCap {
		t.Errorf("max_bytes = %d, want %d", cmd.GetMaxBytes(), artifactRenderCap)
	}
}

func TestFetchArtifactSurfacesTheConnectorsRefusal(t *testing.T) {
	d := NewDispatcher()
	answerFetches(t, d, "conn-1", true, func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult {
		return &connectorv1.FetchArtifactResult{Ok: false, Error: "over the cap"}
	})

	_, err := NewConnectorArtifactSource(d).FetchArtifact(context.Background(), ArtifactRequest{ConnectorID: "conn-1"})
	if err == nil || err.Error() != "over the cap" {
		t.Fatalf("err = %v, want the connector's own refusal", err)
	}
}

// An older connector must say so rather than leave the caller on the timeout.
func TestFetchArtifactRefusesAConnectorThatNeverPromisedBytes(t *testing.T) {
	d := NewDispatcher()
	answerFetches(t, d, "conn-1", false, func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult {
		t.Error("the command was sent to a connector that never promised to answer it")
		return &connectorv1.FetchArtifactResult{Ok: true}
	})

	start := time.Now()
	_, err := NewConnectorArtifactSource(d).FetchArtifact(context.Background(), ArtifactRequest{ConnectorID: "conn-1"})
	if err == nil {
		t.Fatal("want a refusal")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v, so it waited for the timeout instead of refusing", elapsed)
	}
}

// The waiters guard, which is what stops one connector answering another's command.
func TestFetchArtifactIgnoresAReplyFromAnotherConnector(t *testing.T) {
	d := NewDispatcher()
	sub := d.Subscribe("conn-1")
	defer d.Unsubscribe("conn-1", sub)
	d.MarkServesArtifactBytes("conn-1", sub, true)

	ch, release := d.AwaitFetchArtifact("conn-1", "cmd-1")
	defer release()

	routed := d.RouteReply("conn-2", &connectorv1.StatusUpdate{
		CommandId:           "cmd-1",
		FetchArtifactResult: &connectorv1.FetchArtifactResult{Ok: true, Content: []byte("theirs")},
	})
	if !routed {
		t.Error("a fetch result is a reply whoever sent it")
	}
	select {
	case res := <-ch:
		t.Fatalf("took a reply from the wrong connector: %q", res.GetContent())
	case <-time.After(50 * time.Millisecond):
	}
}
