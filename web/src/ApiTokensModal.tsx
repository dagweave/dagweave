"use client";

import { useCallback, useEffect, useState } from "react";
import { api, type ApiToken, type ApiUsage, type ApiUsageHistory } from "./api";
import { copyText } from "./yamlActions";
import { usePane } from "./useDialog";
import { useLeaveGuard } from "./settingsGuard";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { rollUpReads } from "./tokenReads";
import { timeAgo } from "./timeAgo";
import {
  EXPIRY_CHOICES,
  EditScopesDialog,
  ScopeCell,
  ScopePicker,
  fmtDate,
  tokenState,
  type ScopeEdit,
} from "./tokenParts";
import { TeamTokensPanel } from "./TeamTokensPanel";



// The counters sweep at 31 days, so the wider choice is the whole of what is kept.
const READ_WINDOWS = [
  { days: 7, label: "Last 7 days" },
  { days: 31, label: "Last 31 days" },
];

// API tokens: list, mint, revoke, and the live budget the public API enforces.
export function ApiTokensModal() {
  const [tab, setTab] = useState<"personal" | "team">("personal");
  const [tokens, setTokens] = useState<ApiToken[]>([]);
  const [usage, setUsage] = useState<ApiUsage | null>(null);
  const [history, setHistory] = useState<ApiUsageHistory | null>(null);
  const [readDays, setReadDays] = useState(READ_WINDOWS[0].days);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // Mint form.
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<string[]>(["runs:read"]);
  const [expiryDays, setExpiryDays] = useState(90);

  // Held in memory only; the server stores a hash and cannot hand this back.
  const [minted, setMinted] = useState<ApiToken | null>(null);
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  const [editing, setEditing] = useState<ScopeEdit | null>(null);

  // The token is shown once, so leaving before it is copied would lose it for good.
  useLeaveGuard(
    minted?.token && !copied
      ? "The new token is not copied yet. You won't see it again."
      : name.trim()
        ? "The token name you typed is not saved yet."
        : null,
  );
  const dialog = usePane();

  const load = useCallback(async () => {
    try {
      const [list, budget] = await Promise.all([
        api.listApiTokens(),
        api.apiTokenUsage(),
      ]);
      setTokens(list);
      setUsage(budget);
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoaded(true);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  // A failed read stays null: an empty table would claim nothing was ever read.
  useEffect(() => {
    let live = true;
    api
      .apiTokenUsageHistory(readDays)
      .then((h) => {
        if (live) setHistory(h);
      })
      .catch(() => {
        if (live) setHistory(null);
      });
    return () => {
      live = false;
    };
  }, [readDays]);

  async function mint() {
    setBusy(true);
    setError(null);
    try {
      const created = await api.createApiToken(name.trim(), scopes, expiryDays);
      setMinted(created);
      setCopied(false);
      setName("");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  function revoke(t: ApiToken) {
    const used = t.lastUsedAt ? `Last used ${timeAgo(t.lastUsedAt)}. ` : "";
    setConfirming({
      title: `Revoke ${t.name || "this token"}?`,
      body: `${used}Anything using it fails on its next call. You can't undo this.`,
      action: "Revoke",
      run: () => doRevoke(t),
    });
  }

  async function doRevoke(t: ApiToken) {
    setBusy(true);
    setError(null);
    try {
      await api.revokeApiToken(t.id);
      setMinted((m) => (m?.id === t.id ? null : m));
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  // The write is async and can fail, so Copied is set only once it lands.
  // This token is shown once, so a button that says it took a copy it did not take
  // is how somebody loses one.
  async function copyToken() {
    if (!minted?.token) return;
    try {
      await copyText(minted.token);
      setCopied(true);
      setCopyFailed(false);
    } catch {
      setCopied(false);
      setCopyFailed(true);
    }
  }

  return (
    <div className="settings-pane">
      <div
        className="modal code"
        role="region"
        aria-label="API tokens"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <h2>API tokens</h2>
          <div className="code-actions">
          </div>
        </div>

        <div
          className="tabs token-tabs"
          role="tablist"
          aria-label="Whose tokens"
        >
          <button
            role="tab"
            aria-selected={tab === "personal"}
            className={tab === "personal" ? "active" : ""}
            onClick={() => setTab("personal")}
          >
            Personal
          </button>
          <button
            role="tab"
            aria-selected={tab === "team"}
            className={tab === "team" ? "active" : ""}
            onClick={() => setTab("team")}
          >
            Team
          </button>
        </div>

        {tab === "personal" ? (
          <p className="modal-hint">
            Personal tokens let scripts call the public API as you. Each one can
            only do what its scopes allow, and never more than you can. It stops
            working if you leave the team.
          </p>
        ) : (
          <p className="modal-hint">
            A team token is for CI and other automation. It belongs to the team,
            so it keeps working when people leave, and runs show its name. Owners
            and Admins manage them.
          </p>
        )}

        {error && <p className="modal-error">{error}</p>}

        {minted?.token && (
          <div className="token-reveal">
            <p className="token-reveal-warning">
              Copy this token now. You won&apos;t be able to see it again.
            </p>
            <code className="token-plaintext">{minted.token}</code>
            {copyFailed && (
              <p className="modal-error" data-testid="token-copy-failed">
                Couldn&apos;t copy to the clipboard. Select the token and copy
                it yourself before you close this.
              </p>
            )}
            <ApiExample token={minted} />
            <div className="token-reveal-actions">
              <button onClick={() => void copyToken()}>
                {copied ? "Copied" : "Copy"}
              </button>
              <button className="primary" onClick={() => setMinted(null)}>
                Done
              </button>
            </div>
          </div>
        )}

        {tab === "team" && (
          <TeamTokensPanel
            onMinted={(t) => {
              setMinted(t);
              setCopied(false);
              setCopyFailed(false);
            }}
            onRevoked={(id) => setMinted((m) => (m?.id === id ? null : m))}
            confirm={setConfirming}
            editScopes={setEditing}
          />
        )}

        {tab === "personal" && (
          <>
            <form
              className="token-mint"
              onSubmit={(e) => {
                e.preventDefault();
                if (name.trim()) void mint();
              }}
            >
              <div className="token-mint-row">
                <input
                  type="text"
                  aria-label="Token name"
                  aria-describedby="token-name-hint"
                  placeholder="What is this token for?"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
                <label>
                  Expires
                  <select
                    aria-label="Expires"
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
                  disabled={busy || scopes.length === 0}
                  aria-disabled={!name.trim() || undefined}
                >
                  {busy ? "Creating…" : "Create token"}
                </button>
              </div>
              <p className="modal-hint" id="token-name-hint">
                Name the token so you can tell it apart later.
              </p>
              <ScopePicker scopes={scopes} onChange={setScopes} />
            </form>

            {!loaded ? (
              <p className="modal-hint">Loading…</p>
            ) : tokens.length === 0 ? (
              <p className="modal-hint">
                No tokens yet. Create one to start calling the API.
              </p>
            ) : (
              <ul className="workflow-list data-list token-list">
                <li className="data-head">
                  <span className="token-state">State</span>
                  <span className="token-name">Name</span>
                  <span className="token-scope-list">Scopes</span>
                  <span className="token-created">Created</span>
                  <span className="token-used">Last used</span>
                  <span className="token-expires">Expires</span>
                  <span className="row-acts" />
                </li>
                {tokens.map((t) => (
                  <TokenRow
                    key={t.id}
                    token={t}
                    busy={busy}
                    onEdit={() =>
                      setEditing({
                        token: t,
                        save: async (next) => {
                          await api.updateApiTokenScopes(t.id, next);
                          await load();
                        },
                      })
                    }
                    onRevoke={() => revoke(t)}
                  />
                ))}
              </ul>
            )}

            {/* Below the list, and only once there is a token: above the form they buried the one thing a newcomer came to do. */}
            {tokens.length > 0 && usage && <UsageStrip usage={usage} />}

            {tokens.length > 0 && history && (
              <ReadHistory
                history={history}
                tokens={tokens}
                days={readDays}
                onDays={setReadDays}
              />
            )}
          </>
        )}
      </div>

      {confirming && (
        <ConfirmDialog
          confirmation={confirming}
          onClose={() => setConfirming(null)}
        />
      )}

      {editing && (
        <EditScopesDialog edit={editing} onClose={() => setEditing(null)} />
      )}
    </div>
  );
}

// Where the token is used, with one call its scopes allow. The secret stays out of the command.
function ApiExample({ token }: { token: ApiToken }) {
  const base = `${window.location.origin}/api/v1`;
  const auth = `-H "Authorization: Bearer $DAGWEAVE_TOKEN"`;
  const starts = token.scopes.includes("runs:write");
  const reads = token.scopes.includes("runs:read");
  const path = token.scopes.includes("workflows:read") ? "/workflows" : reads ? "/runs" : null;
  return (
    <div className="token-example">
      <p className="modal-hint">
        API base address: <code>{base}</code>
      </p>
      {starts ? (
        <>
          <ExampleCall
            name="Start a run"
            curl={`curl -X POST ${auth} -H "Content-Type: application/json" -H "Idempotency-Key: $(uuidgen)" -d '{"connectorId":"CONNECTOR_ID","namespace":"NAMESPACE"}' ${base}/workflows/WORKFLOW_ID/run`}
          />
          <p className="modal-hint">
            WORKFLOW_ID is the end of the workflow&apos;s address, <code>/workflows/&lt;id&gt;</code>. For
            CONNECTOR_ID and NAMESPACE, send the same header to{" "}
            <code>{base}/workflows/WORKFLOW_ID/clusters</code>.
          </p>
          {reads ? (
            <>
              <ExampleCall name="Read its result" curl={`curl ${auth} ${base}/runs/RUN_ID`} />
              <p className="modal-hint">RUN_ID is the id that starting the run answers with.</p>
            </>
          ) : (
            <p className="modal-hint">Add Read runs to read the result.</p>
          )}
        </>
      ) : (
        path && <ExampleCall name="Example call" curl={`curl ${auth} ${base}${path}`} />
      )}
    </div>
  );
}

function ExampleCall({ name, curl }: { name: string; curl: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <>
      <pre className="token-curl" tabIndex={0} aria-label={name}>
        {curl}
      </pre>
      <button
        type="button"
        aria-label={name === "Example call" ? "Copy the example call" : `Copy ${name}`}
        onClick={() => void copyText(curl).then(() => setCopied(true), () => {})}
      >
        {copied ? "Copied" : "Copy"}
      </button>
    </>
  );
}

// A live gauge of the current window, not a history: the counters reset each window.
function UsageStrip({ usage }: { usage: ApiUsage }) {
  const minutes = Math.round(usage.windowSeconds / 60);
  const per = minutes === 1 ? "minute" : `${minutes} minutes`;
  return (
    <div className="token-usage">
      <span className="token-usage-title">Requests left this {per}</span>
      <UsageGauge
        label="You"
        limit={usage.user.limit}
        remaining={usage.user.remaining}
      />
      <UsageGauge
        label="Team"
        limit={usage.team.limit}
        remaining={usage.team.remaining}
      />
    </div>
  );
}

function UsageGauge({
  label,
  limit,
  remaining,
}: {
  label: string;
  limit: number;
  remaining: number;
}) {
  const used = Math.max(0, limit - remaining);
  const pct = limit > 0 ? Math.min(100, (used / limit) * 100) : 0;
  return (
    <div className="token-usage-gauge">
      <span className="token-usage-label">{label}</span>
      <span className="token-usage-bar">
        <span className="token-usage-fill" style={{ width: `${pct}%` }} />
      </span>
      <span className="token-usage-count">
        {remaining} of {limit}
      </span>
    </div>
  );
}

// The counters read back: which token called which endpoint, how often, when it
// started and when it stopped, and what was turned away.
function ReadHistory({
  history,
  tokens,
  days,
  onDays,
}: {
  history: ApiUsageHistory;
  tokens: ApiToken[];
  days: number;
  onDays: (days: number) => void;
}) {
  const rows = rollUpReads(history, tokens);
  return (
    <div className="token-reads">
      <div className="token-reads-head">
        <span className="token-usage-title">What these tokens read</span>
        <select
          aria-label="Read history window"
          value={days}
          onChange={(e) => onDays(Number(e.target.value))}
        >
          {READ_WINDOWS.map((w) => (
            <option key={w.days} value={w.days}>
              {w.label}
            </option>
          ))}
        </select>
      </div>
      <p className="token-reads-note">
        Calls per token per hour. Each call is also in the audit log.
      </p>
      {rows.length === 0 ? (
        <p className="modal-hint">Nothing read in the last {days} days.</p>
      ) : (
        <ul className="workflow-list data-list token-read-list">
          <li className="data-head">
            <span>Token</span>
            <span>Endpoint</span>
            <span className="calls">Calls</span>
            <span>Refused</span>
            <span>First (UTC)</span>
            <span>Last (UTC)</span>
          </li>
          {rows.map((r) => (
            <li className="data-row" key={`${r.tokenId}/${r.endpoint}`}>
              <span className="row-name" title={r.tokenName}>
                {r.tokenName}
              </span>
              <span className="row-mono" title={r.endpoint}>
                {r.endpoint}
              </span>
              <span className="token-read-calls">{r.calls}</span>
              <span
                className={`token-read-refused${r.refused.length ? " refused" : ""}`}
              >
                {r.refused.length === 0
                  ? "—"
                  : r.refused.map((f) => `${f.calls} ${f.label}`).join(", ")}
              </span>
              <span className="row-mono">{r.first}</span>
              <span className="row-mono">{r.last}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function TokenRow({
  token,
  busy,
  onEdit,
  onRevoke,
}: {
  token: ApiToken;
  busy: boolean;
  onEdit: () => void;
  onRevoke: () => void;
}) {
  const { dead, state } = tokenState(token);
  const name = token.name || "Unnamed";
  return (
    <li className="data-row token-row">
      <span className={`token-state row-state${state.cls}`}>
        <span className="row-state-mark" aria-hidden="true">
          {state.mark}
        </span>
        {state.word}
      </span>
      <span className="token-name row-name" title={name}>
        {name}
      </span>
      <ScopeCell
        className="token-scope-list row-mono"
        label="Scopes"
        scopes={token.scopes}
      />
      <span className="token-created row-mono" data-label="Created">{fmtDate(token.createdAt)}</span>
      <span className="token-used row-mono" data-label="Last used">
        {token.lastUsedAt ? timeAgo(token.lastUsedAt) : "Never"}
      </span>
      <span className="token-expires row-mono" data-label="Expires">
        {token.expiresAt ? fmtDate(token.expiresAt) : "Never"}
      </span>
      {/* Rendered empty on a dead row too, so the right edge stays straight. */}
      <div className="row-acts">
        {!dead && (
          <>
            <button disabled={busy} onClick={onEdit}>
              Edit scopes
            </button>
            <button className="danger" disabled={busy} onClick={onRevoke}>
              Revoke
            </button>
          </>
        )}
      </div>
    </li>
  );
}
