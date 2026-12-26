"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  api,
  type SetupCheck,
  type SetupDiscovery,
  type SetupState,
} from "./api";
import { usePane } from "./useDialog";
import { useLeaveGuard } from "./settingsGuard";


const message = (e: unknown) => (e instanceof Error ? e.message : String(e));

// The instance admin's setup page: the sign-in provider for the whole install, and what else the install needs.
export function SetupModal() {
  const dialog = usePane();
  const [tab, setTab] = useState<"signin" | "checks">("signin");

  return (
    <div className="settings-pane">
      <div
        className="modal code"
        role="region"
        aria-label="Setup"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <h2>Setup</h2>
          <div className="code-actions">
          </div>
        </div>
        <div className="tabs" role="tablist" aria-label="Setup sections">
          <button
            role="tab"
            aria-selected={tab === "signin"}
            className={tab === "signin" ? "active" : ""}
            onClick={() => setTab("signin")}
          >
            Sign-in
          </button>
          <button
            role="tab"
            aria-selected={tab === "checks"}
            className={tab === "checks" ? "active" : ""}
            onClick={() => setTab("checks")}
          >
            Checks
          </button>
        </div>
        <div className="admin-body">
          {tab === "signin" ? <SignInTab /> : <ChecksTab />}
        </div>
      </div>
    </div>
  );
}

// What each provider needs filled in differently; the admin can still change every field after picking one.
const PRESETS = [
  {
    id: "okta",
    label: "Okta",
    name: "Okta",
    issuer: "https://your-org.okta.com",
    scopes: "openid email profile groups offline_access",
    groupsClaim: "groups",
    note: "Use the org URL, or https://your-org.okta.com/oauth2/default for a custom authorization server, which needs a groups claim added under Claims. On the org server, set the groups claim filter on the app's Sign On tab.",
  },
  {
    id: "entra",
    label: "Microsoft Entra ID",
    name: "Microsoft Entra ID",
    issuer: "https://login.microsoftonline.com/<tenant id>/v2.0",
    scopes: "openid email profile offline_access",
    groupsClaim: "groups",
    note: "Name your own tenant, not common. Add the groups claim under Token configuration, limited to groups assigned to the application, and the email optional claim. Groups arrive as object ids.",
  },
] as const;

function SignInTab() {
  const [state, setState] = useState<SetupState | null>(null);
  const [error, setError] = useState<string | null>(null);
  const errorRef = useRef<HTMLParagraphElement>(null);
  useEffect(() => {
    if (error) errorRef.current?.focus();
  }, [error]);
  const [busy, setBusy] = useState(false);
  const [issuer, setIssuer] = useState("");
  const [clientId, setClientId] = useState("");
  const [clientSecret, setClientSecret] = useState("");
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState("openid email profile");
  const [groupsClaim, setGroupsClaim] = useState("groups");
  const [found, setFound] = useState<SetupDiscovery | null>(null);
  const [preset, setPreset] = useState<(typeof PRESETS)[number] | null>(null);
  // Issuer and client id come back from the server, so only a secret typed and not yet saved is at risk.
  useLeaveGuard(clientSecret ? "The client secret you typed is not saved yet." : null);

  const load = useCallback(async () => {
    try {
      setState(await api.setupState());
    } catch (e) {
      setError(message(e));
    }
  }, []);

  useEffect(() => {
    void load();
    // The test sign-in runs in a popup, so the pane reads again when the admin comes back to it.
    window.addEventListener("focus", load);
    return () => window.removeEventListener("focus", load);
  }, [load]);

  // Fill the form once from what is saved.
  const saved = state?.config;
  useEffect(() => {
    if (!saved) return;
    setIssuer(saved.issuer);
    setClientId(saved.clientId);
    setName(saved.name);
    setScopes(saved.scopes || "openid email profile");
    setGroupsClaim(saved.groupsClaim || "groups");
  }, [saved?.issuer, saved?.clientId]); // eslint-disable-line react-hooks/exhaustive-deps

  async function run(fn: () => Promise<void>) {
    setBusy(true);
    setError(null);
    try {
      await fn();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }

  const discover = () =>
    run(async () => {
      setFound(await api.setupDiscover(issuer));
    });

  const save = () =>
    run(async () => {
      setState(
        await api.setupSaveOIDC({ issuer, clientId, clientSecret, name, scopes, groupsClaim }),
      );
      setClientSecret("");
    });

  const enforce = (on: boolean) =>
    run(async () => {
      setState(await api.setupEnforce(on));
    });

  if (!state) return error ? <p className="modal-error">{error}</p> : <p className="modal-hint">Loading…</p>;

  if (state.envManaged) {
    return (
      <p className="modal-hint" data-testid="setup-env-managed">
        This server is set up from its environment (OIDC_ISSUER), and that takes the place of this page.
        Remove it from the chart values to manage sign-in here.
      </p>
    );
  }

  const ready = state.tested && !state.enforced;
  return (
    <div className="setup-signin">
      {error && (
        <p className="modal-error" role="alert" tabIndex={-1} ref={errorRef}>
          {error}
        </p>
      )}
      <p className="modal-hint">
        Sign people in through your own OpenID Connect provider: Okta, Entra ID, Keycloak, Dex. Nothing here needs a
        Helm upgrade or a restart.
      </p>

      <section className="admin-section">
        <h3>1. Provider</h3>
        <div className="team-form team-form-wrap" role="group" aria-label="Provider presets">
          {PRESETS.map((p) => (
            <button
              key={p.id}
              type="button"
              aria-pressed={preset?.id === p.id}
              onClick={() => {
                setPreset(p);
                setName(p.name);
                setScopes(p.scopes);
                setGroupsClaim(p.groupsClaim);
                setFound(null);
              }}
            >
              {p.label}
            </button>
          ))}
        </div>
        {preset && (
          <p className="sso-step-note" data-testid="setup-preset-note">
            {preset.note}
          </p>
        )}
        <div className="team-form team-form-wrap">
          <input
            className="team-form-grow"
            aria-label="Issuer URL"
            placeholder={preset?.issuer ?? "https://idp.dagweave.com"}
            value={issuer}
            onChange={(e) => {
              setIssuer(e.target.value);
              setFound(null);
            }}
          />
          <button type="button" disabled={busy || !issuer.trim()} onClick={discover}>
            Read discovery
          </button>
        </div>
        {found &&
          ("ok" in found && found.ok ? (
            <p className="sso-step-note" data-testid="setup-discovery-ok">
              Found {found.issuer}. Sign-in goes to {found.authorizationEndpoint}.
            </p>
          ) : (
            <p className="modal-error" data-testid="setup-discovery-error">
              {"error" in found ? found.error : ""}
            </p>
          ))}
        <div className="team-form team-form-wrap">
          <input
            className="team-form-grow"
            aria-label="Client ID"
            placeholder="Client ID"
            value={clientId}
            onChange={(e) => setClientId(e.target.value)}
          />
          <input
            className="team-form-grow"
            aria-label="Client secret"
            type="password"
            autoComplete="off"
            placeholder={saved?.hasSecret ? "Saved. Type to replace." : "Client secret"}
            value={clientSecret}
            onChange={(e) => setClientSecret(e.target.value)}
          />
        </div>
        <div className="team-form team-form-wrap">
          <input
            className="team-form-grow"
            aria-label="Button label"
            placeholder="Button label, such as Okta"
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <input
            className="team-form-grow"
            aria-label="Scopes"
            placeholder="Scopes"
            value={scopes}
            onChange={(e) => setScopes(e.target.value)}
          />
          <input
            className="team-form-grow"
            aria-label="Groups claim"
            placeholder="Groups claim"
            value={groupsClaim}
            onChange={(e) => setGroupsClaim(e.target.value)}
          />
        </div>
        <p className="sso-step-note">Register both of these as redirect URIs on the client:</p>
        <ul className="setup-uris">
          {state.redirectUris.map((u) => (
            <li key={u}>
              <code>{u}</code>
            </li>
          ))}
        </ul>
        <div className="team-form">
          <button
            type="button"
            className="primary"
            disabled={busy || !issuer.trim() || !clientId.trim() || (!clientSecret && !saved?.hasSecret)}
            onClick={save}
          >
            Save
          </button>
        </div>
      </section>

      <section className="admin-section">
        <h3>2. Test sign-in</h3>
        <div className="team-form">
          <button
            type="button"
            className={saved && !state.tested ? "primary" : undefined}
            disabled={!saved}
            onClick={() =>
              window.open(
                `${api.base}/api/admin/setup/oidc/test`,
                "dagweave-setup-test",
                "width=520,height=640",
              )
            }
          >
            Test sign-in
          </button>
        </div>
        <p className="sso-step-note" data-testid="setup-test-status">
          {!saved
            ? "Save the provider first."
            : state.tested
              ? `Signed in as ${state.testedEmail || "an account with no verified address"}.`
              : "Not tested against these settings yet."}
        </p>
        {state.tested && (
          <div data-testid="setup-groups">
            {state.groups.length === 0 ? (
              <p className="sso-step-note">
                That sign-in carried no groups. Check that the provider puts a {groupsClaim || "groups"} claim in the
                ID token, or nobody is added by group.
              </p>
            ) : (
              <table className="admin-table">
                <thead>
                  <tr>
                    <th>Group from the provider</th>
                    <th>Team group</th>
                    <th>Role</th>
                  </tr>
                </thead>
                <tbody>
                  {state.groups.map((g) =>
                    g.mappings.length === 0 ? (
                      <tr key={g.group}>
                        <td>{g.group}</td>
                        <td colSpan={2} className="setup-unmapped">
                          Not mapped by any team yet
                        </td>
                      </tr>
                    ) : (
                      g.mappings.map((m) => (
                        <tr key={g.group + m.teamId + m.groupName}>
                          <td>{g.group}</td>
                          <td>
                            {m.teamName} / {m.groupName}
                          </td>
                          <td>{m.role}</td>
                        </tr>
                      ))
                    ),
                  )}
                </tbody>
              </table>
            )}
          </div>
        )}
      </section>

      <section className="admin-section">
        <h3>3. Turn it on</h3>
        <div className="team-form">
          {state.enforced ? (
            <button type="button" disabled={busy} onClick={() => enforce(false)}>
              Turn off
            </button>
          ) : (
            <button type="button" className={ready ? "primary" : undefined} disabled={busy || !state.tested} onClick={() => enforce(true)}>
              Turn on
            </button>
          )}
        </div>
        <p className="sso-step-note" data-testid="setup-live-status">
          {state.enforced
            ? "On. People can sign in with this provider now."
            : state.tested
              ? "Tested. Turning it on adds the sign-in button straight away."
              : "Run a test sign-in first. A client that has not signed anyone in stays off."}
        </p>
      </section>
    </div>
  );
}

function ChecksTab() {
  const [checks, setChecks] = useState<SetupCheck[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(() => {
    setChecks(null);
    api
      .setupChecks()
      .then((r) => setChecks(r.checks))
      .catch((e) => setError(message(e)));
  }, []);
  useEffect(load, [load]);

  if (error) return <p className="modal-error">{error}</p>;
  if (!checks) return <p className="modal-hint">Checking…</p>;
  return (
    <div data-testid="setup-checks">
      <ul className="setup-checks">
        {checks.map((c) => (
          <li key={c.id} className={c.ok ? "setup-check ok" : "setup-check fail"} data-testid={`setup-check-${c.id}`}>
            <span className="setup-check-mark" aria-hidden="true">
              {c.ok ? "\u2713" : "\u2717"}
            </span>
            <span className="setup-check-name">{c.name}</span>
            <span className="setup-check-state">{c.ok ? "ok" : "needs attention"}</span>
            <p className="setup-check-detail">{c.detail}</p>
          </li>
        ))}
      </ul>
      <div className="team-form">
        <button type="button" onClick={load}>
          Check again
        </button>
      </div>
    </div>
  );
}
