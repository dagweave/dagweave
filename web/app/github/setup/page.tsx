"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ApiError, AuthError, api } from "../../../src/api";
import { Logo } from "../../../src/Logo";

// Reads the id out of a bare number or a pasted settings URL; it is the tail of both.
function installationIdFrom(text: string): number {
  const tail = text.trim().replace(/\/+$/, "").replace(/^.*\//, "");
  return /^\d+$/.test(tail) ? Number(tail) : 0;
}

// The claim's refusals, in the words of the person who has to act on them.
function claimError(e: unknown): string {
  // A trip to GitHub and back can outlive a session, and this page has no shell to hand it off to.
  if (e instanceof AuthError) {
    return "You're not signed in any more. Sign in on another tab and press Connect again, or start over from Git integration in settings.";
  }
  if (!(e instanceof ApiError)) {
    return e instanceof Error ? e.message : String(e);
  }
  switch (e.status) {
    case 403:
      // Two refusals share this status; the RBAC one is generic, so anything else is GitHub's.
      return e.message === "you do not have permission to perform this action"
        ? "You need to be an owner or admin of this team to connect a GitHub account. Nothing changed."
        : "GitHub doesn't list that installation for you. Sign in to GitHub as somebody who can administer it, then try again.";
    case 409:
      return "Another team has already connected that installation. An owner of that team can disconnect it under Git integration in settings, then you can connect it here.";
    case 429:
      return `${e.message}. Disconnect one under Git integration in settings, or connect this account on another team. Nothing changed.`;
    case 503:
      // Our own half of the app is unfinished, and they are here because it let them get this far.
      return "Couldn't connect GitHub because Dagweave's GitHub app is only half set up here. That's on us, not you. GitHub kept the access you granted, so start again from Git integration in settings once we've fixed it.";
    default:
      return e.message || "That didn't work. Start again from Git integration in settings.";
  }
}

// Where GitHub sends somebody back after they install or reconfigure the dagweave
// app. The redirect carries an authorization code, and usually the installation id
// too. The claim needs both, and GitHub only documents the code, so a missing id is
// asked for and a missing code is explained. The page never claims on load: the code
// is single-use proof that whoever holds it can administer the installation, and a
// claim fired by a URL alone would let anybody who can open a link in your browser
// bind your team to their GitHub account. You press the button.
export default function GitHubSetupPage() {
  const [ready, setReady] = useState(false);
  const [code, setCode] = useState("");
  const [idText, setIdText] = useState("");
  const [idFromGitHub, setIdFromGitHub] = useState(false);
  const [busy, setBusy] = useState(false);
  const [account, setAccount] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [team, setTeam] = useState<string | null>(null);

  // Client-only, like the verify landing, so the page needs no Suspense boundary.
  useEffect(() => {
    const q = new URLSearchParams(window.location.search);
    const sent = q.get("installation_id") ?? "";
    setCode(q.get("code") ?? "");
    setIdText(sent);
    setIdFromGitHub(sent !== "");
    setReady(true);
    api
      .listTeams()
      .then(({ teams, activeTeamId }) => setTeam(teams.find((t) => t.id === activeTeamId)?.name ?? null))
      .catch(() => {});
  }, []);

  const installationId = installationIdFrom(idText);

  async function connect(e: React.FormEvent) {
    e.preventDefault();
    if (!code || !installationId) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.claimGitInstallation(installationId, code);
      setAccount(res.account);
    } catch (err) {
      setError(claimError(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-screen">
      <div className="modal auth-card">
        <div className="auth-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </div>
        <h2>Connect GitHub</h2>

        {!ready ? (
          <p className="auth-hint">Reading what GitHub sent back…</p>
        ) : account ? (
          <>
            <p className="auth-hint">
              Connected to {account}. Its repositories now show up in Push to Git, and
              GitHub triggers on that account will fire.
            </p>
            <Link className="primary auth-submit" href="/">
              Back to Dagweave
            </Link>
          </>
        ) : !code ? (
          <>
            <p className="modal-error">
              GitHub didn't send back an authorization code, so we can't confirm you
              administer this installation. Turn on "Request user authorization (OAuth)
              during installation" in the Dagweave GitHub app's settings on GitHub.
            </p>
            <Link className="primary auth-submit" href="/">
              Back to Dagweave
            </Link>
          </>
        ) : (
          <form onSubmit={connect}>
            {idFromGitHub ? (
              <p className="auth-hint">
                GitHub sent you back for installation {idText}. Connect it to {team ?? "this team"} so
                pushes on that account can fire your GitHub triggers.
              </p>
            ) : (
              <>
                <p className="auth-hint">
                  GitHub didn't say which installation you just set up. Open your
                  installations on GitHub, click Configure next to dagweave, and paste
                  the number from the end of the address bar.
                </p>
                <label>
                  Installation
                  <input
                    type="text"
                    autoFocus
                    required
                    value={idText}
                    placeholder="12345678"
                    onChange={(ev) => setIdText(ev.target.value)}
                  />
                </label>
              </>
            )}

            {team && (
              <p className="auth-hint" data-testid="claim-team">
                It connects to {team}, the team you&apos;re working in. For a different team, switch
                to it in Dagweave and start again from Git integration in settings.
              </p>
            )}

            {error && <p className="modal-error">{error}</p>}

            <button
              type="submit"
              className="primary auth-submit"
              disabled={busy || !installationId}
            >
              {busy ? "Connecting…" : "Connect installation"}
            </button>
            <Link className="auth-link" href="/">
              Back to Dagweave
            </Link>
          </form>
        )}
      </div>
    </div>
  );
}
