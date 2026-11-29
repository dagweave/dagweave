// The API hands back no bearer secret for a trigger the receiver authenticates by
// signature, whether the trigger is created signed or is signed by the same edit.
// webhookHandler never checks a bearer secret on such a trigger.

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// putTrigger issues the PUT and hands back the status plus the decoded body, which
// putJSON does not, and the body is half of what these tests are asserting.
func putTrigger(t *testing.T, url string, body []byte) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// createWebhookTrigger makes one webhook trigger, signed or not, and returns the
// create reply.
func createWebhookTrigger(t *testing.T, srvURL, connID, wfID string, signed bool) map[string]any {
	t.Helper()
	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"webhook","enabled":true,"signed":` +
		map[bool]string{true: "true", false: "false"}[signed] + `}`)
	var resp map[string]any
	postJSON(t, srvURL+"/api/triggers", body, http.StatusOK, &resp)
	return resp
}

func TestSignedWebhookTriggerIsIssuedNoBearerSecret(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	resp := createWebhookTrigger(t, srv.URL, connID, wfID, true)

	if resp["signingKey"] == nil || resp["signingKey"].(string) == "" {
		t.Fatal("a signed webhook create must return the signing key once")
	}
	if s, ok := resp["secret"]; ok {
		t.Fatalf("a signed webhook create returned a bearer secret (%v); the receiver reads the "+
			"HMAC and never the secret hash, so that value opens nothing", s)
	}
	stored, err := st.GetTriggerByID(resp["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if stored.SecretHash != "" {
		t.Fatalf("a signed trigger stored a secret hash (%q); nothing will ever compare against it",
			stored.SecretHash)
	}
	if stored.SigningKey == "" {
		t.Fatal("a signed trigger stored no signing key")
	}
}

func TestRotateSecretRefusedOnASignedTrigger(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	created := createWebhookTrigger(t, srv.URL, connID, wfID, true)
	id := created["id"].(string)

	edit := []byte(`{"namespace":"argo","enabled":true}`)
	code, body := putTrigger(t, srv.URL+"/api/triggers/"+id+"?rotateSecret=1", edit)
	if code != http.StatusBadRequest {
		t.Fatalf("rotateSecret on a signed trigger = %d, want 400; minting one hands back a "+
			"credential the receiver will never read", code)
	}
	if s, ok := body["secret"]; ok {
		t.Fatalf("the refused rotation still returned a secret (%v)", s)
	}
	stored, _ := st.GetTriggerByID(id)
	if stored.SecretHash != "" {
		t.Fatalf("the refused rotation still wrote a secret hash (%q)", stored.SecretHash)
	}
}

// The same hole reached the other way round: rotate both in one request on an
// unsigned trigger and the secret is inert by the time the response is written.
func TestRotateSecretRefusedWhenTheSameEditEnablesSigning(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	created := createWebhookTrigger(t, srv.URL, connID, wfID, false)
	id := created["id"].(string)
	before, _ := st.GetTriggerByID(id)

	edit := []byte(`{"namespace":"argo","enabled":true}`)
	code, body := putTrigger(t, srv.URL+"/api/triggers/"+id+"?rotateSecret=1&rotateSigningKey=1", edit)
	if code != http.StatusBadRequest {
		t.Fatalf("rotateSecret alongside rotateSigningKey = %d, want 400; the edit that mints the "+
			"secret is the edit that stops it being read", code)
	}
	if s, ok := body["secret"]; ok {
		t.Fatalf("the refused rotation still returned a secret (%v)", s)
	}
	after, _ := st.GetTriggerByID(id)
	if after.SigningKey != "" {
		t.Fatalf("the refused rotation still signed the trigger (%q)", after.SigningKey)
	}
	if after.SecretHash != before.SecretHash {
		t.Fatal("the refused rotation still replaced the bearer secret")
	}
}

// Rotating the bearer secret on an unsigned trigger still works, so the refusal
// above does not break rotation in general.
func TestRotateSecretStillWorksOnAnUnsignedTrigger(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	created := createWebhookTrigger(t, srv.URL, connID, wfID, false)
	id := created["id"].(string)

	edit := []byte(`{"namespace":"argo","enabled":true}`)
	code, body := putTrigger(t, srv.URL+"/api/triggers/"+id+"?rotateSecret=1", edit)
	if code != http.StatusOK {
		t.Fatalf("rotateSecret on an unsigned trigger = %d, want 200", code)
	}
	sec, _ := body["secret"].(string)
	if sec == "" {
		t.Fatal("rotateSecret on an unsigned trigger returned no secret")
	}
	stored, _ := st.GetTriggerByID(id)
	if stored.SecretHash != store.HashToken(sec) {
		t.Fatal("the rotated secret is not the one the trigger now stores")
	}
}

// Signing an existing unsigned trigger has to take the bearer hash with it. The
// secret dispatches a run first, because a trigger that never had a working one
// passes everything below against an empty field.
func TestSigningAnUnsignedTriggerClearsItsBearerHash(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	created := createWebhookTrigger(t, srv.URL, connID, wfID, false)
	id := created["id"].(string)
	secret := created["secret"].(string)
	hookURL := srv.URL + "/api/triggers/" + id + "/webhook"

	if code, _ := postWebhook(t, hookURL, secret, nil); code != http.StatusAccepted {
		t.Fatalf("the bearer secret on a fresh unsigned trigger = %d, want 202; with nothing to "+
			"take away, the rest of this test asserts against an empty field", code)
	}
	before, _ := st.GetTriggerByID(id)
	if before.SecretHash == "" {
		t.Fatal("the unsigned trigger stored no secret hash, so signing it has nothing to clear")
	}

	edit := []byte(`{"namespace":"argo","enabled":true}`)
	code, body := putTrigger(t, srv.URL+"/api/triggers/"+id+"?rotateSigningKey=1", edit)
	if code != http.StatusOK {
		t.Fatalf("rotateSigningKey on an unsigned trigger = %d, want 200", code)
	}
	if body["signingKey"] == nil || body["signingKey"].(string) == "" {
		t.Fatal("the edit that signs the trigger returned no signing key")
	}

	after, _ := st.GetTriggerByID(id)
	if after.SigningKey == "" {
		t.Fatal("the edit did not sign the trigger")
	}
	if after.SecretHash != "" {
		t.Fatalf("signing kept the bearer hash (%q) of a secret that dispatched a run one call "+
			"ago. The receiver stops reading it here, which is not the same as it being gone",
			after.SecretHash)
	}

	if code, _ := postWebhook(t, hookURL, secret, nil); code != http.StatusNotFound {
		t.Fatalf("the pre-signing bearer secret = %d, want 404", code)
	}
	if n := runCount(t, st); n != 1 {
		t.Fatalf("%d runs dispatched, want only the 1 from before the trigger was signed", n)
	}
}

// The empty SecretHash a signed trigger carries must not become a way in if the
// branch in webhookHandler is reordered.
func TestSignedTriggerWithNoSecretHashRefusesABearerCaller(t *testing.T) {
	f := newLockoutFixture(t)
	for _, secret := range []string{"", "not-the-secret"} {
		if code := plainWebhookFrom(f, f.signedID, secret, freshWebhookHost(120, 1)); code != http.StatusNotFound {
			t.Fatalf("a bearer secret of %q against a signed trigger = %d, want 404; a signed "+
				"trigger has no bearer credential and an absent one is not a match", secret, code)
		}
	}
	if n := runCount(t, f.st); n != 0 {
		t.Fatalf("a bearer caller dispatched %d runs against a signed trigger, want 0", n)
	}
}
