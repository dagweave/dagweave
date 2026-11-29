package mailer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNewSelectsMailer: no API key yields the console mailer (the dev default);
// a key yields the Resend transport.
func TestNewSelectsMailer(t *testing.T) {
	if _, ok := New("", "").(*ConsoleMailer); !ok {
		t.Fatal("empty RESEND_API_KEY should select ConsoleMailer")
	}
	if _, ok := New("re_key", "from@test").(*ResendMailer); !ok {
		t.Fatal("a RESEND_API_KEY should select ResendMailer")
	}
}

// The console only logs, so nothing may read its nil error as a delivered mail.
func TestOnlyAProviderDelivers(t *testing.T) {
	if Delivers(nil) || Delivers(New("", "")) || Delivers(ConsoleMailer{}) {
		t.Fatal("the console mailer, or no mailer at all, reported that it delivers mail")
	}
	if !Delivers(New("re_key", "from@test")) {
		t.Fatal("Resend reported that it delivers nothing")
	}
}

// TestConsoleMailerNoError: the console mailer always succeeds so the flows work
// with no provider configured.
func TestConsoleMailerNoError(t *testing.T) {
	c := ConsoleMailer{}
	if err := c.SendVerification(context.Background(), "a@test", "https://app.test/verify?token=x"); err != nil {
		t.Fatalf("SendVerification: %v", err)
	}
	if err := c.SendPasswordReset(context.Background(), "a@test", "https://app.test/reset?token=x"); err != nil {
		t.Fatalf("SendPasswordReset: %v", err)
	}
}

// The file sink exists so a test can read a link a person would otherwise copy
// off the server log. If it silently wrote nothing, three suites would go looking
// for a token that was never there and fail somewhere far away from the cause.
func TestConsoleMailerAlsoWritesTheLinkToMailLogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mail.log")
	t.Setenv("MAIL_LOG_FILE", path)

	m := ConsoleMailer{}
	if err := m.SendPasswordReset(context.Background(), "who@test", "https://x.test/reset?token=abc123"); err != nil {
		t.Fatalf("SendPasswordReset: %v", err)
	}
	if err := m.SendVerification(context.Background(), "who@test", "https://x.test/verify?token=def456"); err != nil {
		t.Fatalf("SendVerification: %v", err)
	}

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the sink wrote no file at all: %v", err)
	}
	for _, want := range []string{"token=abc123", "token=def456", "who@test"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("the sink dropped %q; a reader would look for a token that is not there", want)
		}
	}

	// Unset means unchanged: the log still gets the line and nothing is written
	// anywhere, which is the behaviour every deployment that never sets this has.
	t.Setenv("MAIL_LOG_FILE", "")
	before, _ := os.ReadFile(path)
	if err := m.SendInvite(context.Background(), "who@test", "owner@test", "Team", "https://x.test/invite?token=zzz"); err != nil {
		t.Fatalf("SendInvite: %v", err)
	}
	after, _ := os.ReadFile(path)
	if len(after) != len(before) {
		t.Error("the sink wrote with MAIL_LOG_FILE empty, so it is not opt-in")
	}
}
