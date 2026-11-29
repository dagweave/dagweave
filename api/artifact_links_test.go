// Renewing a download link, driven the way a real one travels: the handler, the
// dispatcher's queue, a stand-in connector draining it, and the reply routed back
// through RouteReply. An older connector is the case that matters most, because
// the contract is that it is told so plainly and is never sent the command.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

const renewConn = "conn-renew"

func renewServer(t *testing.T, renews bool, reply func(*connectorv1.RenewArtifactLink) *connectorv1.RenewArtifactLinkResult) (*Server, string, chan *connectorv1.RenewArtifactLink) {
	t.Helper()
	st := store.NewMemory()
	arts, err := json.Marshal([]runArtifact{{Name: "report", Bucket: "artifacts", Key: reportKey}})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := st.CreateRun(store.Run{OwnerID: "u1", Phase: "SUCCEEDED", Artifacts: arts, ConnectorID: renewConn,
		ArgoNamespace: "prod", ArgoInstanceID: "argo-a"})
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher()
	sub := d.Subscribe(renewConn)
	d.MarkRenewsArtifactLinks(renewConn, sub, renews)
	seen := make(chan *connectorv1.RenewArtifactLink, 4)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range d.drain(renewConn) {
				m := cmd.GetRenewArtifactLink()
				if m == nil {
					continue
				}
				seen <- m
				d.RouteReply(renewConn, &connectorv1.StatusUpdate{CommandId: cmd.GetCommandId(), RenewArtifactLinkResult: reply(m)})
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
		d.Unsubscribe(renewConn, sub)
	})
	return &Server{Store: st, Runs: st, Dispatcher: d, ArtifactLinks: NewConnectorArtifactLinks(d)}, runID, seen
}

func renewFor(s *Server, runID, uid, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodPost, body, uid)
	r.SetPathValue("id", runID)
	s.renewArtifactLink(w, r)
	return w
}

func TestRenewArtifactLinkReturnsTheFreshURL(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	s, runID, seen := renewServer(t, true, func(*connectorv1.RenewArtifactLink) *connectorv1.RenewArtifactLinkResult {
		return &connectorv1.RenewArtifactLinkResult{Ok: true, Url: "https://store.example/fresh", ExpiresAtUnix: exp}
	})

	w := renewFor(s, runID, "u1", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var got artifactLinkResponse
	if err := json.NewDecoder(w.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.URL != "https://store.example/fresh" || got.ExpiresAt.Unix() != exp {
		t.Fatalf("got %+v", got)
	}
	m := <-seen
	if m.GetS3Bucket() != "artifacts" || m.GetS3Key() != reportKey ||
		m.GetTarget().GetNamespace() != "prod" || m.GetTarget().GetArgoInstanceId() != "argo-a" {
		t.Fatalf("the connector was asked %+v", m)
	}
}

func TestRenewArtifactLinkOlderConnectorIsToldPlainlyAndNeverSent(t *testing.T) {
	s, runID, seen := renewServer(t, false, func(*connectorv1.RenewArtifactLink) *connectorv1.RenewArtifactLinkResult {
		t.Error("an older connector was sent the command")
		return &connectorv1.RenewArtifactLinkResult{}
	})

	w := renewFor(s, runID, "u1", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status %d, want 501", w.Code)
	}
	if !strings.Contains(w.Body.String(), "connector is upgraded") {
		t.Errorf("body %q does not say the connector needs upgrading", w.Body)
	}
	select {
	case m := <-seen:
		t.Fatalf("the connector saw %+v", m)
	default:
	}
}

func TestRenewArtifactLinkConnectorRefusalIsGenericAndRelaysNoURL(t *testing.T) {
	s, runID, _ := renewServer(t, true, func(*connectorv1.RenewArtifactLink) *connectorv1.RenewArtifactLinkResult {
		return &connectorv1.RenewArtifactLinkResult{Error: "artifact links: the artifacts feature is off"}
	})

	w := renewFor(s, runID, "u1", `{"bucket":"artifacts","key":"`+reportKey+`"}`)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d, want 502", w.Code)
	}
	if !strings.Contains(w.Body.String(), "couldn't renew") {
		t.Errorf("body %q", w.Body)
	}
}

func TestRenewArtifactLinkGates(t *testing.T) {
	s, runID, seen := renewServer(t, true, func(*connectorv1.RenewArtifactLink) *connectorv1.RenewArtifactLinkResult {
		return &connectorv1.RenewArtifactLinkResult{Ok: true, Url: "https://store.example/fresh"}
	})
	// Another team's held run id is a 404, and an object the run never produced is too.
	if w := renewFor(s, runID, "u2", `{"bucket":"artifacts","key":"`+reportKey+`"}`); w.Code != http.StatusNotFound {
		t.Errorf("another owner: status %d, want 404", w.Code)
	}
	if w := renewFor(s, runID, "u1", `{"bucket":"artifacts","key":"somebody/elses/object"}`); w.Code != http.StatusNotFound {
		t.Errorf("foreign object: status %d, want 404", w.Code)
	}
	select {
	case m := <-seen:
		t.Fatalf("a refused request still reached the connector: %+v", m)
	default:
	}
}
