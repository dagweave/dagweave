package api

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// postMachineToken is what dagweave start sends first: its own assertion, no cookie.
func (f *v1Fixture) postMachineToken(assertion string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/machine/token", nil)
	if assertion != "" {
		r.Header.Set("Authorization", "Bearer "+assertion)
	}
	w := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(w, r)
	return w
}

// enrolledMachine is a kind=local connector owned by userID with a key bound, the state dagweave login leaves.
func (f *v1Fixture) enrolledMachine(t *testing.T, team, userID, name string) (string, ed25519.PrivateKey) {
	t.Helper()
	id, _, err := f.store.CreateMachine(team, userID, name)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := f.store.BindEnrollment(id, pub, "local", "v1"); err != nil {
		t.Fatal(err)
	}
	return id, priv
}

// A signed-in machine swaps its assertion for a short token that starts and reads
// runs as its owner and reads nothing else, so dagweave start needs no second sign-in.
func TestMachineTokenLetsASignedInMachineStartRuns(t *testing.T) {
	f := newV1Fixture(t)
	uid, _ := f.user(t, "owner@test")
	wf := f.workflow(t, uid, "hello")
	id, key := f.enrolledMachine(t, uid, uid, "my-laptop")

	w := f.postMachineToken(mintAssertion(t, key, id, time.Now().Add(time.Minute)))
	if w.Code != http.StatusCreated {
		t.Fatalf("exchange = %d: %s", w.Code, w.Body.String())
	}
	var tok apiTokenView
	if err := json.Unmarshal(w.Body.Bytes(), &tok); err != nil || tok.Token == "" {
		t.Fatalf("no token in %s (%v)", w.Body.String(), err)
	}
	if exp, err := time.Parse(time.RFC3339, tok.ExpiresAt); err != nil || time.Until(exp) > 16*time.Minute {
		t.Fatalf("token expires at %q, want within a quarter of an hour", tok.ExpiresAt)
	}

	if w := f.get("/api/v1/workflows/"+wf, tok.Token); w.Code != http.StatusOK {
		t.Errorf("read workflow = %d: %s", w.Code, w.Body.String())
	}
	if w := f.get("/api/v1/workflows/"+wf+"/clusters", tok.Token); w.Code != http.StatusOK {
		t.Errorf("run targets = %d: %s", w.Code, w.Body.String())
	}
	if w := f.get("/api/v1/connectors", tok.Token); w.Code != http.StatusForbidden {
		t.Errorf("a machine token read the connectors: %d, want 403", w.Code)
	}
}

func TestMachineTokenRefusesWhatIsNotASignedInMachine(t *testing.T) {
	f := newV1Fixture(t)
	uid, _ := f.user(t, "owner@test")
	id, key := f.enrolledMachine(t, uid, uid, "my-laptop")
	cluster, clusterKey := enrolledConnector(t, f.store)

	if w := f.postMachineToken(""); w.Code != http.StatusUnauthorized {
		t.Errorf("no credential = %d, want 401", w.Code)
	}
	if w := f.postMachineToken(mintAssertion(t, key, "somebody-else", time.Now().Add(time.Minute))); w.Code != http.StatusUnauthorized {
		t.Errorf("an assertion for another subject = %d, want 401", w.Code)
	}
	// A cluster connector holds a key too, and a run token for the team is not what it is for.
	if w := f.postMachineToken(mintAssertion(t, clusterKey, cluster, time.Now().Add(time.Minute))); w.Code != http.StatusForbidden {
		t.Errorf("a cluster connector's assertion = %d, want 403", w.Code)
	}
	// The same assertion twice is a replay.
	a := mintAssertion(t, key, id, time.Now().Add(time.Minute))
	if w := f.postMachineToken(a); w.Code != http.StatusCreated {
		t.Fatalf("first use = %d: %s", w.Code, w.Body.String())
	}
	if w := f.postMachineToken(a); w.Code != http.StatusUnauthorized {
		t.Errorf("replayed assertion = %d, want 401", w.Code)
	}
}
