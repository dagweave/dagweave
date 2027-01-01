//go:build pg_integration

// Package store integration test for the WorkflowTemplate store against a real
// Postgres.
//
// The rest of the store suite (memory_test.go, and postgres_test.go /
// template_postgres_test.go, which take their database from startPostgres below)
// proves the logic, but the memory registry stores raw bytes and never validates JSON.
// ResolveOrMint writes the catalog item's WorkflowTemplate, a YAML manifest applied to
// the cluster verbatim, into workflow_templates.body. YAML is not valid JSON, so a JSONB
// body column rejects it with
//
//	Save failed: ERROR: invalid input syntax for type json (SQLSTATE 22P02)
//
// and only a real Postgres shows that. body is TEXT.
//
// This test stands up a real Postgres (the version compose.yaml pins), opens
// the store so the embedded migrations are applied exactly
// as in production, and asserts the YAML-body round-trip succeeds. A sub-test recreates
// a JSONB body column on the (still empty) table and shows the same ResolveOrMint call
// fails with SQLSTATE 22P02, so the test fails on that schema.
//
// It requires a Postgres, so it is gated behind the pg_integration build tag and
// excluded from `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresTemplateStoreIntegration -v
package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/jackc/pgx/v5/pgconn"
)

// pgInvalidTextRepresentation is the SQLSTATE Postgres returns when a value can't
// be parsed as its column's type, which is what a JSONB column raises for a YAML manifest.
const pgInvalidTextRepresentation = "22P02"

// yamlManifest is a realistic WorkflowTemplate body: a multi-line YAML manifest,
// not JSON, the kind of value a JSONB column rejects with 22P02.
const yamlManifest = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: catalog-run-container
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: busybox:1.36
        command: [sh, -c]
        args: ["echo hello from the catalog"]
`

// startPostgres opens a Postgres store on an empty database (db.Migrate applied),
// registering teardown with t.Cleanup. Where that database comes from is
// internal/pgtest: an address in the environment, or a container of its own.
func startPostgres(t *testing.T) *Postgres {
	t.Helper()
	p, err := NewPostgres(context.Background(), pgtest.Fresh(t))
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

// TestPostgresTemplateStoreIntegration guards the 22P02 body-as-YAML case against a
// real Postgres: the manifest round-trips through the store, and the same write fails
// on a JSONB body column.
func TestPostgresTemplateStoreIntegration(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()

	// The migration must have left body as TEXT. If this is still jsonb, every YAML
	// save is broken.
	t.Run("body column is text", func(t *testing.T) {
		var dataType string
		err := p.pool.QueryRow(ctx,
			`SELECT data_type FROM information_schema.columns
			 WHERE table_name = 'workflow_templates' AND column_name = 'body'`).Scan(&dataType)
		if err != nil {
			t.Fatalf("read body column type: %v", err)
		}
		if dataType != "text" {
			t.Fatalf("workflow_templates.body is %q, want \"text\": YAML bodies would 22P02", dataType)
		}
	})

	// Teeth: recreate a JSONB body column on the still-empty table and prove the
	// production call (ResolveOrMint with a YAML body) fails with 22P02. That makes
	// the round-trip assertion below meaningful: swap TEXT back to JSONB and the test
	// fails. Runs first, while the table has no rows, so the USING cast has nothing
	// to reject; then it restores TEXT.
	t.Run("old JSONB schema rejects YAML (proves teeth)", func(t *testing.T) {
		if _, err := p.pool.Exec(ctx,
			`ALTER TABLE workflow_templates ALTER COLUMN body TYPE JSONB USING body::jsonb`); err != nil {
			t.Fatalf("simulate old JSONB schema: %v", err)
		}
		// Restore TEXT for the round-trip sub-tests regardless of outcome.
		defer func() {
			if _, err := p.pool.Exec(ctx,
				`ALTER TABLE workflow_templates ALTER COLUMN body TYPE TEXT`); err != nil {
				t.Fatalf("restore TEXT body: %v", err)
			}
		}()

		owner, _ := newID()
		_, _, err := p.ResolveOrMint(owner, "catalog-run-container", "teeth-hash",
			json.RawMessage(yamlManifest), nil)
		if err == nil {
			t.Fatal("ResolveOrMint accepted a YAML body into a JSONB column; regression guard is toothless")
		}
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != pgInvalidTextRepresentation {
			t.Fatalf("want SQLSTATE %s (invalid_text_representation), got %v", pgInvalidTextRepresentation, err)
		}
		t.Logf("confirmed the old JSONB schema rejects the YAML body with SQLSTATE %s", pgErr.Code)
	})

	// The regression itself: a YAML manifest with a nil input_schema must mint and
	// round-trip byte-for-byte through the TEXT body column.
	t.Run("YAML body with nil input_schema round-trips", func(t *testing.T) {
		owner, _ := newID()
		name, ver, err := p.ResolveOrMint(owner, "catalog-run-container", "hash-yaml",
			json.RawMessage(yamlManifest), nil)
		if err != nil {
			t.Fatalf("ResolveOrMint with YAML body: %v", err)
		}
		if name != "catalog-run-container-v1" || ver != 1 {
			t.Fatalf("mint: got %s v%d, want catalog-run-container-v1 v1", name, ver)
		}
		got, err := p.GetTemplate(owner, name)
		if err != nil {
			t.Fatalf("GetTemplate: %v", err)
		}
		if string(got) != yamlManifest {
			t.Fatalf("body did not round-trip:\n got: %q\nwant: %q", got, yamlManifest)
		}
	})

	// The second 22P02 class: an empty (non-nil) json.RawMessage
	// for input_schema must bind NULL, not "" (which a JSONB column rejects).
	t.Run("empty input_schema binds NULL", func(t *testing.T) {
		owner, _ := newID()
		name, _, err := p.ResolveOrMint(owner, "catalog-no-config", "hash-empty",
			json.RawMessage(yamlManifest), json.RawMessage(""))
		if err != nil {
			t.Fatalf("ResolveOrMint with empty input_schema: %v", err)
		}
		got, err := p.GetTemplate(owner, name)
		if err != nil {
			t.Fatalf("GetTemplate: %v", err)
		}
		if string(got) != yamlManifest {
			t.Fatalf("body did not round-trip with empty input_schema:\n got: %q\nwant: %q", got, yamlManifest)
		}
	})
}

// Examples seeded with an empty owner_id must not be listed or read by any team,
// nor may one team read another's rows.
func TestPostgresEmptyOwnerRowsAreNobodys(t *testing.T) {
	p := startPostgres(t)
	ctx := context.Background()

	if _, err := p.pool.Exec(ctx,
		`INSERT INTO workflows (id, name, folder, ir, owner_id) VALUES ($1, $2, '', $3, '')`,
		"seeded-example", "Seeded example", []byte(`{"x":1}`)); err != nil {
		t.Fatalf("seed global: %v", err)
	}
	a, err := p.Create([]byte(`{"a":1}`), "a's", "", "team-a")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	b, err := p.Create([]byte(`{"b":1}`), "b's", "", "team-b")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, _, err := p.ResolveOrMint(GlobalOwner, "shared", "h0", []byte(`{"t":0}`), nil); err != nil {
		t.Fatalf("ResolveOrMint global: %v", err)
	}
	if _, _, err := p.ResolveOrMint("team-b", "shared", "h1", []byte(`{"t":1}`), nil); err != nil {
		t.Fatalf("ResolveOrMint b: %v", err)
	}

	list := mustList(t, p, "team-a")
	if len(list) != 1 || list[0].ID != a {
		t.Fatalf("team-a List = %+v, want only %s", list, a)
	}
	for _, id := range []string{"seeded-example", b} {
		if _, err := p.Get(id, "team-a"); !errors.Is(err, ErrNotFound) {
			t.Errorf("team-a Get(%s): want ErrNotFound, got %v", id, err)
		}
	}
	if _, err := p.GetTemplate("team-a", "shared-v1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("team-a GetTemplate(shared-v1): want ErrNotFound, got %v", err)
	}
	if got, err := p.ListVersionsForBases("team-a", []string{"shared"}); err != nil || len(got) != 0 {
		t.Errorf("team-a ListVersionsForBases = %+v, %v; want none", got, err)
	}
	if l := mustList(t, p, GlobalOwner); len(l) != 1 || l[0].ID != "seeded-example" {
		t.Errorf("GlobalOwner List = %+v, want only seeded-example", l)
	}

	p.RequireOwner = true
	if _, err := p.Create([]byte(`{}`), "x", "", GlobalOwner); !errors.Is(err, ErrNoOwner) {
		t.Errorf("Create with auth on and no owner: want ErrNoOwner, got %v", err)
	}
	if _, err := p.CreateRun(Run{}); !errors.Is(err, ErrNoOwner) {
		t.Errorf("CreateRun with auth on and no owner: want ErrNoOwner, got %v", err)
	}
}

func TestPostgresListNamesAGenerateNameOnlyWorkflow(t *testing.T) {
	p := startPostgres(t)
	if _, err := p.Create([]byte(`{"name":"","generateName":"nightly-report-"}`), "", "", "team-a"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := p.Create([]byte(`{"name":"kept","generateName":"ignored-"}`), "kept", "", "team-a"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got := map[string]bool{}
	for _, s := range mustList(t, p, "team-a") {
		got[s.Name] = true
	}
	if !got["nightly-report"] || !got["kept"] || len(got) != 2 {
		t.Fatalf("List names = %v, want nightly-report and kept", got)
	}
}

func TestPostgresListReportsAFailedRead(t *testing.T) {
	p := startPostgres(t)
	exec := func(t *testing.T, sql string) {
		t.Helper()
		if _, err := p.pool.Exec(context.Background(), sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, name := range []string{"first", "second"} {
		if _, err := p.Create([]byte(`{}`), name, "", "team-a"); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	wantBoth := func(t *testing.T) {
		t.Helper()
		if list, err := p.List("team-a"); err != nil || len(list) != 2 {
			t.Fatalf("List = %+v, %v; want both workflows", list, err)
		}
	}
	wantError := func(t *testing.T) {
		t.Helper()
		if list, err := p.List("team-a"); err == nil || list != nil {
			t.Fatalf("List = %+v, %v; want no list and an error", list, err)
		}
	}
	wantBoth(t)
	if list, err := p.List("team-b"); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("List of a team with none = %#v, %v; want an empty list", list, err)
	}

	t.Run("scan", func(t *testing.T) {
		exec(t, `ALTER TABLE workflows ALTER COLUMN folder DROP NOT NULL`)
		exec(t, `UPDATE workflows SET folder = NULL WHERE name = 'second'`)
		wantError(t)
		exec(t, `UPDATE workflows SET folder = ''`)
		wantBoth(t)
	})
	// The query is accepted and fails while its rows are read.
	t.Run("iteration", func(t *testing.T) {
		exec(t, `ALTER TABLE workflows RENAME TO workflows_held`)
		exec(t, `CREATE VIEW workflows AS SELECT id, name, folder, ir, labels, owner_id,
			updated_at + (1 / (length(id) - length(id))) * interval '1 second' AS updated_at FROM workflows_held`)
		wantError(t)
		exec(t, `DROP VIEW workflows`)
		exec(t, `ALTER TABLE workflows_held RENAME TO workflows`)
		wantBoth(t)
	})
	t.Run("query", func(t *testing.T) {
		p.Close()
		wantError(t)
	})
}
