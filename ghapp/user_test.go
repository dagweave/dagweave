package ghapp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestUserInstallations walks the whole claim proof: the code is exchanged for a
// user token against the OAuth host, and the token, not the App JWT, is what
// lists the installations. A rejected code comes back as an error rather than an
// empty list, because an empty list would read as "you administer nothing" and
// silently refuse a legitimate claim.
func TestUserInstallations(t *testing.T) {
	key := newTestKey(t)

	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse the exchange form: %v", err)
		}
		if r.URL.Path != "/login/oauth/access_token" {
			t.Errorf("exchange posted to %s", r.URL.Path)
		}
		if r.Form.Get("client_id") != "Iv1.test" || r.Form.Get("client_secret") != "shh" {
			t.Errorf("exchange sent client_id=%q secret=%q", r.Form.Get("client_id"), r.Form.Get("client_secret"))
		}
		if r.Form.Get("code") != "good-code" {
			_, _ = w.Write([]byte(`{"error":"bad_verification_code"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"ghu_usertoken","token_type":"bearer"}`))
	}))
	defer oauth.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := bearer(t, r); got != "ghu_usertoken" {
			t.Errorf("listed installations with %q, want the user token", got)
		}
		_, _ = w.Write([]byte(`{"total_count":1,"installations":[{"id":42,"account":{"login":"acme"}}]}`))
	}))
	defer api.Close()

	c, err := New(Config{AppID: testAppID, PrivateKey: pkcs1PEM(t, key), BaseURL: api.URL,
		ClientID: "Iv1.test", ClientSecret: "shh", OAuthBaseURL: oauth.URL})
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.UserInstallations(context.Background(), "good-code")
	if err != nil {
		t.Fatalf("UserInstallations: %v", err)
	}
	if len(got) != 1 || got[0].ID != 42 || got[0].Account != "acme" {
		t.Fatalf("installations = %+v, want one acme installation with id 42", got)
	}

	if _, err := c.UserInstallations(context.Background(), "stolen-code"); err == nil {
		t.Fatal("a code GitHub rejects must be an error, not an empty list of installations")
	} else if !strings.Contains(err.Error(), "bad_verification_code") {
		t.Errorf("rejection error = %v, want GitHub's reason", err)
	}
}

// TestUserInstallationsWithoutOAuthCredentials: an App configured without its
// client id and secret cannot verify a claim, and says so rather than failing open.
func TestUserInstallationsWithoutOAuthCredentials(t *testing.T) {
	c, err := New(Config{AppID: testAppID, PrivateKey: pkcs1PEM(t, newTestKey(t))})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.UserInstallations(context.Background(), "any-code"); !errors.Is(err, ErrOAuthUnconfigured) {
		t.Fatalf("error = %v, want ErrOAuthUnconfigured", err)
	}
	// The same answer up front, which keeps a user off this path at all.
	if c.OAuthConfigured() {
		t.Error("OAuthConfigured = true on the client that just refused the exchange")
	}
	with, err := New(Config{AppID: testAppID, PrivateKey: pkcs1PEM(t, newTestKey(t)),
		ClientID: "Iv23li-app", ClientSecret: "shh"})
	if err != nil {
		t.Fatal(err)
	}
	if !with.OAuthConfigured() {
		t.Error("OAuthConfigured = false with both halves set, so a working box would hide its own connect button")
	}
}
