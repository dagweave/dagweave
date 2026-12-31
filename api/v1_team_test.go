package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/authz"
)

func TestV1TeamSettings(t *testing.T) {
	f := newV1Fixture(t)
	me, sess := f.user(t, "owner@test")
	created := f.sessionWrite(http.MethodPost, "/api/teams", sess, `{"name":"Data"}`)
	var made struct{ ID string }
	if err := json.Unmarshal(created.Body.Bytes(), &made); err != nil || made.ID == "" {
		t.Fatalf("create team = %d %s", created.Code, created.Body.String())
	}
	uid := made.ID
	reader := f.mint(t, sess, scopeTeamRead)
	tok := f.mint(t, sess, scopeTeamRead, scopeTeamWrite)
	team := "/api/v1/teams/" + uid

	if w := f.send(http.MethodPatch, team, reader.Token, "t-0", `{"name":"Platform"}`); w.Code != http.StatusForbidden {
		t.Fatalf("rename with team:read = %d, want 403", w.Code)
	}
	if w := f.send(http.MethodPatch, team, tok.Token, "t-1", `{"name":"Platform","extra":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("rename with an undeclared field = %d, want 400", w.Code)
	}
	if w := f.send(http.MethodPatch, team, tok.Token, "t-2", `{"name":"Platform"}`); w.Code != http.StatusOK {
		t.Fatalf("rename = %d %s", w.Code, w.Body.String())
	}

	w := f.post(team+"/invites", tok.Token, "t-3", `{"email":"new@dagweave.com","role":"editor"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "token=") || !strings.Contains(w.Body.String(), `"note"`) {
		t.Fatalf("invite nobody emailed = %d %s, want the link and the note", w.Code, w.Body.String())
	}

	assertReadsMatchTheUI(t, f, reader.Token, sess, []v1ReadCase{
		{"/api/v1/teams", "/api/teams", "dagweave_list_teams", nil, false},
		{team + "/members", "/api/teams/" + uid + "/members", "dagweave_list_members", map[string]any{"teamId": uid}, false},
		{team + "/members/" + me + "/removal", "/api/teams/" + uid + "/members/" + me + "/removal", "dagweave_get_member_removal",
			map[string]any{"teamId": uid, "userId": me}, false},
		{team + "/waiting-permissions", "/api/teams/" + uid + "/waiting-permissions", "dagweave_list_waiting_permissions",
			map[string]any{"teamId": uid}, false},
		{team + "/invites", "/api/teams/" + uid + "/invites", "dagweave_list_invites", map[string]any{"teamId": uid}, false},
		{team + "/notifications", "/api/teams/" + uid + "/notifications", "dagweave_get_notifications", map[string]any{"teamId": uid}, false},
	})

	_, resp := f.callTool(t, tok.Token, "dagweave_set_notifications", map[string]any{
		"teamId": uid, "notifyOnFailure": true, "notifyEmail": "alerts@dagweave.com", mcpIdempotencyArg: "m-1"})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("set notifications = %s", text)
	}
	if w := f.get(team+"/notifications", reader.Token); !strings.Contains(w.Body.String(), "alerts@dagweave.com") {
		t.Fatalf("notifications after the tool = %s", w.Body.String())
	}
}

// The role check is the handler's, so a viewer's token can't manage the team.
func TestV1TeamWriteKeepsTheRoleCheck(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	f.srv.Authz = checkerFor(uid, authz.RoleViewer)
	tok := f.mint(t, sess, scopeTeamWrite)
	body, _ := json.Marshal(map[string]string{"email": "new@dagweave.com", "role": "editor"})
	api := f.post("/api/v1/teams/"+uid+"/invites", tok.Token, "t-1", string(body))
	ui := f.sessionWrite(http.MethodPost, "/api/teams/"+uid+"/invites", sess, string(body))
	if api.Code != ui.Code {
		t.Fatalf("invite = %d %s, the UI's = %d %s", api.Code, api.Body.String(), ui.Code, ui.Body.String())
	}
}
