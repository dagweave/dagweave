"use client";

import { useState } from "react";
import { api } from "./api";

// Shown across the top of the editor when the signed-in user has not confirmed
// their email and the server has verification enabled. An unverified account is
// capped at one workflow of ten nodes (enforced server-side); this prompts them
// to verify and lets them re-send the link.
//
// App.tsx swallows the email-verification gate on autosave and shows no error,
// because this banner already explains the limit. A user whose eleventh node
// fails to save is told why here or nowhere.
//
// No browser test covers it: its condition is a signed-in user who is unverified,
// and on a server with verification on nothing produces that pair (signup returns
// no session, and login refuses while !u.EmailVerified). The state belongs to
// sessions that predate verification being switched on, which is what
// api/TestALegacyUnverifiedSessionIsStillCapped covers. A browser test would need a
// fixture that seeds a legacy session.
export function VerifyBanner({ unsaved = false }: { unsaved?: boolean }) {
  const [sent, setSent] = useState(false);
  const [busy, setBusy] = useState(false);

  async function resend() {
    setBusy(true);
    try {
      await api.resendVerification();
      setSent(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="verify-banner" role="status">
      <span>
        {sent
          ? "Verification link sent. Check your inbox."
          : unsaved
            ? "Your latest changes aren't saved. Verify your email to save them."
            : "Verify your email to build more than one workflow or go past ten steps."}
      </span>
      <button type="button" className="verify-banner-btn" onClick={resend} disabled={busy || sent}>
        {busy ? "Sending…" : "Resend link"}
      </button>
    </div>
  );
}
