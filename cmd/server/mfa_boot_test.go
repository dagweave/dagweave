package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"testing"

	"github.com/dagweave/dagweave/auth"
)

func bootLog(t *testing.T, s auth.Store) string {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	warnIfEnrolledWithMFAOff(context.Background(), s)
	return buf.String()
}

// With MFA off, an enrolled user signs in on a password alone, so the operator has to hear about it at boot.
func TestBootWarnsWhenMFAIsOffAndUsersAreEnrolled(t *testing.T) {
	ctx := context.Background()
	m := auth.NewMemoryStore()
	for _, id := range []string{"u1", "u2", "u3"} {
		if err := m.CreateUser(ctx, auth.User{ID: id, Email: id + "@test"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := bootLog(t, m); got != "" {
		t.Fatalf("nobody is enrolled yet, but boot logged %q", got)
	}

	for _, id := range []string{"u1", "u3"} {
		if err := m.SetPendingTOTP(ctx, id, "SECRET"); err != nil {
			t.Fatal(err)
		}
		if err := m.ConfirmTOTP(ctx, id, nil); err != nil {
			t.Fatal(err)
		}
	}
	got := bootLog(t, m)
	if want := "2 user(s) have a second factor enrolled"; !bytes.Contains([]byte(got), []byte(want)) {
		t.Fatalf("boot logged %q, want it to say %q", got, want)
	}
}
