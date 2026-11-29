// A service account key pasted into a .env arrives as a JSON string, so its newlines
// are two characters. jwt.Config wants a PEM; this is the conversion between them.
package api

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
)

func TestServiceAccountKeySurvivesBeingPastedFromJSON(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	real := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	// What Google's JSON actually holds, and what a person copies out of it.
	escaped := strings.ReplaceAll(string(real), "\n", `\n`)
	if !strings.Contains(escaped, `\n`) {
		t.Fatal("the fixture was not escaped, so this test proves nothing")
	}

	d := NewGoogleDirectory("sync@dagweave.iam.gserviceaccount.com", escaped)
	if block, _ := pem.Decode(d.privateKey); block == nil {
		t.Fatalf("a key pasted out of the service account JSON did not parse as PEM, so every "+
			"directory call fails with no way to tell a bad key from a bad grant: %.60q", d.privateKey)
	}

	// A key that already has real newlines must come through untouched.
	plain := NewGoogleDirectory("sync@dagweave.iam.gserviceaccount.com", string(real))
	if string(plain.privateKey) != string(real) {
		t.Error("a correctly pasted key was rewritten")
	}
}
