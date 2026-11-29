"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ApiError, api } from "../../src/api";
import { Logo } from "../../src/Logo";

// Landing for the emailed verification link (/verify?token=...). It consumes the
// token against the API and reports the outcome. The token is read from the URL
// on mount (client-only) so the page needs no Suspense boundary.
//
// Clicking the link is a login as well as a confirmation: password login is shut
// to unverified accounts, so for a new account this is the way in. The reply says
// which happened, hence three outcomes. "seen" is a link whose address is already
// confirmed: it is spent and signs nobody in.
export default function VerifyPage() {
  const [state, setState] = useState<"working" | "ok" | "seen" | "spent" | "sso" | "outage">(
    "working",
  );
  // A link from an invite carries it, so signing in leads back to the team being joined.
  const [next, setNext] = useState("/");
  const [inviteQuery, setInviteQuery] = useState("");
  const [noPassword, setNoPassword] = useState(false);
  const [passwordLinkSent, setPasswordLinkSent] = useState(false);
  // Off until the config says otherwise, so the page never names a button the sign-in screen won't draw.
  const [githubOAuth, setGithubOAuth] = useState(false);
  const [email, setEmail] = useState("");
  const [resent, setResent] = useState(false);

  // The reset link is how a let-in account sets its first password: the mailbox proves it, as it did this link.
  async function sendPasswordLink() {
    setPasswordLinkSent(true);
    const me = await api.me().catch(() => null);
    if (me?.status === "authed") await api.requestPasswordReset(me.user.email);
  }

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const invite = params.get("invite");
    const token = params.get("token");
    api
      .config()
      .then((c) => setGithubOAuth(c.githubOAuth))
      .catch(() => {});
    if (!token) {
      setState("spent");
      return;
    }
    api
      .verifyEmail(token)
      .then((r) => {
        if (invite) setNext(`/invite?token=${encodeURIComponent(invite)}`);
        setNoPassword(r.noPassword === true);
        setState(r.alreadyVerified ? "seen" : "ok");
      })
      .catch((err) => {
        // The server reads everything before it spends the link, so after a 5xx the same link still works.
        if (err instanceof ApiError && err.status >= 500) setState("outage");
        else if (err instanceof ApiError && err.status === 403) {
          if (invite) setInviteQuery(`?invite=${encodeURIComponent(invite)}`);
          setState("sso");
        } else setState("spent");
      });
  }, []);

  return (
    <div className="auth-screen">
      <div className="modal auth-card">
        <div className="auth-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </div>
        {state === "working" && <p className="auth-hint">Verifying your email…</p>}
        {state === "ok" && (
          <>
            <p className="auth-hint">Your email is verified and you're signed in.</p>
            {noPassword && !githubOAuth && (
              <>
                <p className="auth-hint">
                  That link only works once. Set a password now so you can sign in again later.
                </p>
                {passwordLinkSent ? (
                  <p className="auth-hint">Check your email for a link to set a password.</p>
                ) : (
                  <button
                    type="button"
                    className="primary auth-submit"
                    onClick={() => void sendPasswordLink()}
                  >
                    Email me a link to set a password
                  </button>
                )}
              </>
            )}
            <Link className={noPassword && !githubOAuth ? "auth-link" : "primary auth-submit"} href={next}>
              {next === "/" ? "Go to Dagweave" : "Back to your invite"}
            </Link>
            {noPassword && githubOAuth && (
              <p className="auth-hint">
                That link only works once. To sign in again later, use Continue with GitHub with
                this address, or{" "}
                {passwordLinkSent ? (
                  "check your email for a link to set a password."
                ) : (
                  <button type="button" className="auth-link" onClick={() => void sendPasswordLink()}>
                    email me a link to set a password
                  </button>
                )}
              </p>
            )}
          </>
        )}
        {state === "seen" && (
          <>
            <p className="auth-hint">That address is already verified, so sign in as usual.</p>
            <Link className="primary auth-submit" href="/">
              Go to sign in
            </Link>
          </>
        )}
        {state === "sso" && (
          <>
            <p className="auth-hint">
              Your email is verified. Your team signs in with Google, so continue with Google to get in.
            </p>
            <a className="primary auth-submit" href={`${api.base}/api/auth/google${inviteQuery}`}>
              Continue with Google
            </a>
          </>
        )}
        {state === "outage" && (
          <>
            <p className="modal-error">
              Couldn't check that link. The problem is on our side and the link still works, so
              try again in a minute.
            </p>
            <button
              type="button"
              className="primary auth-submit"
              onClick={() => window.location.reload()}
            >
              Try again
            </button>
          </>
        )}
        {state === "spent" && (
          <form
            className="auth-resend"
            onSubmit={(e) => {
              e.preventDefault();
              setResent(true);
              void api.requestVerificationResend(email.trim());
            }}
          >
            <p className="modal-error">This verification link has expired or was already used.</p>
            {resent ? (
              <p className="auth-hint">
                If that address still needs verifying, a new link is on its way.
              </p>
            ) : (
              <>
                <label>
                  Email
                  <input
                    type="email"
                    autoComplete="email"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                  />
                </label>
                <button type="submit" className="primary auth-submit" disabled={!email.trim()}>
                  Send a new link
                </button>
              </>
            )}
            <Link className="auth-link" href="/">
              Back to sign in
            </Link>
          </form>
        )}
      </div>
    </div>
  );
}
