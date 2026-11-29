//go:build pg_integration

// The rule that lets an edit blank a trigger's bearer hash lives in SQL, in the
// UPDATE's assignment list, and the memory store keeps structs in a map so it never
// runs it. A CASE WHEN that survives on one side and not the other means a signed
// trigger goes on carrying a credential in production while the fast suite is green.
// The trigger walks the credentials it really holds, one at a time, because
// migration 0057 refuses a row that carries both at once.
//
// Gated behind the pg_integration build tag (needs docker), excluded from
// `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresTriggerSecretHash -v
//
// It reuses startPostgres from postgres_integration_test.go (same package).
package store

import "testing"

func TestPostgresTriggerSecretHashClearsAndSigningKeyDoesNot(t *testing.T) {
	p := startPostgres(t)

	id, err := p.CreateTrigger(Trigger{
		OwnerID: "acme", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "prod", ArgoInstanceID: "inst-1", Type: TriggerTypeWebhook, Enabled: true,
		SecretHash: "hash-of-a-secret-somebody-holds",
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	stored, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if stored.SecretHash != "hash-of-a-secret-somebody-holds" {
		t.Fatalf("the row went in with secret_hash = %q; there is nothing here to clear", stored.SecretHash)
	}

	// Rotation writes the value it is handed.
	stored.SecretHash = "hash-of-the-next-secret"
	if err := p.UpdateTrigger(stored); err != nil {
		t.Fatalf("UpdateTrigger (rotation): %v", err)
	}
	rotated, _ := p.GetTrigger(id, "acme")
	if rotated.SecretHash != "hash-of-the-next-secret" {
		t.Fatalf("rotated secret_hash = %q, want the new one", rotated.SecretHash)
	}

	// What the API does when an edit signs the trigger: read, blank the hash, write.
	rotated.SecretHash = ""
	rotated.SigningKey = "the-hmac-key"
	if err := p.UpdateTrigger(rotated); err != nil {
		t.Fatalf("the edit that signs the trigger was refused (%v); a store that cannot be "+
			"told to forget a bearer credential cannot retire one", err)
	}
	signed, err := p.GetTrigger(id, "acme")
	if err != nil {
		t.Fatalf("GetTrigger after update: %v", err)
	}
	if signed.SecretHash != "" {
		t.Fatalf("secret_hash = %q after an update that blanked it; the column kept a bearer "+
			"credential the caller asked it to forget", signed.SecretHash)
	}
	if signed.SigningKey != "the-hmac-key" {
		t.Fatalf("signing_key = %q, want the key the same write set", signed.SigningKey)
	}

	// An edit that supplies no signing key must not unsign the trigger.
	signed.SigningKey = ""
	signed.Namespace = "staging"
	if err := p.UpdateTrigger(signed); err != nil {
		t.Fatalf("UpdateTrigger (ordinary edit): %v", err)
	}
	again, _ := p.GetTrigger(id, "acme")
	if again.SigningKey != "the-hmac-key" {
		t.Fatalf("signing_key = %q, want it kept; an omitted field must not unsign a trigger", again.SigningKey)
	}
}
