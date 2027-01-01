//go:build pg_integration

// Upgrade tests 1 and 2, the two that need a real Postgres. Every other
// pg_integration suite starts from an empty container, so fresh-install is covered
// many times over, so a column added NOT NULL against rows that already existed
// would be invisible to all of them. These
// migrate a dump of a populated database, with rows in it, and then read and write
// through the real store and auth code against rows that predate the migration.
package db_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/db"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/dagweave/dagweave/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestMigrateTheLiveSnapshot is upgrade test 1: migrate a snapshot of a populated database.
func TestMigrateTheLiveSnapshot(t *testing.T) {
	ctx := context.Background()
	srv := pgtest.Start(t)
	url := adoptedDatabase(t, srv, "adopted")

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("open a pool on the restored snapshot: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate the live snapshot to head: %v", err)
	}

	t.Run("every migration is recorded", func(t *testing.T) {
		rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var versions []int
		for rows.Next() {
			var v int
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			versions = append(versions, v)
		}
		if len(versions) < 2 || versions[0] != 1 || versions[1] != 2 {
			t.Fatalf("schema_migrations holds %v, want it to start 1, 2", versions)
		}
	})

	t.Run("0002 really dropped the column", func(t *testing.T) {
		var n int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM information_schema.columns
			 WHERE table_name = 'users' AND column_name = 'stripe_customer_id'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatal("users.stripe_customer_id survived 0002, so a non-idempotent migration did not run")
		}
	})

	// The only place 0072's backfill meets rows: every other suite migrates an empty users table.
	t.Run("0072 gave every GitHub account an identity row", func(t *testing.T) {
		var linked int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM users WHERE github_id IS NOT NULL`).Scan(&linked); err != nil {
			t.Fatal(err)
		}
		if linked == 0 {
			t.Skip("the snapshot holds no GitHub account, so a pass here would prove nothing")
		}
		var carried int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM user_identities i JOIN users u ON u.id = i.user_id
			 WHERE i.provider = 'github' AND i.provider_user_id = u.github_id`).Scan(&carried); err != nil {
			t.Fatal(err)
		}
		if carried != linked {
			t.Fatalf("%d accounts carry a github_id and %d of them have the identity row 0072 writes, "+
				"so that many people cannot sign in with GitHub any more", linked, carried)
		}
	})

	// 0073's check is the only thing standing between a mistyped domain and a company locked out of its own account.
	t.Run("0073 refuses enforcement on an unverified connection", func(t *testing.T) {
		var team string
		if err := pool.QueryRow(ctx, `SELECT id FROM teams LIMIT 1`).Scan(&team); err != nil {
			t.Fatalf("the snapshot holds no team, so there is nothing to hang a connection off: %v", err)
		}
		_, err := pool.Exec(ctx,
			`INSERT INTO sso_connections (team_id, hd_domain, enforced) VALUES ($1, 'acme.co.uk', true)`, team)
		if err == nil {
			t.Fatal("enforced went on with verified_at null, so a typo in the domain locks everybody out and nothing refuses it")
		}
		if !strings.Contains(err.Error(), "sso_enforced_needs_verified") {
			t.Fatalf("the insert failed for some other reason, so this proves nothing about the check: %v", err)
		}
		// The same row is fine once the round trip has happened.
		if _, err := pool.Exec(ctx,
			`INSERT INTO sso_connections (team_id, hd_domain, verified_at, enforced) VALUES ($1, 'acme.co.uk', now(), true)`, team); err != nil {
			t.Fatalf("a verified connection cannot be enforced either, so the check is too strict: %v", err)
		}
	})

	// trg-webhook is the shape 0021 targets: a signing key over the hash of the bearer secret it held first.
	t.Run("0021 took the bearer hash off a signed trigger", func(t *testing.T) {
		var hash, key string
		if err := pool.QueryRow(ctx,
			`SELECT secret_hash, signing_key FROM triggers WHERE id = 'trg-webhook'`).Scan(&hash, &key); err != nil {
			t.Fatal(err)
		}
		if key == "" {
			t.Fatal("trg-webhook came out unsigned, so 0021 had no row of this shape to act on")
		}
		if hash != "" {
			t.Fatalf("trg-webhook still holds secret_hash %q behind its signing key; the migration "+
				"left the credential the code stopped writing", hash)
		}
		// An unsigned trigger's hash is the one the receiver still reads.
		var other string
		if err := pool.QueryRow(ctx,
			`SELECT secret_hash FROM triggers WHERE id = 'trg-unsigned-webhook'`).Scan(&other); err != nil {
			t.Fatal(err)
		}
		if other != "seedhash-trg-unsigned-webhook" {
			t.Fatalf("an unsigned trigger's secret_hash came out %q; 0021 took a live bearer "+
				"credential off a trigger whose receiver still reads it", other)
		}
	})

	// 0057 only applies here because 0021 ran first: the snapshot arrives holding exactly the row it forbids.
	t.Run("0057 refuses a trigger holding both credentials", func(t *testing.T) {
		_, err := pool.Exec(ctx,
			`INSERT INTO triggers (id, owner_id, workflow_id, connector_id, namespace,
			   argo_instance_id, type, enabled, secret_hash, signing_key, created_at, updated_at)
			 VALUES ('trg-both', 'team-acme', 'wf-report', 'conn-prod', 'analytics',
			   'argo-prod', 'webhook', true, 'a-bearer-hash', 'an-hmac-key', now(), now())`)
		if err == nil {
			t.Fatal("the database took a trigger carrying a bearer hash behind a signing key; " +
				"the invariant is still only three ifs in api/triggers.go agreeing")
		}
		if !strings.Contains(err.Error(), "triggers_one_credential") {
			t.Fatalf("the insert failed for some other reason: %v", err)
		}

		// A bearer credential on its own is the ordinary unsigned webhook trigger.
		if _, err := pool.Exec(ctx,
			`INSERT INTO triggers (id, owner_id, workflow_id, connector_id, namespace,
			   argo_instance_id, type, enabled, secret_hash, created_at, updated_at)
			 VALUES ('trg-both', 'team-acme', 'wf-report', 'conn-prod', 'analytics',
			   'argo-prod', 'webhook', true, 'a-bearer-hash', now(), now())`); err != nil {
			t.Fatalf("an unsigned webhook trigger was refused: %v", err)
		}

		// The other way in: signing it without taking its bearer hash with it.
		_, err = pool.Exec(ctx,
			`UPDATE triggers SET signing_key = 'an-hmac-key' WHERE id = 'trg-both'`)
		if err == nil {
			t.Fatal("signing a trigger that still holds a bearer hash was accepted; that is the " +
				"edit a migration has to clean up after")
		}
		if !strings.Contains(err.Error(), "triggers_one_credential") {
			t.Fatalf("the update failed for some other reason: %v", err)
		}

		// Signing it the way the API does, both fields in one statement.
		if _, err := pool.Exec(ctx,
			`UPDATE triggers SET signing_key = 'an-hmac-key', secret_hash = '' WHERE id = 'trg-both'`); err != nil {
			t.Fatalf("the edit that swaps one credential for the other was refused: %v", err)
		}
	})

	t.Run("0023 forgot the installs it could not vouch for", func(t *testing.T) {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM installed_templates`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%d install records survived 0023; the snapshot's two were written before an apply ack was required, so any of them may name a template the cluster does not have", n)
		}
	})

	// user-alan is the shape 0055 exists for: a password account from before the flag, holding a false that flag reads as a refusal.
	t.Run("0055 confirmed the accounts nobody had ever asked", func(t *testing.T) {
		var hash string
		var verified bool
		if err := pool.QueryRow(ctx,
			`SELECT password_hash, email_verified FROM users WHERE id = 'user-alan'`).Scan(&hash, &verified); err != nil {
			t.Fatal(err)
		}
		if hash == "" {
			t.Fatal("user-alan came through with no password, so it is not the account EMAIL_VERIFICATION_ENABLED would refuse and this subtest proves nothing")
		}
		if !verified {
			t.Fatal("user-alan is still unverified after the migration: turning EMAIL_VERIFICATION_ENABLED on refuses this account's password login (an unverified account cannot log in by password), and resend is behind the session it just lost")
		}
		var left int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE NOT email_verified`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left != 0 {
			t.Fatalf("%d accounts in the snapshot are still unverified; every one of them loses its password login the day the flag goes on", left)
		}
	})

	// user-ada holds a backfilled team stamped 'free'; user-grace and user-alan are the shape with no team row at all.
	t.Run("0059 grandfathered the teams that predate enforcement", func(t *testing.T) {
		for _, id := range []string{"user-ada", "user-grace", "user-alan"} {
			var plan string
			var personal bool
			if err := pool.QueryRow(ctx,
				`SELECT plan, personal FROM teams WHERE id = $1`, id).Scan(&plan, &personal); err != nil {
				t.Fatalf("%s has no personal team after 0059, so the next boot mints one on 'free': %v", id, err)
			}
			if !personal {
				t.Fatalf("%s's team came out non-personal", id)
			}
			if plan != "legacy" {
				t.Fatalf("%s is on %q; on 'free' the flip caps it at 0 executions a month", id, plan)
			}
		}
		// team-acme chose its plan, so the migration must keep the plan it holds.
		var acme string
		if err := pool.QueryRow(ctx, `SELECT plan FROM teams WHERE id = 'team-acme'`).Scan(&acme); err != nil {
			t.Fatal(err)
		}
		if acme != "pro" {
			t.Fatalf("team-acme came out on %q; 0059 moves 'free' and nothing else", acme)
		}
		var free int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM teams WHERE plan = 'free'`).Scan(&free); err != nil {
			t.Fatal(err)
		}
		if free != 0 {
			t.Fatalf("%d teams in the snapshot are still on 'free'; every one of them stops dispatching the day the flag goes on", free)
		}
	})

	// src-warehouse arrives with both a config of hints and a secret_ref naming a Secret, the only shape 0060 and 0062 have to act on.
	t.Run("0060 and 0062 dropped the columns nobody read, and kept the row", func(t *testing.T) {
		for _, col := range []string{"config", "secret_ref"} {
			var n int
			if err := pool.QueryRow(ctx,
				`SELECT count(*) FROM information_schema.columns
				 WHERE table_name = 'sources' AND column_name = $1`, col).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("sources.%s survived; the connector resolves a source by an operator label and never reads this", col)
			}
		}
		var name, typ string
		if err := pool.QueryRow(ctx,
			`SELECT name, type FROM sources WHERE id = 'src-warehouse'`).Scan(&name, &typ); err != nil {
			t.Fatalf("src-warehouse did not survive the drops: %v", err)
		}
		if name != "warehouse" || typ != "postgres" {
			t.Fatalf("src-warehouse came out %q/%q; the drops took more than the columns with them", name, typ)
		}
	})

	// token-reader was minted when runs:read was the only way to a node's logs, and token-ci never held it.
	t.Run("0063 kept the log read a runs:read token already had", func(t *testing.T) {
		for id, want := range map[string][]string{
			"token-reader": {"runs:read", "workflows:read", "runs:logs"},
			"token-ci":     {"runs:write", "workflows:read"},
		} {
			var scopes []string
			if err := pool.QueryRow(ctx, `SELECT scopes FROM api_tokens WHERE id = $1`, id).Scan(&scopes); err != nil {
				t.Fatalf("%s: %v", id, err)
			}
			if !slices.Equal(scopes, want) {
				t.Fatalf("%s came out %v, want %v; a token that read logs yesterday and cannot today is a 403 "+
					"on a credential its holder cannot re-mint without a login", id, scopes, want)
			}
		}
	})

	t.Run("a second Migrate is a no-op", func(t *testing.T) {
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("re-running Migrate must find nothing pending, got: %v", err)
		}
	})

	// The rest is production code paths over rows the snapshot already had.
	st, err := store.NewPostgres(ctx, url)
	if err != nil {
		t.Fatalf("open the store against the migrated snapshot: %v", err)
	}
	defer st.Close()
	as, err := auth.NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatalf("open the auth store against the migrated snapshot: %v", err)
	}
	defer as.Close()

	t.Run("workflows that predate the migration read and write", func(t *testing.T) {
		ir, err := st.Get("wf-nightly-etl", "team-acme")
		if err != nil {
			t.Fatalf("read a seeded workflow: %v", err)
		}
		if !bytes.Contains(ir, []byte("busybox")) {
			t.Fatalf("the seeded IR came back as %s", ir)
		}
		// wf-example has no owner, so no team lists it.
		if got, err := st.List("team-acme"); err != nil || len(got) != 2 {
			t.Fatalf("List(team-acme) returned %d rows, %v; want 2", len(got), err)
		}
		edited := json.RawMessage(`{"nodes":[],"edges":[],"settings":{"namespace":"argo"}}`)
		if err := st.Update("wf-nightly-etl", "team-acme", edited, "Nightly ETL", "pipelines"); err != nil {
			t.Fatalf("update a seeded workflow: %v", err)
		}
	})

	t.Run("runs read back through the columns the migration added", func(t *testing.T) {
		r, err := st.GetRun("run-ok", "team-acme")
		if err != nil {
			t.Fatalf("read a seeded run: %v", err)
		}
		if r.Phase != "SUCCEEDED" {
			t.Fatalf("run-ok came back in phase %q", r.Phase)
		}
		// team_ids arrived NOT NULL DEFAULT '{}', so a pre-existing row must scan as empty, not NULL.
		if r.TeamIDs == nil || len(r.TeamIDs) != 0 {
			t.Fatalf("run-ok.team_ids scanned as %#v, want an empty slice", r.TeamIDs)
		}
		if r.DispatchedAt != nil {
			t.Fatalf("run-ok.dispatched_at should be NULL on a backfilled row, got %v", r.DispatchedAt)
		}
		runs, err := st.ListRuns("team-acme")
		if err != nil {
			t.Fatalf("list seeded runs: %v", err)
		}
		if len(runs) != 6 {
			t.Fatalf("ListRuns returned %d rows, want the 6 in the seed", len(runs))
		}
		if _, err := st.CreateRun(store.Run{ID: "run-after-migration", OwnerID: "team-acme", WorkflowID: "wf-report", Phase: "QUEUED"}); err != nil {
			t.Fatalf("write a run against the migrated table: %v", err)
		}
	})

	t.Run("auth rows that predate the migration read and write", func(t *testing.T) {
		u, err := as.UserByEmail(ctx, "ada@example.test")
		if err != nil {
			t.Fatalf("read a seeded user: %v", err)
		}
		if u.ID != "user-ada" || !u.EmailVerified {
			t.Fatalf("seeded user came back as %+v", u)
		}
		if _, err := as.GetTeam(ctx, "team-acme"); err != nil {
			t.Fatalf("read a seeded team: %v", err)
		}
		var plan string
		if err := pool.QueryRow(ctx, `SELECT plan FROM teams WHERE id = 'team-acme'`).Scan(&plan); err != nil || plan != "pro" {
			t.Fatalf("team-acme.plan came back as %q, %v", plan, err)
		}
		if err := as.CreateUser(ctx, auth.User{ID: "user-after", Email: "after@example.test", PasswordHash: "x", CreatedAt: time.Now()}); err != nil {
			t.Fatalf("write a user against the migrated table: %v", err)
		}
	})

	// 0004's table is new, so the seed carries the token the counters hang off, not the counters.
	t.Run("counters attach to a token that predates the migration", func(t *testing.T) {
		hour := auth.APIUsageBucketStart(time.Now())
		key := auth.APIUsageKey{TokenID: "token-ci", BucketStart: hour, Endpoint: "GET /api/v1/runs", Outcome: auth.APIUsageOK}
		if err := as.RecordAPIUsage(ctx, []auth.APIUsage{{APIUsageKey: key, Requests: 3}}); err != nil {
			t.Fatalf("record usage against token-ci: %v", err)
		}
		rows, err := as.APIUsageSince(ctx, "user-ada", hour)
		if err != nil {
			t.Fatalf("APIUsageSince: %v", err)
		}
		if len(rows) != 1 || rows[0].TokenID != "token-ci" || rows[0].Requests != 3 {
			t.Fatalf("APIUsageSince returned %+v, want the 3 requests charged to token-ci", rows)
		}
		// token-revoked belongs to somebody else, so the join must not hand it over.
		if other, _ := as.APIUsageSince(ctx, "user-grace", hour); len(other) != 0 {
			t.Fatalf("user-grace can see %+v", other)
		}
	})

	// 0005 put two columns on a users table with rows already in it.
	t.Run("the step-up counter works on a user that predates it", func(t *testing.T) {
		if n, err := as.FailedStepUps(ctx, "user-alan", time.Hour); err != nil || n != 0 {
			t.Fatalf("a backfilled row reads %d,%v; the DEFAULT 0 and the NULL timestamp must read as no failures", n, err)
		}
		for want := 1; want <= 3; want++ {
			if n, err := as.RecordFailedStepUp(ctx, "user-alan", time.Hour); err != nil || n != want {
				t.Fatalf("failure %d against the backfilled row recorded as %d,%v", want, n, err)
			}
		}
		if n, _ := as.FailedStepUps(ctx, "user-alan", time.Hour); n != 3 {
			t.Fatalf("user-alan reads %d failures, want 3", n)
		}
		if n, _ := as.FailedStepUps(ctx, "user-ada", time.Hour); n != 0 {
			t.Fatalf("user-ada picked up %d of user-alan's failures", n)
		}
		if n, _ := as.RecordFailedStepUp(ctx, "user-alan", time.Nanosecond); n != 1 {
			t.Fatalf("a failure past the window continued at %d, want a restart at 1", n)
		}
		if err := as.ClearFailedStepUps(ctx, "user-alan"); err != nil {
			t.Fatalf("ClearFailedStepUps: %v", err)
		}
		if n, _ := as.FailedStepUps(ctx, "user-alan", time.Hour); n != 0 {
			t.Fatalf("cleared account reads %d failures, want 0", n)
		}
		if _, err := as.RecordFailedStepUp(ctx, "user-nobody", time.Hour); err != auth.ErrUserNotFound {
			t.Fatalf("recording against a missing user = %v, want ErrUserNotFound", err)
		}
	})

	// The conditional charge stops incrementing once the account is at the cap.
	t.Run("the conditional charge stops at the cap", func(t *testing.T) {
		const max = 3
		for want := 1; want <= max; want++ {
			if n, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged || n != want {
				t.Fatalf("charge %d recorded as %d,%v,%v, want %d,true,nil", want, n, charged, err, want)
			}
		}
		for i := 0; i < 3; i++ {
			if n, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || charged || n != max {
				t.Fatalf("a charge at the cap recorded as %d,%v,%v, want %d,false,nil", n, charged, err, max)
			}
		}
		if n, _ := as.FailedStepUps(ctx, "user-ada", time.Hour); n != max {
			t.Fatalf("after refused charges the account reads %d, want %d", n, max)
		}
		if _, _, err := as.ChargeFailedStepUp(ctx, "user-nobody", time.Hour, max); err != auth.ErrUserNotFound {
			t.Fatalf("charging a missing user = %v, want ErrUserNotFound", err)
		}
	})

	t.Run("a capped row past its window charges as 1", func(t *testing.T) {
		const max = 3
		if err := as.ClearFailedStepUps(ctx, "user-ada"); err != nil {
			t.Fatalf("ClearFailedStepUps: %v", err)
		}
		for i := 0; i < max; i++ {
			if _, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged {
				t.Fatalf("setup charge %d recorded as %v,%v", i+1, charged, err)
			}
		}
		if n, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Nanosecond, max); err != nil || !charged || n != 1 {
			t.Fatalf("a capped row past its window charged as %d,%v,%v, want 1,true,nil", n, charged, err)
		}
	})

	t.Run("concurrent charges at cap-1 land exactly once", func(t *testing.T) {
		const max, racers = 3, 8
		if err := as.ClearFailedStepUps(ctx, "user-ada"); err != nil {
			t.Fatalf("ClearFailedStepUps: %v", err)
		}
		for i := 0; i < max-1; i++ {
			if _, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged {
				t.Fatalf("setup charge %d recorded as %v,%v", i+1, charged, err)
			}
		}
		type outcome struct {
			charged bool
			err     error
		}
		start := make(chan struct{})
		out := make(chan outcome, racers)
		for i := 0; i < racers; i++ {
			go func() {
				<-start
				_, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max)
				out <- outcome{charged, err}
			}()
		}
		close(start)
		landed := 0
		for i := 0; i < racers; i++ {
			o := <-out
			if o.err != nil {
				t.Fatalf("a racing charge failed: %v", o.err)
			}
			if o.charged {
				landed++
			}
		}
		if landed != 1 {
			t.Fatalf("%d of %d concurrent charges at cap-1 landed, want exactly 1", landed, racers)
		}
		if n, _ := as.FailedStepUps(ctx, "user-ada", time.Hour); n != max {
			t.Fatalf("after the race the account reads %d, want %d", n, max)
		}
	})

	t.Run("a refund hands back one charge and not a concurrent one", func(t *testing.T) {
		const max, before, during, owners = 100, 3, 12, 6
		if err := as.ClearFailedStepUps(ctx, "user-ada"); err != nil {
			t.Fatalf("ClearFailedStepUps: %v", err)
		}
		// Two refunds against one charge floor at zero, which the next charge reading 1 shows.
		if _, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged {
			t.Fatalf("setup charge recorded as %v,%v", charged, err)
		}
		for i := 0; i < 2; i++ {
			if err := as.RefundFailedStepUp(ctx, "user-ada"); err != nil {
				t.Fatalf("RefundFailedStepUp: %v", err)
			}
		}
		if n, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged || n != 1 {
			t.Fatalf("a charge after refunding past zero recorded %d,%v,%v, want 1,true,nil", n, charged, err)
		}
		for i := 1; i < before; i++ {
			if _, charged, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil || !charged {
				t.Fatalf("setup charge %d recorded as %v,%v", i+1, charged, err)
			}
		}
		start := make(chan struct{})
		errs := make(chan error, during+owners)
		for i := 0; i < during; i++ {
			go func() {
				<-start
				_, _, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max)
				errs <- err
			}()
		}
		for i := 0; i < owners; i++ {
			go func() {
				<-start
				if _, _, err := as.ChargeFailedStepUp(ctx, "user-ada", time.Hour, max); err != nil {
					errs <- err
					return
				}
				errs <- as.RefundFailedStepUp(ctx, "user-ada")
			}()
		}
		close(start)
		for i := 0; i < during+owners; i++ {
			if err := <-errs; err != nil {
				t.Fatalf("a racing charge or refund failed: %v", err)
			}
		}
		if n, _ := as.FailedStepUps(ctx, "user-ada", time.Hour); n != before+during {
			t.Fatalf("%d guesses and %d refunded successes left the account at %d, want %d", before+during, owners, n, before+during)
		}
	})

	// The four names were a Go rule only, so a row can be written around the code that holds it.
	t.Run("0075 refuses a role this system does not define", func(t *testing.T) {
		_, err := pool.Exec(ctx,
			`INSERT INTO team_members (team_id, user_id, role) VALUES ('user-ada', 'user-grace', 'member')`)
		if err == nil {
			t.Fatal("the database took the role that took every authorize() call down; validRole is still the only thing standing between a direct write and a 500")
		}
		if !strings.Contains(err.Error(), "team_members_role_is_a_role") {
			t.Fatalf("the insert failed for some other reason, so this proves nothing about the check: %v", err)
		}
		// The same row on one of the four goes in, so the check is not refusing every write.
		if _, err := pool.Exec(ctx,
			`INSERT INTO team_members (team_id, user_id, role) VALUES ('user-ada', 'user-grace', 'viewer')`); err != nil {
			t.Fatalf("a viewer was refused, so the check is too strict: %v", err)
		}
		if _, err := pool.Exec(ctx,
			`UPDATE team_members SET role = 'member' WHERE team_id = 'user-ada' AND user_id = 'user-grace'`); err == nil {
			t.Fatal("an existing member was moved to a role nobody defines; the check has to hold on the update path too, which is where SyncMembership writes")
		}
	})
}

// A team_members row with role 'member' (not one of the four names) on a CI
// account. 0075 repairs it by id, because a predicate
// wide enough to catch it would be a rule about roles nobody defined. What that
// account should hold is a fact about the account, which a WHERE clause cannot work out.
// The API cannot do this one: requireTeamManager reads the caller's own role, and
// 'member' holds no capability, so the account cannot PATCH itself out. An owner of
// that team can, and if one already has, the role predicate leaves their answer
// standing instead of overwriting it.
func TestMigrateRepairsTheRoleThatWasNotARole(t *testing.T) {
	const (
		team = "e40ed8655382d4a1afb69759df1bb0af"
		user = "298dc6accf280df17da47943cfae287b"
	)
	ctx := context.Background()
	srv := pgtest.Start(t)
	url := adoptedDatabase(t, srv, "repair")

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to the snapshot: %v", err)
	}
	if _, err := conn.Exec(ctx,
		`INSERT INTO users (id, email, password_hash, email_verified) VALUES ($1, 'test@dagweave.com', '', true)`, user); err != nil {
		t.Fatalf("put the CI account into the snapshot: %v", err)
	}
	if _, err := conn.Exec(ctx,
		`INSERT INTO teams (id, name, plan, personal) VALUES ($1, 'Dagweave', 'pro', false)`, team); err != nil {
		t.Fatalf("put the team into the snapshot: %v", err)
	}
	if _, err := conn.Exec(ctx,
		`INSERT INTO team_members (team_id, user_id, role) VALUES ($1, $2, 'member')`, team, user); err != nil {
		t.Fatalf("put the live box's row into the snapshot: %v", err)
	}
	_ = conn.Close(ctx)

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("the migration that exists to repair this row refused to apply over it: %v", err)
	}

	var role string
	if err := pool.QueryRow(ctx,
		`SELECT role FROM team_members WHERE team_id = $1 AND user_id = $2`, team, user).Scan(&role); err != nil {
		t.Fatalf("the row is gone; 0075 repairs a role, it does not remove a member: %v", err)
	}
	if role != "editor" {
		t.Fatalf("the CI account came out %q, and 0075 exists to make it editor: the least privilege that keeps it running workflows and triggers, and it has never managed members", role)
	}
}

// Every other row is someone's access with no record of how it got there, so the
// migration stops the boot and names it instead of picking one of the four. That is
// the same severity as a checksum that does not match: a crashloop with an obvious
// cause beats running on a database whose history nobody can vouch for.
func TestMigrateRefusesARoleNobodyDefined(t *testing.T) {
	ctx := context.Background()
	srv := pgtest.Start(t)
	url := adoptedDatabase(t, srv, "badrole")

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to the snapshot: %v", err)
	}
	tag, err := conn.Exec(ctx,
		`UPDATE team_members SET role = 'member' WHERE team_id = 'team-acme' AND user_id = 'user-grace'`)
	if err != nil {
		t.Fatalf("write the row 0075 has to find: %v", err)
	}
	if tag.RowsAffected() != 1 {
		t.Fatal("the seed no longer holds team-acme/user-grace, so nothing was made bad and this proves nothing")
	}
	_ = conn.Close(ctx)

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	err = db.Migrate(ctx, pool)
	if err == nil {
		t.Fatal("a database holding a role nobody defined migrated clean, so the audit is not running")
	}
	for _, want := range []string{"0075", "team-acme", "user-grace", "member"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must name %q, or the operator is left reading a constraint name: %v", want, err)
		}
	}
	// Nothing was applied, so the next boot after the repair starts from the same place.
	var n int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM schema_migrations WHERE version = 75`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("75 is recorded as applied after it raised; apply() writes the version in the migration's own transaction and that has to roll back with it")
	}
}

// TestGrandfatheringIsClosedAndSurvivesAReboot covers the two ways 0059 could be
// undone after it runs, neither of which the row assertions above would notice.
//
// The first is a later team picking the legacy plan up. Grandfathering applies only to
// the accounts that already existed, so the cutoff is a date the database keeps
// instead of a promise in the migration's comment: if the boot backfill wrote
// whatever the default plan setting said, that setting pointing at 'legacy' would
// give the widest plan to every signup with nothing recording it.
//
// The second is the reboot. SeedTeams runs on every start and BackfillPersonalTeams
// stamps a plan into every row it creates, so "the migration held" and "the migration
// held after a restart" are different claims and only the second one matters.
func TestGrandfatheringIsClosedAndSurvivesAReboot(t *testing.T) {
	ctx := context.Background()
	srv := pgtest.Start(t)
	url := adoptedDatabase(t, srv, "grandfathered")

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("open a pool on the restored snapshot: %v", err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate the live snapshot to head: %v", err)
	}

	t.Run("a team created after the cutover cannot be grandfathered", func(t *testing.T) {
		_, err := pool.Exec(ctx,
			`INSERT INTO teams (id, name, plan, personal, created_at)
			 VALUES ('team-new', 'New', 'legacy', false, now())`)
		if err == nil {
			t.Fatal("the database took a team created today onto the grandfathered tier; " +
				"every team created from now on could start on the widest tier we have")
		}
		if !strings.Contains(err.Error(), "teams_grandfathering_closed") {
			t.Fatalf("the insert failed for some other reason: %v", err)
		}

		// The plan a team created today actually starts on.
		if _, err := pool.Exec(ctx,
			`INSERT INTO teams (id, name, plan, personal, created_at)
			 VALUES ('team-new', 'New', 'free', false, now())`); err != nil {
			t.Fatalf("a new team on 'free' was refused: %v", err)
		}
		// Moving to another plan is an update, which the cutoff does not guard.
		if _, err := pool.Exec(ctx, `UPDATE teams SET plan = 'business' WHERE id = 'team-new'`); err != nil {
			t.Fatalf("a new team could not buy Business: %v", err)
		}
		// Coming back the other way is grandfathering, which closed.
		_, err = pool.Exec(ctx, `UPDATE teams SET plan = 'legacy' WHERE id = 'team-new'`)
		if err == nil {
			t.Fatal("a team created today was moved onto the grandfathered tier by an update; the cutoff only guards the insert")
		}
		if !strings.Contains(err.Error(), "teams_grandfathering_closed") {
			t.Fatalf("the update failed for some other reason: %v", err)
		}
	})

	as, err := auth.NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatalf("open the auth store against the migrated snapshot: %v", err)
	}
	defer as.Close()

	// The cohort 0059 could not have seen: users who sign up after it ran.
	if err := as.CreateUser(ctx, auth.User{
		ID: "user-after-cutover", Email: "after-cutover@example.test", PasswordHash: "x", CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("create a user the way signup does: %v", err)
	}

	t.Run("a reboot does not put anybody back on free", func(t *testing.T) {
		for boot := 1; boot <= 2; boot++ {
			if _, err := auth.SeedTeams(ctx, as); err != nil {
				t.Fatalf("boot %d: SeedTeams: %v", boot, err)
			}
		}
		for _, id := range []string{"user-ada", "user-grace", "user-alan"} {
			var plan string
			if err := pool.QueryRow(ctx, `SELECT plan FROM teams WHERE id = $1`, id).Scan(&plan); err != nil {
				t.Fatalf("read %s after the reboot: %v", id, err)
			}
			if plan != "legacy" {
				t.Fatalf("%s came back on %q after a restart; the boot backfill overwrote what the migration decided", id, plan)
			}
		}
		var acmePlan string
		if err := pool.QueryRow(ctx, `SELECT plan FROM teams WHERE id = 'team-acme'`).Scan(&acmePlan); err != nil || acmePlan != "pro" {
			t.Fatalf("team-acme came back as %q,%v after the reboot, want the pro it pays for", acmePlan, err)
		}

		// The new signup gets the plan it signed up for, not the one the migration assigned.
		var afterPlan string
		if err := pool.QueryRow(ctx, `SELECT plan FROM teams WHERE id = 'user-after-cutover'`).Scan(&afterPlan); err != nil {
			t.Fatalf("the boot backfill minted no team for a user who signed up after 0059: %v", err)
		}
		if afterPlan != "free" {
			t.Fatalf("a signup after the cutover landed on %q; grandfathering is meant to be closed", afterPlan)
		}
	})
}

// TestFreshAndAdoptedAgree is upgrade test 2: a fresh install and an adopted database end up with one schema.
func TestFreshAndAdoptedAgree(t *testing.T) {
	ctx := context.Background()
	srv := pgtest.Start(t)

	freshURL := srv.Database(t, "fresh")
	adoptedURL := adoptedDatabase(t, srv, "adopted")

	for _, url := range []string{freshURL, adoptedURL} {
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("open %s: %v", url, err)
		}
		if err := db.Migrate(ctx, pool); err != nil {
			pool.Close()
			t.Fatalf("migrate %s to head: %v", url, err)
		}
		pool.Close()
	}

	// Ordinal position is left out: a dropped column leaves a gap on the adopted side and says nothing about agreement.
	queries := map[string]string{
		"columns": `SELECT table_name || '.' || column_name || ' ' || data_type ||
		                   ' null=' || is_nullable || ' default=' || coalesce(column_default, '-')
		            FROM information_schema.columns WHERE table_schema = 'public' ORDER BY 1`,
		"indexes": `SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' ORDER BY 1`,
		"constraints": `SELECT conrelid::regclass || ' ' || conname || ' ' || pg_get_constraintdef(oid)
		                FROM pg_constraint WHERE connamespace = 'public'::regnamespace ORDER BY 1`,
		// tgenabled carries the ALWAYS in 0064, which is the half of that trigger a definition alone does not show.
		"triggers": `SELECT tgrelid::regclass || ' ' || tgname || ' enabled=' || tgenabled::text || ' ' || pg_get_triggerdef(oid)
		             FROM pg_trigger WHERE NOT tgisinternal ORDER BY 1`,
	}
	for what, q := range queries {
		fresh := readStrings(t, ctx, freshURL, q)
		adopted := readStrings(t, ctx, adoptedURL, q)
		if diff := diffLines(fresh, adopted); diff != "" {
			t.Errorf("the two paths disagree on %s (- fresh, + adopted):\n%s", what, diff)
		}
		if len(fresh) == 0 {
			t.Errorf("read no %s from either database, so this comparison proves nothing", what)
		}
	}
}

// adoptedDatabase creates a database, restores the live snapshot and the seed into it, and returns its URL.
func adoptedDatabase(t *testing.T, srv *pgtest.Server, name string) string {
	t.Helper()
	url := srv.Database(t, name)
	// A connection each: the dump sets search_path to '' for the rest of its session.
	runFile(t, url, "testdata/live-2026-08-06.schema.sql")
	runFile(t, url, "testdata/seed.sql")
	return url
}

func runFile(t *testing.T, url, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// \restrict and \unrestrict are psql meta-commands; the server has never heard of them.
	var kept []string
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.HasPrefix(line, `\`) {
			kept = append(kept, line)
		}
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to run %s: %v", path, err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, strings.Join(kept, "\n")); err != nil {
		t.Fatalf("run %s: %v", path, err)
	}
}

func readStrings(t *testing.T, ctx context.Context, url, query string) []string {
	t.Helper()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to %s: %v", url, err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, query)
	if err != nil {
		t.Fatalf("read the schema: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join(strings.Fields(s), " "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// diffLines reports what is in one list and not the other, and returns "" when they match.
func diffLines(fresh, adopted []string) string {
	in := func(list []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range list {
			m[s] = true
		}
		return m
	}
	freshSet, adoptedSet := in(fresh), in(adopted)
	var b strings.Builder
	for _, s := range fresh {
		if !adoptedSet[s] {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
	}
	for _, s := range adopted {
		if !freshSet[s] {
			fmt.Fprintf(&b, "  + %s\n", s)
		}
	}
	return b.String()
}
