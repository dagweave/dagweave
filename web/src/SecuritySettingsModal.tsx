"use client";

import { useCallback, useEffect, useState } from "react";
import { copyText } from "./yamlActions";
import { api, ApiError, type Passkey } from "./api";
import { usePane } from "./useDialog";
import { routePath } from "./route";
import { useLeaveGuard } from "./settingsGuard";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";

type Props = {
  // Whether the server has two-factor on at all. The password is there either way.
  mfa: boolean;
  // Who is told where to look when it is off.
  instanceAdmin: boolean;
  onOpenSetup: () => void;
  // Called after MFA is turned on or off so the app can refresh its user state.
  onChanged: () => void;
};

// Enrollment moves idle -> enrolling (secret minted, awaiting a confirming code)
// -> codes (confirmed, showing the one-time recovery codes). The app and the
// passkeys are separate sections, because either one alone turns two-factor on.
type Phase = "idle" | "enrolling" | "codes";

// The account's own security: changing the password, and two-factor when the
// server has it on. Reads the user's current state on mount, walks a fresh user
// through QR enrollment + a confirming code, shows the recovery codes once, and
// lets an enrolled user disable with a current code.
export function SecuritySettingsModal({ mfa, instanceAdmin, onOpenSetup, onChanged }: Props) {
  const [enabled, setEnabled] = useState(false);
  // An authenticator app specifically. A passkey-only account has two-factor on and no app code to type.
  const [totp, setTotp] = useState(false);
  const [codesCopyFailed, setCodesCopyFailed] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [phase, setPhase] = useState<Phase>("idle");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // Enrollment material.
  const [qr, setQr] = useState("");
  const [secret, setSecret] = useState("");
  const [enrollCode, setEnrollCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[]>([]);
  const [savedAck, setSavedAck] = useState(false);

  // Disable form.
  const [disableCode, setDisableCode] = useState("");

  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [pwBusy, setPwBusy] = useState(false);
  const [pwError, setPwError] = useState<string | null>(null);
  const [pwChanged, setPwChanged] = useState(false);

  // Passkeys (WebAuthn): a second factor alongside TOTP, feeding the same
  // enabled state. Only shown when the server has passkey support configured.
  const [webauthnEnabled, setWebauthnEnabled] = useState(false);
  const [passkeys, setPasskeys] = useState<Passkey[]>([]);
  const [passkeyName, setPasskeyName] = useState("");
  const [passkeyBusy, setPasskeyBusy] = useState(false);
  const [confirming, setConfirming] = useState<Confirmation | null>(null);
  // Set when removing a passkey took the last second factor with it.
  const [turnedOff, setTurnedOff] = useState(false);

  // Two-factor is already on while the codes show, so leaving without saving them is how someone gets locked out.
  useLeaveGuard(
    phase === "codes" && !savedAck
      ? "Your recovery codes are not saved yet."
      : [currentPassword, newPassword, enrollCode, disableCode, passkeyName].some((v) => v !== "")
        ? "A form on this pane has changes that are not saved."
        : null,
  );
  const dialog = usePane();

  const load = useCallback(async () => {
    try {
      const [res, cfg] = await Promise.all([api.me(), api.config()]);
      setEnabled(res.status === "authed" && res.user.mfaEnabled === true);
      setTotp(res.status === "authed" && res.user.totpEnabled === true);
      setWebauthnEnabled(cfg.webauthnEnabled);
      if (cfg.webauthnEnabled) {
        setPasskeys(await api.listPasskeys());
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setLoaded(true);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  async function changePassword() {
    setPwBusy(true);
    setPwError(null);
    setPwChanged(false);
    try {
      await api.changePassword(currentPassword, newPassword);
      setCurrentPassword("");
      setNewPassword("");
      setPwChanged(true);
    } catch (e) {
      setPwError(e instanceof Error ? e.message : String(e));
    } finally {
      setPwBusy(false);
    }
  }

  async function startEnroll() {
    setBusy(true);
    setError(null);
    try {
      const res = await api.enrollTotp();
      setQr(res.qr);
      setSecret(res.secret);
      setEnrollCode("");
      setPhase("enrolling");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  async function confirmEnroll() {
    const code = enrollCode.trim();
    if (!code) return;
    setBusy(true);
    setError(null);
    try {
      const res = await api.confirmTotp(code);
      setRecoveryCodes(res.recoveryCodes);
      setSavedAck(false);
      setPhase("codes");
      setEnabled(true);
      setTotp(true);
      // Do not call onChanged() here. App.tsx answers it with window.location.reload(),
      // and the codes just put in state are shown by the very next render. Reloading
      // now would throw them away before anybody could read one. The reload happens
      // on Done instead, once the user has ticked that they saved them.
    } catch (e) {
      if (e instanceof ApiError && e.status === 400) {
        setError("That code didn't match. Check your authenticator app and try again.");
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusy(false);
    }
  }

  async function disable() {
    const code = disableCode.trim();
    if (!code) return;
    setBusy(true);
    setError(null);
    try {
      await api.disableMfa(code);
      // Passkeys outlive the app, so two-factor may still be on.
      setEnabled(passkeys.length > 0);
      setTotp(false);
      setPhase("idle");
      setDisableCode("");
      onChanged();
    } catch (e) {
      if (e instanceof ApiError && e.status === 400) {
        setError("That code didn't match. Check your authenticator app and try again.");
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setBusy(false);
    }
  }

  async function addPasskey() {
    setPasskeyBusy(true);
    setError(null);
    try {
      await api.registerPasskey(passkeyName.trim() || "Passkey");
      setPasskeyName("");
      setPasskeys(await api.listPasskeys());
      setEnabled(true);
      onChanged();
    } catch (e) {
      if (e instanceof DOMException) {
        setError("Passkey registration was cancelled.");
      } else {
        setError(e instanceof Error ? e.message : String(e));
      }
    } finally {
      setPasskeyBusy(false);
    }
  }

  function askRemovePasskey(p: Passkey) {
    const name = p.name || "Passkey";
    setConfirming({
      title: `Remove the passkey ${name}?`,
      body:
        passkeys.length === 1
          ? "This is your only passkey. Unless you also use an authenticator app, removing it turns two-factor off, and a stolen password will be enough to sign in."
          : "You won't be able to use it to sign in any more. Your other passkeys keep working.",
      action: passkeys.length === 1 ? "Remove passkey" : "Remove",
      run: () => removePasskey(p.id),
    });
  }

  // Without an app there is no code to turn two-factor off with, so for a
  // passkey-only account turning it off is removing every passkey.
  function askTurnOffPasskeys() {
    setConfirming({
      title: "Turn off two-factor?",
      body: `This removes your ${passkeys.length === 1 ? "passkey" : `${passkeys.length} passkeys`}, and a stolen password will be enough to sign in.`,
      action: "Turn off",
      run: () => removePasskeys(passkeys.map((p) => p.id)),
    });
  }

  async function removePasskey(id: string) {
    await removePasskeys([id]);
  }

  async function removePasskeys(ids: string[]) {
    setPasskeyBusy(true);
    setError(null);
    setTurnedOff(false);
    try {
      for (const id of ids) await api.deletePasskey(id);
      setPasskeys(await api.listPasskeys());
      // Removing the last factor turns two-factor off server-side; re-read the
      // enabled state so the panel reflects it.
      const me = await api.me();
      const stillOn = me.status === "authed" && me.user.mfaEnabled === true;
      setTurnedOff(enabled && !stillOn);
      setEnabled(stillOn);
      onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPasskeyBusy(false);
    }
  }

  // Same fire-and-forget write the token panel had. This one never claimed to have
  // copied, so nobody was misled, but these codes are shown once too and a button
  // that does nothing on a refused clipboard should say so.
  async function copyCodes() {
    try {
      await copyText(recoveryCodes.join("\n"));
      setCodesCopyFailed(false);
    } catch {
      setCodesCopyFailed(true);
    }
  }

  function downloadCodes() {
    const blob = new Blob([recoveryCodes.join("\n") + "\n"], { type: "text/plain" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "dagweave-recovery-codes.txt";
    a.click();
    URL.revokeObjectURL(url);
  }

  return (
    <div className="settings-pane">
      <div
        className="modal code"
        role="region"
        aria-label="Security"
        tabIndex={-1}
        ref={dialog.panel}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="code-header">
          <h2>Security</h2>
          <div className="code-actions">
          </div>
        </div>

        {phase !== "codes" && phase !== "enrolling" && (
          <form
            className="security-password"
            onSubmit={(e) => {
              e.preventDefault();
              void changePassword();
            }}
          >
            <h3>Password</h3>
            <label>
              Current password
              <input
                type="password"
                autoComplete="current-password"
                value={currentPassword}
                onChange={(e) => setCurrentPassword(e.target.value)}
              />
            </label>
            <label>
              New password
              <input
                type="password"
                autoComplete="new-password"
                minLength={8}
                aria-describedby="new-password-rule"
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
              />
            </label>
            <p className="modal-hint" id="new-password-rule">
              At least 8 characters.
            </p>
            {pwError && <p className="modal-error">{pwError}</p>}
            {pwChanged && (
              <p className="modal-hint" role="status">
                Password changed. Every other browser and device signed in as you has
                been signed out.
              </p>
            )}
            <button
              className="primary"
              type="submit"
              disabled={pwBusy || !currentPassword || newPassword.length < 8}
            >
              {pwBusy ? "Changing…" : "Change password"}
            </button>
          </form>
        )}

        <h3 className="security-mfa-head">Two-factor</h3>
        {!mfa && (
          <p className="modal-hint">
            Two-factor isn&apos;t available on this server. Ask whoever runs it to turn it on.
            {instanceAdmin && (
              <>
                {" "}
                <a
                  href={routePath({ page: "settings", pane: "setup" })}
                  onClick={(e) => {
                    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                    e.preventDefault();
                    onOpenSetup();
                  }}
                >
                  Open Setup
                </a>
              </>
            )}
          </p>
        )}
        {error && <p className="modal-error">{error}</p>}
        {turnedOff && (
          <p className="modal-error" role="status">
            Two-factor is off, because no second factor is left. Add a passkey or an
            authenticator app to turn it back on.
          </p>
        )}

        {!mfa ? null : !loaded ? (
          <p className="modal-hint">Loading…</p>
        ) : phase === "codes" ? (
          <div className="mfa-codes">
            <p className="modal-hint">
              Your authenticator app is set up. Save these recovery codes somewhere
              safe. Each works once if you lose your app and your passkeys.{" "}
              <strong>You won&apos;t see them again.</strong>
            </p>
            <ul className="mfa-recovery-list">
              {recoveryCodes.map((c) => (
                <li key={c} className="mfa-recovery-code">
                  {c}
                </li>
              ))}
            </ul>
            {codesCopyFailed && (
              <p className="modal-error" data-testid="codes-copy-failed">
                Couldn&apos;t copy to the clipboard. Use Download, or select the codes
                and copy them yourself.
              </p>
            )}
            <div className="mfa-code-actions">
              <button onClick={() => void copyCodes()}>Copy</button>
              <button onClick={downloadCodes}>Download</button>
            </div>
            <label className="mfa-ack">
              <input
                type="checkbox"
                checked={savedAck}
                onChange={(e) => {
                  setSavedAck(e.target.checked);
                }}
              />
              I&apos;ve saved my recovery codes
            </label>
            <button
              className="primary"
              disabled={!savedAck}
              onClick={() => {
                setPhase("idle");
                // The deferred half of enrolment: the parent reloads to pick the
                // new state up, after the codes were read.
                onChanged();
              }}
            >
              Done
            </button>
          </div>
        ) : totp ? (
          <div className="mfa-enabled">
            <p className="modal-hint">
              Two-factor authentication is <strong>on</strong>. You&apos;ll be asked for a
              code from your authenticator app each time you sign in with your
              password{passkeys.length > 0 ? ", or you can use a passkey" : ""}.
            </p>
            <form
              className="workflow-rename"
              onSubmit={(e) => {
                e.preventDefault();
                void disable();
              }}
            >
              <input
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                value={disableCode}
                placeholder={passkeys.length > 0 ? "Current code to remove the app" : "Current code to turn off"}
                onChange={(e) => setDisableCode(e.target.value)}
              />
              <button className="danger" type="submit" disabled={busy || !disableCode.trim()}>
                {busy ? "Removing…" : passkeys.length > 0 ? "Remove app" : "Turn off"}
              </button>
            </form>
          </div>
        ) : phase === "enrolling" ? (
          <div className="mfa-enroll">
            <p className="modal-hint">
              Scan this QR code with your authenticator app, or type in the key
              below. Then enter the 6-digit code it shows.
            </p>
            {/* Server-rendered PNG data URL, so no client QR library. */}
            {qr && <img className="mfa-qr" src={qr} alt="Two-factor QR code" width={200} height={200} />}
            <p className="mfa-secret">
              <span className="modal-hint">Manual key:</span> <code>{secret}</code>
            </p>
            <form
              className="workflow-rename"
              onSubmit={(e) => {
                e.preventDefault();
                void confirmEnroll();
              }}
            >
              <input
                type="text"
                inputMode="numeric"
                autoComplete="one-time-code"
                autoFocus
                value={enrollCode}
                placeholder="123456"
                onChange={(e) => setEnrollCode(e.target.value)}
              />
              <button className="primary" type="submit" disabled={busy || !enrollCode.trim()}>
                {busy ? "Confirming…" : "Confirm"}
              </button>
            </form>
            <button className="auth-link" onClick={() => setPhase("idle")}>
              Cancel
            </button>
          </div>
        ) : (
          <div className="mfa-idle">
            {enabled ? (
              <p className="modal-hint">
                Two-factor authentication is <strong>on</strong>, with your passkeys.
                Add an authenticator app too, so you can still sign in without the
                device, and to get recovery codes.
              </p>
            ) : (
              <p className="modal-hint">
                Use an authenticator app like Google Authenticator, 1Password or Authy,
                so a stolen password isn&apos;t enough to sign in.
              </p>
            )}
            <button className="primary" onClick={() => void startEnroll()} disabled={busy}>
              {busy ? "Starting…" : enabled ? "Add an authenticator app" : "Turn on two-factor"}
            </button>
          </div>
        )}

        {mfa && loaded && webauthnEnabled && phase !== "codes" && phase !== "enrolling" && (
          <div className="mfa-passkeys">
            <h3>Passkeys</h3>
            <p className="modal-hint">
              Use Face ID, Touch ID, Windows Hello or a security key as your second
              factor, instead of typing an authenticator code.
            </p>
            {passkeys.length > 0 && (
              <ul className="mfa-passkey-list">
                {passkeys.map((p) => (
                  <li key={p.id} className="mfa-passkey">
                    <span className="mfa-passkey-name">{p.name || "Passkey"}</span>
                    <span className="mfa-passkey-date">
                      Added {new Date(p.createdAt).toLocaleDateString()}
                    </span>
                    <button
                      className="danger"
                      disabled={passkeyBusy}
                      onClick={() => askRemovePasskey(p)}
                    >
                      Remove
                    </button>
                  </li>
                ))}
              </ul>
            )}
            <form
              className="workflow-rename"
              onSubmit={(e) => {
                e.preventDefault();
                void addPasskey();
              }}
            >
              <input
                type="text"
                value={passkeyName}
                placeholder="Passkey name (e.g. MacBook)"
                onChange={(e) => setPasskeyName(e.target.value)}
              />
              <button className="primary" type="submit" disabled={passkeyBusy}>
                {passkeyBusy ? "Waiting…" : "Add a passkey"}
              </button>
            </form>
            {enabled && !totp && passkeys.length > 0 && (
              <div className="mfa-passkeys-off">
                <p className="modal-hint">
                  Your passkeys are your only second factor, so turning two-factor off
                  removes them.
                </p>
                <button className="danger" disabled={passkeyBusy} onClick={askTurnOffPasskeys}>
                  Turn off two-factor
                </button>
              </div>
            )}
          </div>
        )}
      </div>
      {confirming && (
        <ConfirmDialog confirmation={confirming} onClose={() => setConfirming(null)} />
      )}
    </div>
  );
}
