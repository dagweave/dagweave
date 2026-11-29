package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// capturingTransport answers every request 200 and keeps the body it was posted.
// A RoundTripper rather than an httptest server, because the endpoint is a constant
// in send and adding a field to point it elsewhere would be production code that
// exists only for a test.
type capturingTransport struct{ body []byte }

func (c *capturingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		c.body, _ = io.ReadAll(r.Body)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(nil)),
		Header:     make(http.Header),
		Request:    r,
	}, nil
}

// captureSend hands back the JSON body the mailer posted.
func captureSend(t *testing.T, call func(m *ResendMailer) error) map[string]any {
	t.Helper()
	tr := &capturingTransport{}
	m := &ResendMailer{
		APIKey: "k",
		From:   "dagweave <no-reply@dagweave.com>",
		HTTP:   &http.Client{Transport: tr},
	}
	if err := call(m); err != nil {
		t.Fatalf("send: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(tr.body, &got); err != nil {
		t.Fatalf("decode the posted body: %v", err)
	}
	return got
}

// The invite is the one message that carries an HTML part, and everything it says
// has to be in the text part too, because a client that ignores html must lose only
// the colour.
func TestTheInviteCarriesBothPartsAndNamesTheTeam(t *testing.T) {
	got := captureSend(t, func(m *ResendMailer) error {
		return m.SendInvite(context.Background(), "cold@example.com", "ana@acme.example.com", "Acme Data", "https://app.example/invite?token=abc")
	})

	subject, _ := got["subject"].(string)
	for _, want := range []string{"Acme Data", "ana@acme.example.com"} {
		if !strings.Contains(subject, want) {
			t.Errorf("subject %q never says %q, and a cold reader needs the team and who sent it", subject, want)
		}
	}
	text, _ := got["text"].(string)
	htmlBody, _ := got["html"].(string)
	if htmlBody == "" {
		t.Fatal("the invite went out with no html part")
	}
	for _, want := range []string{"ana@acme.example.com", "Acme Data", "https://app.example/invite?token=abc", "Argo Workflows"} {
		if !strings.Contains(text, want) {
			t.Errorf("text part never says %q", want)
		}
		if !strings.Contains(htmlBody, want) {
			t.Errorf("html part never says %q", want)
		}
	}
	// A logo would be an empty box in most clients, which block remote images.
	if strings.Contains(htmlBody, "<img") {
		t.Error("the html part carries an <img>, which most clients block by default")
	}
	if strings.Contains(text, "Somebody") || strings.Contains(htmlBody, "Somebody") {
		t.Error("the invite still says Somebody instead of who sent it")
	}
}

// A personal team is named after its owner's address, so naming it back at the
// reader would give "Somebody on ana@acme.example.com has invited you", which reads as spam.
func TestAPersonalTeamInviteReadsAsTheirTeam(t *testing.T) {
	got := captureSend(t, func(m *ResendMailer) error {
		return m.SendInvite(context.Background(), "ben@example.com", "ana@acme.example.com", "ana@acme.example.com", "https://app.example/invite?token=abc")
	})
	for _, part := range []string{"subject", "text", "html"} {
		body, _ := got[part].(string)
		if strings.Count(body, "ana@acme.example.com") != 1 {
			t.Errorf("%s names ana@acme.example.com %d times, want once as the inviter: %q", part, strings.Count(body, "ana@acme.example.com"), body)
		}
		if !strings.Contains(body, "their team") {
			t.Errorf("%s never says their team: %q", part, body)
		}
	}
}

// Resend's refusal carries a reason, and a log line with only the status would not
// say whether the key, the sender or the address was wrong.
func TestARefusedSendSaysWhatResendSaidAndIsLogged(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	m := &ResendMailer{APIKey: "k", From: "f", HTTP: &http.Client{Transport: refusingTransport{}}}

	err := m.SendPasswordReset(context.Background(), "private@example.com", "https://l")
	if err == nil {
		t.Fatal("a 422 from Resend came back as a sent mail")
	}
	for _, want := range []string{"422", "validation_error", "The from address is not verified"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error %q never says %q", err, want)
		}
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log %q never says %q", logged.String(), want)
		}
	}
	if !strings.Contains(logged.String(), "password reset") {
		t.Errorf("the log %q does not say which mail failed", logged.String())
	}
	if strings.Contains(logged.String(), "private@example.com") {
		t.Errorf("the mailer logged the recipient: %q", logged.String())
	}
}

type refusingTransport struct{}

func (refusingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusUnprocessableEntity,
		Body:       io.NopCloser(strings.NewReader(`{"statusCode":422,"name":"validation_error","message":"The from address is not verified"}`)),
		Header:     make(http.Header),
		Request:    r,
	}, nil
}

// The other five are unchanged on the wire: no html key at all, not an empty one.
func TestTheOtherMessagesStillSendTextOnly(t *testing.T) {
	for name, call := range map[string]func(m *ResendMailer) error{
		"verification": func(m *ResendMailer) error {
			return m.SendVerification(context.Background(), "a@b", "https://l")
		},
		"password reset": func(m *ResendMailer) error {
			return m.SendPasswordReset(context.Background(), "a@b", "https://l")
		},
		"duplicate signup": func(m *ResendMailer) error {
			return m.SendDuplicateSignup(context.Background(), "a@b", "https://l")
		},
		"run failed": func(m *ResendMailer) error {
			return m.SendRunFailed(context.Background(), "a@b", "subject", "body")
		},
		"mfa lockout": func(m *ResendMailer) error {
			return m.SendMFALockout(context.Background(), "a@b", 5)
		},
		"operator notice": func(m *ResendMailer) error {
			return m.SendOperatorNotice(context.Background(), "a@b", "", "subject", "body")
		},
	} {
		got := captureSend(t, call)
		if _, present := got["reply_to"]; present {
			t.Errorf("%s sends a reply_to key nobody asked for", name)
		}
		if _, present := got["html"]; present {
			t.Errorf("%s now sends an html key; three of these are security mail and "+
				"looking like marketing makes a real one harder to tell from a fake", name)
		}
	}
}

// An operator answering an ask replies to whoever asked, not to noreply.
func TestAnOperatorNoticeRepliesToWhoeverAsked(t *testing.T) {
	got := captureSend(t, func(m *ResendMailer) error {
		return m.SendOperatorNotice(context.Background(), "ops@example.com", "ben@acme.example.com", "subject", "body")
	})
	if got["reply_to"] != "ben@acme.example.com" {
		t.Errorf("reply_to = %v, want ben@acme.example.com", got["reply_to"])
	}
	if to, _ := got["to"].([]any); len(to) != 1 || to[0] != "ops@example.com" {
		t.Errorf("to = %v, want the operator alone", got["to"])
	}
	if got["text"] != "body" || got["subject"] != "subject" {
		t.Errorf("the notice lost its subject or body: %v", got)
	}
}

// With no provider the log is where an operator reads the notice, so all of it goes there.
func TestTheConsoleLogsTheWholeOperatorNotice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mail.log")
	t.Setenv("MAIL_LOG_FILE", path)
	if err := (ConsoleMailer{}).SendOperatorNotice(context.Background(), "ops@test", "asker@test", "the subject", "the body\nhttps://app.test/admin?team=t1"); err != nil {
		t.Fatalf("SendOperatorNotice: %v", err)
	}
	logged, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the mail log: %v", err)
	}
	for _, want := range []string{"ops@test", "asker@test", "the subject", "the body", "admin?team=t1"} {
		if !strings.Contains(string(logged), want) {
			t.Errorf("the console dropped %q: %s", want, logged)
		}
	}
}
