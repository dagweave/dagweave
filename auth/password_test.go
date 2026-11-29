package auth

import "testing"

func TestHashVerify(t *testing.T) {
	hash, err := Hash("correct horse battery staple")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if hash == "" {
		t.Fatal("empty hash")
	}

	ok, err := Verify(hash, "correct horse battery staple")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !ok {
		t.Fatal("correct password rejected")
	}
}

func TestVerifyWrongPassword(t *testing.T) {
	hash, err := Hash("s3cret")
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	ok, err := Verify(hash, "wrong")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if ok {
		t.Fatal("wrong password accepted")
	}
}

func TestHashUnique(t *testing.T) {
	a, _ := Hash("same")
	b, _ := Hash("same")
	if a == b {
		t.Fatal("hashes of the same password should differ (random salt)")
	}
}

func TestVerifyMalformedHash(t *testing.T) {
	if _, err := Verify("not-a-phc-string", "x"); err != ErrInvalidHash {
		t.Fatalf("want ErrInvalidHash, got %v", err)
	}
}

// TestVerifyDecoy proves the decoy is a genuine, well-formed argon2id hash: a
// call builds it and Verify computes against it cleanly (returns false, no
// error). That is what makes an unknown-email login do the same argon2 work as a
// wrong password, closing the enumeration-by-timing gap.
func TestVerifyDecoy(t *testing.T) {
	VerifyDecoy("anything") // builds the decoy once
	if decoyHash == "" {
		t.Fatal("decoy hash was not built")
	}
	ok, err := Verify(decoyHash, "anything")
	if err != nil {
		t.Fatalf("decoy is not a valid argon2id hash: %v", err)
	}
	if ok {
		t.Fatal("decoy password unexpectedly matched")
	}
}
