"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useCallback, useEffect, useState } from "react";
import { ApiError, AuthError, api, type InviteLookup } from "../../src/api";
import { AuthScreen } from "../../src/AuthScreen";
import { Logo } from "../../src/Logo";

type Config = Awaited<ReturnType<typeof api.config>>;

// Somebody signed in accepts and lands in the team. Somebody signed out is asked
// for a password (the emailed link makes the account in that one step), to sign
// in (the address has an account), or for a sign-in link (the owner's copy of the
// link, which proves no mailbox).
type State =
  | { kind: "working" }
  | { kind: "joined" }
  | { kind: "create"; invite: InviteLookup }
  | { kind: "signin"; invite: InviteLookup }
  | { kind: "otherAccount"; message: string }
  | { kind: "error"; message: string };

// A personal team is called after its owner's address until somebody renames it.
function teamLabel(name: string): string {
  return /^[^\s@]+@[^\s@]+$/.test(name) ? `${name}'s team` : name;
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function InviteContent() {
  const token = useSearchParams().get("token");
  const [state, setState] = useState<State>({ kind: "working" });
  const [config, setConfig] = useState<Config | null>(null);

  const land = () => {
    setState({ kind: "joined" });
    // A full navigation, so the server renders the workspace on the team just joined.
    window.location.href = "/";
  };

  const accept = useCallback(async () => {
    if (!token) {
      setState({ kind: "error", message: "This invite link is missing its token." });
      return;
    }
    try {
      await api.acceptInvite(token);
      land();
    } catch (e) {
      if (e instanceof ApiError && e.status === 403) {
        setState({ kind: "otherAccount", message: message(e) });
        return;
      }
      if (!(e instanceof AuthError)) {
        setState({ kind: "error", message: message(e) });
        return;
      }
      try {
        const invite = await api.lookupInvite(token);
        setState({ kind: invite.account ? "signin" : "create", invite });
      } catch (err) {
        setState({ kind: "error", message: message(err) });
      }
    }
  }, [token]);

  useEffect(() => {
    void accept();
    api.config().then(setConfig, () => setConfig(null));
  }, [accept]);

  if (state.kind === "signin" && token) {
    return (
      <AuthScreen
        initialConfig={config ?? undefined}
        configFailed={config === null}
        invite={{ token, email: state.invite.email, teamName: teamLabel(state.invite.teamName) }}
        onSignedIn={() => void accept()}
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

        {state.kind === "working" && <p className="auth-hint">Opening your invite…</p>}

        {state.kind === "joined" && <p className="auth-hint">You're in. Taking you to the team…</p>}

        {state.kind === "create" && token && (
          <CreateAccount token={token} invite={state.invite} config={config} onJoined={land} />
        )}

        {state.kind === "otherAccount" && (
          <>
            <p className="modal-error">{state.message}</p>
            <p className="auth-hint">Sign out, then open the invite link again to use the address it was sent to.</p>
            <button
              type="button"
              className="primary auth-submit"
              onClick={() => void api.logout().then(() => accept())}
            >
              Sign out
            </button>
          </>
        )}

        {state.kind === "error" && (
          <>
            <p className="modal-error">{state.message}</p>
            <Link className="primary auth-submit" href="/">
              Back to Dagweave
            </Link>
          </>
        )}
      </div>
    </div>
  );
}

function CreateAccount({
  token,
  invite,
  config,
  onJoined,
}: {
  token: string;
  invite: InviteLookup;
  config: Config | null;
  onJoined: () => void;
}) {
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [linkSent, setLinkSent] = useState(false);
  const team = teamLabel(invite.teamName);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError(null);
    try {
      if (invite.direct) {
        await api.joinFromInvite(token, password);
        onJoined();
      } else {
        await api.signupFromInvite(token);
        setLinkSent(true);
      }
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form className="auth-invite" onSubmit={(e) => void submit(e)}>
      <p className="auth-title">Create your account to join {team}</p>
      <label>
        Email
        <input type="email" autoComplete="email" readOnly value={invite.email} />
      </label>
      {invite.direct ? (
        <label>
          Password
          <input
            type="password"
            autoComplete="new-password"
            required
            autoFocus
            value={password}
            placeholder="At least 8 characters"
            onChange={(e) => setPassword(e.target.value)}
          />
        </label>
      ) : (
        <p className="auth-hint">
          {linkSent
            ? `A sign-in link is on its way to ${invite.email}. It brings you back here to join.`
            : `This is not the link from the invitation email, so we email ${invite.email} a sign-in link first.`}
        </p>
      )}

      {error && <p className="modal-error">{error}</p>}

      <button
        type="submit"
        className="primary auth-submit"
        disabled={busy || linkSent || (invite.direct && password.length === 0)}
      >
        {invite.direct
          ? busy
            ? "Creating your account…"
            : `Create account and join`
          : busy
            ? "Sending…"
            : "Email me a sign-in link"}
      </button>

      {config?.githubOAuth && (
        <>
          <div className="auth-divider">
            <span>or</span>
          </div>
          {/* A real navigation: the server keeps the invite in a cookie across GitHub and lands back here. */}
          <a className="auth-github" href={`${api.base}/api/auth/github?invite=${encodeURIComponent(token)}`}>
            Continue with GitHub
          </a>
        </>
      )}
    </form>
  );
}

export default function InvitePage() {
  return (
    <Suspense fallback={<div className="auth-screen" />}>
      <InviteContent />
    </Suspense>
  );
}
