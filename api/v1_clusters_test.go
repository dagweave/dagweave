package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
)

func TestV1ConnectorLogsAndDelete(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	connID, _, err := f.store.CreateConnector(uid, "prod")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	reader := f.mint(t, sess, scopeClustersRead)

	playLogConnector(f.srv.Dispatcher, connID, &connectorv1.GetConnectorLogsResult{Lines: []string{"channel up"}})
	_, resp := f.callTool(t, reader.Token, "dagweave_get_connector_logs", map[string]any{"connectorId": connID, "tail": 50})
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, "channel up") {
		t.Fatalf("connector logs = %s (isError %v)", text, isErr)
	}

	if w := f.send(http.MethodDelete, "/api/v1/connectors/"+connID, reader.Token, "c-0", ""); w.Code != http.StatusForbidden {
		t.Fatalf("delete with clusters:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeClustersWrite)
	if w := f.send(http.MethodDelete, "/api/v1/connectors/"+connID, tok.Token, "c-1", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body.String())
	}
	if list, _ := f.store.ListConnectors(uid); len(list) != 0 {
		t.Fatalf("connectors after delete = %d", len(list))
	}
}

func TestV1DataSources(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.Sources = f.store
	uid, sess := f.user(t, "owner@test")
	connID, _, err := f.store.CreateConnector(uid, "prod")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	tok := f.mint(t, sess, scopeClustersRead, scopeClustersWrite)
	w := f.post("/api/v1/sources", tok.Token, "s-1", `{"connectorId":"`+connID+`","name":"orders","type":"postgres"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("create source = %d %s", w.Code, w.Body.String())
	}
	var src sourceView
	_ = json.Unmarshal(w.Body.Bytes(), &src)
	assertReadsMatchTheUI(t, f, tok.Token, sess, []v1ReadCase{
		{"/api/v1/sources", "/api/sources", "dagweave_list_sources", nil, false},
		{"/api/v1/machines", "/api/machines", "dagweave_list_machines", nil, false},
	})
	_, resp := f.callTool(t, tok.Token, "dagweave_delete_source", map[string]any{"sourceId": src.ID, mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("delete source = %s", text)
	}
}

// Making a token or a connector shows a secret once, so the API sends you to the app.
func TestV1PointsAtTheAppForOneTimeSecrets(t *testing.T) {
	f := newV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, allScopes()...)
	for _, path := range []string{"/api/v1/tokens", "/api/v1/connectors"} {
		w := f.post(path, tok.Token, "k-1", `{"name":"x"}`)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "in the app") {
			t.Errorf("POST %s = %d %s, want 400 pointing at the app", path, w.Code, w.Body.String())
		}
	}
}

func TestV1ConnectorHealthIsTeamScoped(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.ConnectorHealth = newConnectorHealth()
	uid, sess := f.user(t, "owner@test")
	otherUID, _ := f.user(t, "other@test")
	mine, _, _ := f.store.CreateConnector(uid, "ci")
	theirs, _, _ := f.store.CreateConnector(otherUID, "theirs")
	f.srv.ConnectorHealth.streamOpened(mine)
	f.srv.ConnectorHealth.streamOpened(theirs)
	reader := f.mint(t, sess, scopeClustersRead)

	w := f.get("/api/v1/connectors/"+mine+"/health", reader.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("own connector = %d %s", w.Code, w.Body.String())
	}
	var got struct {
		ConnectorID string `json:"connectorId"`
		Name        string `json:"name"`
		StreamOpen  bool   `json:"streamOpen"`
		Gate        bool   `json:"gatePasses"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.ConnectorID != mine || got.Name != "ci" || !got.StreamOpen || got.Gate {
		t.Fatalf("health = %+v", got)
	}
	if w := f.get("/api/v1/connectors/"+theirs+"/health", reader.Token); w.Code != http.StatusNotFound {
		t.Fatalf("another team's connector = %d, want 404", w.Code)
	}
	other := f.mint(t, sess, scopeRunsRead)
	if w := f.get("/api/v1/connectors/"+mine+"/health", other.Token); w.Code != http.StatusForbidden {
		t.Fatalf("without clusters:read = %d, want 403", w.Code)
	}
}
