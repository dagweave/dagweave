"use client";

import { useEffect, useRef } from "react";
import { api, setOnUnauthorized, type AuthUser, type LoginResult } from "./api";

// 'loading' is unused because the server seeds the mode, but stays in the union
// for existing consumers.
export type AuthMode = "loading" | "disabled" | "anon" | "authed";

export type Auth = {
  mode: AuthMode;
  user: AuthUser | null;
  // Whether the server has GitHub OAuth configured, so the login screen can
  // offer a "Sign in with GitHub" button.
  githubOAuth: boolean;
  // Resolves "ok" once signed in (and refreshes the route), or "mfa" when a second
  // factor is still required, in which case the caller drives verifyMfa. Only an "ok"
  // login triggers the session-change refresh.
  login: (email: string, password: string) => Promise<LoginResult>;
  // Complete a login that returned "mfa": submit the pending token + a TOTP or
  // recovery code. Refreshes the route on success.
  verifyMfa: (pendingToken: string, code: string) => Promise<void>;
  // Complete an "mfa" login with a passkey instead of a code: runs the WebAuthn
  // assertion keyed on the pending token. Refreshes the route on success.
  verifyMfaPasskey: (pendingToken: string) => Promise<void>;
  // Starts no session, so it does not refresh the route: the caller stays on the
  // screen and tells them to log in. Signup cannot sign in an address that already
  // has an account, so it signs nobody in.
  signup: (email: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
};

/**
 * SSR-first session state. The server has already resolved the mode/user/config
 * (see app/page.tsx) and seeds them here, so there is no client boot fetch and no
 * flash. Every session transition (login, logout, or a session-expiry 401 on any
 * workflow call) invokes `onSessionChange`, which the caller wires to
 * `router.refresh()` so the server recomputes the mode and swaps the login screen
 * and the editor.
 */
export function useAuth(
  initial: { mode: AuthMode; user: AuthUser | null; githubOAuth: boolean },
  onSessionChange: () => void,
): Auth {
  // Keep the latest callback in a ref so the global 401 handler is registered
  // once, not on every render.
  const cbRef = useRef(onSessionChange);
  cbRef.current = onSessionChange;

  useEffect(() => {
    setOnUnauthorized(() => cbRef.current());
    return () => setOnUnauthorized(null);
  }, []);

  async function login(email: string, password: string): Promise<LoginResult> {
    const res = await api.login(email, password);
    // Only refresh once a session actually exists; an "mfa" result has no cookie
    // yet, so the screen stays up to collect the second factor.
    if (res.status === "ok") {
      cbRef.current();
    }
    return res;
  }

  async function verifyMfa(pendingToken: string, code: string) {
    await api.verifyMfa(pendingToken, code);
    cbRef.current();
  }

  async function verifyMfaPasskey(pendingToken: string) {
    await api.stepUpWithPasskey(pendingToken);
    cbRef.current();
  }

  async function signup(email: string, password: string) {
    await api.signup(email, password);
  }

  async function logout() {
    try {
      await api.logout();
    } finally {
      cbRef.current();
    }
  }

  return {
    mode: initial.mode,
    user: initial.user,
    githubOAuth: initial.githubOAuth,
    login,
    verifyMfa,
    verifyMfaPasskey,
    signup,
    logout,
  };
}
