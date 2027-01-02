// The two lookups the first paint rests on, each settled on its own. A config
// document that arrived is the deployment describing itself, so every flag in it
// is a fact the browser was told. A request that did not answer describes
// nothing, so it is kept apart from the document and not collapsed onto the
// same false, and the screens are handed the difference.

export type BootConfig = {
  authEnabled: boolean;
  githubOAuth: boolean;
  googleOAuth: boolean;
  // The button label for the operator's OpenID Connect provider; empty when there is none.
  oidcName?: string;
  // The same for the operator's SAML identity provider.
  samlName?: string;
  emailVerification: boolean;
  // False when a reset link could reach nobody; absent from an older server.
  emailSetUp?: boolean;
  mfaEnabled: boolean;
  webauthnEnabled: boolean;
  signupOpen: boolean;
};

export type BootUser = {
  id: string;
  email: string;
  emailVerified?: boolean;
  mfaEnabled?: boolean;
};

// Set when a sign-on requirement ended this cookie's session.
export type SignedOut = { provider: string; organisation: boolean };

// authed/disabled reach the editor; anon gets the login screen.
export type BootMode = "authed" | "disabled" | "anon";

export type Boot = {
  mode: BootMode;
  user: BootUser | null;
  config: BootConfig;
  // True when /api/config never answered, so nothing in config was told to us.
  configFailed: boolean;
  signedOut?: SignedOut;
};

// Every flag false, which is why configFailed has to travel beside it.
const NOTHING_TOLD: BootConfig = {
  authEnabled: false,
  githubOAuth: false,
  googleOAuth: false,
  emailVerification: false,
  mfaEnabled: false,
  webauthnEnabled: false,
  signupOpen: false,
};

// An answer is a settled request, an ok status and a body that parsed.
async function answered<T>(r: PromiseSettledResult<Response>): Promise<T | null> {
  if (r.status !== "fulfilled" || !r.value.ok) return null;
  try {
    return (await r.value.json()) as T;
  } catch {
    return null;
  }
}

// allSettled, not all: a failure in one must not throw away the other's answer.
export async function resolveBoot(
  base: string,
  headers: Record<string, string>,
): Promise<Boot> {
  const [me, cfg] = await Promise.allSettled([
    fetch(`${base}/api/auth/me`, { headers, cache: "no-store" }),
    fetch(`${base}/api/config`, { headers, cache: "no-store" }),
  ]);

  const config = await answered<BootConfig>(cfg);
  const user = await answered<BootUser>(me);
  const meStatus = me.status === "fulfilled" ? me.value.status : 0;

  // 404 -> auth disabled, 401 -> anonymous, 200 -> signed in. Mirrors api.me().
  let mode: BootMode;
  if (user) {
    mode = "authed";
  } else if (meStatus === 401) {
    mode = "anon";
  } else if (meStatus === 404) {
    mode = "disabled";
  } else {
    // Session unread: follow the document if one came, else degrade to auth-off.
    mode = config?.authEnabled ? "anon" : "disabled";
  }

  let signedOut: SignedOut | undefined;
  if (me.status === "fulfilled" && meStatus === 401) {
    // An unreadable body only loses the explanation.
    signedOut = await me.value.json().then((b: { signedOut?: SignedOut }) => b.signedOut, () => undefined);
  }

  return { mode, user, config: config ?? NOTHING_TOLD, configFailed: config === null, ...(signedOut && { signedOut }) };
}
