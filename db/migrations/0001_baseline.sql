-- The schema as it stood when versioning started: store/schema.sql followed by
-- auth/schema.sql, concatenated verbatim, both files deleted in the same commit.
-- Adopting the database on 192.168.101.10 is just running this against it: every
-- statement below has replayed on every boot since July, so it finds most of its
-- work already done. See docs/adr/0009-database-migrations.md section 4.
-- This is the LAST migration allowed to contain IF NOT EXISTS. Everything after
-- it states what it does and fails if the database is not where it claims to be.
-- Schema for the Postgres-backed workflow store. Mirrors what Memory holds:
-- an id, a display name, and the graph IR JSON. Applied idempotently on Open.
CREATE TABLE IF NOT EXISTS workflows (
    id       TEXT  PRIMARY KEY,
    name     TEXT  NOT NULL,
    folder   TEXT  NOT NULL DEFAULT '',
    ir       JSONB NOT NULL,
    owner_id TEXT  NOT NULL DEFAULT ''
);

-- Migrate pre-ownership databases. owner_id '' is the global/shared owner, so
-- existing rows stay visible to everyone.
ALTER TABLE workflows ADD COLUMN IF NOT EXISTS owner_id TEXT NOT NULL DEFAULT '';

-- Migrate pre-folder databases. '' is the unfoldered default.
ALTER TABLE workflows ADD COLUMN IF NOT EXISTS folder TEXT NOT NULL DEFAULT '';

-- Labels are free-form workspace tags a user attaches to a workflow for
-- filtering (workflows-gui-452). Stored as a text array; '{}' is the default
-- (no labels). The namespace facet is not stored — it is derived from the IR's
-- settings.namespace at list time (see List), so no column is needed for it.
ALTER TABLE workflows ADD COLUMN IF NOT EXISTS labels TEXT[] NOT NULL DEFAULT '{}';

-- Owner-scoped list is the hot read: `WHERE owner_id = $1 OR owner_id = ''
-- ORDER BY id` (see Postgres.List), which also backs opt-in ?limit/?offset
-- pagination (perf item 12). This composite lets each owner range be scanned in
-- id order rather than a full-table sort. id order (not name) because List sorts
-- by id in both backends; there is no created_at column on workflows.
CREATE INDEX IF NOT EXISTS idx_workflows_owner ON workflows (owner_id, id);

-- WorkflowTemplate registry (WFT Phase B). Each row is one vetted-or-minted
-- version of a reusable child template. `base` is the content-hash-free family
-- name (e.g. run-container); `version` counts up per (owner_id, base) starting
-- at 1; `name` is base-vN. `content_hash` is the sha256 of the canonical child
-- body with metadata.name blanked, so identical bodies dedup within an owner+base.
-- The two UNIQUE constraints back the ResolveOrMint choke point: (owner_id,name)
-- guards the minted name, (owner_id,base,content_hash) is the dedup key that
-- makes re-minting the same body a no-op (and turns a race into a re-read).
CREATE TABLE IF NOT EXISTS workflow_templates (
    id           TEXT        PRIMARY KEY,
    base         TEXT        NOT NULL,
    version      INT         NOT NULL,
    name         TEXT        NOT NULL,
    content_hash TEXT        NOT NULL,
    -- body is a WorkflowTemplate MANIFEST (YAML), applied to the cluster verbatim as
    -- ManifestYaml. It must be TEXT: YAML is not valid JSON, so a JSONB column rejects
    -- it with SQLSTATE 22P02 on Postgres (the in-memory test store never validates).
    body         TEXT        NOT NULL,
    input_schema JSONB,
    vetted       BOOLEAN     NOT NULL DEFAULT false,
    published    BOOLEAN     NOT NULL DEFAULT false,
    owner_id     TEXT        NOT NULL DEFAULT '',
    visibility   TEXT        NOT NULL DEFAULT 'private',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, name),
    UNIQUE (owner_id, base, content_hash)
);

-- Sharing scope of a published WFT (workflows-gui-2to.8). 'private' (the default,
-- today's owner-only behaviour) vs 'team' (other members of the owning team may
-- reference it). Only widens reads when TEAMS_ENABLED gates the shared lookups.
-- No DDL narrows 'marketplace' to the publishing team: see store.VisibilityMarketplace.
ALTER TABLE workflow_templates ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'private';

-- Distinct 'published' flag (workflows-gui-4ga.6). Publish/install previously
-- reused 'vetted' as the "referenceable in My Templates" marker, conflating author
-- intent with dagweave curation + GC-protection. 'published' now carries author
-- intent (set on publish/install, toggled by unpublish); 'vetted' reverts to
-- curation/GC. Backfill: existing author-published rows (vetted, non-global owner)
-- become published so the picker doesn't regress; global/catalog rows stay
-- published=false (they stay referenceable via 'vetted'). Runs only once — after
-- it, published and vetted diverge and this WHERE no longer matches new rows
-- (a re-run is a harmless no-op since publish already sets published=true).
ALTER TABLE workflow_templates ADD COLUMN IF NOT EXISTS published BOOLEAN NOT NULL DEFAULT false;
UPDATE workflow_templates SET published = true WHERE vetted = true AND owner_id <> '' AND published = false;

-- Migrate an existing JSONB body column to TEXT. It was mistakenly JSONB, which
-- rejects the WorkflowTemplate YAML manifest with 22P02; a fresh install already
-- gets TEXT above. jsonb->text is an implicit cast, so no USING clause is needed.
DO $$ BEGIN
  IF (SELECT data_type FROM information_schema.columns
      WHERE table_name = 'workflow_templates' AND column_name = 'body') = 'jsonb' THEN
    ALTER TABLE workflow_templates ALTER COLUMN body TYPE TEXT;
  END IF;
END $$;

-- Version lookup: max(version) per (owner_id, base) drives the next mint, and
-- ListVersions reads a base's history in order.
CREATE INDEX IF NOT EXISTS idx_workflow_templates_base_version
    ON workflow_templates (owner_id, base, version);

-- Reverse index: which WFT names a workflow references. Replaced wholesale by
-- RecordRefs, read by UsedBy to answer "what uses this template".
CREATE TABLE IF NOT EXISTS workflow_template_refs (
    workflow_id TEXT NOT NULL,
    wft_name    TEXT NOT NULL,
    owner_id    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (workflow_id, wft_name)
);

CREATE INDEX IF NOT EXISTS idx_workflow_template_refs_wft
    ON workflow_template_refs (owner_id, wft_name);

-- Installed-templates tracking (catalog deploy path, workflows-gui-1bh.1). The
-- source of truth for which WFT@version (wft_name + content_hash) has been applied
-- to which cluster target (owner + argo_instance_id + namespace). Unlike
-- workflow_template_refs (which workflows reference a name), this records what is
-- physically resident on a cluster, so dispatchRun can apply a referenced backing
-- WFT exactly once before submitting a run that references it. The full key is the
-- idempotency guard: a matching row means the apply can be skipped.
CREATE TABLE IF NOT EXISTS installed_templates (
    owner_id         TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    namespace        TEXT        NOT NULL DEFAULT '',
    wft_name         TEXT        NOT NULL,
    content_hash     TEXT        NOT NULL,
    cluster_scoped   BOOLEAN     NOT NULL DEFAULT false,
    installed_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, argo_instance_id, namespace, wft_name, content_hash, cluster_scoped)
);

-- A ClusterWorkflowTemplate install has no namespace, so namespace is '' for one
-- and says nothing about where the object lives. Namespace therefore cannot tell
-- the two kinds apart by itself: without this column, a cluster-scoped install and
-- a namespaced one sharing a name and content hash are the same row, and either
-- answers the other's idempotency check. Scope is in the key instead of hidden in
-- a reserved namespace string because '' is already this column's default — any
-- caller that just forgot a namespace would land in the cluster-scoped keyspace by
-- accident. Every existing row is namespaced, which is what the default gives them.
ALTER TABLE installed_templates ADD COLUMN IF NOT EXISTS cluster_scoped BOOLEAN NOT NULL DEFAULT false;
DO $$ BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM information_schema.key_column_usage
    WHERE table_name = 'installed_templates' AND column_name = 'cluster_scoped'
      AND constraint_name = 'installed_templates_pkey'
  ) THEN
    ALTER TABLE installed_templates DROP CONSTRAINT IF EXISTS installed_templates_pkey;
    ALTER TABLE installed_templates ADD PRIMARY KEY
      (owner_id, argo_instance_id, namespace, wft_name, content_hash, cluster_scoped);
  END IF;
END $$;

-- Connector registrations. One row per in-cluster connector a customer enrolls.
-- The enrollment token is never stored — only its SHA-256 hex hash — and the
-- hash and public_key are never surfaced over the REST API. `enrolled` flips true
-- on first successful enrollment, which also binds `public_key` (first key wins).
-- Connectors are strictly per-owner: reads scope on owner_id with no global
-- fallback. The by-hash and by-id lookups (enrollment, bearer auth) are unscoped.
CREATE TABLE IF NOT EXISTS connectors (
    id                    TEXT        PRIMARY KEY,
    owner_id              TEXT        NOT NULL DEFAULT '',
    name                  TEXT        NOT NULL,
    enrollment_token_hash TEXT        NOT NULL,
    enrolled              BOOLEAN     NOT NULL DEFAULT false,
    public_key            BYTEA,
    connector_version     TEXT        NOT NULL DEFAULT '',
    cluster_id            TEXT        NOT NULL DEFAULT '',
    served_instances      JSONB       NOT NULL DEFAULT '[]',
    status                TEXT        NOT NULL DEFAULT 'pending',
    created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at          TIMESTAMPTZ,
    enrolled_at           TIMESTAMPTZ,
    enrollment_expires_at TIMESTAMPTZ
);

-- Backfill dates pre-expiry pending tokens from row birth; it matches legacy rows only, since CreateConnector always writes an expiry.
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS enrollment_expires_at TIMESTAMPTZ;
UPDATE connectors SET enrollment_expires_at = created_at + interval '24 hours'
    WHERE enrollment_expires_at IS NULL AND enrolled = false;

-- The operator's permission menu as this connector reports it. Ids and labels
-- only; the PolicyRules stay in the cluster. '[]' is a default install, where
-- run identity is off; docs/adr/0001-enterprise-rbac.md section 5.
ALTER TABLE connectors ADD COLUMN IF NOT EXISTS run_identity_templates JSONB NOT NULL DEFAULT '[]';

-- Enrollment lookup by token hash (unscoped: the caller presents the token).
CREATE INDEX IF NOT EXISTS idx_connectors_token_hash
    ON connectors (enrollment_token_hash);

-- Binding is what turns a public key into an identity, so a key that is already an identity must not become a second one; a database that already holds duplicates keeps them and still starts.
DO $$ BEGIN
    CREATE UNIQUE INDEX IF NOT EXISTS idx_connectors_public_key
        ON connectors (public_key) WHERE public_key IS NOT NULL;
EXCEPTION WHEN unique_violation THEN
    RAISE WARNING 'connectors.public_key holds duplicates; skipped idx_connectors_public_key';
END $$;

-- Registered data sources (workflows-gui-11j.3, docs/connector-data-source-design.md
-- §3). A source is a readable DB/bucket the owning connector may enumerate on an
-- author's behalf. Owner-scoped exactly like connectors (no global fallback) and
-- bound to the one connector that serves its cluster.
--
-- SECURITY INVARIANT (Option A): secret_ref is a k8s Secret NAME the connector
-- resolves inside the customer cluster — a REFERENCE, never the credential
-- material — and config holds only NON-SECRET connection hints (host/db/table
-- allowlist for postgres; bucket/prefix/region for s3). No password/key column
-- exists by design; the credential never crosses the perimeter into dagweave.
CREATE TABLE IF NOT EXISTS sources (
    id           TEXT        PRIMARY KEY,
    owner_id     TEXT        NOT NULL DEFAULT '',
    connector_id TEXT        NOT NULL DEFAULT '',
    name         TEXT        NOT NULL,
    type         TEXT        NOT NULL,
    secret_ref   TEXT        NOT NULL DEFAULT '',
    config       JSONB       NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Dispatched runs. One row per workflow execution dagweave hands a connector to
-- drive against an Argo instance. dagweave assigns id/command_id at dispatch; the
-- connector fills in the argo_* identity and status columns as the run progresses
-- (D1b). Owner-scoped like connectors.
CREATE TABLE IF NOT EXISTS runs (
    id               TEXT        PRIMARY KEY,
    owner_id         TEXT        NOT NULL DEFAULT '',
    connector_id     TEXT        NOT NULL DEFAULT '',
    workflow_id      TEXT        NOT NULL DEFAULT '',
    trigger_id       TEXT        NOT NULL DEFAULT '',
    command_id       TEXT        NOT NULL DEFAULT '',
    argo_namespace   TEXT        NOT NULL DEFAULT '',
    argo_name        TEXT        NOT NULL DEFAULT '',
    argo_uid         TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    phase            TEXT        NOT NULL DEFAULT '',
    message          TEXT        NOT NULL DEFAULT '',
    progress         TEXT        NOT NULL DEFAULT '',
    nodes            JSONB,
    artifacts        JSONB,
    logs             JSONB,
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Migrate pre-trigger databases. '' is the ad-hoc (no trigger) default.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS trigger_id TEXT NOT NULL DEFAULT '';

-- Execution-UX columns (workflows-gui-njv.1). source is how the run was fired
-- (manual/cron/webhook/api); actor_id is the user id for a manual run and '' for
-- automated sources (the trigger identity lives in trigger_id). resources holds
-- per-node requested-vs-actual samples the connector will fill (njv.5). The two
-- root_cause_* columns denormalise the first failed node so a failed run renders
-- in the history list with no per-run drill-in.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS actor_id TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS resources JSONB;
ALTER TABLE runs ADD COLUMN IF NOT EXISTS root_cause_node TEXT NOT NULL DEFAULT '';
ALTER TABLE runs ADD COLUMN IF NOT EXISTS root_cause_message TEXT NOT NULL DEFAULT '';

-- Re-run support (workflows-gui-878.4): the runtime parameters a run was
-- dispatched with, persisted so a re-run reproduces it with the same params.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS params JSONB;

-- The exact manifest bytes dispatchRun handed the connector, kept so a past run
-- can be compared against a later one (run diff). It is the submitted YAML
-- verbatim, after every rewrite dagweave applies (generateName, pod labels,
-- runtime parameters, run identity) — NOT a re-render of workflows.ir, which is
-- overwritten in place and so no longer describes the run it produced. '' means
-- a run dispatched before this column existed, which the diff reports as
-- uncomparable rather than as unchanged. Plain text, not compressed: the median
-- compiled manifest is under a kilobyte and Postgres TOASTs the tail itself.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS manifest TEXT NOT NULL DEFAULT '';

-- The content hash of the workflow IR a run was compiled from, written in the
-- same UPDATE as the manifest. The manifest carries each run's own generated
-- name, pod labels, parameters and service account, so two runs of an untouched
-- workflow never match byte for byte; this does, which is what lets the diff say
-- the definition itself was edited between two runs. '' is a run dispatched
-- before the column existed and the diff reports it as uncomparable. Deliberately
-- not backfilled from workflows.ir: that IR has been overwritten since, so
-- stamping it on a past run would assert something nobody can check.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS ir_hash TEXT NOT NULL DEFAULT '';

-- First-class test marker (workflows-gui-11j.2): a "test with sample data" run
-- executes for real but is EXEMPT from the execution quota, excluded from the
-- health metrics, and hidden from the Executions history by default. source still
-- records "test" for display; this bool is the load-bearing marker the quota,
-- metrics and history queries filter on (replacing the source="test" proxy).
ALTER TABLE runs ADD COLUMN IF NOT EXISTS test BOOLEAN NOT NULL DEFAULT false;

-- Adopted runs (workflows-gui-4w9.18): a run dagweave never dispatched, recorded
-- because the connector's cluster-wide watcher reported a Workflow we hold no
-- command for — a CronWorkflow child, an `argo submit`, an argo-events run. It is
-- a SEPARATE POPULATION from every dispatched run: excluded from the execution
-- quota, the health aggregates, the stuck-run sweep and the ordinary history, and
-- read behind its own visibility gate (api/adopted_runs.go). Deliberately not the
-- source column: source says what FIRED a run we dispatched, and for a run we did
-- not dispatch we do not know, so source stays ''.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS adopted BOOLEAN NOT NULL DEFAULT false;

-- Phase 'QUEUED' is a run dagweave accepted and is holding: nothing on a cluster, no argo_uid, no command_id. See docs/adr/0005-smart-queue-shape.md.
-- The caller's team ids as they stood when the run was accepted; a held run is dispatched later with no session to resolve a team-visible template from.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS team_ids TEXT[] NOT NULL DEFAULT '{}';
-- When the run was handed to a connector, which stops being created_at once it can wait first; the stuck-run sweep ages a PENDING run from it. NULL while queued.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS dispatched_at TIMESTAMPTZ;

-- The clusters the submitter ranked for this run, and once it has gone out, which
-- of them took it and what the higher choices were doing instead
-- (workflows-gui-491.6). connector_id/argo_instance_id/argo_namespace say WHERE a
-- run went and always have; this is the only thing that says why that one and not
-- the one above it in the list. NULL is a run submitted with no ranking, which is
-- every trigger fire and every row written before the column existed.
ALTER TABLE runs ADD COLUMN IF NOT EXISTS placement JSONB;

-- The release sweep re-reads the whole queue every tick, which is what survives a restart, so it gets an index rather than a scan.
CREATE INDEX IF NOT EXISTS idx_runs_queued
    ON runs (created_at, id)
    WHERE upper(phase) = 'QUEUED';

-- Status updates match a run by command_id first, then argo_uid.
CREATE INDEX IF NOT EXISTS idx_runs_command_id ON runs (command_id);
CREATE INDEX IF NOT EXISTS idx_runs_argo_uid ON runs (argo_uid);
CREATE INDEX IF NOT EXISTS idx_runs_owner ON runs (owner_id, created_at DESC);

-- Per-workflow history (njv.2): the Executions list keys on (owner, workflow)
-- newest-first, so this covers the listing and its pagination.
CREATE INDEX IF NOT EXISTS idx_runs_owner_workflow
    ON runs (owner_id, workflow_id, created_at DESC);

-- Failed-only filter (njv.2): a partial index over the terminal failure phases so
-- the "Failed" tab is a cheap index scan rather than a full per-workflow sweep.
CREATE INDEX IF NOT EXISTS idx_runs_failed
    ON runs (owner_id, workflow_id, created_at DESC)
    WHERE phase IN ('FAILED', 'ERROR');

-- The adopted list is its own endpoint over its own population, so it gets its own
-- partial index rather than riding idx_runs_owner past every dispatched row.
CREATE INDEX IF NOT EXISTS idx_runs_adopted
    ON runs (owner_id, created_at DESC)
    WHERE adopted;

-- One adopted row per cluster Workflow per reporting connector. The watcher
-- re-reports the same UID on every change and two reports can race, so uniqueness
-- is the database's job rather than the request's. Partial on adopted because a
-- dispatched run binds its argo_uid late and several may sit at ''.
CREATE UNIQUE INDEX IF NOT EXISTS idx_runs_adopted_uid
    ON runs (owner_id, connector_id, argo_uid)
    WHERE adopted;

-- Triggers. One row per firing rule binding a workflow to a connector. Owner-
-- scoped like connectors/runs, with no global fallback. The webhook secret is
-- never stored — only its SHA-256 hex hash (secret_hash) — and that hash is never
-- surfaced over the REST API. Cron triggers persist next_fire_at so the scheduler
-- is restart-safe and advances it via a compare-and-swap (ClaimCronFire).
CREATE TABLE IF NOT EXISTS triggers (
    id               TEXT        PRIMARY KEY,
    owner_id         TEXT        NOT NULL DEFAULT '',
    workflow_id      TEXT        NOT NULL DEFAULT '',
    connector_id     TEXT        NOT NULL DEFAULT '',
    namespace        TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    type             TEXT        NOT NULL,
    enabled          BOOLEAN     NOT NULL DEFAULT true,
    cron_spec        TEXT        NOT NULL DEFAULT '',
    next_fire_at     TIMESTAMPTZ,
    last_fired_at    TIMESTAMPTZ,
    secret_hash      TEXT        NOT NULL DEFAULT '',
    signing_key      TEXT        NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    git_repo         TEXT        NOT NULL DEFAULT '',
    git_branch       TEXT        NOT NULL DEFAULT '',
    git_event        TEXT        NOT NULL DEFAULT 'push',
    config           JSONB,
    last_error       TEXT        NOT NULL DEFAULT ''
);

-- Migrate pre-signing databases. '' is the unsigned (plain bearer-secret)
-- default; a non-empty signing_key is the opt-in flag for HMAC replay protection.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS signing_key TEXT NOT NULL DEFAULT '';

-- Migrate pre-github databases. A github trigger matches a push by (git_repo,
-- git_branch); '' is the non-github default. No per-trigger secret — the shared
-- App webhook secret is verified at the receiver.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS git_repo   TEXT NOT NULL DEFAULT '';
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS git_branch TEXT NOT NULL DEFAULT '';

-- Migrate pre-PR/tag databases. A github trigger discriminates the delivery it
-- fires on: 'push' (default, matches the historical push-to-git_branch behavior),
-- 'pull_request', or 'tag'. Existing github triggers backfill to 'push', keeping
-- them byte-identical in behavior.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS git_event  TEXT NOT NULL DEFAULT 'push';

-- Generic per-source config bag (workflows-gui-52i.4). Nullable JSONB, the
-- extension point for push/poll sources whose settings the typed columns above do
-- not cover: an SNS trigger stores its expected topic ARN here; the future
-- S3/SQS pollers will store bucket/queue coords the same way. NULL for the older
-- typed-only trigger types, so existing rows are unaffected.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS config JSONB;

-- Trigger-fire supervision (workflows-gui-878.2). last_error records the outcome
-- of the most recent fire attempt: '' after a clean fire, otherwise the dispatch
-- error, so a trigger that silently stopped firing (e.g. its connector went
-- offline) shows a user-visible reason next to its last_fired_at. Paired with the
-- existing last_fired_at, set together by RecordTriggerFire on every fire path.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '';

-- Nobody is logged in when a trigger fires, so it carries its own dispatch authorization; docs/adr/0001-enterprise-rbac.md section 4.
ALTER TABLE triggers ADD COLUMN IF NOT EXISTS dispatch_scope_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_triggers_owner ON triggers (owner_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_triggers_workflow ON triggers (workflow_id, owner_id);

-- Scheduler hot path: only enabled cron triggers with a pending next_fire_at.
CREATE INDEX IF NOT EXISTS idx_triggers_due
    ON triggers (next_fire_at)
    WHERE enabled AND type = 'cron';

-- GitHub receiver hot path: enabled github triggers matched by (repo, branch),
-- across all owners (the receiver authenticates with the shared App secret).
CREATE INDEX IF NOT EXISTS idx_triggers_github
    ON triggers (git_repo, git_branch)
    WHERE enabled AND type = 'github';

-- One place a run may be sent: a connector, an Argo instance and a namespace, given an id so a grant can name it; docs/adr/0001-enterprise-rbac.md section 3.
CREATE TABLE IF NOT EXISTS dispatch_scopes (
    id               TEXT        PRIMARY KEY,
    owner_id         TEXT        NOT NULL DEFAULT '',
    connector_id     TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    namespace        TEXT        NOT NULL DEFAULT '',
    -- Written by step 6 of the ADR's ship sequence, read by nothing yet.
    ephemeral        BOOLEAN     NOT NULL DEFAULT false,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, connector_id, argo_instance_id, namespace)
);

-- The identity a group's runs assume, held as a template id plus the answers to
-- that template's form. Never PolicyRules: dagweave does not render Kubernetes
-- RBAC, the connector does, from its own operator-written menu. An approved row
-- is frozen and forks to version+1; docs/adr/0001-enterprise-rbac.md sections 5 and 6.
CREATE TABLE IF NOT EXISTS sa_specs (
    id            TEXT        PRIMARY KEY,
    owner_id      TEXT        NOT NULL DEFAULT '',
    name          TEXT        NOT NULL,
    version       INTEGER     NOT NULL DEFAULT 1,
    state         TEXT        NOT NULL DEFAULT 'draft',
    template_id   TEXT        NOT NULL DEFAULT '',
    params        JSONB       NOT NULL DEFAULT '{}',
    -- 'user' | 'group' | 'team'
    subject_type  TEXT        NOT NULL DEFAULT '',
    subject_id    TEXT        NOT NULL DEFAULT '',
    created_by    TEXT        NOT NULL DEFAULT '',
    decided_by    TEXT        NOT NULL DEFAULT '',
    decided_at    TIMESTAMPTZ,
    decision_note TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, name, version)
);

-- Which dispatch scopes a spec may be used on. No FK to dispatch_scopes: that
-- table is in this pool but a scope may be deleted while a spec still names it,
-- and a dangling id stops matching rather than cascading a spec away.
CREATE TABLE IF NOT EXISTS sa_spec_scopes (
    sa_spec_id TEXT NOT NULL REFERENCES sa_specs(id) ON DELETE CASCADE,
    scope_id   TEXT NOT NULL,
    PRIMARY KEY (sa_spec_id, scope_id)
);

-- Dispatch hot path: the approved specs covering one scope.
CREATE INDEX IF NOT EXISTS idx_sa_spec_scopes_scope ON sa_spec_scopes (scope_id);

-- Which lifetime a scope's namespace has, when ephemeral is true: 'group' for one
-- namespace the group keeps, 'run' for one per run. Empty is the only value that
-- pairs with ephemeral = false, and the store keeps the two in step.
ALTER TABLE dispatch_scopes ADD COLUMN IF NOT EXISTS ephemeral_mode TEXT NOT NULL DEFAULT '';

-- The namespaces dagweave asked a connector to create. A ledger, not the source of
-- truth: the cluster is that, and the labels the connector writes are what an
-- operator reads when dagweave is unreachable. This table exists for the case the
-- labels cannot cover, which is a delete that never reached the connector.
-- No FK to runs or dispatch_scopes: a namespace outliving the row that named it
-- still has to be deleted, and a cascade would drop exactly the evidence needed.
CREATE TABLE IF NOT EXISTS ephemeral_namespaces (
    id               TEXT        PRIMARY KEY,
    owner_id         TEXT        NOT NULL DEFAULT '',
    connector_id     TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    name             TEXT        NOT NULL,
    run_id           TEXT        NOT NULL DEFAULT '',
    group_id         TEXT        NOT NULL DEFAULT '',
    -- 'group' | 'run'
    mode             TEXT        NOT NULL DEFAULT 'group',
    -- 'creating' | 'ready' | 'deleting' | 'deleted'
    state            TEXT        NOT NULL DEFAULT 'creating',
    expires_at       TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at       TIMESTAMPTZ
);

-- The reconcile sweep reads every open row past its deadline, across all owners: a namespace nobody is looking at is the one that leaks.
CREATE INDEX IF NOT EXISTS idx_ephemeral_namespaces_open
    ON ephemeral_namespaces (expires_at) WHERE state <> 'deleted';

CREATE INDEX IF NOT EXISTS idx_ephemeral_namespaces_name ON ephemeral_namespaces (owner_id, name);
CREATE INDEX IF NOT EXISTS idx_ephemeral_namespaces_run ON ephemeral_namespaces (owner_id, run_id);

-- Append-only audit trail (workflows-gui-h8n): who did what to which object,
-- when, from where, and the outcome. Owner-scoped like every other resource so
-- an audit query reuses owner scoping. No UPDATE/DELETE surface — the trail is
-- immutable by construction; details is action-specific JSON (never secrets).
CREATE TABLE IF NOT EXISTS audit_events (
    id            TEXT        PRIMARY KEY,
    occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    owner_id      TEXT        NOT NULL DEFAULT '',
    actor_user_id TEXT        NOT NULL DEFAULT '',
    actor_email   TEXT        NOT NULL DEFAULT '',
    actor_ip      TEXT        NOT NULL DEFAULT '',
    action        TEXT        NOT NULL,
    object_type   TEXT        NOT NULL DEFAULT '',
    object_id     TEXT        NOT NULL DEFAULT '',
    outcome       TEXT        NOT NULL,
    details       JSONB
);

-- Query hot path: a team's events, newest first, optionally filtered by action.
CREATE INDEX IF NOT EXISTS idx_audit_owner ON audit_events (owner_id, occurred_at DESC);

-- Commands awaiting a connector, and the hand-off between replicas; see store/command.go.
CREATE TABLE IF NOT EXISTS connector_commands (
    command_id   TEXT        PRIMARY KEY,
    seq          BIGSERIAL   NOT NULL,
    connector_id TEXT        NOT NULL DEFAULT '',
    payload      BYTEA       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Whichever replica holds the stream leases a command before it sends it.
ALTER TABLE connector_commands ADD COLUMN IF NOT EXISTS lease_holder TEXT NOT NULL DEFAULT '';
ALTER TABLE connector_commands ADD COLUMN IF NOT EXISTS lease_expires_at TIMESTAMPTZ;

-- A read is worth delivering only while its blocked request lives, so it is reaped, not replayed.
ALTER TABLE connector_commands ADD COLUMN IF NOT EXISTS ephemeral BOOLEAN NOT NULL DEFAULT false;

-- Restore reads the whole table in enqueue order; claiming reads one connector's share.
CREATE INDEX IF NOT EXISTS idx_connector_commands_seq ON connector_commands (seq);
CREATE INDEX IF NOT EXISTS idx_connector_commands_claim
    ON connector_commands (connector_id, seq);

-- Replies parked for a waiter in another replica; payload is the whole StatusUpdate.
CREATE TABLE IF NOT EXISTS connector_command_replies (
    command_id TEXT        PRIMARY KEY,
    payload    BYTEA       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- A reply may only answer the waiter for the connector the command was sent to.
ALTER TABLE connector_command_replies ADD COLUMN IF NOT EXISTS connector_id TEXT NOT NULL DEFAULT '';

-- Reaper hot path: replies whose waiter gave up before collecting them.
CREATE INDEX IF NOT EXISTS idx_connector_command_replies_created
    ON connector_command_replies (created_at);

-- Connectors deleted here, for the replica holding their stream; see store/command.go.
CREATE TABLE IF NOT EXISTS connector_revocations (
    connector_id TEXT        PRIMARY KEY,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Reaper hot path: revocations no replica ever claimed, because no replica held that stream.
CREATE INDEX IF NOT EXISTS idx_connector_revocations_created
    ON connector_revocations (created_at);

-- One row per spent connector assertion, so a captured one cannot be presented to a second replica.
CREATE TABLE IF NOT EXISTS connector_assertion_jtis (
    jti          TEXT        PRIMARY KEY,
    connector_id TEXT        NOT NULL,
    not_after    TIMESTAMPTZ NOT NULL
);

-- Prune hot path: rows whose assertion has expired anyway.
CREATE INDEX IF NOT EXISTS idx_connector_assertion_jtis_not_after
    ON connector_assertion_jtis (not_after);

-- One row per API write claimed under an idempotency key, holding the reply a retry gets back.
CREATE TABLE IF NOT EXISTS api_idempotent_writes (
    owner_id     TEXT        NOT NULL,
    key          TEXT        NOT NULL,
    request_hash TEXT        NOT NULL,
    status       INTEGER     NOT NULL DEFAULT 0,
    body         BYTEA,
    done         BOOLEAN     NOT NULL DEFAULT false,
    expires_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (owner_id, key)
);

-- Prune hot path: rows whose reply nobody can still be retrying for.
CREATE INDEX IF NOT EXISTS idx_api_idempotent_writes_expires
    ON api_idempotent_writes (expires_at);

-- One row per waitlist address dagweave has already alerted on. The waitlist lives
-- in Cloudflare D1 and we only ever read it, so the "already told him" marker has to
-- live here or a restart would re-send every alert. The digest is enough for that,
-- so prospects' addresses stay in D1 and out of this database.
CREATE TABLE IF NOT EXISTS waitlist_alerts (
    email_hash  TEXT        PRIMARY KEY,
    notified_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per team per billing month: the log bytes attributed to that team, and
-- the raw Loki distributor counter the last sample read. Loki's counter runs from
-- the distributor's start, not from the first of the month, so only the growth
-- between two samples is this period's traffic -- last_counter is what makes that
-- subtraction possible across a restart of the API. It doubles as the
-- compare-and-swap witness that stops two replicas adding the same delta twice.
CREATE TABLE IF NOT EXISTS log_usage (
    team_id      TEXT        NOT NULL,
    period_start TIMESTAMPTZ NOT NULL,
    bytes        BIGINT      NOT NULL DEFAULT 0,
    last_counter BIGINT      NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, period_start)
);

-- When the base reading landed, which is where bytes starts counting from. It is
-- period_start only when metering was already running on the first of the month;
-- a team enrolled on the 15th has a row that says "this month" and a number that
-- covers half of it. GET /api/usage shows this so the customer can see which.
-- Nullable on purpose: rows predating the column have no honest value to give.
ALTER TABLE log_usage ADD COLUMN IF NOT EXISTS measured_from TIMESTAMPTZ;

-- When this period's overage was posted to Stripe. NULL means it has not been, and
-- the billing job claims a row by setting it, so two API replicas cannot both bill
-- the same team for the same month.
ALTER TABLE log_usage ADD COLUMN IF NOT EXISTS reported_at TIMESTAMPTZ;

-- Standing schedules dagweave has applied to a customer's cluster. deploy-schedule
-- enqueued an ApplyCronWorkflow and kept nothing, so the product could not list a
-- team's schedules, remove one, or say what the next one would cost. One row per
-- CronWorkflow object, keyed the way a cluster identifies it: the Argo instance,
-- the namespace and the object's name. Re-deploying an edited schedule replaces
-- the row rather than adding one, or a customer fixing their own cadence would be
-- charged for both.
--
-- runs_per_month is what schedules projects to over a fixed 30-day window,
-- settled once at install. It is what the install-time gate sums; the expressions
-- beside it are what was actually applied. See
-- docs/adr/0006-bounding-standing-schedules.md.
CREATE TABLE IF NOT EXISTS installed_schedules (
    owner_id         TEXT        NOT NULL DEFAULT '',
    argo_instance_id TEXT        NOT NULL DEFAULT '',
    namespace        TEXT        NOT NULL DEFAULT '',
    name             TEXT        NOT NULL,
    connector_id     TEXT        NOT NULL DEFAULT '',
    workflow_id      TEXT        NOT NULL DEFAULT '',
    schedules        TEXT[]      NOT NULL DEFAULT '{}',
    runs_per_month   INTEGER     NOT NULL DEFAULT 0,
    installed_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (owner_id, argo_instance_id, namespace, name)
);
-- Schema for the Postgres-backed auth store. Applied idempotently on Open.
-- users.stripe_customer_id is RETIRED (80e.7): billing lives on the team (the
-- billing entity, teams.stripe_customer_id); the code no longer reads/writes this
-- column. It is kept for now and dropped in a later migration. github_id is
-- nullable and set only for GitHub-OAuth accounts (password accounts leave it
-- null and store an empty password_hash for OAuth-only accounts).
CREATE TABLE IF NOT EXISTS users (
    id                 TEXT        PRIMARY KEY,
    email              TEXT        NOT NULL UNIQUE,
    password_hash      TEXT        NOT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    github_id          TEXT,
    stripe_customer_id TEXT,
    email_verified     BOOLEAN     NOT NULL DEFAULT false
);

-- Add github_id to deployments created before it existed, and enforce one
-- account per GitHub identity (nulls are exempt).
ALTER TABLE users ADD COLUMN IF NOT EXISTS github_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS users_github_id_idx
    ON users(github_id) WHERE github_id IS NOT NULL;

-- Email verification (workflows-gui-90s). Backfills to false for existing rows;
-- the onboarding gate only restricts unverified users when
-- EMAIL_VERIFICATION_ENABLED is on, so backfilling false is inert until then.
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT false;

-- Single-use, expiring tokens for email verification and password reset. Only
-- the SHA-256 hash is stored (the plaintext lives in the emailed link), matching
-- sessions. used_at is set on redemption so a token cannot be replayed.
CREATE TABLE IF NOT EXISTS user_tokens (
    token_hash TEXT        PRIMARY KEY,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS user_tokens_user_idx ON user_tokens(user_id);

-- App-based multi-factor auth (workflows-gui-90s.7). Opt-in per user, gated by
-- MFA_ENABLED; backfills to false, so it is inert until a user enrolls. Mirrors
-- email_verified. v1 covers PASSWORD login only — the GitHub OAuth path is out of
-- scope and issues a session directly.
ALTER TABLE users ADD COLUMN IF NOT EXISTS mfa_enabled BOOLEAN NOT NULL DEFAULT false;

-- One row per user holding the TOTP shared secret. `secret` is the CONFIRMED
-- factor: base32, used to validate codes, so it MUST be readable and cannot be
-- hashed — it is treated like a credential (a dedicated column, never returned to
-- the client after enrollment). `pending_secret` holds an unconfirmed enrollment
-- secret until a confirming code promotes it to `secret`. Both null means the user
-- has no TOTP factor.
CREATE TABLE IF NOT EXISTS mfa_totp (
    user_id        TEXT        PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    secret         TEXT,
    pending_secret TEXT,
    confirmed_at   TIMESTAMPTZ
);

-- Single-use recovery codes, accepted as an alternative to a TOTP code at the
-- login step-up. Only the SHA-256 hash is stored (the plaintext is shown to the
-- user ONCE at enrollment); used_at is set on redemption so a code cannot be
-- replayed. Ten codes are minted per enrollment.
CREATE TABLE IF NOT EXISTS mfa_recovery_codes (
    code_hash  TEXT        PRIMARY KEY,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    used_at    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS mfa_recovery_codes_user_idx ON mfa_recovery_codes(user_id);

-- Short-lived pending-MFA step-up tokens. When a password login succeeds for an
-- MFA-enabled user, NO session cookie is set; instead one of these is minted and
-- its plaintext returned to the client, which posts it back with a TOTP or
-- recovery code to /api/auth/login/mfa. Only the SHA-256 hash is stored (mirrors
-- sessions). attempts counts failed code submissions so a small hard cap can kill
-- the token — a 6-digit code is otherwise brute-forceable.
CREATE TABLE IF NOT EXISTS mfa_pending_tokens (
    token_hash TEXT        PRIMARY KEY,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    attempts   INT         NOT NULL DEFAULT 0
);

-- Passkeys / WebAuthn credentials (workflows-gui-90s.8), a SECOND factor that
-- sits alongside TOTP: a registered passkey counts toward users.mfa_enabled and
-- may be used at the same login step-up. One row per registered authenticator.
-- credential_id is the base64url of the raw credential ID (the WebAuthn lookup
-- key, globally unique). The scalar columns (public_key/attestation_type/aaguid/
-- sign_count/name) are projections for lookup and display; `credential` holds the
-- FULL serialized go-webauthn Credential JSON and is authoritative for
-- verification — the library requires the whole record (flags, transports,
-- attestation) preserved to validate assertions, so it is stored as TEXT (JSON),
-- never JSONB, and rewritten with the refreshed sign count on each login.
CREATE TABLE IF NOT EXISTS webauthn_credentials (
    credential_id    TEXT        PRIMARY KEY,
    user_id          TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    public_key       BYTEA       NOT NULL,
    attestation_type TEXT        NOT NULL DEFAULT '',
    aaguid           BYTEA,
    sign_count       BIGINT      NOT NULL DEFAULT 0,
    name             TEXT        NOT NULL DEFAULT '',
    credential       TEXT        NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS webauthn_credentials_user_idx ON webauthn_credentials(user_id);

-- Short-lived server-side storage for the in-flight WebAuthn ceremony challenge
-- (the SessionData the go-webauthn library mints at Begin and verifies at Finish).
-- It MUST NOT be client-modifiable, so it lives here, keyed by an opaque string:
-- "reg:<user_id>" for a registration ceremony (the user is signed in) and
-- "login:<pending_token_hash>" for a step-up authentication ceremony (keyed off
-- the same pending-MFA token as the TOTP/recovery path). expires_at bounds the
-- window; a stale row reads as ErrWebAuthnSessionNotFound.
CREATE TABLE IF NOT EXISTS webauthn_sessions (
    session_key TEXT        PRIMARY KEY,
    data        TEXT        NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL
);

-- Only the SHA-256 hash of an opaque token is stored, never the token itself.
CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT        PRIMARY KEY,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS sessions_user_id_idx ON sessions(user_id);

-- Idle timeout (workflows-gui-q69.9): last_seen_at drives expiry of sessions
-- unused for the idle window, independent of the absolute expires_at cap.
-- Backfills to now() so existing sessions start their idle clock fresh.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now();

-- Teams (workflows-gui-80e). A team is the tenant + billing entity that owns
-- resources. The personal team minted for each user reuses that user's id
-- (teams.id = users.id) so every existing owned row — which already carries
-- owner_id = user.id — is, by identity, owned by that user's personal team with
-- zero row rewrites. plan and stripe_customer_id live here (the team is the
-- billing entity). slug is nullable/UNIQUE so personal teams (no slug) don't
-- collide, while named teams get a unique handle. GlobalOwner '' is never a real
-- teams row: it stays a reserved sentinel meaning global/public.
CREATE TABLE IF NOT EXISTS teams (
    id                 TEXT        PRIMARY KEY,
    name               TEXT        NOT NULL DEFAULT '',
    slug               TEXT        UNIQUE,
    plan               TEXT        NOT NULL DEFAULT 'free',
    personal           BOOLEAN     NOT NULL DEFAULT false,
    stripe_customer_id TEXT,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Run-failure notifications (backlog item 6 fast-follow): per-team on/off plus an
-- optional recipient override and Slack incoming-webhook URL. Columns live on the
-- team (mirroring plan/stripe_customer_id); backfill defaults keep them inert
-- (off, no channels) until an owner/admin turns them on.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS notify_on_failure BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE teams ADD COLUMN IF NOT EXISTS notify_email      TEXT;
ALTER TABLE teams ADD COLUMN IF NOT EXISTS slack_webhook_url TEXT;

-- 'off' skips the dispatch scope check outright; 'enforce' makes an unscoped dispatch a 403. See docs/adr/0001-enterprise-rbac.md section 3.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS dispatch_scoping TEXT NOT NULL DEFAULT 'off';

-- The ADR spells this sa_approval_required default true; inverted here so the Go zero value and the column default agree that a person has to approve. Section 6.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS sa_auto_approve BOOLEAN NOT NULL DEFAULT false;

-- One customer's allowance raised or lowered without touching everyone else on
-- the plan: a JSON object of quota key -> absolute cap, laid over the plan
-- catalog by the entitlements engine. NULL, the default, means the plan's own
-- numbers stand. Quotas only; features stay a plan decision.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS quota_overrides JSONB;

-- The subscription item holding the metered log price. Overage quantity is posted
-- against this id. NULL for every subscription that predates the metered price,
-- and a NULL means no overage is billed at all rather than an error.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS stripe_log_item_id TEXT;

-- The subscription that item lives on, which is its own MONTHLY subscription and
-- not the one the plan is sold on: Stripe makes every price on one subscription
-- share an interval, so an annual plan would otherwise carry a year of overage to
-- its renewal. Stored so the meter can be cancelled when the plan is.
ALTER TABLE teams ADD COLUMN IF NOT EXISTS stripe_log_sub_id TEXT;

-- Team membership plus a coarse role (owner|admin|editor|viewer). One row grants
-- one user a role on one team; PK (team_id, user_id) makes AddMember idempotent
-- via ON CONFLICT.
CREATE TABLE IF NOT EXISTS team_members (
    team_id    TEXT        NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT        NOT NULL DEFAULT 'viewer',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (team_id, user_id)
);

CREATE INDEX IF NOT EXISTS team_members_user_idx ON team_members(user_id);

-- Active team context. default_team_id backfills to the user's personal team;
-- active_team_id lets a session pin a non-default team. Both nullable and left
-- as plain TEXT (no FK) to match the loose owner_id style and keep backfill
-- ordering trivial. The resolver prefers the session's active team and falls
-- back to the personal team (= user.id).
ALTER TABLE users    ADD COLUMN IF NOT EXISTS default_team_id TEXT;
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS active_team_id  TEXT;

-- Superadmin customer impersonation (workflows-gui-omj.2). A nullable overlay on
-- an ordinary session row, mirroring active_team_id: user_id stays the EFFECTIVE
-- (target) user so the existing owner resolver transparently scopes to the target,
-- impersonator_user_id records the REAL admin for audit attribution, and
-- impersonation_expires_at caps the session to a short window enforced on every
-- request. Both null for a normal session — inert until an impersonation starts.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS impersonator_user_id     TEXT;
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS impersonation_expires_at TIMESTAMPTZ;

-- Relation tuples (workflows-gui-ci6): the ReBAC store backing the embedded
-- authorization checker. It holds explicit fine-grained grants and role
-- assignments (subject_type is always 'user' in v1). Object-to-team ownership is
-- NOT materialized here — it is derived from each owned row's owner_id column —
-- so the table stays O(members + explicit grants), never O(workflows), which is
-- the move that keeps the port to OpenFGA clean (design section 3). The full
-- six-column PK matches OpenFGA's tuple identity so grants port directly.
-- subject_relation is reserved for userset rewrites (e.g. team#member) and
-- defaults to '' for the direct user tuples v1 writes. Lives in the auth pool
-- because tuples reference user ids.
CREATE TABLE IF NOT EXISTS relation_tuples (
    object_type      TEXT NOT NULL,
    object_id        TEXT NOT NULL,
    relation         TEXT NOT NULL,
    subject_type     TEXT NOT NULL,
    subject_id       TEXT NOT NULL,
    subject_relation TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (object_type, object_id, relation, subject_type, subject_id, subject_relation)
);

-- Reverse lookup for ListForSubject (which objects a subject holds a grant on).
CREATE INDEX IF NOT EXISTS relation_tuples_subject_idx
    ON relation_tuples(subject_type, subject_id, object_type);

-- A named set of users in one team, usable as a tuple subject so one grant covers a squad (docs/adr/0001-enterprise-rbac.md section 3).
CREATE TABLE IF NOT EXISTS groups (
    id           TEXT        PRIMARY KEY,
    team_id      TEXT        NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    source       TEXT        NOT NULL DEFAULT 'manual',   -- 'idp' rows belong to a directory sync and are read-only here
    idp_group_id TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (team_id, name)
);

-- Lives in the auth pool for the same reason team_members does: it references users(id).
CREATE TABLE IF NOT EXISTS group_members (
    group_id   TEXT        NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    user_id    TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (group_id, user_id)
);

-- Every authorization decision for a user reads their groups, so index that direction too.
CREATE INDEX IF NOT EXISTS group_members_user_idx ON group_members(user_id);

-- Team invites (workflows-gui-80e.5): a pending invitation for an email to join
-- a team with a role. Only the SHA-256 hash of the opaque token is stored (the
-- plaintext lives in the link); accepted_at is set on redemption so a link can't
-- be replayed.
CREATE TABLE IF NOT EXISTS team_invites (
    id          TEXT        PRIMARY KEY,
    team_id     TEXT        NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    email       TEXT        NOT NULL,
    role        TEXT        NOT NULL,
    token_hash  TEXT        NOT NULL UNIQUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ
);

-- Pending-invites-per-team listing.
CREATE INDEX IF NOT EXISTS idx_team_invites_team
    ON team_invites(team_id) WHERE accepted_at IS NULL;

-- Scoped, revocable per-user API tokens for the public API. Only the
-- sha256 hash of the opaque token is stored (the plaintext is shown once at
-- creation), matching sessions and team_invites. team_id pins the owner the
-- token's requests resolve to; revoked_at makes revocation immediate because
-- every request re-reads the row; last_used_at is throttled to one write an hour.
CREATE TABLE IF NOT EXISTS api_tokens (
    id           TEXT        PRIMARY KEY,
    user_id      TEXT        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    team_id      TEXT        NOT NULL DEFAULT '',
    name         TEXT        NOT NULL DEFAULT '',
    token_hash   TEXT        NOT NULL UNIQUE,
    scopes       TEXT[]      NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ
);

-- Backfill columns for deployments created before each was added.
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS team_id      TEXT   NOT NULL DEFAULT '';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS scopes       TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ;
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS revoked_at   TIMESTAMPTZ;

-- The token list is always read for one user, live tokens first.
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);
