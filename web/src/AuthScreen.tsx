"use client";

import { useEffect, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { ApiError, api } from "./api";
import { Logo } from "./Logo";
import { useAuth } from "./useAuth";

type Props = {
  // Seeded by the server so the GitHub and Google button decisions need no client fetch.
  initialConfig?: {
    authEnabled: boolean;
    githubOAuth: boolean;
    googleOAuth?: boolean;
    oidcName?: string;
    samlName?: string;
    emailVerification?: boolean;
    emailSetUp?: boolean;
    webauthnEnabled?: boolean;
    signupOpen?: boolean;
  };
  // True when that document never arrived, so the flags above are defaults.
  configFailed?: boolean;
  // The invite page's sign-in: the address is the invite's and every way in comes back to it.
  invite?: { token: string; email: string; teamName: string };
  // The dagweave login code on /device, so a Google or GitHub round trip lands back on it.
  device?: string;
  // Called in place of refreshing the route once a session exists.
  onSignedIn?: () => void;
  // Opens on Forgot your password, for the reset page's expired link.
  startInReset?: boolean;
  // Why the session ended, when a sign-on requirement ended it.
  signedOut?: { provider: string; organisation: boolean };
};

// Map an auth failure to a friendly, non-leaky message. Login uses a generic
// message for 401 so we never reveal whether the email exists. Signup has no
// case for a registered address: it answers those with a 200 too.
//
// That one 401 also covers an unverified account giving its right
// password, which is why the copy mentions the emailed link. It has to be the
// same sentence for all three: split it and the wording tells an attacker which
// of the three happened.
// The auth limiter hands back one token every three seconds after a burst of
// eight, so the wait is seconds and the copy should not imply minutes.
const TOO_MANY_TRIES = "Too many tries. Wait a few seconds and try again.";

// A 5xx means nothing typed was ever checked, so it must not read as a wrong password or code.
const COULD_NOT_CHECK =
  "Something went wrong on our side, not with what you typed. Try again in a minute.";

function friendlyError(mode: "login" | "signup", e: unknown): string {
  if (e instanceof ApiError) {
    if (e.status >= 500) {
      return COULD_NOT_CHECK;
    }
    if (mode === "login" && e.status === 401) {
      return "Incorrect email or password. If you've just signed up, click the link in your email first.";
    }
    if (e.status === 400) {
      return e.message || "Check your email address and password, then try again.";
    }
    return e.message || "Couldn't finish that. Reload the page and try again.";
  }
  return e instanceof Error ? e.message : String(e);
}

// What the screen says after a signup, which is the only thing standing between a
// returning user and a dead end: the server will not tell them their address was
// already taken, so the copy has to cover both people at once. With mail on, the
// difference lands in their inbox. With it off, nothing is sent, so the second
// sentence is all the returning user gets and it has to point somewhere useful.
// A null mailOn is the third case: the config document never arrived, so neither
// claim is in hand and the copy has to hold both open.
function signupSentMessage(mailOn: boolean | null, email: string): string {
  if (mailOn === null) {
    return "Check your email for a sign-in link. If none arrives, sign in with the email and password you just used.";
  }
  return mailOn
    ? `We sent a link to ${email}. Click it to sign in. If you already have an account, the email has a password reset link instead.`
    : "Sign in with the email and password you just used. If you already had an account, sign in with its password.";
}

// The one sentence for a config document that never arrived. It says the screen
// could not ask, never that the deployment has nothing to offer, because those
// are different facts and only one of them was ever in hand.
const SIGN_IN_OPTIONS_UNKNOWN =
  "Couldn't load every sign-in option, so some may be missing.";

// A method nobody told us about stays undrawn: a button onto an unmounted route
// is a worse dead end than a sentence. The retry re-runs the render that failed.
function SignInOptionsUnknown({ onRetry }: { onRetry: () => void }) {
  return (
    <>
      <p className="modal-error">{SIGN_IN_OPTIONS_UNKNOWN}</p>
      <button type="button" className="auth-link" onClick={onRetry}>
        Try again
      </button>
    </>
  );
}

// The single pre-editor screen shown when auth is enabled and the visitor is
// anonymous. Toggles between logging in and creating an account.
export function AuthScreen({
  initialConfig,
  configFailed = false,
  invite,
  device,
  onSignedIn,
  startInReset = false,
  signedOut,
}: Props) {
  const router = useRouter();
  // On success this refreshes the route; the server re-resolves to 'authed' and
  // renders the editor in place of this screen.
  const auth = useAuth(
    { mode: "anon", user: null, githubOAuth: initialConfig?.githubOAuth ?? false },
    () => (onSignedIn ? onSignedIn() : router.refresh()),
  );
  // The page signed out on, so a provider round trip lands back there as the password form does.
  // Read after mount: the server render has no location, and a different href would not hydrate.
  const [here, setHere] = useState("");
  useEffect(() => {
    const path = window.location.pathname + window.location.search;
    if (path !== "/") setHere(path);
  }, []);
  const inviteQuery = invite
    ? `?invite=${encodeURIComponent(invite.token)}`
    : device
      ? `?device=${encodeURIComponent(device)}`
      : here
        ? `?next=${encodeURIComponent(here)}`
        : "";
  const githubOAuth = auth.githubOAuth;
  const googleOAuth = initialConfig?.googleOAuth ?? false;
  const oidcName = initialConfig?.oidcName ?? "";
  const samlName = initialConfig?.samlName ?? "";
  // Literal paths, so the route test can match each against the server.
  const ssoPath = { google: "/api/auth/google", oidc: "/api/auth/oidc", saml: "/api/auth/saml" };
  // What a required provider's button says; the operator names their own.
  const ssoLabel = (p: "google" | "oidc" | "saml") =>
    p === "google" ? "Google" : (p === "oidc" ? oidcName : samlName) || "your identity provider";
  const webauthnEnabled = initialConfig?.webauthnEnabled ?? false;
  // Closed, the deployment makes accounts only for addresses somebody let in.
  const signupOpen = initialConfig?.signupOpen ?? false;

  const [mode, setMode] = useState<"login" | "signup" | "reset">(
    startInReset ? "reset" : "login",
  );
  const [email, setEmail] = useState(invite?.email ?? "");
  const [password, setPassword] = useState("");
  // null until discover has answered for this address; login only, and reset by any edit to the email.
  const [method, setMethod] = useState<"password" | "sso" | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [resetSent, setResetSent] = useState(false);
  const [signupSent, setSignupSent] = useState(false);
  // The provider the team requires, once a password login has been refused for it.
  const [ssoRequired, setSsoRequired] = useState<"google" | "oidc" | "saml" | null>(null);
  // One press per screen: the button says what happened and does not invite a
  // second try that the per-address rate limit would refuse anyway.
  const [resent, setResent] = useState(false);
  // Set once a correct password comes back needing a second factor; while set, the
  // screen shows the code-entry step instead of the credentials form.
  const [pendingToken, setPendingToken] = useState<string | null>(null);
  const [mfaCode, setMfaCode] = useState("");

  const signup = mode === "signup";
  const reset = mode === "reset";

  // The provider this address signs in with, which the screen says before leaving for it.
  const [elsewhere, setElsewhere] = useState<"google" | "oidc" | "saml" | null>(null);
  // No server mail, so a reset form would promise a link that never arrives.
  const noMail = !configFailed && initialConfig?.emailSetUp === false;

  // A press with nothing usable in a field says so beside the field, and sends nothing.
  const emailRef = useRef<HTMLInputElement>(null);
  const passwordRef = useRef<HTMLInputElement>(null);
  const continueRef = useRef<HTMLAnchorElement>(null);
  const codeRef = useRef<HTMLInputElement>(null);
  const [fieldError, setFieldError] = useState<{ field: "email" | "password" | "code"; text: string } | null>(null);
  const emailError = fieldError?.field === "email" ? fieldError.text : null;
  const passwordError = fieldError?.field === "password" ? fieldError.text : null;
  const codeError = fieldError?.field === "code" ? fieldError.text : null;

  // The password box appears after Next; the next thing to type is there.
  useEffect(() => {
    if (method === "password") passwordRef.current?.focus();
  }, [method]);

  useEffect(() => {
    continueRef.current?.focus();
  }, [elsewhere]);

  function emailProblem(): string | null {
    if (!email.trim()) return "Enter your email address.";
    if (emailRef.current && !emailRef.current.checkValidity()) {
      return "Enter a valid email address, like name@example.com.";
    }
    return null;
  }

  function reject(field: "email" | "password" | "code", text: string, input: HTMLInputElement | null) {
    setFieldError({ field, text });
    setError(null);
    input?.focus();
  }

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const bad = emailProblem();
    if (bad) return reject("email", bad, emailRef.current);
    if (!reset && (signup || method === "password") && !password) {
      return reject("password", signup ? "Choose a password." : "Enter your password.", passwordRef.current);
    }
    setFieldError(null);
    setBusy(true);
    setError(null);
    setSsoRequired(null);
    try {
      if (reset) {
        // Discover answers by domain, so this says nothing about whether the account exists.
        const found = await api.discoverLoginMethod(email);
        if (found !== "password") {
          setElsewhere(found);
        } else {
          // Always resolves: the server never reveals whether the email exists.
          await api.requestPasswordReset(email);
          setResetSent(true);
        }
      } else if (signup) {
        // No session comes back, so nothing refreshes; the screen has to say so.
        await auth.signup(email, password);
        setSignupSent(true);
        // With mail off, sign in with what was typed; on failure the sentence below still says what to do.
        if (!configFailed && initialConfig?.emailVerification === false) {
          const res = await auth.login(email, password).catch(() => null);
          if (res?.status === "mfa") setPendingToken(res.pendingToken);
        }
      } else if (method === null) {
        const found = await api.discoverLoginMethod(email);
        if (found !== "password") {
          setElsewhere(found);
          return;
        }
        setMethod("password");
      } else {
        const res = await auth.login(email, password);
        // A correct password may still need a second factor: switch to code entry.
        if (res.status === "mfa") {
          setPendingToken(res.pendingToken);
        }
      }
      // On login/signup success the route refreshes into the editor.
    } catch (err) {
      setError(friendlyError(mode === "reset" ? "login" : mode, err));
      if (mode === "login" && err instanceof ApiError && err.status === 403) {
        const found = await api.discoverLoginMethod(email);
        setSsoRequired(found === "password" ? "google" : found);
      }
    } finally {
      setBusy(false);
    }
  }

  async function submitMfa(e: React.FormEvent) {
    e.preventDefault();
    if (!pendingToken) return;
    if (!mfaCode.trim()) {
      return reject("code", "Enter the code from your authenticator app.", codeRef.current);
    }
    setFieldError(null);
    setBusy(true);
    setError(null);
    try {
      await auth.verifyMfa(pendingToken, mfaCode.trim());
      // On success the route refreshes into the editor.
    } catch (err) {
      if (err instanceof ApiError && err.status >= 500) {
        setError(COULD_NOT_CHECK);
      } else if (err instanceof ApiError && err.status === 401) {
        setError("That code didn't match. Try again, or use a recovery code.");
      } else if (err instanceof ApiError && err.status === 429) {
        setError(TOO_MANY_TRIES);
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  }

  async function passkeySignIn() {
    if (!pendingToken) return;
    setBusy(true);
    setError(null);
    try {
      await auth.verifyMfaPasskey(pendingToken);
      // On success the route refreshes into the editor.
    } catch (err) {
      if (err instanceof ApiError && err.status >= 500) {
        setError(COULD_NOT_CHECK);
      } else if (err instanceof ApiError && err.status === 400) {
        setError("No passkey is registered on this account. Use your authenticator code instead.");
      } else if (err instanceof ApiError && err.status === 401) {
        setError("That passkey couldn't be verified. Try again, or use a code.");
      } else if (err instanceof ApiError && err.status === 429) {
        setError(TOO_MANY_TRIES);
      } else if (err instanceof DOMException) {
        // The user dismissed the browser prompt, or no authenticator was available.
        setError("Passkey sign-in was cancelled.");
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  }

  function switchMode(next: "login" | "signup" | "reset") {
    setMode(next);
    setError(null);
    setResetSent(false);
    setSignupSent(false);
    setResent(false);
    setSsoRequired(null);
    setElsewhere(null);
    setFieldError(null);
  }

  if (pendingToken) {
    return (
      <div className="auth-screen">
        <form className="modal auth-card" onSubmit={submitMfa} noValidate>
          <div className="auth-brand">
            <Logo className="brand-logo" />
            <span>dagweave</span>
          </div>

          {configFailed && <SignInOptionsUnknown onRetry={() => router.refresh()} />}

          <p className="auth-hint">
            Enter the 6-digit code from your authenticator app, or one of your
            recovery codes.
          </p>

          <label>
            Authentication code
            <input
              type="text"
              autoComplete="one-time-code"
              autoCapitalize="off"
              spellCheck={false}
              autoFocus
              ref={codeRef}
              value={mfaCode}
              placeholder="123456"
              aria-invalid={codeError ? true : undefined}
              aria-describedby={codeError ? "auth-code-error" : undefined}
              onChange={(e) => {
                setMfaCode(e.target.value);
                setFieldError(null);
              }}
            />
          </label>
          {codeError && (
            <p id="auth-code-error" className="auth-field-error" role="alert">
              {codeError}
            </p>
          )}

          {error && <p className="modal-error">{error}</p>}

          <button
            type="submit"
            className="primary auth-submit"
            disabled={busy}
          >
            {busy ? "Verifying…" : "Verify"}
          </button>

          {webauthnEnabled && (
            <>
              <div className="auth-divider">
                <span>or</span>
              </div>
              <button
                type="button"
                className="auth-submit"
                disabled={busy}
                onClick={() => void passkeySignIn()}
              >
                Use a passkey
              </button>
            </>
          )}

          <button
            type="button"
            className="auth-link"
            onClick={() => {
              setPendingToken(null);
              setMfaCode("");
              setError(null);
            }}
          >
            Back to sign in
          </button>
        </form>
      </div>
    );
  }

  const mailOn = configFailed ? null : (initialConfig?.emailVerification ?? false);

  if (elsewhere || (reset && noMail)) {
    const domain = email.slice(email.indexOf("@"));
    return (
      <div className="auth-screen">
        <div className="modal auth-card">
          <div className="auth-brand">
            <Logo className="brand-logo" />
            <span>dagweave</span>
          </div>
          <p className="auth-hint" role="status">
            {!elsewhere
              ? "This server can't send email, so it can't send a reset link. Ask your Dagweave administrator for help signing in."
              : reset
                ? `${email.trim()} signs in with ${ssoLabel(elsewhere)}, so there is no Dagweave password to reset.`
                : `${domain.trim()} addresses sign in with ${ssoLabel(elsewhere)}, not with a Dagweave password.`}
          </p>
          {elsewhere && (
            <a className="primary auth-submit" ref={continueRef} href={`${api.base}${ssoPath[elsewhere]}${inviteQuery}`}>
              Continue with {ssoLabel(elsewhere)}
            </a>
          )}
          <button
            type="button"
            className="auth-link"
            onClick={() => switchMode("login")}
          >
            {!reset ? "Use a different email" : "Back to sign in"}
          </button>
        </div>
      </div>
    );
  }

  // The filled-in form stayed up after signup, so it read as though nothing had happened.
  if (signup && signupSent) {
    return (
      <div className="auth-screen">
        <div className="modal auth-card">
          <div className="auth-brand">
            <Logo className="brand-logo" />
            <span>dagweave</span>
          </div>
          <h2 className="auth-title">{mailOn === false ? "Now sign in" : "Check your email"}</h2>
          <p className="auth-hint">{signupSentMessage(mailOn, email.trim())}</p>
          {mailOn !== false && (
            <button
              type="button"
              className="auth-link"
              disabled={resent}
              onClick={() => {
                setResent(true);
                void api.requestVerificationResend(email.trim());
              }}
            >
              {resent ? "Sent. Check your email again." : "Didn't get it? Send it again"}
            </button>
          )}
          <button
            type="button"
            className={mailOn === false ? "primary auth-submit" : "auth-link"}
            onClick={() => switchMode("login")}
          >
            {mailOn === false ? "Sign in" : "Back to sign in"}
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="auth-screen">
      <form className="modal auth-card" onSubmit={submit} noValidate>
        <div className="auth-brand">
          <Logo className="brand-logo" />
          <span>dagweave</span>
        </div>

        {configFailed && <SignInOptionsUnknown onRetry={() => router.refresh()} />}

        {signedOut && !reset && (
          <p className="auth-hint" role="status">
            You were signed out when {signedOut.organisation ? "your organisation" : "your team"} started requiring{" "}
            {signedOut.provider === "github" ? "GitHub" : ssoLabel((signedOut.provider || "google") as "google" | "oidc" | "saml")}{" "}
            sign-in.
          </p>
        )}

        {!reset && !invite && (
          <>
            <p className="auth-hint auth-intro">
              Draw Argo workflows as a graph, run them on your cluster, and read the logs.
            </p>
            <a className="auth-link" href="https://docs.dagweave.com/" target="_blank" rel="noreferrer">
              Read the docs
            </a>
          </>
        )}

        {invite && !reset && (
          <p className="auth-hint">
            Sign in as {invite.email} to join {invite.teamName}.
          </p>
        )}

        {!reset && signupOpen && !invite && (
          <div className="auth-tabs" role="tablist" aria-label="Authentication">
            <button
              type="button"
              role="tab"
              aria-selected={!signup}
              className={!signup ? "active" : ""}
              onClick={() => switchMode("login")}
            >
              Sign in
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={signup}
              className={signup ? "active" : ""}
              onClick={() => switchMode("signup")}
            >
              Sign up
            </button>
          </div>
        )}

        {reset && <p className="auth-hint">Enter your email and we'll send a reset link.</p>}

        <label>
          Email
          <input
            type="email"
            autoComplete="email"
            ref={emailRef}
            readOnly={invite !== undefined && !reset}
            value={email}
            aria-invalid={emailError ? true : undefined}
            aria-describedby={emailError ? "auth-email-error" : undefined}
            onChange={(e) => {
              setFieldError(null);
              setEmail(e.target.value);
              setMethod(null);
              setSsoRequired(null);
            }}
          />
        </label>
        {emailError && (
          <p id="auth-email-error" className="auth-field-error" role="alert">
            {emailError}
          </p>
        )}

        {!reset && (signup || method === "password") && (
          <label>
            Password
            <input
              type="password"
              autoComplete={signup ? "new-password" : "current-password"}
              ref={passwordRef}
              value={password}
              placeholder={signup ? "At least 8 characters" : undefined}
              aria-invalid={passwordError ? true : undefined}
              aria-describedby={passwordError ? "auth-password-error" : undefined}
              onChange={(e) => {
                setFieldError(null);
                setPassword(e.target.value);
              }}
            />
          </label>
        )}
        {passwordError && (
          <p id="auth-password-error" className="auth-field-error" role="alert">
            {passwordError}
          </p>
        )}
        {/* The same line for a known and an unknown email, so it says nothing about which this is. */}
        {mode === "login" && method === "password" && signupOpen && !invite && (
          <p className="auth-hint auth-signup-hint">
            No account yet?{" "}
            <button type="button" className="link-button" onClick={() => switchMode("signup")}>
              Choose Sign up
            </button>
            .
          </p>
        )}

        {error && <p className="modal-error">{error}</p>}
        {ssoRequired && (
          <a className="primary auth-submit" href={`${api.base}${ssoPath[ssoRequired]}${inviteQuery}`}>
            Continue with {ssoLabel(ssoRequired)}
          </a>
        )}
        {reset && resetSent && (
          <p className="auth-hint">If that email has an account, a reset link is on its way.</p>
        )}

        <button
          type="submit"
          className="primary auth-submit"
          disabled={busy || (reset && resetSent)}
        >
          {busy
            ? reset
              ? "Sending…"
              : signup
                ? "Creating account…"
                : "Signing in…"
            : reset
              ? "Send reset link"
              : signup
                ? "Create account"
                : method === null
                  ? "Next"
                  : "Sign in"}
        </button>

        {!reset && (
          <button type="button" className="auth-link" onClick={() => switchMode("reset")}>
            Forgot your password?
          </button>
        )}
        {/* Offered whatever is typed, and the server answers every address the
            same way, so pressing it reveals nothing about who has an account.
            Signup issues no session, so this is the only route back for somebody
            whose first link was delayed, filtered or deleted. */}
        {!reset && !signup && mailOn !== false && (
          <button
            type="button"
            className="auth-link"
            disabled={resent}
            onClick={() => {
              const bad = emailProblem();
              if (bad) return reject("email", bad, emailRef.current);
              setFieldError(null);
              setResent(true);
              void api.requestVerificationResend(email.trim());
            }}
          >
            {resent
              ? "Sent. If that address still needs verifying, check your email."
              : "Didn't get the verification email? Send it again"}
          </button>
        )}
        {reset && (
          <button type="button" className="auth-link" onClick={() => switchMode("login")}>
            Back to sign in
          </button>
        )}

        {!reset && (githubOAuth || ((googleOAuth || oidcName || samlName) && !ssoRequired)) && (
          <>
            <div className="auth-divider">
              <span>or</span>
            </div>
            {/* Full-page navigations: the server sets a state cookie and
                redirects to the provider, so these must be real links, not fetches. */}
            {googleOAuth && !ssoRequired && (
              <a className="auth-google" href={`${api.base}/api/auth/google${inviteQuery}`}>
                <GoogleMark />
                Continue with Google
              </a>
            )}
            {oidcName && !ssoRequired && (
              <a className="auth-oidc" href={`${api.base}/api/auth/oidc${inviteQuery}`}>
                Continue with {oidcName}
              </a>
            )}
            {samlName && !ssoRequired && (
              <a className="auth-oidc" href={`${api.base}/api/auth/saml${inviteQuery}`}>
                Continue with {samlName}
              </a>
            )}
            {githubOAuth && (
              <a className="auth-github" href={`${api.base}/api/auth/github${inviteQuery}`}>
                <GitHubMark />
                Continue with GitHub
              </a>
            )}
          </>
        )}

        {/* Only on a document that said so: a config that never arrived has not said signup is closed. */}
        {!reset && !signupOpen && !configFailed && !invite && (
          <p className="auth-hint auth-waitlist">
            No account yet? Ask an admin of this dagweave for an invite.
          </p>
        )}
      </form>
    </div>
  );
}

function GitHubMark() {
  return (
    <svg width="18" height="18" viewBox="0 0 16 16" aria-hidden="true" fill="currentColor">
      <path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27.68 0 1.36.09 2 .27 1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8z" />
    </svg>
  );
}

function GoogleMark() {
  return (
    <svg width="18" height="18" viewBox="0 0 48 48" aria-hidden="true">
      <path fill="#EA4335" d="M24 9.5c3.54 0 6.71 1.22 9.21 3.6l6.85-6.85C35.9 2.38 30.47 0 24 0 14.62 0 6.51 5.38 2.56 13.22l7.98 6.19C12.43 13.72 17.74 9.5 24 9.5z" />
      <path fill="#4285F4" d="M46.98 24.55c0-1.57-.15-3.09-.38-4.55H24v9.02h12.94c-.58 2.96-2.26 5.48-4.78 7.18l7.73 6c4.51-4.18 7.09-10.36 7.09-17.65z" />
      <path fill="#FBBC05" d="M10.53 28.59c-.48-1.45-.76-2.99-.76-4.59s.27-3.14.76-4.59l-7.98-6.19C.92 16.46 0 20.12 0 24c0 3.88.92 7.54 2.56 10.78l7.97-6.19z" />
      <path fill="#34A853" d="M24 48c6.48 0 11.93-2.13 15.89-5.81l-7.73-6c-2.15 1.45-4.92 2.3-8.16 2.3-6.26 0-11.57-4.22-13.47-9.91l-7.98 6.19C6.51 42.62 14.62 48 24 48z" />
    </svg>
  );
}
