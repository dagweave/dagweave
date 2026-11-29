"use client";

import { useSearchParams } from "next/navigation";
import { Suspense, useCallback, useEffect, useState } from "react";
import { ApiError, AuthError, api, type DeviceLogin } from "../../src/api";
import { AuthScreen } from "../../src/AuthScreen";
import { Logo } from "../../src/Logo";

type Config = Awaited<ReturnType<typeof api.config>>;

// Where dagweave login sends a person. They sign in if they need to, see which
// machine the code belongs to and which team it joins, and approve or deny it.
type State =
  | { kind: "enter"; message?: string }
  | { kind: "working" }
  | { kind: "signin"; code: string }
  | { kind: "ask"; code: string; login: DeviceLogin }
  | { kind: "approved"; login: DeviceLogin }
  | { kind: "denied"; login: DeviceLogin }
  | { kind: "error"; message: string; signOut?: boolean };

// A personal team is called after its owner's address until somebody renames it.
function teamLabel(name: string): string {
  return /^[^\s@]+@[^\s@]+$/.test(name) ? `your personal team (${name})` : name;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function sentence(text: string): string {
  const t = text.charAt(0).toUpperCase() + text.slice(1);
  return /[.!?]$/.test(t) ? t : `${t}.`;
}

function DeviceContent() {
  const initial = useSearchParams().get("code") ?? "";
  const [state, setState] = useState<State>(initial ? { kind: "working" } : { kind: "enter" });
  const [config, setConfig] = useState<Config | null>(null);
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);

  const look = useCallback(async (code: string) => {
    setState({ kind: "working" });
    try {
      const login = await api.lookupDeviceLogin(code);
      setState({ kind: "ask", code, login });
    } catch (e) {
      if (e instanceof AuthError) setState({ kind: "signin", code });
      else if (e instanceof ApiError && e.status === 404) setState({ kind: "enter", message: sentence(e.message) });
      else setState({ kind: "error", message: sentence(message(e)) });
    }
  }, []);

  useEffect(() => {
    if (initial) void look(initial);
    api.config().then(setConfig, () => setConfig(null));
  }, [initial, look]);

  async function decide(code: string, login: DeviceLogin, verdict: "approve" | "deny") {
    setBusy(true);
    try {
      await (verdict === "approve" ? api.approveDeviceLogin(code) : api.denyDeviceLogin(code));
      setState(verdict === "approve" ? { kind: "approved", login } : { kind: "denied", login });
    } catch (e) {
      // The only 403 that a sign-out fixes is the team's Google rule.
      const sso = e instanceof ApiError && e.status === 403 && /Google/.test(e.message);
      setState({ kind: "error", message: sentence(message(e)), signOut: sso });
    } finally {
      setBusy(false);
    }
  }

  if (state.kind === "signin") {
    return (
      <AuthScreen
        initialConfig={config ?? undefined}
        configFailed={config === null}
        device={state.code}
        onSignedIn={() => void look(state.code)}
      />
    );
  }

  return (
    <div className="auth-screen">
      <div className="modal auth-card">
        <div className="auth-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </div>

        {state.kind === "working" && <p className="auth-hint">Checking your code…</p>}

        {state.kind === "enter" && (
          <form
            className="auth-invite"
            onSubmit={(e) => {
              e.preventDefault();
              void look(typed);
            }}
          >
            <p className="auth-title">Connect a machine</p>
            <label>
              Code from your terminal
              <input
                autoFocus
                required
                autoComplete="off"
                spellCheck={false}
                placeholder="ABCD-EFGH"
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
              />
            </label>
            {state.message && <p className="modal-error">{state.message}</p>}
            <button type="submit" className="primary auth-submit" disabled={typed.trim() === ""}>
              Continue
            </button>
          </form>
        )}

        {state.kind === "ask" && (
          <>
            <p className="auth-title">
              Let {state.login.machineName} run and report workflows as you in {teamLabel(state.login.teamName)}?
            </p>
            <p className="auth-hint">
              Only approve this if you just ran dagweave login on {state.login.machineName} and it showed the code{" "}
              <strong>{state.login.userCode}</strong>.
            </p>
            <button
              type="button"
              className="primary auth-submit"
              disabled={busy}
              onClick={() => void decide(state.code, state.login, "approve")}
            >
              Approve
            </button>
            <button
              type="button"
              className="auth-link"
              disabled={busy}
              onClick={() => void decide(state.code, state.login, "deny")}
            >
              Deny
            </button>
          </>
        )}

        {state.kind === "approved" && (
          <p className="auth-hint">
            {state.login.machineName} is connected. You can close this tab and go back to your terminal.
          </p>
        )}

        {state.kind === "denied" && (
          <p className="auth-hint">
            Denied. {state.login.machineName} won't be connected. If you didn't run dagweave login yourself, nothing else is
            needed. You can close this tab.
          </p>
        )}

        {state.kind === "error" && (
          <>
            <p className="modal-error">{state.message}</p>
            {state.signOut && (
              <button
                type="button"
                className="primary auth-submit"
                onClick={() => void api.logout().then(() => void look(initial || typed))}
              >
                Sign out
              </button>
            )}
          </>
        )}
      </div>
    </div>
  );
}

export default function DevicePage() {
  return (
    <Suspense fallback={<div className="auth-screen" />}>
      <DeviceContent />
    </Suspense>
  );
}
