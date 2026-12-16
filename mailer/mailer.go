// Package mailer sends the transactional emails the onboarding flow needs:
// email verification and password reset. It is a small pluggable seam: the
// default ConsoleMailer just logs the link (so dev works end to end with no
// provider), and ResendMailer posts to Resend when RESEND_API_KEY is set. Nothing here
// assumes a live provider; New falls back to the console.
package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Mailer sends the two onboarding emails. Both take the recipient and the fully
// built link; composing the link (base URL + token) is the caller's job so the
// mailer stays a dumb transport.
type Mailer interface {
	SendVerification(ctx context.Context, email, link string) error
	SendPasswordReset(ctx context.Context, email, link string) error
	// SendInvite reaches somebody who may never have heard of dagweave, which is why
	// it is the one message here that carries an HTML part and names the team. The
	// other five go to people who already have an account, and three of those are
	// security mail where looking promotional would make a real one harder to tell
	// from a fake. inviter is the address of whoever sent it,
	// because a stranger's mail that names nobody reads as spam.
	SendInvite(ctx context.Context, email, inviter, teamName, link string) error
	// SendDuplicateSignup tells the owner of an existing account that someone tried
	// to sign up with their address. Signup answers a known and an unknown address
	// identically, so this mail is the only thing that tells the two apart, and the
	// link is a reset because the account it names already exists.
	SendDuplicateSignup(ctx context.Context, email, link string) error
	// SendRunFailed notifies an operator that a run failed. Unlike the onboarding
	// emails it takes a pre-composed subject and body (the caller assembles the run
	// name, failing node/message, and the run link), keeping the transport dumb.
	SendRunFailed(ctx context.Context, email, subject, body string) error
	// SendMFALockout tells the holder of an account that its second factor was
	// guessed at until the account cap started refusing codes; attempts is what the
	// cap counted. It carries no link, because whoever is guessing decides when this
	// cap counted. It carries no link, because whoever is guessing decides when this
	// mail is sent and a reset token is a credential, and it names no source
	// address, because every address the API can see is the proxy's.
	SendMFALockout(ctx context.Context, email string, attempts int) error
	// SendOperatorNotice tells somebody who runs the deployment about something only
	// they can act on. Like SendRunFailed it takes a composed subject and body.
	// replyTo, when set, is who a reply reaches, so answering the person who asked
	// is one click rather than a copied address.
	SendOperatorNotice(ctx context.Context, email, replyTo, subject, body string) error
	// SendSignInLink reaches somebody who never signed up: an operator let the
	// address in, or it followed a team invite. The link signs them in once, so it
	// is the whole of their first way in.
	SendSignInLink(ctx context.Context, email, link string) error
}

// New selects a Mailer from configuration: a non-empty resendAPIKey picks
// ResendMailer, otherwise the ConsoleMailer. from is the sender address used by
// ResendMailer (ignored by the console). Defaulting to the console means a dev
// or self-host instance works with no provider configured.
func New(resendAPIKey, from string) Mailer {
	if resendAPIKey != "" {
		return &ResendMailer{APIKey: resendAPIKey, From: from, HTTP: http.DefaultClient}
	}
	return &ConsoleMailer{}
}

// Delivers reports whether m puts mail in an inbox. The console only logs, so a
// screen that said "emailed" off its nil error would be wrong.
func Delivers(m Mailer) bool {
	switch m.(type) {
	case nil, ConsoleMailer, *ConsoleMailer:
		return false
	}
	return true
}

// ConsoleMailer logs the link instead of sending mail. It is the default so the
// verification and reset flows are fully exercisable in dev: read the link off
// the server log and paste it into the browser.
//
// MAIL_LOG_FILE makes that second step less manual. When it is set, every line
// this logs is also appended to that file, so a script or a browser test can read
// a link instead of a person copying one. It changes nothing about what is sent,
// which is nothing, and it is ignored entirely once a real provider is
// configured, because New only reaches here when RESEND_API_KEY is empty.
//
// Three flows need it and none could be driven end to end without it: password
// reset, email verification, and impersonation, which needs a superadmin address
// verified first (api/auth.go:496 creates one unverified).
type ConsoleMailer struct{}

// mailLog writes the same line to the log and, when MAIL_LOG_FILE names one, to
// that file. A file that cannot be opened is not an error worth failing a signup
// over: the log line still went out, which is the behaviour without the variable.
func mailLog(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	log.Print(line)
	path := os.Getenv("MAIL_LOG_FILE")
	if path == "" {
		return
	}
	// The directory may not exist yet: a fresh worktree has no scratch-ui, which
	// is where the e2e suites point this. Doing nothing there would hide the failure,
	// because the log line still goes out and the file never appears. Make the path,
	// and say so once if it still will not open.
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		log.Printf("[mailer] MAIL_LOG_FILE %s could not be opened: %v", path, err)
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func (ConsoleMailer) SendVerification(_ context.Context, email, link string) error {
	mailLog("[mailer] verify email for %s: %s", email, link)
	return nil
}

func (ConsoleMailer) SendPasswordReset(_ context.Context, email, link string) error {
	mailLog("[mailer] password reset for %s: %s", email, link)
	return nil
}

func (ConsoleMailer) SendInvite(_ context.Context, email, _, teamName, link string) error {
	mailLog("[mailer] invite to %s for %s: %s", teamName, email, link)
	return nil
}

func (ConsoleMailer) SendDuplicateSignup(_ context.Context, email, link string) error {
	mailLog("[mailer] signup on the existing account %s, reset link: %s", email, link)
	return nil
}

func (ConsoleMailer) SendRunFailed(_ context.Context, email, subject, body string) error {
	log.Printf("[mailer] run-failed alert for %s: %s — %s", email, subject, body)
	return nil
}

func (ConsoleMailer) SendMFALockout(_ context.Context, email string, attempts int) error {
	log.Printf("[mailer] two-factor lockout notice for %s after %d wrong codes", email, attempts)
	return nil
}

// The whole notice goes to the log, because with no provider the log is the only place an operator can read it.
func (ConsoleMailer) SendOperatorNotice(_ context.Context, email, replyTo, subject, body string) error {
	mailLog("[mailer] operator notice for %s, reply to %s: %s\n%s", email, replyTo, subject, body)
	return nil
}

func (ConsoleMailer) SendSignInLink(_ context.Context, email, link string) error {
	mailLog("[mailer] sign-in link for %s: %s", email, link)
	return nil
}

// ResendMailer sends via Resend's HTTP API. It is thin and untested without a
// real key: a single POST with a Bearer token. Selected only when RESEND_API_KEY
// is set.
type ResendMailer struct {
	APIKey string
	From   string
	HTTP   *http.Client
}

func (m *ResendMailer) SendVerification(ctx context.Context, email, link string) error {
	return m.send(ctx, "verification", email, "Verify your email",
		fmt.Sprintf("Verify your email to finish setting up Dagweave: %s", link))
}

func (m *ResendMailer) SendPasswordReset(ctx context.Context, email, link string) error {
	return m.send(ctx, "password reset", email, "Reset your password",
		fmt.Sprintf("Reset your dagweave password: %s", link))
}

// inviteWhere is how the invite names the team. A personal team is called after its
// owner's address until somebody renames it, and "ana@acme.dagweave.com invited you to join
// ana@acme.dagweave.com" reads as a mistake, so an address-shaped name says "their team".
func inviteWhere(teamName string) string {
	if addr, err := mail.ParseAddress(teamName); teamName == "" || (err == nil && addr.Address == teamName) {
		return "their team"
	}
	return teamName
}

func (m *ResendMailer) SendInvite(ctx context.Context, email, inviter, teamName, link string) error {
	where := inviteWhere(teamName)
	subject := fmt.Sprintf("%s invited you to %s on dagweave", inviter, where)
	text := fmt.Sprintf(
		"%s has invited you to join %s on dagweave.\n\n"+
			"dagweave is a visual builder for Argo Workflows: you draw a pipeline on a "+
			"canvas and it compiles to real Argo Workflows YAML that you own and can "+
			"check into git.\n\n"+
			"Accept the invitation here. You set a password, or sign in if you already "+
			"have an account, and you are in the team:\n\n%s\n\n"+
			"If you were not expecting this, ignore it. The link does nothing until "+
			"somebody uses it, and it expires on its own.", inviter, where, link)
	return m.sendHTML(ctx, "invite", email, "", subject, text, inviteHTML(inviter, where, link))
}

// inviteHTML is the only HTML body dagweave sends. Tables and inline styles because
// a mail client is not a browser, and the wordmark is text, not an image:
// most clients block remote images by default, so a logo would be an empty box for
// the reader this message is meant to persuade. Everything it says is also in the
// text part, so a client showing only that loses nothing but the colour.
func inviteHTML(inviter, where, link string) string {
	return `<!doctype html><html><body style="margin:0;padding:0;background:#f6f7f9">` +
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#f6f7f9">` +
		`<tr><td align="center" style="padding:32px 16px">` +
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:520px;background:#ffffff;border:1px solid #e3e6ea;border-radius:10px">` +
		`<tr><td style="padding:28px 28px 0 28px;font:600 20px/1.2 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#2f6bff">dagweave</td></tr>` +
		`<tr><td style="padding:18px 28px 0 28px;font:400 16px/1.5 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#14171d">` +
		`<strong>` + htmlEscape(inviter) + `</strong> has invited you to join ` + htmlEscape(where) + ` on dagweave.</td></tr>` +
		`<tr><td style="padding:14px 28px 0 28px;font:400 15px/1.5 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#4a5160">` +
		`dagweave is a visual builder for Argo Workflows: you draw a pipeline on a canvas and it compiles to real Argo Workflows YAML that you own and can check into git.</td></tr>` +
		`<tr><td style="padding:24px 28px 0 28px">` +
		`<a href="` + htmlEscape(link) + `" style="display:inline-block;padding:11px 20px;background:#2f6bff;color:#ffffff;` +
		`font:600 15px/1 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;text-decoration:none;border-radius:7px">Accept the invitation</a></td></tr>` +
		`<tr><td style="padding:18px 28px 0 28px;font:400 13px/1.5 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#667085;word-break:break-all">` +
		`Or paste this into your browser:<br>` + htmlEscape(link) + `</td></tr>` +
		`<tr><td style="padding:18px 28px 28px 28px;font:400 13px/1.5 -apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#667085">` +
		`If you were not expecting this, ignore it. The link does nothing until somebody uses it, and it expires on its own.</td></tr>` +
		`</table></td></tr></table></body></html>`
}

// htmlEscape is html.EscapeString, named here so the body above reads as one thing.
func htmlEscape(s string) string { return html.EscapeString(s) }

func (m *ResendMailer) SendDuplicateSignup(ctx context.Context, email, link string) error {
	return m.send(ctx, "duplicate signup", email, "Someone tried to sign up with your email",
		fmt.Sprintf("Someone just tried to create a dagweave account with this address. "+
			"You already have one, so we left it alone and did not make a second. "+
			"Sign in as usual, or reset your password here: %s", link))
}

func (m *ResendMailer) SendRunFailed(ctx context.Context, email, subject, body string) error {
	return m.send(ctx, "notice", email, subject, body)
}

func (m *ResendMailer) SendMFALockout(ctx context.Context, email string, attempts int) error {
	return m.send(ctx, "mfa lockout", email, "Someone tried to guess your two-factor code",
		fmt.Sprintf("Someone got %d two-factor codes wrong on your dagweave account in the "+
			"last hour. We have stopped taking codes for the account until an hour has gone "+
			"by, and that applies to you as much as to them: a sign-in will not go through "+
			"until then.\n\n"+
			"Getting as far as the code step means getting past your password first, so that "+
			"is the part worth changing. The forgot-your-password link on the sign-in page "+
			"works now, without waiting.\n\n"+
			"If the wrong codes were your own, an old entry in your authenticator or a phone "+
			"with a drifting clock, there is nothing to do but wait it out. Recovery codes "+
			"are refused for the hour too, so they will not get you round it.", attempts))
}

func (m *ResendMailer) SendOperatorNotice(ctx context.Context, email, replyTo, subject, body string) error {
	return m.sendHTML(ctx, "operator notice", email, replyTo, subject, body, "")
}

func (m *ResendMailer) SendSignInLink(ctx context.Context, email, link string) error {
	return m.send(ctx, "sign-in link", email, "Your dagweave account is ready",
		fmt.Sprintf("There's a dagweave account for this address now. This link signs you in, "+
			"and it works once, within seven days:\n\n%s\n\n"+
			"To come back after that, use Continue with GitHub if your GitHub account has this "+
			"address, or choose Forgot your password? on the sign-in page to set a password.\n\n"+
			"If you weren't expecting this, you can ignore it.", link))
}

func (m *ResendMailer) send(ctx context.Context, kind, to, subject, text string) error {
	return m.sendHTML(ctx, kind, to, "", subject, text, "")
}

// sendHTML is send with an optional HTML part and Reply-To. Each key is omitted
// instead of sent empty when there is none, so a text-only message carries
// neither key.
//
// Every failure is logged here, by kind and never by recipient, so a caller that
// drops the error cannot make a send vanish without a trace.
func (m *ResendMailer) sendHTML(ctx context.Context, kind, to, replyTo, subject, text, htmlBody string) error {
	err := m.post(ctx, to, replyTo, subject, text, htmlBody)
	if err != nil {
		log.Printf("[mailer] %s mail did not send: %v", kind, err)
	}
	return err
}

func (m *ResendMailer) post(ctx context.Context, to, replyTo, subject, text, htmlBody string) error {
	body := map[string]any{
		"from":    m.From,
		"to":      []string{to},
		"subject": subject,
		"text":    text,
	}
	if htmlBody != "" {
		body["html"] = htmlBody
	}
	if replyTo != "" {
		body["reply_to"] = replyTo
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+m.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := m.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		// Resend's refusal says why ("name", "message"); the status alone does not.
		var refusal struct {
			Name    string `json:"name"`
			Message string `json:"message"`
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(raw, &refusal) != nil || refusal.Message == "" {
			refusal.Message = strings.TrimSpace(string(raw))
		}
		return fmt.Errorf("resend answered %d %s: %s", resp.StatusCode, refusal.Name, refusal.Message)
	}
	return nil
}
