package api

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// TestConnectorStatusDerivesOffline covers the read-time liveness derivation: a
// connector that stopped heart-beating (stale LastSeenAt) reports offline rather
// than a stale "online", while a fresh or never-enrolled connector is unchanged.
func TestConnectorStatusDerivesOffline(t *testing.T) {
	now := time.Now()
	fresh := now.Add(-10 * time.Second)
	// Ten minutes, not five: five is connectorOfflineThreshold exactly, and the
	// comparison is strictly greater, so it read online the moment that rose.
	stale := now.Add(-10 * time.Minute)

	cases := []struct {
		name string
		c    store.Connector
		want string
	}{
		{
			"never enrolled stays pending",
			store.Connector{Status: store.ConnectorStatusPending},
			store.ConnectorStatusPending,
		},
		{
			"enrolled + fresh heartbeat is online",
			store.Connector{Enrolled: true, Status: store.ConnectorStatusOnline, LastSeenAt: &fresh},
			store.ConnectorStatusOnline,
		},
		{
			"enrolled + stale heartbeat is offline",
			store.Connector{Enrolled: true, Status: store.ConnectorStatusOnline, LastSeenAt: &stale},
			store.ConnectorStatusOffline,
		},
		{
			"said goodbye seconds ago is offline",
			store.Connector{Enrolled: true, Status: store.ConnectorStatusDisconnected, LastSeenAt: &fresh},
			store.ConnectorStatusOffline,
		},
		{
			"enrolled but never seen falls back to stored status",
			store.Connector{Enrolled: true, Status: store.ConnectorStatusOnline},
			store.ConnectorStatusOnline,
		},
	}
	for _, tc := range cases {
		if got := connectorStatus(tc.c, now); got != tc.want {
			t.Errorf("%s: connectorStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A laptop that said goodbye and a connector that stopped heart-beating both read offline. The UI tells them apart by this field.
func TestConnectorViewSaysWhichOfflineConnectorsSaidGoodbye(t *testing.T) {
	seen := time.Now()
	bye := toConnectorView(store.Connector{Enrolled: true, Status: store.ConnectorStatusDisconnected, LastSeenAt: &seen})
	if bye.Status != store.ConnectorStatusOffline || !bye.Disconnected {
		t.Errorf("a connector that said goodbye has status %q and disconnected %v, want offline and true", bye.Status, bye.Disconnected)
	}
	out, err := json.Marshal(bye)
	if err != nil {
		t.Fatalf("marshal connectorView: %v", err)
	}
	if !strings.Contains(string(out), `"disconnected":true`) {
		t.Errorf("the web reads disconnected, and the view sends %s", out)
	}
	stale := seen.Add(-time.Hour)
	dead := toConnectorView(store.Connector{Enrolled: true, Status: store.ConnectorStatusOffline, LastSeenAt: &stale})
	if dead.Status != store.ConnectorStatusOffline || dead.Disconnected {
		t.Errorf("a connector the reaper claimed has status %q and disconnected %v, want offline and false", dead.Status, dead.Disconnected)
	}
}

// The fingerprint is what /security#keys points at to show two clusters share no
// key, so it has to be the same string every time for a given key and a different
// one for a different key. A pending connector has no key and must show nothing
// rather than the digest of an empty slice.
func TestConnectorViewKeyFingerprint(t *testing.T) {
	pub := testPublicKey(1)
	// Recompute it here and the test would only prove the function agrees with itself.
	const want = "3475 0f98 bd59"

	if got := toConnectorView(store.Connector{PublicKey: pub}).KeyFingerprint; got != want {
		t.Errorf("enrolled connector: KeyFingerprint = %q, want %q", got, want)
	}
	pending := store.Connector{Status: store.ConnectorStatusPending}
	if got := toConnectorView(pending).KeyFingerprint; got != "" {
		t.Errorf("pending connector: KeyFingerprint = %q, want empty (it has no key yet)", got)
	}
	other := toConnectorView(store.Connector{PublicKey: testPublicKey(2)}).KeyFingerprint
	if other == want {
		t.Errorf("two connectors with different keys both read %q", other)
	}
}

// The list view is the one place a connector's secrets could leak by accident, so
// this reads the bytes that actually go out rather than the struct's field list.
func TestConnectorViewOmitsSecrets(t *testing.T) {
	pub := testPublicKey(1)
	c := store.Connector{
		ID: "c1", Name: "prod-eu-west", Enrolled: true, PublicKey: pub,
		Status: store.ConnectorStatusOnline, EnrollmentTokenHash: "de1e7ed0",
	}
	out, err := json.Marshal(toConnectorView(c))
	if err != nil {
		t.Fatalf("marshal connectorView: %v", err)
	}
	body := string(out)

	full := sha256.Sum256(pub)
	for _, secret := range []struct{ what, s string }{
		{"the enrollment token hash", c.EnrollmentTokenHash},
		{"the public key", base64.StdEncoding.EncodeToString(pub)},
		{"the whole digest", hex.EncodeToString(full[:])},
	} {
		if strings.Contains(body, secret.s) {
			t.Errorf("connectorView serialises %s: %s", secret.what, body)
		}
	}
}

// A connector's real key comes from crypto/rand; a seeded one keeps the digests
// above pinnable.
func testPublicKey(seed byte) ed25519.PublicKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
}

// Creating a connector is not gated.
func TestCreateConnectorIsUngated(t *testing.T) {
	body := `{"name":"c"}`

	ost := store.NewMemory()
	off := &Server{Store: ost, Connectors: ost}
	w := httptest.NewRecorder()
	off.createConnector(w, reqAs(http.MethodPost, body, "u1"))
	if w.Code != http.StatusOK {
		t.Fatalf("createConnector flag-off: status %d, want 200 (no gating)", w.Code)
	}
}

// The row's upgrade command has to name the same release, chart and namespace as
// the install command, or it upgrades something the install never made.
func TestListedUpgradeCommandMatchesTheInstallCommand(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, ConnectorChart: "oci://example/charts/connector"}
	w := httptest.NewRecorder()
	s.createConnector(w, reqAs(http.MethodPost, `{"name":"prod-eu"}`, "u1"))
	var created connectorCreateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("create: %v (%s)", err, w.Body)
	}

	w = httptest.NewRecorder()
	s.listConnectors(w, reqAs(http.MethodGet, "", "u1"))
	var list []connectorView
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list: %v, %d rows (%s)", err, len(list), w.Body)
	}
	up := list[0].UpgradeCommand
	for _, want := range []string{"helm upgrade prod-eu oci://example/charts/connector", "--namespace connector-system", "--reset-then-reuse-values"} {
		if !strings.Contains(up, want) {
			t.Errorf("upgrade command %q is missing %q", up, want)
		}
	}
	if !strings.HasPrefix(created.HelmCommand, "helm install prod-eu oci://example/charts/connector --namespace connector-system") {
		t.Errorf("install command %q no longer matches the upgrade's release, chart and namespace", created.HelmCommand)
	}
	if strings.Contains(up, "enrollment.token") {
		t.Errorf("upgrade command %q carries a token; a list read must never", up)
	}
}

// offlineConnStore is a ConnectorStore stub whose GetConnector returns a fixed
// (offline) connector, so dispatchRun's offline guard can be exercised without a
// way to backdate a real store's LastSeenAt.
type offlineConnStore struct {
	store.ConnectorStore
	c store.Connector
}

func (o offlineConnStore) GetConnector(_, _ string) (store.Connector, error) { return o.c, nil }

// TestDispatchRunDeniesOfflineConnector proves a run to an enrolled-but-offline
// connector is refused up front (errConnectorOffline) rather than silently queued
// into the void to hang PENDING forever.
func TestDispatchRunDeniesOfflineConnector(t *testing.T) {
	stale := time.Now().Add(-5 * time.Minute)
	s := &Server{
		Connectors: offlineConnStore{c: store.Connector{
			ID: "conn-1", Enrolled: true, Status: store.ConnectorStatusOnline, LastSeenAt: &stale,
		}},
	}
	_, err := s.dispatchRun(store.GlobalOwner, "wf", "conn-1", "argo", "", "", "manual", "", nil, nil, nil, false, nil)
	if !errors.Is(err, errConnectorOffline) {
		t.Fatalf("dispatchRun to offline connector: err = %v, want errConnectorOffline", err)
	}
}
