"use client";

import { useCallback, useEffect, useState } from "react";
import {
  api,
  ApiError,
  type ApiToken,
  type GitHubTrust,
  type GitHubTrustRule,
} from "./api";
import { type Confirmation } from "./ConfirmDialog";
import { timeAgo } from "./timeAgo";
import {
  EXPIRY_CHOICES,
  ScopeCell,
  ScopePicker,
  fmtDate,
  tokenState,
  type ScopeEdit,
} from "./tokenParts";
import { copyText } from "./yamlActions";

// Team tokens and GitHub trust rules for the active team. The server decides who
// sees them, and this words its refusal.
type Props = {
  onMinted: (t: ApiToken) => void;
  onRevoked: (id: string) => void;
  confirm: (c: Confirmation) => void;
  editScopes: (e: ScopeEdit) => void;
};

// 403 and 404 mean different things to the reader, so each has its own sentence.
function refusal(e: unknown): string | null {
  if (!(e instanceof ApiError)) return null;
  switch (e.status) {
    case 403:
      return "Only the team's Owners and Admins can see and manage team tokens.";
    case 404:
      return "Team tokens aren't available on this install.";
  }
  return null;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export function TeamTokensPanel({
  onMinted,
  onRevoked,
  confirm,
  editScopes,
}: Props) {
  const [tokens, setTokens] = useState<ApiToken[]>([]);
  const [trust, setTrust] = useState<GitHubTrust | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [refused, setRefused] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState("");

  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<string[]>(["runs:read"]);
  const [expiryDays, setExpiryDays] = useState(90);

  const [repository, setRepository] = useState("");
  const [ref, setRef] = useState("");
  const [environment, setEnvironment] = useState("");
  const [ruleScopes, setRuleScopes] = useState<string[]>(["runs:write"]);

  const load = useCallback(async () => {
    try {
      const list = await api.listTeamTokens();
      setTokens(list);
      setRefused(null);
      // An install without trust rules answers 404 here and still has team tokens.
      setTrust(await api.listGitHubTrust().catch(() => null));
      setError(null);
    } catch (e) {
      const said = refusal(e);
      if (said) setRefused(said);
      else setError(message(e));
    } finally {
      setLoaded(true);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function run(action: () => Promise<void>) {
    setBusy(true);
    setError(null);
    try {
      await action();
      await load();
    } catch (e) {
      setError(refusal(e) ?? message(e));
    } finally {
      setBusy(false);
    }
  }

  const mint = () =>
    run(async () => {
      const created = await api.createTeamToken(
        name.trim(),
        scopes,
        expiryDays,
      );
      onMinted(created);
      setName("");
    });

  const addRule = () =>
    run(async () => {
      await api.createGitHubTrust({
        repository: repository.trim(),
        ref: ref.trim(),
        environment: environment.trim(),
        scopes: ruleScopes,
      });
      setRepository("");
      setRef("");
      setEnvironment("");
    });

  function revoke(t: ApiToken) {
    confirm({
      title: `Revoke ${t.name}?`,
      body: "Anything using it fails on its next call, for everyone on the team. You can't undo this.",
      action: "Revoke",
      run: () =>
        run(async () => {
          await api.revokeTeamToken(t.id);
          onRevoked(t.id);
        }),
    });
  }

  function removeRule(r: GitHubTrustRule) {
    confirm({
      title: `Stop trusting ${r.repository}?`,
      body: "Its jobs can no longer get a token. Tokens they already have run out within 15 minutes.",
      action: "Remove",
      run: () => run(() => api.deleteGitHubTrust(r.id)),
    });
  }

  if (!loaded) return <p className="modal-hint">Loading…</p>;
  if (refused) {
    return (
      <p className="modal-hint" data-testid="team-tokens-refused">
        {refused}
      </p>
    );
  }

  return (
    <>
      {error && <p className="modal-error">{error}</p>}

      <form
        className="token-mint"
        onSubmit={(e) => {
          e.preventDefault();
          void mint();
        }}
      >
        <div className="token-mint-row">
          <input
            type="text"
            aria-label="Team token name"
            placeholder="Name it, for example ci-provisioner"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <label>
            Expires
            <select
              aria-label="Team token expires"
              value={expiryDays}
              onChange={(e) => setExpiryDays(Number(e.target.value))}
            >
              {EXPIRY_CHOICES.map((c) => (
                <option key={c.days} value={c.days}>
                  {c.label}
                </option>
              ))}
            </select>
          </label>
          <button
            className="primary"
            type="submit"
            disabled={busy || scopes.length === 0 || name.trim() === ""}
          >
            Create team token
          </button>
        </div>
        <ScopePicker
          scopes={scopes}
          onChange={setScopes}
          label="Team token scopes"
        />
      </form>

      {tokens.length === 0 ? (
        <p className="modal-hint">No team tokens yet.</p>
      ) : (
        <ul className="workflow-list data-list token-list team-token-list">
          <li className="data-head">
            <span>State</span>
            <span>Name</span>
            <span>Scopes</span>
            <span>Created by</span>
            <span>Last used</span>
            <span>Expires</span>
            <span className="row-acts" />
          </li>
          {tokens.map((t) => {
            const { dead, state } = tokenState(t);
            return (
              <li className="data-row token-row" key={t.id}>
                <span className={`token-state row-state${state.cls}`}>
                  <span className="row-state-mark" aria-hidden="true">
                    {state.mark}
                  </span>
                  {state.word}
                </span>
                <span className="row-name" title={t.name}>
                  {t.name}
                </span>
                <ScopeCell className="row-mono" label="Scopes" scopes={t.scopes} />
                <span className="row-mono" title={t.createdByEmail} data-label="Created by">
                  {t.createdByEmail || "A former member"}
                </span>
                <span className="row-mono" data-label="Last used">
                  {t.lastUsedAt ? timeAgo(t.lastUsedAt) : "Never"}
                </span>
                <span className="row-mono" data-label="Expires">
                  {t.expiresAt ? fmtDate(t.expiresAt) : "Never"}
                </span>
                <div className="row-acts">
                  {!dead && (
                    <>
                      <button
                        disabled={busy}
                        onClick={() =>
                          editScopes({
                            token: t,
                            save: async (next) => {
                              await api.updateTeamTokenScopes(t.id, next);
                              await load();
                            },
                          })
                        }
                      >
                        Edit scopes
                      </button>
                      <button
                        className="danger"
                        disabled={busy}
                        onClick={() => revoke(t)}
                      >
                        Revoke
                      </button>
                    </>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      )}

      {trust && (
        <section className="github-trust" aria-label="GitHub Actions">
          <h3>GitHub Actions, with no token to store</h3>
          <p className="modal-hint">
            Let workflows in a GitHub repository call Dagweave without keeping a token in GitHub.
            Add the repository below, then put this step in its workflow. Each run gets a token
            that lasts 15 minutes. Pin a branch or an environment so pull requests can&apos;t use it.
          </p>
          <div className="github-trust-snippet">
            <pre>
              <code>{githubStep(trust.teamId, trust.audience)}</code>
            </pre>
            <button
              type="button"
              onClick={() =>
                copyText(githubStep(trust.teamId, trust.audience)).then(
                  () => setCopied("Copied"),
                  () => setCopied("Couldn't copy"),
                )
              }
            >
              {copied || "Copy"}
            </button>
          </div>
          <form
            className="token-mint"
            onSubmit={(e) => {
              e.preventDefault();
              void addRule();
            }}
          >
            <div className="token-mint-row">
              <input
                type="text"
                aria-label="Repository"
                placeholder="owner/repository"
                value={repository}
                onChange={(e) => setRepository(e.target.value)}
              />
              <input
                type="text"
                aria-label="Ref"
                placeholder="Any ref, or refs/heads/main"
                value={ref}
                onChange={(e) => setRef(e.target.value)}
              />
              <input
                type="text"
                aria-label="Environment"
                placeholder="Any environment"
                value={environment}
                onChange={(e) => setEnvironment(e.target.value)}
              />
              <button
                className="primary"
                type="submit"
                disabled={
                  busy || ruleScopes.length === 0 || repository.trim() === ""
                }
              >
                Trust repository
              </button>
            </div>
            <ScopePicker
              scopes={ruleScopes}
              onChange={setRuleScopes}
              label="Trust rule scopes"
            />
          </form>
          {trust.rules.length === 0 ? (
            <p className="modal-hint">No repositories trusted yet.</p>
          ) : (
            <ul className="workflow-list data-list github-trust-list">
              <li className="data-head">
                <span>Repository</span>
                <span>Ref</span>
                <span>Environment</span>
                <span>Scopes</span>
                <span className="row-acts" />
              </li>
              {trust.rules.map((r) => (
                <li className="data-row" key={r.id}>
                  <span className="row-name" title={r.repository}>
                    {r.repository}
                  </span>
                  <span className="row-mono">{r.ref || "Any"}</span>
                  <span className="row-mono">{r.environment || "Any"}</span>
                  <ScopeCell className="row-mono" scopes={r.scopes} />
                  <div className="row-acts">
                    <button
                      disabled={busy}
                      onClick={() =>
                        editScopes({
                          token: { name: r.repository, scopes: r.scopes },
                          note: "Jobs get the new scopes from their next token. A token a job already has keeps its scopes until it runs out, within 15 minutes.",
                          save: async (next) => {
                            await api.updateGitHubTrustScopes(r.id, next);
                            await load();
                          },
                        })
                      }
                    >
                      Edit scopes
                    </button>
                    <button
                      className="danger"
                      disabled={busy}
                      onClick={() => removeRule(r)}
                    >
                      Remove
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
    </>
  );
}

// The workflow step that swaps a job's GitHub ID token for a Dagweave one.
function githubStep(teamId: string, audience: string): string {
  const api = typeof window === "undefined" ? "" : window.location.origin;
  return `permissions:
  id-token: write

steps:
  - name: Get a Dagweave token
    run: |
      ID_TOKEN=$(curl -sSf -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \\
        "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=${audience}" | jq -r .value)
      TOKEN=$(curl -sSf -X POST ${api}/api/v1/oidc/github/token \\
        -H "Content-Type: application/json" \\
        -d "{\\"idToken\\":\\"$ID_TOKEN\\",\\"teamId\\":\\"${teamId}\\"}" | jq -r .token)
      echo "::add-mask::$TOKEN"
      echo "DAGWEAVE_TOKEN=$TOKEN" >> "$GITHUB_ENV"`;
}
