package auth

import (
	"context"
	"testing"
	"time"
)

// mkUser creates a user in st and returns it.
func mkUser(t *testing.T, st Store, email string) User {
	t.Helper()
	id, _ := NewUserID()
	u := User{ID: id, Email: email, PasswordHash: "x", CreatedAt: time.Now()}
	if err := st.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

// teamStoreCRUD exercises the TeamStore contract against any implementation, so
// the Memory and Postgres twins are held to identical behaviour.
func teamStoreCRUD(t *testing.T, st Store, ts TeamStore) {
	t.Helper()
	ctx := context.Background()

	u := mkUser(t, st, "crud-"+time.Now().Format("150405.000000")+"@example.com")

	// Missing team.
	if _, err := ts.GetTeam(ctx, "nope"); err != ErrTeamNotFound {
		t.Fatalf("GetTeam missing: want ErrTeamNotFound, got %v", err)
	}

	// Create + read back.
	tm := Team{ID: u.ID, Name: "Personal", Personal: true, CreatedAt: time.Now()}
	if err := ts.CreateTeam(ctx, tm); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	got, err := ts.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam: %v", err)
	}
	if got.ID != u.ID || !got.Personal {
		t.Fatalf("GetTeam round trip mismatch: %+v", got)
	}

	// Duplicate id is rejected.
	if err := ts.CreateTeam(ctx, tm); err != ErrTeamExists {
		t.Fatalf("CreateTeam dup: want ErrTeamExists, got %v", err)
	}

	// Membership.
	if _, err := ts.GetMembership(ctx, u.ID, u.ID); err != ErrMemberNotFound {
		t.Fatalf("GetMembership missing: want ErrMemberNotFound, got %v", err)
	}
	if err := ts.AddMember(ctx, TeamMember{TeamID: u.ID, UserID: u.ID, Role: RoleOwner, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	// Re-adding is idempotent (first role wins).
	if err := ts.AddMember(ctx, TeamMember{TeamID: u.ID, UserID: u.ID, Role: RoleViewer, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("AddMember re-add: %v", err)
	}
	mem, err := ts.GetMembership(ctx, u.ID, u.ID)
	if err != nil {
		t.Fatalf("GetMembership: %v", err)
	}
	if mem.Role != RoleOwner {
		t.Fatalf("role after idempotent re-add: want owner, got %q", mem.Role)
	}

	// A second member exercises list / count / role-update / remove.
	u2 := mkUser(t, st, "crud2-"+time.Now().Format("150405.000000")+"@example.com")
	if err := ts.AddMember(ctx, TeamMember{TeamID: u.ID, UserID: u2.ID, Role: RoleEditor, CreatedAt: time.Now().Add(time.Second)}); err != nil {
		t.Fatalf("AddMember 2: %v", err)
	}
	members, err := ts.ListMembers(ctx, u.ID)
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	// api's last-owner guard counts owners off this list, so Role has to come back.
	if len(members) != 2 || members[0].UserID != u.ID || members[1].UserID != u2.ID ||
		members[0].Role != RoleOwner || members[1].Role != RoleEditor {
		t.Fatalf("ListMembers: want [owner, editor] oldest-first, got %+v", members)
	}
	if err := ts.UpdateMemberRole(ctx, u.ID, u2.ID, RoleAdmin); err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	if m2, _ := ts.GetMembership(ctx, u.ID, u2.ID); m2.Role != RoleAdmin {
		t.Fatalf("role after update: want admin, got %q", m2.Role)
	}
	if err := ts.UpdateMemberRole(ctx, u.ID, "ghost", RoleAdmin); err != ErrMemberNotFound {
		t.Fatalf("UpdateMemberRole missing: want ErrMemberNotFound, got %v", err)
	}
	if err := ts.RemoveMember(ctx, u.ID, u2.ID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if _, err := ts.GetMembership(ctx, u.ID, u2.ID); err != ErrMemberNotFound {
		t.Fatalf("after remove: want ErrMemberNotFound, got %v", err)
	}
	if err := ts.RemoveMember(ctx, u.ID, u2.ID); err != ErrMemberNotFound {
		t.Fatalf("RemoveMember missing: want ErrMemberNotFound, got %v", err)
	}

	// ListTeamsForUser sees the team.
	teams, err := ts.ListTeamsForUser(ctx, u.ID)
	if err != nil {
		t.Fatalf("ListTeamsForUser: %v", err)
	}
	if len(teams) != 1 || teams[0].ID != u.ID {
		t.Fatalf("ListTeamsForUser: want [%s], got %+v", u.ID, teams)
	}

	// SetDefaultTeam persists onto the user.
	if err := ts.SetDefaultTeam(ctx, u.ID, u.ID); err != nil {
		t.Fatalf("SetDefaultTeam: %v", err)
	}
	back, err := st.UserByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if back.DefaultTeamID == nil || *back.DefaultTeamID != u.ID {
		t.Fatalf("default_team_id: want %s, got %v", u.ID, back.DefaultTeamID)
	}
	if err := ts.SetDefaultTeam(ctx, "ghost", "t"); err != ErrUserNotFound {
		t.Fatalf("SetDefaultTeam unknown user: want ErrUserNotFound, got %v", err)
	}

	// SetActiveTeam persists onto the session.
	sess := NewSessions(st, time.Hour)
	token, err := sess.Issue(ctx, u.ID)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	th := hashToken(token)
	if err := ts.SetActiveTeam(ctx, th, u.ID); err != nil {
		t.Fatalf("SetActiveTeam: %v", err)
	}
	s, err := st.SessionByTokenHash(ctx, th)
	if err != nil {
		t.Fatalf("SessionByTokenHash: %v", err)
	}
	if s.ActiveTeamID == nil || *s.ActiveTeamID != u.ID {
		t.Fatalf("active_team_id: want %s, got %v", u.ID, s.ActiveTeamID)
	}
	if err := ts.SetActiveTeam(ctx, "ghosthash", "t"); err != ErrSessionNotFound {
		t.Fatalf("SetActiveTeam unknown session: want ErrSessionNotFound, got %v", err)
	}

	// Run-failure notification settings. Default off/empty, a full round-trip, a
	// clear-back-to-empty, and ErrTeamNotFound on an unknown team, held identical
	// across the Memory and Postgres twins. MuteConnectorOffline rides along, and
	// its default false is what a team that never opens settings has: alerts on.
	if cfg, err := ts.GetNotificationSettings(ctx, u.ID); err != nil || cfg.NotifyOnFailure || cfg.NotifyEmail != "" || cfg.SlackWebhookURL != "" || cfg.MuteConnectorOffline {
		t.Fatalf("default notification settings: want off/empty, got %+v (err %v)", cfg, err)
	}
	if err := ts.SetNotificationSettings(ctx, u.ID, NotificationSettings{
		NotifyOnFailure: true, NotifyEmail: "ops@example.com", SlackWebhookURL: "https://hooks.slack/x",
		MuteConnectorOffline: true,
	}); err != nil {
		t.Fatalf("SetNotificationSettings: %v", err)
	}
	cfg, err := ts.GetNotificationSettings(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetNotificationSettings: %v", err)
	}
	if !cfg.NotifyOnFailure || cfg.NotifyEmail != "ops@example.com" || cfg.SlackWebhookURL != "https://hooks.slack/x" || !cfg.MuteConnectorOffline {
		t.Fatalf("notification settings round trip: %+v", cfg)
	}
	if err := ts.SetNotificationSettings(ctx, u.ID, NotificationSettings{NotifyOnFailure: false}); err != nil {
		t.Fatalf("SetNotificationSettings clear: %v", err)
	}
	if cfg, _ := ts.GetNotificationSettings(ctx, u.ID); cfg.NotifyOnFailure || cfg.NotifyEmail != "" || cfg.SlackWebhookURL != "" || cfg.MuteConnectorOffline {
		t.Fatalf("after clear: want off/empty, got %+v", cfg)
	}
	if _, err := ts.GetNotificationSettings(ctx, "ghost"); err != ErrTeamNotFound {
		t.Fatalf("GetNotificationSettings unknown: want ErrTeamNotFound, got %v", err)
	}
	if err := ts.SetNotificationSettings(ctx, "ghost", NotificationSettings{}); err != ErrTeamNotFound {
		t.Fatalf("SetNotificationSettings unknown: want ErrTeamNotFound, got %v", err)
	}
}
func TestMemoryTeamStoreCRUD(t *testing.T) {
	st := NewMemoryStore()
	teamStoreCRUD(t, st, st)
}

// createTeamCarriesTheMute holds both twins to the same insert. The Memory store
// keeps the whole struct so it always did; Postgres has to name the column, and
// dropping it there is invisible until a connector on a fresh team goes quiet.
func createTeamCarriesTheMute(t *testing.T, st Store, ts TeamStore) {
	t.Helper()
	ctx := context.Background()
	u := mkUser(t, st, "mute-"+time.Now().Format("150405.000000")+"@example.com")

	if err := ts.CreateTeam(ctx, Team{ID: u.ID, Name: "Muted", CreatedAt: time.Now(), MuteConnectorOffline: true}); err != nil {
		t.Fatalf("CreateTeam muted: %v", err)
	}
	if cfg, err := ts.GetNotificationSettings(ctx, u.ID); err != nil || !cfg.MuteConnectorOffline {
		t.Fatalf("mute dropped on insert: %+v (err %v)", cfg, err)
	}

	// The other side: a team literal that says nothing still alerts, as every caller but one does.
	u2 := mkUser(t, st, "unmuted-"+time.Now().Format("150405.000000")+"@example.com")
	if err := ts.CreateTeam(ctx, Team{ID: u2.ID, Name: "Plain", CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateTeam plain: %v", err)
	}
	if cfg, err := ts.GetNotificationSettings(ctx, u2.ID); err != nil || cfg.MuteConnectorOffline {
		t.Fatalf("a plain team came back muted: %+v (err %v)", cfg, err)
	}
}
func TestMemoryCreateTeamCarriesTheMute(t *testing.T) {
	st := NewMemoryStore()
	createTeamCarriesTheMute(t, st, st)
}

// dispatchScopingSwitch holds both stores to the same default: a team nobody has
// touched is not enforcing, because turning the check on has to be an explicit choice.
func dispatchScopingSwitch(t *testing.T, st Store, ts TeamStore) {
	t.Helper()
	ctx := context.Background()
	u := mkUser(t, st, "scoping-"+time.Now().Format("150405.000000")+"@example.com")
	if err := ts.CreateTeam(ctx, Team{ID: u.ID, Name: "Personal", CreatedAt: time.Now()}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}

	fresh, err := ts.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam: %v", err)
	}
	if fresh.DispatchScoping == DispatchScopingEnforce {
		t.Fatal("a brand new team came back enforcing; scoping must be opt-in")
	}

	if err := ts.SetDispatchScoping(ctx, u.ID, DispatchScopingEnforce); err != nil {
		t.Fatalf("SetDispatchScoping: %v", err)
	}
	on, err := ts.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam after enforce: %v", err)
	}
	if on.DispatchScoping != DispatchScopingEnforce {
		t.Fatalf("DispatchScoping = %q, want enforce", on.DispatchScoping)
	}

	// Turning it back off has to work, or a team that tries it is stuck.
	if err := ts.SetDispatchScoping(ctx, u.ID, DispatchScopingOff); err != nil {
		t.Fatalf("SetDispatchScoping off: %v", err)
	}
	off, err := ts.GetTeam(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetTeam after off: %v", err)
	}
	if off.DispatchScoping != DispatchScopingOff {
		t.Fatalf("DispatchScoping = %q, want off", off.DispatchScoping)
	}
	if err := ts.SetDispatchScoping(ctx, "ghost", DispatchScopingEnforce); err != ErrTeamNotFound {
		t.Fatalf("SetDispatchScoping unknown: want ErrTeamNotFound, got %v", err)
	}
}
func TestMemoryDispatchScopingSwitch(t *testing.T) {
	st := NewMemoryStore()
	dispatchScopingSwitch(t, st, st)
}

// backfillIdempotent verifies the seed creates one personal team per user and is
// a no-op on re-run.
func backfillIdempotent(t *testing.T, st Store, ts TeamStore) {
	t.Helper()
	ctx := context.Background()

	suffix := time.Now().Format("150405.000000")
	ua := mkUser(t, st, "bf-a-"+suffix+"@example.com")
	ub := mkUser(t, st, "bf-b-"+suffix+"@example.com")

	created, err := SeedTeams(ctx, ts)
	if err != nil {
		t.Fatalf("SeedTeams: %v", err)
	}
	if created < 2 {
		t.Fatalf("first backfill: created=%d, want >=2", created)
	}

	// Each user now owns a personal team with id == user.id, plus default_team_id.
	for _, u := range []User{ua, ub} {
		tm, err := ts.GetTeam(ctx, u.ID)
		if err != nil {
			t.Fatalf("GetTeam(%s): %v", u.ID, err)
		}
		if !tm.Personal {
			t.Fatalf("personal team %s: %+v", u.ID, tm)
		}
		mem, err := ts.GetMembership(ctx, u.ID, u.ID)
		if err != nil || mem.Role != RoleOwner {
			t.Fatalf("owner membership %s: mem=%+v err=%v", u.ID, mem, err)
		}
		back, _ := st.UserByID(ctx, u.ID)
		if back.DefaultTeamID == nil || *back.DefaultTeamID != u.ID {
			t.Fatalf("default_team_id %s: %v", u.ID, back.DefaultTeamID)
		}
	}

	// Re-running is a no-op: no new teams created.
	again, err := SeedTeams(ctx, ts)
	if err != nil {
		t.Fatalf("SeedTeams re-run: %v", err)
	}
	if again != 0 {
		t.Fatalf("second backfill: created=%d, want 0", again)
	}
}
func TestMemoryBackfillIdempotent(t *testing.T) {
	st := NewMemoryStore()
	backfillIdempotent(t, st, st)
}
