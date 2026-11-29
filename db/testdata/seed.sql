-- Rows for every table in live-2026-08-06.schema.sql, so migrating that snapshot
-- is migrating a database with data in it. A snapshot with empty tables passes an
-- ALTER TABLE ... ADD COLUMN NOT NULL that would 23502 against production, which
-- is the one thing this file exists to stop.
-- Hand-written, not dumped: the live mfa_totp holds plaintext shared secrets and
-- a dump of that database is a credential. Every secret below is invented. If a
-- migration touches a table this file does not populate, grow it in that commit.

INSERT INTO users (id, email, password_hash, created_at, stripe_customer_id, github_id, email_verified, default_team_id, mfa_enabled) VALUES
  ('user-ada',   'ada@example.test',   '$argon2id$v=19$m=65536,t=3,p=4$c2VlZHNhbHQ$bm90YXJlYWxoYXNo', '2026-06-01 09:00:00+00', 'cus_seed_stale', NULL,    true,  'user-ada',  false),
  ('user-grace', 'grace@example.test', '',                                                            '2026-06-02 09:00:00+00', NULL,             '90210', true,  'team-acme', false),
  ('user-alan',  'alan@example.test',  '$argon2id$v=19$m=65536,t=3,p=4$c2VlZHNhbHQ$YW5vdGhlcmZha2U',  '2026-06-03 09:00:00+00', NULL,             NULL,    false, 'team-acme', true);

INSERT INTO teams (id, name, slug, plan, personal, stripe_customer_id, created_at, notify_on_failure, notify_email, slack_webhook_url, dispatch_scoping, sa_auto_approve) VALUES
  ('user-ada',  'Ada',       NULL,   'free', true,  NULL,            '2026-06-01 09:00:00+00', false, NULL,                  NULL,                                  'off',     false),
  ('team-acme', 'Acme Data', 'acme', 'pro',  false, 'cus_seed_acme', '2026-06-05 09:00:00+00', true,  'alerts@example.test', 'https://hooks.example.test/T/B/XXX',  'enforce', true);

INSERT INTO team_members (team_id, user_id, role, created_at) VALUES
  ('user-ada',  'user-ada',   'owner',  '2026-06-01 09:00:00+00'),
  ('team-acme', 'user-ada',   'owner',  '2026-06-05 09:00:00+00'),
  ('team-acme', 'user-grace', 'editor', '2026-06-06 09:00:00+00'),
  ('team-acme', 'user-alan',  'viewer', '2026-06-07 09:00:00+00');

INSERT INTO groups (id, team_id, name, source, idp_group_id, created_at) VALUES
  ('group-platform', 'team-acme', 'platform', 'manual', '',           '2026-06-08 09:00:00+00'),
  ('group-analysts', 'team-acme', 'analysts', 'idp',    'okta-77421', '2026-06-08 09:05:00+00');

INSERT INTO group_members (group_id, user_id, created_at) VALUES
  ('group-platform', 'user-grace', '2026-06-08 09:10:00+00'),
  ('group-analysts', 'user-alan',  '2026-06-08 09:11:00+00');

INSERT INTO team_invites (id, team_id, email, role, token_hash, created_at, expires_at, accepted_at) VALUES
  ('invite-open',     'team-acme', 'newcomer@example.test', 'editor', 'seedhash-invite-open',     '2026-08-01 09:00:00+00', '2026-08-08 09:00:00+00', NULL),
  ('invite-redeemed', 'team-acme', 'grace@example.test',    'editor', 'seedhash-invite-redeemed', '2026-06-06 08:00:00+00', '2026-06-13 08:00:00+00', '2026-06-06 09:00:00+00');

-- token-reader is the cohort 0063 exists for: minted when runs:read was the only
-- way to reach a node's logs, and it must still reach them after the upgrade.
INSERT INTO api_tokens (id, user_id, team_id, name, token_hash, scopes, created_at, expires_at, last_used_at, revoked_at) VALUES
  ('token-ci',      'user-ada',   'team-acme', 'ci',      'seedhash-token-ci',      '{runs:write,workflows:read}', '2026-07-01 09:00:00+00', NULL,                     '2026-08-05 12:00:00+00', NULL),
  ('token-reader',  'user-ada',   'team-acme', 'reports', 'seedhash-token-reader',  '{runs:read,workflows:read}',  '2026-07-03 09:00:00+00', NULL,                     '2026-08-05 13:00:00+00', NULL),
  ('token-revoked', 'user-grace', 'team-acme', 'laptop',  'seedhash-token-revoked', '{}',                          '2026-07-02 09:00:00+00', '2026-12-01 00:00:00+00', NULL,                     '2026-07-20 09:00:00+00');

INSERT INTO sessions (token_hash, user_id, created_at, expires_at, active_team_id, last_seen_at, impersonator_user_id, impersonation_expires_at) VALUES
  ('seedhash-session-ada',   'user-ada',   '2026-08-05 09:00:00+00', '2026-08-19 09:00:00+00', 'team-acme', '2026-08-06 08:00:00+00', NULL,       NULL),
  ('seedhash-session-grace', 'user-grace', '2026-08-05 10:00:00+00', '2026-08-19 10:00:00+00', NULL,        '2026-08-06 07:30:00+00', NULL,       NULL),
  ('seedhash-session-imp',   'user-alan',  '2026-08-06 08:00:00+00', '2026-08-06 09:00:00+00', 'team-acme', '2026-08-06 08:05:00+00', 'user-ada', '2026-08-06 08:30:00+00');

INSERT INTO user_tokens (token_hash, user_id, kind, created_at, expires_at, used_at) VALUES
  ('seedhash-verify-alan', 'user-alan', 'verify_email',   '2026-06-03 09:00:00+00', '2026-06-04 09:00:00+00', NULL),
  ('seedhash-reset-ada',   'user-ada',  'password_reset', '2026-07-15 09:00:00+00', '2026-07-15 10:00:00+00', '2026-07-15 09:20:00+00');

-- Invented base32, not a working factor; see the file header.
INSERT INTO mfa_totp (user_id, secret, pending_secret, confirmed_at) VALUES
  ('user-alan',  'AAAAAAAAAAAAAAAA', NULL,               '2026-06-04 09:00:00+00'),
  ('user-grace', NULL,               'BBBBBBBBBBBBBBBB', NULL);

INSERT INTO mfa_recovery_codes (code_hash, user_id, created_at, used_at) VALUES
  ('seedhash-recovery-1', 'user-alan', '2026-06-04 09:00:00+00', NULL),
  ('seedhash-recovery-2', 'user-alan', '2026-06-04 09:00:00+00', '2026-07-01 11:00:00+00');

INSERT INTO mfa_pending_tokens (token_hash, user_id, created_at, expires_at, attempts) VALUES
  ('seedhash-pending-alan', 'user-alan', '2026-08-06 08:00:00+00', '2026-08-06 08:05:00+00', 1);

INSERT INTO webauthn_credentials (credential_id, user_id, public_key, attestation_type, aaguid, sign_count, name, credential, created_at) VALUES
  ('cred-grace-yubikey', 'user-grace', '\x0102030405'::bytea, 'none', '\x00112233445566778899aabbccddeeff'::bytea, 7, 'yubikey', '{"id":"cred-grace-yubikey","publicKey":"AQIDBAU="}', '2026-06-10 09:00:00+00');

INSERT INTO webauthn_sessions (session_key, data, expires_at) VALUES
  ('reg:user-grace', '{"challenge":"c2VlZC1jaGFsbGVuZ2U"}', '2026-08-06 08:10:00+00');

INSERT INTO relation_tuples (object_type, object_id, relation, subject_type, subject_id, subject_relation) VALUES
  ('workflow', 'wf-nightly-etl', 'viewer', 'user',  'user-alan',      ''),
  ('workflow', 'wf-nightly-etl', 'editor', 'group', 'group-platform', 'member'),
  ('team',     'team-acme',      'admin',  'user',  'user-ada',       '');

INSERT INTO workflows (id, name, folder, ir, owner_id, labels) VALUES
  ('wf-nightly-etl', 'Nightly ETL',   'pipelines', '{"nodes":[{"id":"n1","type":"container","image":"busybox:1.36"}],"edges":[],"settings":{"namespace":"argo"}}',        'team-acme', '{etl,nightly}'),
  ('wf-report',      'Weekly report', 'reports',   '{"nodes":[{"id":"n1","type":"container","image":"python:3.13"}],"edges":[],"settings":{"namespace":"analytics"}}',    'team-acme', '{}'),
  ('wf-example',     'Hello world',   '',          '{"nodes":[{"id":"n1","type":"container","image":"busybox:1.36"}],"edges":[],"settings":{}}',                          '',          '{}');

-- run-container-v1 is vetted and unpublished, the one shape the baseline's published backfill rewrites.
INSERT INTO workflow_templates (id, base, version, name, content_hash, body, input_schema, vetted, owner_id, created_at, visibility, published) VALUES
  ('wft-run-1',  'run-container', 1, 'run-container-v1', 'hash-run-container-1', E'apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: run-container-v1\n', NULL,               true,  'team-acme', '2026-06-20 09:00:00+00', 'private', false),
  ('wft-run-2',  'run-container', 2, 'run-container-v2', 'hash-run-container-2', E'apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: run-container-v2\n', '{"type":"object"}', false, 'team-acme', '2026-07-04 09:00:00+00', 'team',    true),
  ('wft-global', 'catalog-echo',  1, 'catalog-echo-v1',  'hash-catalog-echo-1',  E'apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: catalog-echo-v1\n',  NULL,               true,  '',          '2026-06-01 09:00:00+00', 'private', false);

INSERT INTO workflow_template_refs (workflow_id, wft_name, owner_id) VALUES
  ('wf-nightly-etl', 'run-container-v2', 'team-acme'),
  ('wf-report',      'catalog-echo-v1',  'team-acme');

INSERT INTO installed_templates (owner_id, argo_instance_id, namespace, wft_name, content_hash, installed_at, cluster_scoped) VALUES
  ('team-acme', 'argo-prod', 'argo', 'run-container-v2', 'hash-run-container-2', '2026-07-05 09:00:00+00', false),
  ('team-acme', 'argo-prod', '',     'catalog-echo-v1',  'hash-catalog-echo-1',  '2026-07-05 09:01:00+00', true);

-- conn-pending has no expiry, which is what the baseline's enrollment_expires_at backfill matches.
INSERT INTO connectors (id, owner_id, name, enrollment_token_hash, enrolled, public_key, connector_version, cluster_id, served_instances, status, created_at, last_seen_at, enrolled_at, enrollment_expires_at, run_identity_templates) VALUES
  ('conn-prod',    'team-acme', 'prod cluster',    'seedhash-conn-prod',    true,  '\xdeadbeef'::bytea, '0.9.3', 'cluster-prod', '[{"id":"argo-prod","namespace":"argo"}]', 'online',  '2026-06-15 09:00:00+00', '2026-08-06 07:59:00+00', '2026-06-15 09:05:00+00', '2026-06-16 09:00:00+00', '[]'),
  ('conn-pending', 'team-acme', 'staging cluster', 'seedhash-conn-pending', false, NULL,                '',      '',             '[]',                                      'pending', '2026-08-05 09:00:00+00', NULL,                     NULL,                     NULL,                     '[]');

INSERT INTO sources (id, owner_id, connector_id, name, type, secret_ref, config, created_at) VALUES
  ('src-warehouse', 'team-acme', 'conn-prod', 'warehouse', 'postgres', 'warehouse-readonly', '{"host":"warehouse.internal","database":"analytics"}', '2026-06-20 09:00:00+00');

INSERT INTO dispatch_scopes (id, owner_id, connector_id, argo_instance_id, namespace, ephemeral, created_at, ephemeral_mode) VALUES
  ('scope-prod',    'team-acme', 'conn-prod', 'argo-prod', 'argo',    false, '2026-06-16 09:00:00+00', ''),
  ('scope-sandbox', 'team-acme', 'conn-prod', 'argo-prod', 'sandbox', true,  '2026-06-16 09:05:00+00', 'group');

INSERT INTO sa_specs (id, owner_id, name, version, state, template_id, params, subject_type, subject_id, created_by, decided_by, decided_at, decision_note, created_at) VALUES
  ('sa-platform-1', 'team-acme', 'platform', 1, 'approved', 'tmpl-readonly', '{"namespaces":["argo"]}',           'group', 'group-platform', 'user-ada',   'user-ada', '2026-06-18 09:00:00+00', 'looks right', '2026-06-17 09:00:00+00'),
  ('sa-platform-2', 'team-acme', 'platform', 2, 'draft',    'tmpl-readonly', '{"namespaces":["argo","sandbox"]}', 'group', 'group-platform', 'user-grace', '',         NULL,                     '',            '2026-07-30 09:00:00+00');

INSERT INTO sa_spec_scopes (sa_spec_id, scope_id) VALUES
  ('sa-platform-1', 'scope-prod'),
  ('sa-platform-2', 'scope-sandbox');

INSERT INTO ephemeral_namespaces (id, owner_id, connector_id, argo_instance_id, name, run_id, group_id, mode, state, expires_at, created_at, deleted_at) VALUES
  ('ns-live', 'team-acme', 'conn-prod', 'argo-prod', 'dw-eph-live', '',           'group-platform', 'group', 'ready',   '2026-08-13 09:00:00+00', '2026-08-06 09:00:00+00', NULL),
  ('ns-gone', 'team-acme', 'conn-prod', 'argo-prod', 'dw-eph-gone', 'run-failed', '',               'run',   'deleted', '2026-07-02 09:00:00+00', '2026-07-01 09:00:00+00', '2026-07-02 09:10:00+00');

-- Six runs across the phases, because a NOT NULL added with no default needs something to violate. One adopted row only: idx_runs_adopted_uid is unique.
INSERT INTO runs (id, owner_id, connector_id, workflow_id, command_id, argo_namespace, argo_name, argo_uid, argo_instance_id, phase, message, progress, nodes, artifacts, logs, started_at, finished_at, created_at, trigger_id, source, actor_id, resources, root_cause_node, root_cause_message, params, test, manifest, ir_hash, adopted) VALUES
  ('run-ok',      'team-acme', 'conn-prod', 'wf-nightly-etl', 'cmd-ok',   'argo',      'nightly-etl-abc12', 'uid-ok',    'argo-prod', 'SUCCEEDED', '',                      '3/3', '[{"id":"n1","phase":"Succeeded"}]', '[]', '[]', '2026-08-05 02:00:00+00', '2026-08-05 02:04:00+00', '2026-08-05 02:00:00+00', 'trg-nightly', 'cron',   '',           '{"cpu":"250m"}', '',   '',            NULL,                    false, 'apiVersion: argoproj.io/v1alpha1', 'irhash-a', false),
  ('run-failed',  'team-acme', 'conn-prod', 'wf-nightly-etl', 'cmd-fail', 'argo',      'nightly-etl-def34', 'uid-fail',  'argo-prod', 'FAILED',    'step transform failed', '2/3', '[{"id":"n2","phase":"Failed"}]',    '[]', '[]', '2026-08-04 02:00:00+00', '2026-08-04 02:02:00+00', '2026-08-04 02:00:00+00', 'trg-nightly', 'cron',   '',           NULL,             'n2', 'exit code 1', NULL,                    false, 'apiVersion: argoproj.io/v1alpha1', 'irhash-a', false),
  ('run-running', 'team-acme', 'conn-prod', 'wf-report',      'cmd-run',  'analytics', 'report-ghi56',      'uid-run',   'argo-prod', 'RUNNING',   '',                      '1/2', '[{"id":"n1","phase":"Running"}]',   '[]', '[]', '2026-08-06 07:00:00+00', NULL,                     '2026-08-06 07:00:00+00', '',            'manual', 'user-ada',   NULL,             '',   '',            '{"date":"2026-08-06"}', false, '',                                 '',         false),
  ('run-queued',  'team-acme', '',          'wf-report',      '',         '',          '',                  '',          '',          'QUEUED',    '',                      '',    NULL,                                NULL, NULL, NULL,                     NULL,                     '2026-08-06 07:30:00+00', '',            'api',    'user-grace', NULL,             '',   '',            NULL,                    false, '',                                 '',         false),
  ('run-test',    'team-acme', 'conn-prod', 'wf-report',      'cmd-test', 'analytics', 'report-jkl78',      'uid-test',  'argo-prod', 'SUCCEEDED', '',                      '2/2', '[]',                                '[]', '[]', '2026-08-03 11:00:00+00', '2026-08-03 11:01:00+00', '2026-08-03 11:00:00+00', '',            'test',   'user-ada',   NULL,             '',   '',            NULL,                    true,  '',                                 '',         false),
  ('run-adopted', 'team-acme', 'conn-prod', '',               '',         'argo',      'cron-child-mno90',  'uid-adopt', 'argo-prod', 'ERROR',     'pod evicted',           '',    '[]',                                '[]', '[]', '2026-08-02 04:00:00+00', '2026-08-02 04:03:00+00', '2026-08-02 04:00:00+00', '',            '',       '',           NULL,             '',   'pod evicted', NULL,                    false, '',                                 '',         true);

INSERT INTO triggers (id, owner_id, workflow_id, connector_id, namespace, argo_instance_id, type, enabled, cron_spec, next_fire_at, last_fired_at, secret_hash, created_at, updated_at, signing_key, git_repo, git_branch, git_event, config, last_error, dispatch_scope_id) VALUES
  ('trg-nightly', 'team-acme', 'wf-nightly-etl', 'conn-prod', 'argo',      'argo-prod', 'cron',    true,  '0 2 * * *', '2026-08-07 02:00:00+00', '2026-08-05 02:00:00+00', '',                     '2026-06-21 09:00:00+00', '2026-08-05 02:00:00+00', '',                 '',               '',     'push',         NULL,                      '',                  'scope-prod'),
  ('trg-webhook', 'team-acme', 'wf-report',      'conn-prod', 'analytics', 'argo-prod', 'webhook', true,  '',          NULL,                     NULL,                     'seedhash-trg-webhook', '2026-06-22 09:00:00+00', '2026-06-22 09:00:00+00', 'seed-signing-key', '',               '',     'push',         NULL,                      '',                  ''),
  ('trg-github',  'team-acme', 'wf-report',      'conn-prod', 'analytics', 'argo-prod', 'github',  false, '',          NULL,                     '2026-07-28 14:00:00+00', '',                     '2026-06-23 09:00:00+00', '2026-07-28 14:00:00+00', '',                 'acme/pipelines', 'main', 'pull_request', '{"topicArn":"arn:seed"}', 'connector offline', ''),
  ('trg-unsigned-webhook', 'team-acme', 'wf-report', 'conn-prod', 'analytics', 'argo-prod', 'webhook', true, '',       NULL,                     NULL,                     'seedhash-trg-unsigned-webhook', '2026-06-24 09:00:00+00', '2026-06-24 09:00:00+00', '',         '',               '',     'push',         NULL,                      '',                  '');

INSERT INTO audit_events (id, occurred_at, owner_id, actor_user_id, actor_email, actor_ip, action, object_type, object_id, outcome, details) VALUES
  ('audit-1', '2026-08-05 09:00:00+00', 'team-acme', 'user-ada',   'ada@example.test',   '203.0.113.7',  'workflow.update', 'workflow',  'wf-nightly-etl', 'success', '{"folder":"pipelines"}'),
  ('audit-2', '2026-08-05 09:05:00+00', 'team-acme', 'user-grace', 'grace@example.test', '203.0.113.8',  'run.dispatch',    'run',       'run-running',    'success', NULL),
  ('audit-3', '2026-08-05 09:10:00+00', 'team-acme', '',           '',                   '198.51.100.4', 'token.use',       'api_token', 'token-revoked',  'denied',  '{"reason":"revoked"}');

INSERT INTO connector_commands (command_id, connector_id, payload, created_at, lease_holder, lease_expires_at, ephemeral) VALUES
  ('cmd-pending', 'conn-prod', '\x7b7d'::bytea, '2026-08-06 07:45:00+00', '',             NULL,                     false),
  ('cmd-leased',  'conn-prod', '\x7b7d'::bytea, '2026-08-06 07:46:00+00', 'api-replica-1', '2026-08-06 07:47:00+00', true);

INSERT INTO connector_command_replies (command_id, payload, created_at, connector_id) VALUES
  ('cmd-answered', '\x7b226f6b223a747275657d'::bytea, '2026-08-06 07:40:00+00', 'conn-prod');

INSERT INTO connector_revocations (connector_id, created_at) VALUES
  ('conn-retired', '2026-07-10 09:00:00+00');

INSERT INTO connector_assertion_jtis (jti, connector_id, not_after) VALUES
  ('jti-seed-0001', 'conn-prod', '2026-08-06 08:05:00+00');

INSERT INTO api_idempotent_writes (owner_id, key, request_hash, status, body, done, expires_at) VALUES
  ('team-acme', 'idem-run-0001', 'seedhash-idem-request', 202, '\x7b226964223a2272756e2d717565756564227d'::bytea, true, '2026-08-07 07:30:00+00');

INSERT INTO waitlist_alerts (email_hash, notified_at) VALUES
  ('seedhash-waitlist-1', '2026-07-20 09:00:00+00');
