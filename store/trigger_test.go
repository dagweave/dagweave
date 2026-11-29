package store

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTriggerCreateGetListOwnerScoped(t *testing.T) {
	m := NewMemory()

	id, err := m.CreateTrigger(Trigger{
		OwnerID:     "alice",
		WorkflowID:  "wf-1",
		ConnectorID: "conn-1",
		Namespace:   "argo",
		Type:        TriggerTypeManual,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	if id == "" {
		t.Fatal("want allocated id")
	}

	tr, err := m.GetTrigger(id, "alice")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if tr.WorkflowID != "wf-1" || tr.Type != TriggerTypeManual || tr.CreatedAt.IsZero() || tr.UpdatedAt.IsZero() {
		t.Fatalf("unexpected trigger: %+v", tr)
	}

	// Owner scoping: bob cannot read alice's trigger.
	if _, err := m.GetTrigger(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner GetTrigger: want ErrNotFound, got %v", err)
	}

	// But the unscoped by-id lookup (webhook path) resolves it.
	if _, err := m.GetTriggerByID(id); err != nil {
		t.Fatalf("GetTriggerByID: %v", err)
	}

	m.CreateTrigger(Trigger{OwnerID: "alice", WorkflowID: "wf-2", Type: TriggerTypeManual})
	m.CreateTrigger(Trigger{OwnerID: "bob", WorkflowID: "wf-3", Type: TriggerTypeManual})

	list, _ := m.ListTriggers("alice")
	if len(list) != 2 {
		t.Fatalf("want 2 triggers for alice, got %d", len(list))
	}
	byWf, _ := m.ListTriggersByWorkflow("wf-1", "alice")
	if len(byWf) != 1 || byWf[0].ID != id {
		t.Fatalf("ListTriggersByWorkflow = %+v", byWf)
	}
	// A workflow list is owner-scoped: bob sees none of alice's wf-1 triggers.
	if bwf, _ := m.ListTriggersByWorkflow("wf-1", "bob"); len(bwf) != 0 {
		t.Fatalf("cross-owner workflow list = %+v, want empty", bwf)
	}
}

func TestTriggerUpdateAndDeleteOwnerScoped(t *testing.T) {
	m := NewMemory()
	next := time.Now().Add(time.Hour)
	id, _ := m.CreateTrigger(Trigger{
		OwnerID:    "alice",
		Type:       TriggerTypeCron,
		CronSpec:   "* * * * *",
		Enabled:    true,
		NextFireAt: &next,
		SecretHash: "",
	})

	// Cross-owner update is a no-op ErrNotFound.
	if err := m.UpdateTrigger(Trigger{ID: id, OwnerID: "bob", Namespace: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner UpdateTrigger: want ErrNotFound, got %v", err)
	}

	newNext := time.Now().Add(2 * time.Hour)
	err := m.UpdateTrigger(Trigger{
		ID:         id,
		OwnerID:    "alice",
		Enabled:    false,
		Namespace:  "prod",
		CronSpec:   "0 * * * *",
		NextFireAt: &newNext,
	})
	if err != nil {
		t.Fatalf("UpdateTrigger: %v", err)
	}
	tr, _ := m.GetTrigger(id, "alice")
	if tr.Enabled || tr.Namespace != "prod" || tr.CronSpec != "0 * * * *" || tr.NextFireAt == nil {
		t.Fatalf("update not applied: %+v", tr)
	}

	// Cross-owner delete refused, owner delete succeeds.
	if err := m.DeleteTrigger(id, "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner delete: want ErrNotFound, got %v", err)
	}
	if err := m.DeleteTrigger(id, "alice"); err != nil {
		t.Fatalf("DeleteTrigger: %v", err)
	}
	if _, err := m.GetTrigger(id, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("trigger not deleted: %v", err)
	}
}

// UpdateTrigger writes secret_hash as given, so signing a trigger can blank it.
// The signing key has the opposite rule.
func TestTriggerUpdateClearsTheSecretHashAndKeepsTheSigningKey(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateTrigger(Trigger{
		OwnerID: "alice", Type: TriggerTypeWebhook, Enabled: true,
		SecretHash: "hash-of-a-secret-somebody-holds", SigningKey: "the-hmac-key",
	})

	// What the API does when an edit signs the trigger: read, blank the hash, write.
	err := m.UpdateTrigger(Trigger{ID: id, OwnerID: "alice", Namespace: "prod", Enabled: true})
	if err != nil {
		t.Fatalf("UpdateTrigger: %v", err)
	}
	tr, _ := m.GetTrigger(id, "alice")
	if tr.SecretHash != "" {
		t.Fatalf("secret hash = %q after an update that supplied none, want empty; a store that "+
			"cannot be told to forget a bearer credential cannot retire one", tr.SecretHash)
	}
	if tr.SigningKey != "the-hmac-key" {
		t.Fatalf("signing key = %q, want it kept; an omitted field must not unsign a trigger", tr.SigningKey)
	}

	// Rotation still writes the value it is handed.
	tr.SecretHash = "hash-of-the-next-secret"
	if err := m.UpdateTrigger(tr); err != nil {
		t.Fatalf("UpdateTrigger (rotation): %v", err)
	}
	again, _ := m.GetTrigger(id, "alice")
	if again.SecretHash != "hash-of-the-next-secret" {
		t.Fatalf("rotated secret hash = %q, want the new one", again.SecretHash)
	}
}

func TestTriggerConfigRoundTrips(t *testing.T) {
	m := NewMemory()

	// A trigger with a generic config bag (SNS topic ARN) round-trips through the
	// store unchanged.
	id, err := m.CreateTrigger(Trigger{
		OwnerID: "alice",
		Type:    TriggerTypeSNS,
		Enabled: true,
		Config:  map[string]string{"topicArn": "arn:aws:sns:us-east-1:123456789012:t"},
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	tr, err := m.GetTrigger(id, "alice")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if tr.Type != TriggerTypeSNS {
		t.Fatalf("type = %q, want sns", tr.Type)
	}
	if tr.Config["topicArn"] != "arn:aws:sns:us-east-1:123456789012:t" {
		t.Fatalf("config not round-tripped: %+v", tr.Config)
	}

	// A trigger with no config keeps Config nil (the typed-only path).
	id2, _ := m.CreateTrigger(Trigger{OwnerID: "alice", Type: TriggerTypeManual, Enabled: true})
	tr2, _ := m.GetTrigger(id2, "alice")
	if tr2.Config != nil {
		t.Fatalf("want nil config for a manual trigger, got %+v", tr2.Config)
	}
}

// The path filter is a typed column rather than a key in Config, which is
// map[string]string and cannot hold a list of globs. An edit has to be able to
// change it, which is what UpdateTrigger could not do for Config at all.
func TestTriggerPathFilterRoundTripsAndIsEditable(t *testing.T) {
	m := NewMemory()

	id, err := m.CreateTrigger(Trigger{
		OwnerID: "alice", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: GitEventPush,
		GitPaths: GitPathFilter{Include: []string{"services/api/**"}, Exclude: []string{"docs/**"}},
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	tr, err := m.GetTrigger(id, "alice")
	if err != nil {
		t.Fatalf("GetTrigger: %v", err)
	}
	if len(tr.GitPaths.Include) != 1 || tr.GitPaths.Include[0] != "services/api/**" ||
		len(tr.GitPaths.Exclude) != 1 || tr.GitPaths.Exclude[0] != "docs/**" {
		t.Fatalf("filter not round-tripped: %+v", tr.GitPaths)
	}

	tr.GitPaths = GitPathFilter{Exclude: []string{"**.md"}}
	if err := m.UpdateTrigger(tr); err != nil {
		t.Fatalf("UpdateTrigger: %v", err)
	}
	again, _ := m.GetTrigger(id, "alice")
	if len(again.GitPaths.Include) != 0 || len(again.GitPaths.Exclude) != 1 || again.GitPaths.Exclude[0] != "**.md" {
		t.Fatalf("edit not applied: %+v", again.GitPaths)
	}

	tr.GitPaths = GitPathFilter{}
	if err := m.UpdateTrigger(tr); err != nil {
		t.Fatalf("UpdateTrigger clearing: %v", err)
	}
	cleared, _ := m.GetTrigger(id, "alice")
	if !cleared.GitPaths.Empty() {
		t.Fatalf("filter not cleared: %+v", cleared.GitPaths)
	}

	// Every trigger written before the column reads back as no filter at all.
	id2, _ := m.CreateTrigger(Trigger{OwnerID: "alice", Type: TriggerTypeManual, Enabled: true})
	tr2, _ := m.GetTrigger(id2, "alice")
	if !tr2.GitPaths.Empty() {
		t.Fatalf("want no filter on a manual trigger, got %+v", tr2.GitPaths)
	}
}

func TestGithubTriggersForMatchesRepoBranchEnabled(t *testing.T) {
	m := NewMemory()

	// A matching enabled github trigger.
	want, _ := m.CreateTrigger(Trigger{
		OwnerID: "alice", WorkflowID: "wf-1", ConnectorID: "conn-1", Namespace: "argo",
		Type: TriggerTypeGithub, Enabled: true, GitRepo: "acme/widget", GitBranch: "main",
	})
	// Same repo, different branch, must not match.
	m.CreateTrigger(Trigger{
		OwnerID: "alice", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "dev",
	})
	// Right repo+branch but disabled, must not match.
	m.CreateTrigger(Trigger{
		OwnerID: "alice", Type: TriggerTypeGithub, Enabled: false,
		GitRepo: "acme/widget", GitBranch: "main",
	})
	// A webhook trigger (wrong type), must not match.
	m.CreateTrigger(Trigger{
		OwnerID: "alice", Type: TriggerTypeWebhook, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main",
	})
	// Another owner's trigger on the same repo. It matches on content, and it must
	// still not come back: the delivery belongs to whoever claimed the installation.
	other, _ := m.CreateTrigger(Trigger{
		OwnerID: "bob", WorkflowID: "wf-2", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main",
	})

	// GitEvent is left empty on every trigger above: an empty event is treated as
	// push, so a push lookup matches them.
	got, err := m.GithubTriggersFor("acme/widget", "main", GitEventPush, "alice")
	if err != nil {
		t.Fatalf("GithubTriggersFor: %v", err)
	}
	if len(got) != 1 || got[0].ID != want {
		t.Fatalf("matched %+v, want only alice's %s; bob's %s is another tenant's", got, want, other)
	}

	// No trigger matches an unknown repo.
	if none, _ := m.GithubTriggersFor("acme/other", "main", GitEventPush, "alice"); len(none) != 0 {
		t.Fatalf("unknown repo = %+v, want empty", none)
	}
}

// TestGithubTriggersForEventMatching covers the git_event discriminator and the
// per-event branch semantics: a push, a pull_request (base-branch and any-branch),
// and a tag (branch-agnostic) trigger on the same repo fire only for their event.
func TestGithubTriggersForEventMatching(t *testing.T) {
	m := NewMemory()

	pushT, _ := m.CreateTrigger(Trigger{
		OwnerID: "a", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: GitEventPush,
	})
	prMainT, _ := m.CreateTrigger(Trigger{
		OwnerID: "a", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: GitEventPullRequest,
	})
	prAnyT, _ := m.CreateTrigger(Trigger{
		OwnerID: "a", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "", GitEvent: GitEventPullRequest,
	})
	tagT, _ := m.CreateTrigger(Trigger{
		OwnerID: "a", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "", GitEvent: GitEventTag,
	})

	ids := func(ts []Trigger) map[string]bool {
		out := map[string]bool{}
		for _, t := range ts {
			out[t.ID] = true
		}
		return out
	}

	// A push to main matches only the push trigger.
	push, _ := m.GithubTriggersFor("acme/widget", "main", GitEventPush, "a")
	if got := ids(push); len(got) != 1 || !got[pushT] {
		t.Fatalf("push match = %v, want just %s", got, pushT)
	}

	// A PR with base main matches both the base=main and the any-branch PR triggers.
	prMain, _ := m.GithubTriggersFor("acme/widget", "main", GitEventPullRequest, "a")
	if got := ids(prMain); len(got) != 2 || !got[prMainT] || !got[prAnyT] {
		t.Fatalf("PR base=main match = %v, want %s and %s", got, prMainT, prAnyT)
	}

	// A PR with base dev matches only the any-branch PR trigger.
	prDev, _ := m.GithubTriggersFor("acme/widget", "dev", GitEventPullRequest, "a")
	if got := ids(prDev); len(got) != 1 || !got[prAnyT] {
		t.Fatalf("PR base=dev match = %v, want just %s", got, prAnyT)
	}

	// A tag matches the tag trigger regardless of the (meaningless) branch arg.
	tag, _ := m.GithubTriggersFor("acme/widget", "v1.0.0", GitEventTag, "a")
	if got := ids(tag); len(got) != 1 || !got[tagT] {
		t.Fatalf("tag match = %v, want just %s", got, tagT)
	}

	// A push trigger on a glob takes Renovate's branches and leaves main to pushT.
	renovateT, _ := m.CreateTrigger(Trigger{
		OwnerID: "a", Type: TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "renovate/**",
	})
	ren, _ := m.GithubTriggersFor("acme/widget", "renovate/golang-1.x", GitEventPush, "a")
	if got := ids(ren); len(got) != 1 || !got[renovateT] {
		t.Fatalf("push to renovate/golang-1.x = %v, want just %s", got, renovateT)
	}
	push, _ = m.GithubTriggersFor("acme/widget", "main", GitEventPush, "a")
	if got := ids(push); len(got) != 1 || !got[pushT] {
		t.Fatalf("push to main with a glob beside it = %v, want just %s", got, pushT)
	}
}

// TestBranchGlobMatch pins the pattern language: path.Match, where * and ? stop at
// a slash, plus ** that crosses one. An exact branch is a pattern with no
// metacharacters, so it still matches only itself.
func TestBranchGlobMatch(t *testing.T) {
	for _, tc := range []struct {
		pattern, branch string
		want            bool
	}{
		{"main", "main", true},
		{"main", "main2", false},
		{"release/v1", "release/v1", true},
		{"renovate/**", "renovate/golang-1.x", true},
		{"renovate/**", "renovate/major/golang", true},
		{"renovate/**", "renovate/", true},
		{"renovate/**", "renovate", false},
		{"renovate/**", "main", false},
		{"renovate/**", "not-renovate/x", false},
		{"renovate/*", "renovate/golang-1.x", true},
		{"renovate/*", "renovate/major/golang", false},
		{"**", "anything/at/all", true},
		{"**/hotfix", "a/b/hotfix", true},
		{"**/hotfix", "a/b/hotfix2", false},
		{"feat/**/done", "feat/x/y/done", true},
		{"feat/**/done", "feat/done", false},
		{"v?", "v1", true},
		{"v[0-9]", "v7", true},
		{"v[0-9]", "vx", false},
		{"renovate/**", "renovate/ünïcode", true},
		{"a**b**c", "a" + strings.Repeat("b", 200) + "x", false},
	} {
		if got := BranchGlobMatch(tc.pattern, tc.branch); got != tc.want {
			t.Errorf("BranchGlobMatch(%q, %q) = %v, want %v", tc.pattern, tc.branch, got, tc.want)
		}
		if got := gitBranchMatches(GitEventPush, tc.pattern, tc.branch); got != tc.want {
			t.Errorf("gitBranchMatches(push, %q, %q) = %v, want %v", tc.pattern, tc.branch, got, tc.want)
		}
	}
}

// TestValidBranchGlobRefusesWhatCouldNeverMatch keeps a typo from becoming a
// trigger that is silently dead.
func TestValidBranchGlobRefusesWhatCouldNeverMatch(t *testing.T) {
	for _, ok := range []string{"main", "renovate/**", "renovate/*", "v[0-9]", "**/x"} {
		if err := ValidBranchGlob(ok); err != nil {
			t.Errorf("ValidBranchGlob(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"v[0-9", "renovate/**/[", `trailing\`} {
		if err := ValidBranchGlob(bad); err == nil {
			t.Errorf("ValidBranchGlob(%q) = nil, want an error", bad)
		}
	}
}

func TestDueCronTriggersFilter(t *testing.T) {
	m := NewMemory()
	now := time.Now()
	past := now.Add(-time.Minute)
	future := now.Add(time.Minute)

	dueID, _ := m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeCron, Enabled: true, CronSpec: "* * * * *", NextFireAt: &past})
	// Not due yet (future).
	m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeCron, Enabled: true, CronSpec: "* * * * *", NextFireAt: &future})
	// Disabled cron with a past next: excluded.
	m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeCron, Enabled: false, CronSpec: "* * * * *", NextFireAt: &past})
	// Webhook with a past next: excluded (not a cron).
	m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeWebhook, Enabled: true, NextFireAt: &past})
	// Cron with no next set: excluded.
	m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeCron, Enabled: true, CronSpec: "* * * * *"})

	due, err := m.DueCronTriggers(now)
	if err != nil {
		t.Fatalf("DueCronTriggers: %v", err)
	}
	if len(due) != 1 || due[0].ID != dueID {
		t.Fatalf("DueCronTriggers = %+v, want just the due enabled cron", due)
	}
}

func TestClaimCronFireTwoClaimsOneWins(t *testing.T) {
	m := NewMemory()
	expected := time.Now().Truncate(time.Second)
	id, _ := m.CreateTrigger(Trigger{OwnerID: "a", Type: TriggerTypeCron, Enabled: true, CronSpec: "* * * * *", NextFireAt: &expected})

	newNext := expected.Add(time.Minute)
	firedAt := expected.Add(time.Second)

	// Two claimants race the same window; exactly one wins the CAS.
	var wins int32
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won, err := m.ClaimCronFire(id, expected, newNext, firedAt)
			if err != nil {
				t.Errorf("ClaimCronFire: %v", err)
				return
			}
			if won {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("want exactly one winning claim, got %d", wins)
	}

	// The winner advanced NextFireAt and recorded LastFiredAt, so a stale
	// re-claim on the old expected value now loses.
	tr, _ := m.GetTrigger(id, "a")
	if tr.NextFireAt == nil || !tr.NextFireAt.Equal(newNext) {
		t.Fatalf("NextFireAt not advanced: %+v", tr.NextFireAt)
	}
	if tr.LastFiredAt == nil || !tr.LastFiredAt.Equal(firedAt) {
		t.Fatalf("LastFiredAt not recorded: %+v", tr.LastFiredAt)
	}
	won, _ := m.ClaimCronFire(id, expected, newNext, firedAt)
	if won {
		t.Fatal("stale re-claim on the old expectedNext should lose")
	}
}

func TestRecordTriggerFireSetsAndClearsLastError(t *testing.T) {
	m := NewMemory()
	id, _ := m.CreateTrigger(Trigger{
		OwnerID: "alice", WorkflowID: "wf-1", ConnectorID: "conn-1",
		Namespace: "argo", Type: TriggerTypeWebhook, Enabled: true,
	})

	// A failed fire records both the attempt time and the error.
	t1 := time.Now().Truncate(time.Second)
	if err := m.RecordTriggerFire(id, t1, "connector offline"); err != nil {
		t.Fatalf("RecordTriggerFire (error): %v", err)
	}
	tr, _ := m.GetTrigger(id, "alice")
	if tr.LastFiredAt == nil || !tr.LastFiredAt.Equal(t1) {
		t.Fatalf("LastFiredAt = %v, want %v", tr.LastFiredAt, t1)
	}
	if tr.LastError != "connector offline" {
		t.Fatalf("LastError = %q, want %q", tr.LastError, "connector offline")
	}

	// A later clean fire advances the time and clears the error.
	t2 := t1.Add(time.Minute)
	if err := m.RecordTriggerFire(id, t2, ""); err != nil {
		t.Fatalf("RecordTriggerFire (clean): %v", err)
	}
	tr, _ = m.GetTrigger(id, "alice")
	if tr.LastFiredAt == nil || !tr.LastFiredAt.Equal(t2) {
		t.Fatalf("LastFiredAt = %v, want %v", tr.LastFiredAt, t2)
	}
	if tr.LastError != "" {
		t.Fatalf("LastError = %q, want cleared", tr.LastError)
	}

	// An unknown trigger is ErrNotFound (best-effort caller ignores it).
	if err := m.RecordTriggerFire("nope", t2, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RecordTriggerFire unknown: want ErrNotFound, got %v", err)
	}
}

func TestStuckPendingRunsFiltersByPhaseAndAge(t *testing.T) {
	m := NewMemory()
	old := time.Now().Add(-time.Hour)
	fresh := time.Now()
	// Stuck: PENDING and old.
	stuckID, _ := m.CreateRun(Run{OwnerID: "a", ConnectorID: "c", CommandID: "cmd-1", Phase: "PENDING", CreatedAt: old})
	// Not stuck: PENDING but recent.
	m.CreateRun(Run{OwnerID: "a", ConnectorID: "c", CommandID: "cmd-2", Phase: "PENDING", CreatedAt: fresh})
	// Not stuck: old but RUNNING (already acked).
	m.CreateRun(Run{OwnerID: "a", ConnectorID: "c", CommandID: "cmd-3", Phase: "RUNNING", CreatedAt: old})
	// Not stuck: old but already terminal.
	m.CreateRun(Run{OwnerID: "a", ConnectorID: "c", CommandID: "cmd-4", Phase: "FAILED", CreatedAt: old})

	got, err := m.StuckPendingRuns(time.Now().Add(-15 * time.Minute))
	if err != nil {
		t.Fatalf("StuckPendingRuns: %v", err)
	}
	if len(got) != 1 || got[0].ID != stuckID {
		t.Fatalf("StuckPendingRuns = %+v, want only the old PENDING run %s", got, stuckID)
	}
}
