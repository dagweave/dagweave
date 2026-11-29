--
-- PostgreSQL database dump
--

\restrict crKNk32Kz4blJ1IOxJzJwBh9aU3zyZxNebdag7xsVOeoA842teYQNNMpc2uh3bZ

-- Dumped from database version 18.4 (Debian 18.4-1.pgdg13+1)
-- Dumped by pg_dump version 18.4 (Debian 18.4-1.pgdg13+1)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: api_idempotent_writes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_idempotent_writes (
    owner_id text NOT NULL,
    key text NOT NULL,
    request_hash text NOT NULL,
    status integer DEFAULT 0 NOT NULL,
    body bytea,
    done boolean DEFAULT false NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: api_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_tokens (
    id text NOT NULL,
    user_id text NOT NULL,
    team_id text DEFAULT ''::text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    token_hash text NOT NULL,
    scopes text[] DEFAULT '{}'::text[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone,
    last_used_at timestamp with time zone,
    revoked_at timestamp with time zone
);


--
-- Name: audit_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.audit_events (
    id text NOT NULL,
    occurred_at timestamp with time zone DEFAULT now() NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    actor_user_id text DEFAULT ''::text NOT NULL,
    actor_email text DEFAULT ''::text NOT NULL,
    actor_ip text DEFAULT ''::text NOT NULL,
    action text NOT NULL,
    object_type text DEFAULT ''::text NOT NULL,
    object_id text DEFAULT ''::text NOT NULL,
    outcome text NOT NULL,
    details jsonb
);


--
-- Name: connector_assertion_jtis; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.connector_assertion_jtis (
    jti text NOT NULL,
    connector_id text NOT NULL,
    not_after timestamp with time zone NOT NULL
);


--
-- Name: connector_command_replies; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.connector_command_replies (
    command_id text NOT NULL,
    payload bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL
);


--
-- Name: connector_commands; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.connector_commands (
    command_id text NOT NULL,
    seq bigint NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    payload bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    lease_holder text DEFAULT ''::text NOT NULL,
    lease_expires_at timestamp with time zone,
    ephemeral boolean DEFAULT false NOT NULL
);


--
-- Name: connector_commands_seq_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.connector_commands_seq_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: connector_commands_seq_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.connector_commands_seq_seq OWNED BY public.connector_commands.seq;


--
-- Name: connector_revocations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.connector_revocations (
    connector_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: connectors; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.connectors (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    name text NOT NULL,
    enrollment_token_hash text NOT NULL,
    enrolled boolean DEFAULT false NOT NULL,
    public_key bytea,
    connector_version text DEFAULT ''::text NOT NULL,
    cluster_id text DEFAULT ''::text NOT NULL,
    served_instances jsonb DEFAULT '[]'::jsonb NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_seen_at timestamp with time zone,
    enrolled_at timestamp with time zone,
    enrollment_expires_at timestamp with time zone,
    run_identity_templates jsonb DEFAULT '[]'::jsonb NOT NULL
);


--
-- Name: dispatch_scopes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.dispatch_scopes (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    argo_instance_id text DEFAULT ''::text NOT NULL,
    namespace text DEFAULT ''::text NOT NULL,
    ephemeral boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ephemeral_mode text DEFAULT ''::text NOT NULL
);


--
-- Name: ephemeral_namespaces; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ephemeral_namespaces (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    argo_instance_id text DEFAULT ''::text NOT NULL,
    name text NOT NULL,
    run_id text DEFAULT ''::text NOT NULL,
    group_id text DEFAULT ''::text NOT NULL,
    mode text DEFAULT 'group'::text NOT NULL,
    state text DEFAULT 'creating'::text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone
);


--
-- Name: group_members; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.group_members (
    group_id text NOT NULL,
    user_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: groups; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.groups (
    id text NOT NULL,
    team_id text NOT NULL,
    name text NOT NULL,
    source text DEFAULT 'manual'::text NOT NULL,
    idp_group_id text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: installed_templates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installed_templates (
    owner_id text DEFAULT ''::text NOT NULL,
    argo_instance_id text DEFAULT ''::text NOT NULL,
    namespace text DEFAULT ''::text NOT NULL,
    wft_name text NOT NULL,
    content_hash text NOT NULL,
    installed_at timestamp with time zone DEFAULT now() NOT NULL,
    cluster_scoped boolean DEFAULT false NOT NULL
);


--
-- Name: mfa_pending_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mfa_pending_tokens (
    token_hash text NOT NULL,
    user_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    attempts integer DEFAULT 0 NOT NULL
);


--
-- Name: mfa_recovery_codes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mfa_recovery_codes (
    code_hash text NOT NULL,
    user_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    used_at timestamp with time zone
);


--
-- Name: mfa_totp; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mfa_totp (
    user_id text NOT NULL,
    secret text,
    pending_secret text,
    confirmed_at timestamp with time zone
);


--
-- Name: relation_tuples; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.relation_tuples (
    object_type text NOT NULL,
    object_id text NOT NULL,
    relation text NOT NULL,
    subject_type text NOT NULL,
    subject_id text NOT NULL,
    subject_relation text DEFAULT ''::text NOT NULL
);


--
-- Name: runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runs (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    workflow_id text DEFAULT ''::text NOT NULL,
    command_id text DEFAULT ''::text NOT NULL,
    argo_namespace text DEFAULT ''::text NOT NULL,
    argo_name text DEFAULT ''::text NOT NULL,
    argo_uid text DEFAULT ''::text NOT NULL,
    argo_instance_id text DEFAULT ''::text NOT NULL,
    phase text DEFAULT ''::text NOT NULL,
    message text DEFAULT ''::text NOT NULL,
    progress text DEFAULT ''::text NOT NULL,
    nodes jsonb,
    artifacts jsonb,
    logs jsonb,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    trigger_id text DEFAULT ''::text NOT NULL,
    source text DEFAULT ''::text NOT NULL,
    actor_id text DEFAULT ''::text NOT NULL,
    resources jsonb,
    root_cause_node text DEFAULT ''::text NOT NULL,
    root_cause_message text DEFAULT ''::text NOT NULL,
    params jsonb,
    test boolean DEFAULT false NOT NULL,
    manifest text DEFAULT ''::text NOT NULL,
    ir_hash text DEFAULT ''::text NOT NULL,
    adopted boolean DEFAULT false NOT NULL
);


--
-- Name: sa_spec_scopes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sa_spec_scopes (
    sa_spec_id text NOT NULL,
    scope_id text NOT NULL
);


--
-- Name: sa_specs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sa_specs (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    name text NOT NULL,
    version integer DEFAULT 1 NOT NULL,
    state text DEFAULT 'draft'::text NOT NULL,
    template_id text DEFAULT ''::text NOT NULL,
    params jsonb DEFAULT '{}'::jsonb NOT NULL,
    subject_type text DEFAULT ''::text NOT NULL,
    subject_id text DEFAULT ''::text NOT NULL,
    created_by text DEFAULT ''::text NOT NULL,
    decided_by text DEFAULT ''::text NOT NULL,
    decided_at timestamp with time zone,
    decision_note text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sessions (
    token_hash text NOT NULL,
    user_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    active_team_id text,
    last_seen_at timestamp with time zone DEFAULT now() NOT NULL,
    impersonator_user_id text,
    impersonation_expires_at timestamp with time zone
);


--
-- Name: sources; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sources (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    name text NOT NULL,
    type text NOT NULL,
    secret_ref text DEFAULT ''::text NOT NULL,
    config jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: team_invites; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.team_invites (
    id text NOT NULL,
    team_id text NOT NULL,
    email text NOT NULL,
    role text NOT NULL,
    token_hash text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    accepted_at timestamp with time zone
);


--
-- Name: team_members; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.team_members (
    team_id text NOT NULL,
    user_id text NOT NULL,
    role text DEFAULT 'viewer'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: teams; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.teams (
    id text NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    slug text,
    plan text DEFAULT 'free'::text NOT NULL,
    personal boolean DEFAULT false NOT NULL,
    stripe_customer_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    notify_on_failure boolean DEFAULT false NOT NULL,
    notify_email text,
    slack_webhook_url text,
    dispatch_scoping text DEFAULT 'off'::text NOT NULL,
    sa_auto_approve boolean DEFAULT false NOT NULL
);


--
-- Name: triggers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.triggers (
    id text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    workflow_id text DEFAULT ''::text NOT NULL,
    connector_id text DEFAULT ''::text NOT NULL,
    namespace text DEFAULT ''::text NOT NULL,
    argo_instance_id text DEFAULT ''::text NOT NULL,
    type text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    cron_spec text DEFAULT ''::text NOT NULL,
    next_fire_at timestamp with time zone,
    last_fired_at timestamp with time zone,
    secret_hash text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    signing_key text DEFAULT ''::text NOT NULL,
    git_repo text DEFAULT ''::text NOT NULL,
    git_branch text DEFAULT ''::text NOT NULL,
    git_event text DEFAULT 'push'::text NOT NULL,
    config jsonb,
    last_error text DEFAULT ''::text NOT NULL,
    dispatch_scope_id text DEFAULT ''::text NOT NULL
);


--
-- Name: user_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_tokens (
    token_hash text NOT NULL,
    user_id text NOT NULL,
    kind text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id text NOT NULL,
    email text NOT NULL,
    password_hash text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    stripe_customer_id text,
    github_id text,
    email_verified boolean DEFAULT false NOT NULL,
    default_team_id text,
    mfa_enabled boolean DEFAULT false NOT NULL
);


--
-- Name: waitlist_alerts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.waitlist_alerts (
    email_hash text NOT NULL,
    notified_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: webauthn_credentials; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webauthn_credentials (
    credential_id text NOT NULL,
    user_id text NOT NULL,
    public_key bytea NOT NULL,
    attestation_type text DEFAULT ''::text NOT NULL,
    aaguid bytea,
    sign_count bigint DEFAULT 0 NOT NULL,
    name text DEFAULT ''::text NOT NULL,
    credential text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: webauthn_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webauthn_sessions (
    session_key text NOT NULL,
    data text NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: workflow_template_refs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_template_refs (
    workflow_id text NOT NULL,
    wft_name text NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL
);


--
-- Name: workflow_templates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_templates (
    id text NOT NULL,
    base text NOT NULL,
    version integer NOT NULL,
    name text NOT NULL,
    content_hash text NOT NULL,
    body text NOT NULL,
    input_schema jsonb,
    vetted boolean DEFAULT false NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    visibility text DEFAULT 'private'::text NOT NULL,
    published boolean DEFAULT false NOT NULL
);


--
-- Name: workflows; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflows (
    id text NOT NULL,
    name text NOT NULL,
    folder text DEFAULT ''::text NOT NULL,
    ir jsonb NOT NULL,
    owner_id text DEFAULT ''::text NOT NULL,
    labels text[] DEFAULT '{}'::text[] NOT NULL
);


--
-- Name: connector_commands seq; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connector_commands ALTER COLUMN seq SET DEFAULT nextval('public.connector_commands_seq_seq'::regclass);


--
-- Name: api_idempotent_writes api_idempotent_writes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_idempotent_writes
    ADD CONSTRAINT api_idempotent_writes_pkey PRIMARY KEY (owner_id, key);


--
-- Name: api_tokens api_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_tokens
    ADD CONSTRAINT api_tokens_pkey PRIMARY KEY (id);


--
-- Name: api_tokens api_tokens_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_tokens
    ADD CONSTRAINT api_tokens_token_hash_key UNIQUE (token_hash);


--
-- Name: audit_events audit_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.audit_events
    ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);


--
-- Name: connector_assertion_jtis connector_assertion_jtis_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connector_assertion_jtis
    ADD CONSTRAINT connector_assertion_jtis_pkey PRIMARY KEY (jti);


--
-- Name: connector_command_replies connector_command_replies_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connector_command_replies
    ADD CONSTRAINT connector_command_replies_pkey PRIMARY KEY (command_id);


--
-- Name: connector_commands connector_commands_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connector_commands
    ADD CONSTRAINT connector_commands_pkey PRIMARY KEY (command_id);


--
-- Name: connector_revocations connector_revocations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connector_revocations
    ADD CONSTRAINT connector_revocations_pkey PRIMARY KEY (connector_id);


--
-- Name: connectors connectors_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.connectors
    ADD CONSTRAINT connectors_pkey PRIMARY KEY (id);


--
-- Name: dispatch_scopes dispatch_scopes_owner_id_connector_id_argo_instance_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dispatch_scopes
    ADD CONSTRAINT dispatch_scopes_owner_id_connector_id_argo_instance_id_name_key UNIQUE (owner_id, connector_id, argo_instance_id, namespace);


--
-- Name: dispatch_scopes dispatch_scopes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.dispatch_scopes
    ADD CONSTRAINT dispatch_scopes_pkey PRIMARY KEY (id);


--
-- Name: ephemeral_namespaces ephemeral_namespaces_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ephemeral_namespaces
    ADD CONSTRAINT ephemeral_namespaces_pkey PRIMARY KEY (id);


--
-- Name: group_members group_members_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.group_members
    ADD CONSTRAINT group_members_pkey PRIMARY KEY (group_id, user_id);


--
-- Name: groups groups_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.groups
    ADD CONSTRAINT groups_pkey PRIMARY KEY (id);


--
-- Name: groups groups_team_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.groups
    ADD CONSTRAINT groups_team_id_name_key UNIQUE (team_id, name);


--
-- Name: installed_templates installed_templates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installed_templates
    ADD CONSTRAINT installed_templates_pkey PRIMARY KEY (owner_id, argo_instance_id, namespace, wft_name, content_hash, cluster_scoped);


--
-- Name: mfa_pending_tokens mfa_pending_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_pending_tokens
    ADD CONSTRAINT mfa_pending_tokens_pkey PRIMARY KEY (token_hash);


--
-- Name: mfa_recovery_codes mfa_recovery_codes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_recovery_codes
    ADD CONSTRAINT mfa_recovery_codes_pkey PRIMARY KEY (code_hash);


--
-- Name: mfa_totp mfa_totp_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_totp
    ADD CONSTRAINT mfa_totp_pkey PRIMARY KEY (user_id);


--
-- Name: relation_tuples relation_tuples_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.relation_tuples
    ADD CONSTRAINT relation_tuples_pkey PRIMARY KEY (object_type, object_id, relation, subject_type, subject_id, subject_relation);


--
-- Name: runs runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runs
    ADD CONSTRAINT runs_pkey PRIMARY KEY (id);


--
-- Name: sa_spec_scopes sa_spec_scopes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sa_spec_scopes
    ADD CONSTRAINT sa_spec_scopes_pkey PRIMARY KEY (sa_spec_id, scope_id);


--
-- Name: sa_specs sa_specs_owner_id_name_version_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sa_specs
    ADD CONSTRAINT sa_specs_owner_id_name_version_key UNIQUE (owner_id, name, version);


--
-- Name: sa_specs sa_specs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sa_specs
    ADD CONSTRAINT sa_specs_pkey PRIMARY KEY (id);


--
-- Name: sessions sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (token_hash);


--
-- Name: sources sources_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sources
    ADD CONSTRAINT sources_pkey PRIMARY KEY (id);


--
-- Name: team_invites team_invites_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_invites
    ADD CONSTRAINT team_invites_pkey PRIMARY KEY (id);


--
-- Name: team_invites team_invites_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_invites
    ADD CONSTRAINT team_invites_token_hash_key UNIQUE (token_hash);


--
-- Name: team_members team_members_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_members
    ADD CONSTRAINT team_members_pkey PRIMARY KEY (team_id, user_id);


--
-- Name: teams teams_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.teams
    ADD CONSTRAINT teams_pkey PRIMARY KEY (id);


--
-- Name: teams teams_slug_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.teams
    ADD CONSTRAINT teams_slug_key UNIQUE (slug);


--
-- Name: triggers triggers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.triggers
    ADD CONSTRAINT triggers_pkey PRIMARY KEY (id);


--
-- Name: user_tokens user_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_tokens
    ADD CONSTRAINT user_tokens_pkey PRIMARY KEY (token_hash);


--
-- Name: users users_email_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_email_key UNIQUE (email);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: waitlist_alerts waitlist_alerts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.waitlist_alerts
    ADD CONSTRAINT waitlist_alerts_pkey PRIMARY KEY (email_hash);


--
-- Name: webauthn_credentials webauthn_credentials_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webauthn_credentials
    ADD CONSTRAINT webauthn_credentials_pkey PRIMARY KEY (credential_id);


--
-- Name: webauthn_sessions webauthn_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webauthn_sessions
    ADD CONSTRAINT webauthn_sessions_pkey PRIMARY KEY (session_key);


--
-- Name: workflow_template_refs workflow_template_refs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_template_refs
    ADD CONSTRAINT workflow_template_refs_pkey PRIMARY KEY (workflow_id, wft_name);


--
-- Name: workflow_templates workflow_templates_owner_id_base_content_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_templates
    ADD CONSTRAINT workflow_templates_owner_id_base_content_hash_key UNIQUE (owner_id, base, content_hash);


--
-- Name: workflow_templates workflow_templates_owner_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_templates
    ADD CONSTRAINT workflow_templates_owner_id_name_key UNIQUE (owner_id, name);


--
-- Name: workflow_templates workflow_templates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_templates
    ADD CONSTRAINT workflow_templates_pkey PRIMARY KEY (id);


--
-- Name: workflows workflows_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflows
    ADD CONSTRAINT workflows_pkey PRIMARY KEY (id);


--
-- Name: group_members_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX group_members_user_idx ON public.group_members USING btree (user_id);


--
-- Name: idx_api_idempotent_writes_expires; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_idempotent_writes_expires ON public.api_idempotent_writes USING btree (expires_at);


--
-- Name: idx_api_tokens_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_api_tokens_user ON public.api_tokens USING btree (user_id);


--
-- Name: idx_audit_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_audit_owner ON public.audit_events USING btree (owner_id, occurred_at DESC);


--
-- Name: idx_connector_assertion_jtis_not_after; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connector_assertion_jtis_not_after ON public.connector_assertion_jtis USING btree (not_after);


--
-- Name: idx_connector_command_replies_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connector_command_replies_created ON public.connector_command_replies USING btree (created_at);


--
-- Name: idx_connector_commands_claim; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connector_commands_claim ON public.connector_commands USING btree (connector_id, seq);


--
-- Name: idx_connector_commands_seq; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connector_commands_seq ON public.connector_commands USING btree (seq);


--
-- Name: idx_connector_revocations_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connector_revocations_created ON public.connector_revocations USING btree (created_at);


--
-- Name: idx_connectors_public_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_connectors_public_key ON public.connectors USING btree (public_key) WHERE (public_key IS NOT NULL);


--
-- Name: idx_connectors_token_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_connectors_token_hash ON public.connectors USING btree (enrollment_token_hash);


--
-- Name: idx_ephemeral_namespaces_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ephemeral_namespaces_name ON public.ephemeral_namespaces USING btree (owner_id, name);


--
-- Name: idx_ephemeral_namespaces_open; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ephemeral_namespaces_open ON public.ephemeral_namespaces USING btree (expires_at) WHERE (state <> 'deleted'::text);


--
-- Name: idx_ephemeral_namespaces_run; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ephemeral_namespaces_run ON public.ephemeral_namespaces USING btree (owner_id, run_id);


--
-- Name: idx_runs_adopted; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_adopted ON public.runs USING btree (owner_id, created_at DESC) WHERE adopted;


--
-- Name: idx_runs_adopted_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_runs_adopted_uid ON public.runs USING btree (owner_id, connector_id, argo_uid) WHERE adopted;


--
-- Name: idx_runs_argo_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_argo_uid ON public.runs USING btree (argo_uid);


--
-- Name: idx_runs_command_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_command_id ON public.runs USING btree (command_id);


--
-- Name: idx_runs_failed; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_failed ON public.runs USING btree (owner_id, workflow_id, created_at DESC) WHERE (phase = ANY (ARRAY['FAILED'::text, 'ERROR'::text]));


--
-- Name: idx_runs_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_owner ON public.runs USING btree (owner_id, created_at DESC);


--
-- Name: idx_runs_owner_workflow; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_runs_owner_workflow ON public.runs USING btree (owner_id, workflow_id, created_at DESC);


--
-- Name: idx_sa_spec_scopes_scope; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sa_spec_scopes_scope ON public.sa_spec_scopes USING btree (scope_id);


--
-- Name: idx_team_invites_team; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_team_invites_team ON public.team_invites USING btree (team_id) WHERE (accepted_at IS NULL);


--
-- Name: idx_triggers_due; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_triggers_due ON public.triggers USING btree (next_fire_at) WHERE (enabled AND (type = 'cron'::text));


--
-- Name: idx_triggers_github; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_triggers_github ON public.triggers USING btree (git_repo, git_branch) WHERE (enabled AND (type = 'github'::text));


--
-- Name: idx_triggers_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_triggers_owner ON public.triggers USING btree (owner_id, created_at DESC);


--
-- Name: idx_triggers_workflow; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_triggers_workflow ON public.triggers USING btree (workflow_id, owner_id);


--
-- Name: idx_workflow_template_refs_wft; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_template_refs_wft ON public.workflow_template_refs USING btree (owner_id, wft_name);


--
-- Name: idx_workflow_templates_base_version; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_templates_base_version ON public.workflow_templates USING btree (owner_id, base, version);


--
-- Name: idx_workflows_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflows_owner ON public.workflows USING btree (owner_id, id);


--
-- Name: mfa_recovery_codes_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX mfa_recovery_codes_user_idx ON public.mfa_recovery_codes USING btree (user_id);


--
-- Name: relation_tuples_subject_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX relation_tuples_subject_idx ON public.relation_tuples USING btree (subject_type, subject_id, object_type);


--
-- Name: sessions_user_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sessions_user_id_idx ON public.sessions USING btree (user_id);


--
-- Name: team_members_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX team_members_user_idx ON public.team_members USING btree (user_id);


--
-- Name: user_tokens_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX user_tokens_user_idx ON public.user_tokens USING btree (user_id);


--
-- Name: users_github_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX users_github_id_idx ON public.users USING btree (github_id) WHERE (github_id IS NOT NULL);


--
-- Name: webauthn_credentials_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX webauthn_credentials_user_idx ON public.webauthn_credentials USING btree (user_id);


--
-- Name: api_tokens api_tokens_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_tokens
    ADD CONSTRAINT api_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: group_members group_members_group_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.group_members
    ADD CONSTRAINT group_members_group_id_fkey FOREIGN KEY (group_id) REFERENCES public.groups(id) ON DELETE CASCADE;


--
-- Name: group_members group_members_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.group_members
    ADD CONSTRAINT group_members_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: groups groups_team_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.groups
    ADD CONSTRAINT groups_team_id_fkey FOREIGN KEY (team_id) REFERENCES public.teams(id) ON DELETE CASCADE;


--
-- Name: mfa_pending_tokens mfa_pending_tokens_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_pending_tokens
    ADD CONSTRAINT mfa_pending_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: mfa_recovery_codes mfa_recovery_codes_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_recovery_codes
    ADD CONSTRAINT mfa_recovery_codes_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: mfa_totp mfa_totp_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mfa_totp
    ADD CONSTRAINT mfa_totp_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: sa_spec_scopes sa_spec_scopes_sa_spec_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sa_spec_scopes
    ADD CONSTRAINT sa_spec_scopes_sa_spec_id_fkey FOREIGN KEY (sa_spec_id) REFERENCES public.sa_specs(id) ON DELETE CASCADE;


--
-- Name: sessions sessions_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: team_invites team_invites_team_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_invites
    ADD CONSTRAINT team_invites_team_id_fkey FOREIGN KEY (team_id) REFERENCES public.teams(id) ON DELETE CASCADE;


--
-- Name: team_members team_members_team_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_members
    ADD CONSTRAINT team_members_team_id_fkey FOREIGN KEY (team_id) REFERENCES public.teams(id) ON DELETE CASCADE;


--
-- Name: team_members team_members_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_members
    ADD CONSTRAINT team_members_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: user_tokens user_tokens_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_tokens
    ADD CONSTRAINT user_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: webauthn_credentials webauthn_credentials_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webauthn_credentials
    ADD CONSTRAINT webauthn_credentials_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

\unrestrict crKNk32Kz4blJ1IOxJzJwBh9aU3zyZxNebdag7xsVOeoA842teYQNNMpc2uh3bZ

