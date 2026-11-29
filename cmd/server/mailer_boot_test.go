package main

import (
	"strings"
	"testing"
)

// mailer.New falls back to ConsoleMailer on an empty key. That is right in dev,
// where the point is to read the link off the log, and silent in production,
// where verification stays required and the link reaches the log instead of the
// person who just signed up.
//
// Boot already prints "email verification enabled" whichever mailer it built, so
// nothing said the flow could not finish. Like the GITHUB_APP_CLIENT pair above,
// this names the variable whose absence the operator cannot otherwise see.
func TestBootSaysWhenVerificationMailGoesNowhere(t *testing.T) {
	bin := buildServer(t)
	// No DATABASE_URL: the origins refusal only fires with one (main.go:181), and a
	// boot that dies dialling postgres never reaches the mailer at all.
	on := []string{"AUTH_ENABLED=true", "EMAIL_VERIFICATION_ENABLED=true"}

	t.Run("no key", func(t *testing.T) {
		_, logged := boot(t, bin, on...)
		if !strings.Contains(logged, "RESEND_API_KEY") {
			t.Fatalf("boot never names RESEND_API_KEY, so an operator reads \"email verification enabled\" and nothing about the mail that will not be sent; every signup then waits for a link that reached this log instead\n%s", logged)
		}
		// The consequence, not just the variable: a warning that says only "unset"
		// leaves the reader to work out that signup is a dead end.
		if !strings.Contains(logged, "never sent") {
			t.Fatalf("the warning names the variable but not what it costs, which is that anyone signing up is asked to verify and cannot\n%s", logged)
		}
	})

	t.Run("key set", func(t *testing.T) {
		_, logged := boot(t, bin, append(on, "RESEND_API_KEY=re_test_key")...)
		if strings.Contains(logged, "RESEND_API_KEY is unset") {
			t.Fatalf("a box that can send verification mail is warned it cannot, so the warning says nothing about any box\n%s", logged)
		}
	})
}
