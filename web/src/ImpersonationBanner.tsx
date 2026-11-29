"use client";

import { useEffect, useState } from "react";
import { api } from "./api";

// Shown across the top of the app while a superadmin is impersonating a user.
// It names the target being acted as and offers a one-click
// "Stop impersonating" that ends the read-mostly, audited session and returns the
// admin to their own identity; a full reload re-runs the SSR session resolution.
export function ImpersonationBanner({
  targetEmail,
  adminEmail,
  expiresAt,
}: {
  targetEmail?: string;
  adminEmail?: string;
  expiresAt?: string;
}) {
  const [busy, setBusy] = useState(false);
  const [now, setNow] = useState(() => Date.now());

  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), 15_000);
    return () => window.clearInterval(t);
  }, []);

  const minsLeft = expiresAt
    ? Math.max(0, Math.ceil((new Date(expiresAt).getTime() - now) / 60_000))
    : null;

  async function stop() {
    setBusy(true);
    try {
      await api.stopImpersonation();
      window.location.reload();
    } catch {
      setBusy(false);
    }
  }

  return (
    <div className="impersonation-banner" role="alert">
      <span>
        Impersonating <strong>{targetEmail ?? "a user"}</strong>
        {adminEmail ? ` as ${adminEmail}` : ""}. This session is read-only and audited
        {minsLeft === null ? "." : `, ${minsLeft} min left.`}
      </span>
      <button type="button" className="verify-banner-btn" onClick={stop} disabled={busy}>
        {busy ? "Stopping…" : "Stop impersonating"}
      </button>
    </div>
  );
}
