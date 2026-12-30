package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/mailer"
)

// The settings screen only promises alert email on a server that can send it.
func TestNotificationSettingsSayWhetherEmailIsSetUp(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    mailer.Mailer
		want bool
	}{
		{"no mailer", nil, false},
		{"the console, which only logs", &mailer.ConsoleMailer{}, false},
		{"a provider", &inviteMailer{}, true},
	} {
		s, as := teamServer()
		s.Auth.Mailer = tc.m
		owner := mkTeamUser(t, as, "owner@test")
		r := reqAsUser(http.MethodGet, "", owner)
		r.SetPathValue("id", createTeamAs(t, s, owner, "Acme"))
		w := httptest.NewRecorder()
		s.getNotificationSettings(w, r)
		var got map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v: %s", tc.name, err, w.Body)
		}
		if got["emailSetUp"] != tc.want {
			t.Errorf("%s: emailSetUp = %v, want %v", tc.name, got["emailSetUp"], tc.want)
		}
	}
}
