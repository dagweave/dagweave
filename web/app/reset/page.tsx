"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ApiError, api } from "../../src/api";
import { Logo } from "../../src/Logo";

// Landing for the emailed password-reset link (/reset?token=...). It shows a
// new-password form and submits the token + password to the API. The token is
// read from the URL on mount (client-only) so the page needs no Suspense
// boundary.
export default function ResetPage() {
  const [token, setToken] = useState<string | null | undefined>(undefined);
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [spent, setSpent] = useState(false);
  const [done, setDone] = useState(false);

  useEffect(() => {
    setToken(new URLSearchParams(window.location.search).get("token"));
  }, []);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!token) return;
    setBusy(true);
    setError(null);
    try {
      await api.resetPassword(token, password);
      setDone(true);
    } catch (err) {
      if (err instanceof ApiError && err.status >= 500) {
        setError(
          "Something went wrong on our side, so your password wasn't changed. Try again in a minute.",
        );
      } else if (err instanceof ApiError && err.status === 400 && password.length >= 8) {
        // Past the length check the server's only 400 is a link it won't take.
        setSpent(true);
      } else {
        setError(err instanceof Error ? err.message : "Couldn't reset your password.");
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="auth-screen">
      <form className="modal auth-card" onSubmit={submit}>
        <div className="auth-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </div>

        {done ? (
          <>
            <p className="auth-hint">Your password has been reset. You can now sign in.</p>
            <Link className="primary auth-submit" href="/">
              Go to sign in
            </Link>
          </>
        ) : token === null || spent ? (
          <>
            <p className="modal-error">This reset link has expired or was already used.</p>
            <Link className="primary auth-submit" href="/?forgot=1">
              Request a new one
            </Link>
          </>
        ) : (
          <>
            <p className="auth-hint">Choose a new password.</p>
            <label>
              New password
              <input
                type="password"
                autoComplete="new-password"
                required
                minLength={8}
                value={password}
                placeholder="At least 8 characters"
                onChange={(e) => setPassword(e.target.value)}
              />
            </label>
            {error && <p className="modal-error">{error}</p>}
            <button
              type="submit"
              className="primary auth-submit"
              disabled={busy || password.length < 8}
            >
              {busy ? "Resetting…" : "Reset password"}
            </button>
          </>
        )}
      </form>
    </div>
  );
}
