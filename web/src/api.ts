import type {
  AuditEvent,
  ExpressionAnswer,
  ExpressionRequest,
  ExpressionVocabulary,
  BlueprintEntry,
  ClusterImportRequest,
  ClusterListRequest,
  ClusterResourceRef,
  ClusterResourcesResponse,
  ClusterListResponse,
  Connector,
  MachinesResponse,
  ConnectorLogs,
  ConnectorMenu,
  CreateConnectorResult,
  CreateTriggerRequest,
  CreateTriggerResult,
  DispatchRole,
  DispatchScope,
  DispatchScopingMode,
  EphemeralNamespaceMode,
  GitClaimResult,
  GitFile,
  GitImportRequest,
  GitLink,
  ImportFidelity,
  GitRepoList,
  GitStatus,
  Grant,
  GrantRelation,
  Group,
  GroupEntry,
  HandOver,
  InviteMail,
  IR,
  MarketplaceListing,
  MemberRemoval,
  MemberShare,
  NodeLogRange,
  NodeLogResult,
  NodeType,
  NotificationSettings,
  NotificationSummary,
  OrganisationState,
  SSOConnection,
  SSORole,
  PublishRequest,
  RunClusterOption,
  ResourceQty,
  RightsizeResult,
  ScheduleDeployment,
  ShareTaker,
  RunDetail,
  RunDiff,
  RunInputUpload,
  RunMetrics,
  RunLocal,
  RunSummary,
  PodEvent,
  RunTree,
  RunWorkflowRequest,
  SASpec,
  Source,
  SourceItemResponse,
  SourceItemsResponse,
  Team,
  TeamInvite,
  TeamMember,
  TeamRole,
  TemplateEntry,
  TemplateBody,
  Trigger,
  WaitingPermission,
  WorkflowsHealth,
  Analysis,
  WorkflowSummary,
} from "./types";
import { drawableIR } from "./graph";
import { statusSentence, WORKFLOW_GONE } from "./statusSentence";

// Empty (the default) makes client requests same-origin (/api), which the Next
// rewrite proxies to the Go API. Override with NEXT_PUBLIC_API_BASE only to point
// the browser at a different origin.
const BASE: string = process.env.NEXT_PUBLIC_API_BASE ?? "";

// Sent on every request. The server (when auth is enabled) requires this custom
// header on state-changing requests as its CSRF defence: a cross-site HTML form
// cannot set a custom header. Harmless when auth is off. Keep the name in sync
// with csrfHeader in api/helpers.go.
const CSRF_HEADER = "X-Requested-With";
const CSRF_VALUE = "dagweave";

// --- Auth types --------------------------------------------------------
// emailVerified drives the "verify your email" banner + onboarding gate prompts.
// Always present when auth is on; only acted on when the server has verification
// enabled.
// isSuperadmin gates the internal cross-team admin dashboard entry point. It is
// cosmetic (the server enforces the same check on /api/admin/*) and absent
// (undefined/false) for every ordinary user.
export type SetupOIDCInput = {
  issuer: string;
  clientId: string;
  clientSecret: string;
  name: string;
  scopes: string;
  groupsClaim: string;
};

export type SetupDiscovery =
  | { ok: true; issuer: string; authorizationEndpoint: string; tokenEndpoint: string }
  | { ok: false; error: string };

export type SetupCheck = { id: string; name: string; ok: boolean; detail: string };

export type SetupState = {
  envManaged: boolean;
  config: (Omit<SetupOIDCInput, "clientSecret"> & { hasSecret: boolean }) | null;
  redirectUris: string[];
  tested: boolean;
  testedAt?: string;
  testedEmail?: string;
  enforced: boolean;
  live: boolean;
  groups: {
    group: string;
    mappings: { teamId: string; teamName: string; groupName: string; role: string }[];
  }[];
};

export type AuthUser = {
  id: string;
  email: string;
  emailVerified?: boolean;
  // mfaEnabled is true once any second factor is confirmed, an authenticator app
  // or a passkey. It drives the security panel's on/off state. Always present when
  // auth is on; only acted on when the server has MFA enabled.
  mfaEnabled?: boolean;
  // The authenticator app on its own, which a passkey-only account does not have. Only /api/auth/me sends it.
  totpEnabled?: boolean;
  isSuperadmin?: boolean;
  // Reveals the Setup entry. Cosmetic: the /api/admin/setup routes check it again.
  isInstanceAdmin?: boolean;
  // Superadmin impersonation. When impersonating is
  // true this user is the target the admin is acting as; impersonatedEmail is that
  // target and realAdminEmail the admin behind the session. All absent for an
  // ordinary user. Drives the app-wide impersonation banner.
  impersonating?: boolean;
  impersonatedEmail?: string;
  realAdminEmail?: string;
  impersonationExpiresAt?: string;
};

// Result of a password login (POST /api/auth/login). "ok" carries the signed-in
// user; "mfa" means the password was correct but a second factor is required, so
// the caller must complete sign-in with verifyMfa(pendingToken, code).
export type LoginResult =
  | { status: "ok"; user: AuthUser }
  | { status: "mfa"; pendingToken: string };

// A registered passkey (WebAuthn credential) as shown in the security panel. id
// is the base64url credential id used to address it for removal; the key material
// never leaves the server.
export type Passkey = {
  id: string;
  name: string;
  createdAt: string;
};

// One API token as the settings screen sees it. `token` is the plaintext and is
// present only on the mint response: the server stores a hash and cannot ever
// hand it back, so a list never carries it.
export type ApiToken = {
  id: string;
  name: string;
  teamId?: string;
  scopes: string[];
  createdAt: string;
  expiresAt?: string;
  lastUsedAt?: string;
  revokedAt?: string;
  token?: string;
  // "personal" acts as you; "team" belongs to the team and acts under its own name.
  kind?: string;
  // Team tokens only: who made it, while that account still exists.
  createdByEmail?: string;
};

// A GitHub repository the team lets swap its Actions ID token for a short-lived token.
export type GitHubTrustRule = {
  id: string;
  repository: string;
  ref?: string;
  environment?: string;
  scopes: string[];
  createdAt: string;
  createdByEmail?: string;
};

// GET /api/tokens/github-trust: the rules, plus what a workflow file has to name.
export type GitHubTrust = {
  teamId: string;
  audience: string;
  rules: GitHubTrustRule[];
};

// One side of the public API's rate budget for the current window.
export type ApiRateBudget = {
  limit: number;
  remaining: number;
  reset: string;
};

// GET /api/tokens/usage: what the public API would allow the caller right now.
export type ApiUsage = {
  windowSeconds: number;
  user: ApiRateBudget;
  team: ApiRateBudget;
};

// One stored counter row: what one token spent on one endpoint in one UTC hour,
// under one outcome. `outcome` is a closed vocabulary of five, "ok" among them.
export type ApiUsageBucket = {
  tokenId: string;
  start: string;
  endpoint: string;
  outcome: string;
  requests: number;
};

// GET /api/tokens/usage/history: the caller's own tokens, counted by the hour and
// kept for 31 days. A successful read over the public API lands here and in no
// audit row, so this is the only record there is of it.
export type ApiUsageHistory = {
  since: string;
  bucketSeconds: number;
  buckets: ApiUsageBucket[];
};

// GET /api/usage: what the team has sent to the log ledger over the last 30
// days. Every figure is an estimate, counted as the logs were sent, and the UI
// says "about" for that reason. since is empty when nothing was sent. How long
// logs are kept is set by the Loki this install reads, not by this server.
//
// The endpoint 404s where this server keeps no logs for the team, and
// api.logUsage turns that into null: a zero would be a claim about a log
// pipeline the server cannot see.
export type LogUsage = {
  sentBytes: number;
  since?: string;
  // What the team sent a day over the last 30 days, 0 when there is too little
  // to tell.
  bytesPerDay: number;
};

// Result of GET /api/auth/me, discriminated by server response:
//   404 -> auth is disabled on the server (routes not registered)
//   401 -> auth enabled, caller is anonymous
//   200 -> auth enabled, caller is signed in
export type MeResult =
  | { status: "disabled" }
  | { status: "anon" }
  | { status: "authed"; user: AuthUser };

// Shape of GET /api/admin/stats. All money is whole USD.
export type AdminStats = {
  totalTeams: number;
  totalUsers: number;
  totalWorkflows: number;
  totalRuns: number;
  signups: { day: string; count: number }[];
  topTeams: {
    teamId: string;
    name: string;
    personal: boolean;
    workflows: number;
    runs: number;
    // Log bytes this month, or null when the meter has nothing for this team.
    // Null is not zero: it means no byte has been attributed to them.
    logBytes: number | null;
  }[];
  topTeamsCap: number;
  // Log bytes this month under a tenant that is not one of the teams, biggest
  // first. Empty on a healthy instance; anything in it is ingest nobody is
  // attributed.
  unattributedLogTenants: { tenant: string; bytes: number }[];
  connectorsEnrolled: number;
  connectorsLive: number;
  recentRuns: number;
  recentRunDays: number;
};

// What an invite link is before anybody signs in. account: sign in to accept.
// direct: a password here makes the account and joins, with no mail in between.
export type DeviceLogin = {
  machineName: string;
  teamName: string;
  userCode: string;
};

export type InviteLookup = {
  email: string;
  teamName: string;
  account: boolean;
  direct: boolean;
  // Set when a password won't join this team; provider "" means Google.
  sso?: { provider: string; org?: string };
};

export type RemovalNotice = { id: string; teamName: string };

export type AdminTeamSSO = { domain: string; enforced: boolean; provider: string; providerName: string };

// One team as GET /api/admin/teams and /api/admin/teams/{id} show it to a superadmin.
export type AdminTeam = {
  id: string;
  name: string;
  personal: boolean;
  members: { userId: string; email: string; role: string }[];
  // Only when the team has a sign-on connection.
  sso?: AdminTeamSSO;
  // Its organisation, whose connection stands in for the team's while it is required.
  organisation?: { id: string; name: string; sso?: AdminTeamSSO };
};

// What POST /api/admin/accounts says it did. created is false when the address
// already had an account nobody had signed into, which gets a fresh link instead.
export type LetInResult = {
  userId: string;
  email: string;
  teamName: string;
  created: boolean;
};

// Thrown when a normal workflow API call returns 401 while auth is enabled:
// the session has expired or was never established. The app catches this to
// flip back to the login screen.
export class AuthError extends Error {
  constructor() {
    super("Not signed in");
    this.name = "AuthError";
  }
}

// Carries the HTTP status of a failed request so a caller can branch on it. The
// login/signup screen maps it to a friendly message (401 bad creds, 409 email
// taken, 400 weak); autosave reads a 404 as "that row is gone".
export class ApiError extends Error {
  status: number;
  detail?: string;
  // The server's own error text when it sent one, even a bare status phrase that message replaces.
  serverText?: string;
  constructor(status: number, message: string, detail?: string, serverText?: string) {
    super(message);
    this.status = status;
    this.detail = detail;
    this.serverText = serverText;
    this.name = "ApiError";
  }
}

// Thrown by req() when the server's error JSON carries a machine-readable "code"
// (currently only the email-verification gate's "email_unverified"). Lets a
// caller (e.g. autosave) recognise the gate and avoid alarming a brand-new
// user with a red "Save failed" toast when the always-on verify banner already
// explains the limit. It is still an Error, so message-only callers are unaffected.
export class GateError extends Error {
  code: string;
  constructor(message: string, code: string) {
    super(message);
    this.code = code;
    this.name = "GateError";
  }
}

// The verify-gate code the server stamps on a 403 for an unverified user who hit
// the onboarding cap. Kept here so callers can match it without hardcoding.
export const EMAIL_UNVERIFIED_CODE = "email_unverified";

// The code the server stamps on a 503 from compile or decompile when the
// waiting room in front of the compute bound is full. It means the document was
// never read, so a caller must not report it as a fault in the document.
// Keep in sync with computeBusyCode in api/public_compute.go.
export const COMPUTE_BUSY_CODE = "compute_busy";

// The code on the 409 a save of a workflow linked to Git gets. Keep in sync with
// gitLinkedCode in api/git_links.go.
export const GIT_LINKED_CODE = "git_linked";

// Per-manifest outcome of a bulk import (POST /api/import/bulk). status is:
//   imported: created; id is set.
//   failed: a bad manifest; error explains why. The batch continued.
//   blocked: the verification gate stopped the batch here; code
//            is the machine-readable reason (e.g. email_unverified).
//   skipped: an item after a block that was not attempted.
export type ImportItemResult = {
  name: string;
  status: "imported" | "failed" | "blocked" | "skipped";
  id?: string;
  error?: string;
  code?: string;
  // What the manifest lost on the way in. Only present on an item that landed.
  fidelity?: ImportFidelity;
};

export type BulkImportResponse = {
  imported: number;
  results: ImportItemResult[];
};

// App-level hook invoked whenever a workflow call 401s, so the UI can drop back
// to the anonymous/login state without threading callbacks through every call.
let onUnauthorized: (() => void) | null = null;
export function setOnUnauthorized(cb: (() => void) | null) {
  onUnauthorized = cb;
}

// A body that is only a status phrase ("not found", "502 Bad Gateway") tells a person nothing,
// so the dialog shows the shared sentence for the status instead.
const BARE_STATUS =
  /^(?:[45]\d\d\b.*|(?:\w+ )?(?:not found|forbidden|unauthorized|bad request|conflict|internal server error|bad gateway|service unavailable|gateway timeout|too many requests))\.?$/i;
function isBareStatus(text: string): boolean {
  return BARE_STATUS.test(text.trim());
}

// The server builds an invite link from the host it was reached on. Behind the web app's proxy that
// is the API host (often localhost), which nobody else can open, so a loopback link is re-pointed
// at the address this page was loaded from.
export function browserOriginLink(link: string, origin: string): string {
  try {
    const u = new URL(link);
    const loopback = ["localhost", "127.0.0.1", "[::1]", "0.0.0.0"].includes(u.hostname);
    if (!loopback || u.origin === origin) return link;
    return origin + u.pathname + u.search + u.hash;
  } catch {
    return link;
  }
}
function withBrowserOrigin<T extends { link: string }>(inv: T): T {
  return { ...inv, link: browserOriginLink(inv.link, window.location.origin) };
}

async function errorMessage(res: Response): Promise<string> {
  return (await errorInfo(res)).message;
}

// Like errorMessage but also surfaces the optional machine-readable "code" the
// server attaches to gated denials (e.g. email_unverified), so req() can throw a
// GateError the caller can branch on without string-matching the message.
async function errorInfo(
  res: Response,
): Promise<{ message: string; code?: string; detail?: string; serverText?: string }> {
  let message = statusSentence(res.status);
  let code: string | undefined;
  let detail: string | undefined;
  let serverText: string | undefined;
  try {
    const body = (await res.json()) as { error?: string; code?: string; detail?: string };
    serverText = body.error || undefined;
    if (body.error && !isBareStatus(body.error)) message = body.error;
    if (body.code) code = body.code;
    if (body.detail) detail = body.detail;
  } catch {
    // non-JSON error body; keep status text
  }
  return { message, code, detail, serverText };
}

// What the global runs lists can be narrowed by.
export type RunListFilter = {
  phase?: string;
  connectorId?: string;
  workflowId?: string;
  since?: string;
  // Runs created at or after it are left out.
  until?: string;
  includeTest?: boolean;
  namespace?: string;
  namePrefix?: string;
  // "include" lists archived Argo runs beside live ones.
  archived?: "include";
};

function runListQuery(opts?: { limit?: number; offset?: number } & RunListFilter): URLSearchParams {
  const q = new URLSearchParams();
  if (opts?.limit != null) q.set("limit", String(opts.limit));
  if (opts?.offset != null) q.set("offset", String(opts.offset));
  if (opts?.phase) q.set("phase", opts.phase);
  if (opts?.connectorId) q.set("connectorId", opts.connectorId);
  if (opts?.workflowId) q.set("workflowId", opts.workflowId);
  if (opts?.since) q.set("since", opts.since);
  if (opts?.until) q.set("until", opts.until);
  if (opts?.namespace) q.set("namespace", opts.namespace);
  if (opts?.namePrefix) q.set("namePrefix", opts.namePrefix);
  if (opts?.archived) q.set("archived", opts.archived);
  return q;
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  return (await reqWithVersion<T>(path, init)).body;
}

// req plus the ETag a workflow read or save answers with.
async function reqWithVersion<T>(
  path: string,
  init?: RequestInit,
): Promise<{ body: T; version?: string }> {
  const res = await fetch(`${BASE}${path}`, {
    ...init,
    // Send the session cookie. Harmless when auth is off / same-origin.
    credentials: "include",
    headers: {
      // A multipart body has to keep the boundary the browser puts on it, so it names its own type.
      ...(init?.body instanceof FormData ? {} : { "Content-Type": "application/json" }),
      [CSRF_HEADER]: CSRF_VALUE,
      ...(init?.headers ?? {}),
    },
  });
  if (res.status === 401) {
    onUnauthorized?.();
    throw new AuthError();
  }
  if (!res.ok) {
    const { message, code, detail } = await errorInfo(res);
    throw code ? new GateError(message, code) : new ApiError(res.status, message, detail);
  }
  const version = res.headers.get("ETag") ?? undefined;
  // Mutations (PUT update, etc.) reply 200/204 with no body, so there is nothing to parse.
  if (res.status === 204) return { body: undefined as T, version };
  const text = await res.text();
  return { body: (text ? JSON.parse(text) : undefined) as T, version };
}

// getRaw is req for GETs that must preserve the HTTP status: it throws ApiError
// with the status (not a bare Error) so a caller can branch on it.
async function getRaw<T>(path: string): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    credentials: "include",
    headers: { [CSRF_HEADER]: CSRF_VALUE },
  });
  if (res.status === 401) {
    onUnauthorized?.();
    throw new AuthError();
  }
  if (!res.ok) {
    const info = await errorInfo(res);
    throw new ApiError(res.status, info.message, undefined, info.serverText);
  }
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

// postRaw is req for POSTs that must preserve the HTTP status: it throws ApiError
// with the status (not a bare Error) so a caller can branch on it. The
// marketplace publish and install flows use this.
async function postRaw<T>(path: string, body: unknown): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
    body: JSON.stringify(body),
  });
  if (res.status === 401) {
    onUnauthorized?.();
    throw new AuthError();
  }
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res));
  }
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

// Auth POST that surfaces the HTTP status via ApiError so the screen can craft
// a friendly message. Does not trip the global onUnauthorized handler: a 401
// here means "bad credentials", not "session lost".
async function authPost<T>(path: string, body: unknown): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res));
  }
  // A handler with nothing to say replies 200 and empty; res.json() calls that an error.
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

// AuditQuery is the filter surface shared by getAudit and exportAuditCsv. All
// fields are optional; empty ones are omitted from the query string. from/to are
// RFC3339 timestamps bounding the occurrence window.
// What consuming a verification link gives back. signedIn means a session cookie
// came with the reply, which is the normal path for a new account: password login
// is closed to unverified accounts, so the link is how they get in the first time.
// alreadyVerified is an old link to an address confirmed some other way. The token
// is spent in both cases; only that one hands back no session.
export type VerifyResult = {
  emailVerified: boolean;
  signedIn?: boolean;
  alreadyVerified?: boolean;
  // An account somebody let in, which has no password yet and so no way back but this link.
  noPassword?: boolean;
};

export type AuditQuery = {
  action?: string;
  actor?: string;
  outcome?: string;
  objectType?: string;
  objectId?: string;
  // Any part of the name or id of what was acted on.
  object?: string;
  reads?: "hide" | "only";
  from?: string;
  to?: string;
  before?: string;
  limit?: number;
};

// What building or editing a run identity sends. One of userId, groupId or team names who runs as it.
export type SASpecBody = {
  name: string;
  templateId: string;
  params: Record<string, string>;
  scopeIds: string[];
  userId?: string;
  groupId?: string;
  team?: boolean;
};

// auditParams serializes an AuditQuery into query params, dropping empties.
function auditParams(opts?: AuditQuery): URLSearchParams {
  const q = new URLSearchParams();
  if (opts?.action) q.set("action", opts.action);
  if (opts?.actor) q.set("actor", opts.actor);
  if (opts?.outcome) q.set("outcome", opts.outcome);
  if (opts?.objectType) q.set("objectType", opts.objectType);
  if (opts?.objectId) q.set("objectId", opts.objectId);
  if (opts?.object) q.set("object", opts.object);
  if (opts?.reads) q.set("reads", opts.reads);
  if (opts?.from) q.set("from", opts.from);
  if (opts?.to) q.set("to", opts.to);
  if (opts?.before) q.set("before", opts.before);
  if (opts?.limit != null) q.set("limit", String(opts.limit));
  return q;
}

// withDiffArrays fills in the three arrays a RunDiff declares. The type says
// they are always there and the server always sends them, but the type is an
// assertion over whatever JSON.parse returned, so a proxy, a stub or an older
// build can hand the renderer a shape it will read .length off and throw on.
function withDiffArrays(d: RunDiff): RunDiff {
  return {
    ...d,
    compared: Array.isArray(d?.compared) ? d.compared : [],
    changes: Array.isArray(d?.changes) ? d.changes : [],
    unknown: Array.isArray(d?.unknown) ? d.unknown : [],
  };
}

// The same hole one screen up from the diff: PlacementLine maps over skipped, a
// RunPlacement declares it, and nothing between JSON.parse and the render checks.
function withPlacementSkips(r: RunDetail): RunDetail {
  if (!r?.placement || Array.isArray(r.placement.skipped)) return r;
  return { ...r, placement: { ...r.placement, skipped: [] } };
}

// --- WebAuthn / passkey glue -------------------------------------------
// The server speaks the JSON WebAuthn dialect (base64url strings) while the
// browser credentials API speaks ArrayBuffers. These helpers bridge the two
// directly, so no extra dependency is needed.

function bufToB64url(buf: ArrayBuffer): string {
  const bytes = new Uint8Array(buf);
  let bin = "";
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function b64urlToBuf(s: string): ArrayBuffer {
  const pad = s.length % 4 === 0 ? "" : "=".repeat(4 - (s.length % 4));
  const bin = atob(s.replace(/-/g, "+").replace(/_/g, "/") + pad);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return bytes.buffer;
}

// The credential-options JSON the server returns from a Begin call. Only the
// fields we must decode into ArrayBuffers are named; the rest pass through.
type OptionsJSON = Record<string, unknown> & {
  challenge: string;
  user?: { id: string } & Record<string, unknown>;
  excludeCredentials?: ({ id: string } & Record<string, unknown>)[];
  allowCredentials?: ({ id: string } & Record<string, unknown>)[];
};

function decodeCreationOptions(pk: OptionsJSON): PublicKeyCredentialCreationOptions {
  return {
    ...(pk as unknown as PublicKeyCredentialCreationOptions),
    challenge: b64urlToBuf(pk.challenge),
    user: {
      ...(pk.user as unknown as PublicKeyCredentialUserEntity),
      id: b64urlToBuf(pk.user!.id),
    },
    excludeCredentials: (pk.excludeCredentials ?? []).map((c) => ({
      ...(c as unknown as PublicKeyCredentialDescriptor),
      id: b64urlToBuf(c.id),
    })),
  };
}

function decodeRequestOptions(pk: OptionsJSON): PublicKeyCredentialRequestOptions {
  return {
    ...(pk as unknown as PublicKeyCredentialRequestOptions),
    challenge: b64urlToBuf(pk.challenge),
    allowCredentials: (pk.allowCredentials ?? []).map((c) => ({
      ...(c as unknown as PublicKeyCredentialDescriptor),
      id: b64urlToBuf(c.id),
    })),
  };
}

function encodeAttestation(cred: PublicKeyCredential) {
  const resp = cred.response as AuthenticatorAttestationResponse;
  return {
    id: cred.id,
    rawId: bufToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      attestationObject: bufToB64url(resp.attestationObject),
      clientDataJSON: bufToB64url(resp.clientDataJSON),
      transports: resp.getTransports?.() ?? [],
    },
  };
}

function encodeAssertion(cred: PublicKeyCredential) {
  const resp = cred.response as AuthenticatorAssertionResponse;
  return {
    id: cred.id,
    rawId: bufToB64url(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      authenticatorData: bufToB64url(resp.authenticatorData),
      clientDataJSON: bufToB64url(resp.clientDataJSON),
      signature: bufToB64url(resp.signature),
      userHandle: resp.userHandle ? bufToB64url(resp.userHandle) : undefined,
    },
  };
}

// The repo list four screens ask for, while one fan-out over the team's GitHub
// accounts is still running. Held only until it settles, so nothing here has an
// age.
let reposInFlight: Promise<GitRepoList> | null = null;

// A cluster can be what was not found, so a 404 asks whether the workflow still reads.
function orWorkflowGone<T>(id: string, sent: Promise<T>): Promise<T> {
  return sent.catch(async (e: unknown) => {
    if (e instanceof ApiError && e.status === 404) {
      const gone = await api.getWorkflow(id).then(
        () => false,
        (again) => again instanceof ApiError && again.status === 404,
      );
      if (gone) throw new ApiError(404, WORKFLOW_GONE, undefined, e.serverText);
    }
    throw e;
  });
}

export const api = {
  base: BASE,

  async getNodeTypes(): Promise<NodeType[]> {
    const types = await req<NodeType[]>("/api/node-types");
    // Guard against null ports (a node type with no inputs/outputs).
    return types.map((t) => ({
      ...t,
      ports: {
        inputs: t.ports?.inputs ?? [],
        outputs: t.ports?.outputs ?? [],
      },
    }));
  },

  // Returns yaml on success; throws Error(message) on a 400 { error }. The
  // optional mode selects the assembly: absent/"monolith" is the single-doc
  // megaworkflow (the live view); "registry" splits reusable templates into
  // standalone versioned (vN) WorkflowTemplates the root references, which is the
  // export bundle. "registry" resolves through the server-side WFT registry, which
  // writes vN rows, so only call it on an explicit export, not the live loop.
  compile(ir: IR, mode?: "monolith" | "decomposed" | "registry"): Promise<{ yaml: string }> {
    const q = mode && mode !== "monolith" ? `?mode=${mode}` : "";
    return req<{ yaml: string }>(`/api/compile${q}`, {
      method: "POST",
      body: JSON.stringify(ir),
    });
  },

  // The vendored dagweave-catalog items (GET /api/catalog), shaped as NodeType so
  // they slot into the picker beside core/custom types. Each item's typeId is its
  // catalog id; picking one drops a catalog-ref node bound to that id + version.
  // Ports are guarded like getNodeTypes (the endpoint emits arrays, never null).
  async catalog(): Promise<NodeType[]> {
    const items = await req<NodeType[]>("/api/catalog");
    return items.map((t) => ({
      ...t,
      ports: {
        inputs: t.ports?.inputs ?? [],
        outputs: t.ports?.outputs ?? [],
      },
    }));
  },

  // The embedded IR JSON Schema: the single source of truth for form shape,
  // titles and enums, shared with server-side validation.
  getIrSchema(): Promise<Record<string, unknown>> {
    return req<Record<string, unknown>>("/api/ir-schema");
  },

  // Reverse: a WorkflowTemplate YAML (raw text) -> reconstructed IR.
  // dropped names the keys the workflow doesn't keep; null when the server couldn't tell.
  async decompile(yaml: string): Promise<{ ir: IR; dropped: string[] | null }> {
    const res = await fetch(`${BASE}/api/decompile?dropped=1`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "text/plain", [CSRF_HEADER]: CSRF_VALUE },
      body: yaml,
    });
    if (!res.ok) {
      let message = statusSentence(res.status);
      let detail: string | undefined;
      try {
        const body = (await res.json()) as { error?: string; detail?: string };
        detail = body.detail;
        if (body.error) message = body.error;
      } catch {
        // non-JSON error body; keep status text
      }
      throw new ApiError(res.status, message, detail);
    }
    const { droppedKeys = [], ...ir } = (await res.json()) as { droppedKeys?: string[] | null };
    return { ir: drawableIR(ir), dropped: droppedKeys };
  },

  // Bulk import: a multi-document Argo YAML paste (or the concatenation of
  // several uploaded files, joined on `---`) creates one workflow per manifest
  // in the caller's workspace, through the same gated create path as
  // createWorkflow. Returns the per-item summary; a non-2xx is a whole-request
  // failure (e.g. empty body), whereas per-manifest failures ride back in results.
  async importBulk(yaml: string): Promise<BulkImportResponse> {
    const res = await fetch(`${BASE}/api/import/bulk`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "text/plain", [CSRF_HEADER]: CSRF_VALUE },
      body: yaml,
    });
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) {
      throw new Error(await errorMessage(res));
    }
    return (await res.json()) as BulkImportResponse;
  },

  listWorkflows(): Promise<WorkflowSummary[]> {
    return req<WorkflowSummary[]>("/api/workflows");
  },

  blueprints(): Promise<BlueprintEntry[]> {
    return req<BlueprintEntry[]>("/api/blueprints").then((bs) =>
      bs.map((b) => ({ ...b, ir: drawableIR(b.ir) })),
    );
  },

  templates(): Promise<TemplateEntry[]> {
    return req<TemplateEntry[]>("/api/templates");
  },

  // Publish the current canvas as a named, reusable WorkflowTemplate.
  // The server compiles the IR to a WFT body, mints a
  // referenceable base-vN under the sanitized name, and returns the minted name.
  // visibility optionally shares it: "team" (teammates may reference it),
  // "marketplace" (listed for the publishing team only) or "organisation" (listed
  // for every team in its organisation).
  publishTemplate(
    name: string,
    ir: IR,
    visibility?: "team" | "marketplace" | "organisation",
  ): Promise<{ name: string; base: string; version: number }> {
    return postRaw<{ name: string; base: string; version: number }>(
      "/api/templates/publish",
      { name, ir, visibility },
    );
  },

  // Browse the marketplace gallery: the listings of every team the caller is in,
  // latest version per base, with publishing-team attribution. limit/offset
  // paginate, and the server clamps the page and caps the limit, so the
  // gallery is always bounded.
  marketplaceListings(opts?: { limit?: number; offset?: number }): Promise<MarketplaceListing[]> {
    const q = new URLSearchParams();
    if (opts?.limit != null) q.set("limit", String(opts.limit));
    if (opts?.offset != null) q.set("offset", String(opts.offset));
    const qs = q.toString();
    return getRaw<MarketplaceListing[]>(`/api/marketplace/listings${qs ? `?${qs}` : ""}`);
  },

  // One listing's WorkflowTemplate, to look inside before installing.
  marketplaceListing(name: string): Promise<TemplateBody & { owner: string; ownerName?: string; own?: boolean }> {
    return getRaw<TemplateBody & { owner: string; ownerName?: string; own?: boolean }>(`/api/marketplace/listings/${encodeURIComponent(name)}`);
  },

  // Install a marketplace listing by its minted name, re-minted under the listing's
  // own base: the server copies the WFT into the caller's own registry as an
  // editable, referenceable base-vN.
  installListing(name: string): Promise<{ name: string; base: string; version: number }> {
    return postRaw<{ name: string; base: string; version: number }>(
      "/api/marketplace/install",
      { name },
    );
  },

  // One WorkflowTemplate body by its minted name: the YAML
  // manifest plus the entrypoint + declared input parameters the reference-node UI
  // derives from it (the templateRef target and the params form).
  templateBody(name: string): Promise<TemplateBody> {
    return req<TemplateBody>(`/api/templates/${encodeURIComponent(name)}`);
  },

  // Runtime feature flags the login screen needs: whether auth is on at all and
  // whether "Sign in with GitHub" should be offered.
  config(): Promise<{
    authEnabled: boolean;
    githubOAuth: boolean;
    googleOAuth?: boolean;
    oidcName?: string;
    samlName?: string;
    emailVerification: boolean;
    mfaEnabled: boolean;
    webauthnEnabled: boolean;
    runUploadRoute?: boolean;
    signupOpen?: boolean;
  }> {
    return req<{
      authEnabled: boolean;
      githubOAuth: boolean;
      emailVerification: boolean;
      mfaEnabled: boolean;
      webauthnEnabled: boolean;
      runUploadRoute?: boolean;
        signupOpen?: boolean;
    }>("/api/config");
  },

  // One file into the cluster's store ahead of the run, sent as itself and not as 4/3 of itself.
  uploadRunInput(
    workflowId: string,
    target: { connectorId: string; namespace: string; argoInstanceId?: string },
    artifact: string,
    file: File,
  ): Promise<RunInputUpload> {
    const form = new FormData();
    form.append("connectorId", target.connectorId);
    form.append("namespace", target.namespace);
    form.append("argoInstanceId", target.argoInstanceId ?? "");
    form.append("artifact", artifact);
    form.append("file", file, file.name);
    return req<RunInputUpload>(
      `/api/workflows/${encodeURIComponent(workflowId)}/inputs`,
      { method: "POST", body: form },
    );
  },

  // Read-only cross-team stats for the superadmin dashboard (GET /api/admin/stats).
  // Server-gated by ADMIN_EMAILS: a non-superadmin gets a 404 (the endpoint's
  // existence is never revealed), which surfaces here as an ApiError with status 404.
  adminStats(): Promise<AdminStats> {
    return req<AdminStats>("/api/admin/stats");
  },

  // The instance admin's setup page. A non-admin gets a 404 on every one of these.
  setupState(): Promise<SetupState> {
    return req<SetupState>("/api/admin/setup");
  },
  setupChecks(): Promise<{ checks: SetupCheck[] }> {
    return req<{ checks: SetupCheck[] }>("/api/admin/setup/checks");
  },
  // Reads the issuer's discovery document and answers ok or the exact error; saves nothing.
  setupDiscover(issuer: string): Promise<SetupDiscovery> {
    return req<SetupDiscovery>("/api/admin/setup/oidc/discover", {
      method: "POST",
      body: JSON.stringify({ issuer }),
    });
  },
  // A blank clientSecret keeps the saved one.
  setupSaveOIDC(c: SetupOIDCInput): Promise<SetupState> {
    return req<SetupState>("/api/admin/setup/oidc", { method: "PUT", body: JSON.stringify(c) });
  },
  setupEnforce(enforced: boolean): Promise<SetupState> {
    return req<SetupState>("/api/admin/setup/oidc/enforced", {
      method: "PUT",
      body: JSON.stringify({ enforced }),
    });
  },


  // A team name, part of one, a team id or a member's full address.
  adminFindTeams(q: string): Promise<{ teams: AdminTeam[]; cap: number }> {
    return req(`/api/admin/teams?q=${encodeURIComponent(q)}`);
  },

  adminTeam(id: string): Promise<AdminTeam> {
    return req<AdminTeam>(`/api/admin/teams/${encodeURIComponent(id)}`);
  },

  // The way back in for a team locked out by its own single sign-on.
  adminRemoveSSO(teamId: string): Promise<void> {
    return req<void>(`/api/admin/teams/${encodeURIComponent(teamId)}/sso`, { method: "DELETE" });
  },

  adminRemoveOrganisationSSO(organisationId: string): Promise<void> {
    return req<void>(`/api/admin/organisations/${encodeURIComponent(organisationId)}/sso`, { method: "DELETE" });
  },

  // Ends a dispatched run the cluster stopped reporting on. 409 for one already finished or still queued.
  adminEndRun(teamId: string, runId: string): Promise<{ runId: string; phase: string }> {
    return req(
      `/api/admin/teams/${encodeURIComponent(teamId)}/runs/${encodeURIComponent(runId)}/end`,
      { method: "POST" },
    );
  },

  // Give an address an account and mail it a link that signs it in once.
  letIn(email: string, teamName: string): Promise<LetInResult> {
    return postRaw<LetInResult>("/api/admin/accounts", { email, teamName });
  },

  // Begin a superadmin impersonation of a target user. Requires
  // a fresh MFA step-up code; the server reissues the session cookie for a short,
  // read-mostly, fully-audited impersonation session. Surfaces the server's 403/404
  // reason via ApiError so the admin sees why a start was refused.
  startImpersonation(targetUserId: string, mfaCode: string): Promise<AuthUser> {
    return authPost<AuthUser>("/api/admin/impersonate", { targetUserId, mfaCode });
  },

  // The same start proved with a passkey; two round trips, and the target rides the finish.
  async startImpersonationWithPasskey(targetUserId: string): Promise<AuthUser> {
    const options = await authPost<{ publicKey: OptionsJSON }>(
      "/api/admin/impersonate/passkey/begin",
      {},
    );
    const cred = (await navigator.credentials.get({
      publicKey: decodeRequestOptions(options.publicKey),
    })) as PublicKeyCredential | null;
    if (!cred) throw new Error("Passkey step-up was cancelled.");
    return authPost<AuthUser>("/api/admin/impersonate/passkey/finish", {
      targetUserId,
      credential: encodeAssertion(cred),
    });
  },

  // End the current impersonation and return the admin to their own session (no
  // re-login). Resolves with the admin's user on success.
  stopImpersonation(): Promise<AuthUser> {
    return authPost<AuthUser>("/api/admin/impersonate/stop", {});
  },

  // Publish (or unpublish) one minted WorkflowTemplate version, addressed by its
  // minted name. Publishing makes it referenceable in My
  // Templates; false is unpublish. 200 with no body on success.
  setPublished(name: string, published: boolean): Promise<void> {
    return req<void>(`/api/templates/${encodeURIComponent(name)}/published`, {
      method: "PUT",
      body: JSON.stringify({ published }),
    });
  },

  // Moves steps on an older version of base to its newest published one.
  upgradeWorkflow(id: string, base?: string): Promise<{ upgraded: number }> {
    return req<{ upgraded: number }>(
      `/api/workflows/${encodeURIComponent(id)}/upgrade`,
      { method: "POST", body: JSON.stringify(base ? { base } : {}) },
    );
  },

  async createWorkflow(ir: IR): Promise<{ id: string; version?: string }> {
    const { body, version } = await reqWithVersion<{ id: string }>("/api/workflows", {
      method: "POST",
      body: JSON.stringify({ ...ir, workflowId: "" }),
    });
    return { ...body, version };
  },

  getWorkflow(id: string): Promise<IR> {
    return req<IR>(`/api/workflows/${encodeURIComponent(id)}`).then(drawableIR);
  },

  // The version to quote on the next save comes back with the read.
  async getWorkflowWithVersion(id: string): Promise<{ ir: IR; version?: string }> {
    const { body, version } = await reqWithVersion<unknown>(`/api/workflows/${encodeURIComponent(id)}`);
    return { ir: drawableIR(body), version };
  },

  // With baseVersion set, a workflow changed since then is refused with a 409.
  async updateWorkflow(id: string, ir: IR, baseVersion?: string): Promise<string | undefined> {
    const { version } = await reqWithVersion<void>(`/api/workflows/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(ir),
      ...(baseVersion ? { headers: { "If-Match": baseVersion } } : {}),
    });
    return version;
  },

  // Replace a workflow's labels (workspace filter facet). Server normalises
  // (trim/dedup/sort); 200 with no body on success.
  setWorkflowLabels(id: string, labels: string[]): Promise<void> {
    return req<void>(`/api/workflows/${encodeURIComponent(id)}/labels`, {
      method: "PUT",
      body: JSON.stringify({ labels }),
    });
  },

  // 204 No Content on success, so there is no body to parse.
  async deleteWorkflow(id: string): Promise<void> {
    const res = await fetch(
      `${BASE}/api/workflows/${encodeURIComponent(id)}`,
      {
        method: "DELETE",
        credentials: "include",
        headers: { [CSRF_HEADER]: CSRF_VALUE },
      },
    );
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  duplicateWorkflow(id: string): Promise<{ id: string }> {
    return req<{ id: string }>(
      `/api/workflows/${encodeURIComponent(id)}/duplicate`,
      { method: "POST" },
    );
  },

  publish(id: string, body: PublishRequest): Promise<{ url: string }> {
    return req<{ url: string }>(
      `/api/workflows/${encodeURIComponent(id)}/publish`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
  },

  // The repositories the dagweave GitHub App can publish to (empty when the App
  // is unconfigured or the caller may write to none), and the connected accounts
  // that did not answer. Populates the Publish repo dropdown.
  listGitRepos(): Promise<GitRepoList> {
    if (reposInFlight) return reposInFlight;
    const load = req<GitRepoList>("/api/git/repos");
    reposInFlight = load;
    const settled = () => {
      reposInFlight = null;
    };
    load.then(settled, settled);
    return load;
  },

  // Whether the App is configured here, and which accounts this team has claimed.
  gitStatus(): Promise<GitStatus> {
    return req<GitStatus>("/api/git/status");
  },

  // Bind an installation to the caller's team; both arguments come off GitHub's redirect.
  claimGitInstallation(installationId: number, code: string): Promise<GitClaimResult> {
    return req<GitClaimResult>("/api/git/installations/claim", {
      method: "POST",
      body: JSON.stringify({ installationId, code }),
    });
  },

  // Give up a claimed installation; the answer counts the workflows it unlinked.
  releaseGitInstallation(id: number): Promise<{ unlinked: number }> {
    return req<{ unlinked: number }>(`/api/git/installations/${id}`, { method: "DELETE" });
  },

  // Import every Argo manifest from a GitHub repo the App can reach, creating one
  // saved workflow per manifest through the same gated create path as bulk import.
  // Returns the identical per-item summary; a non-2xx is a whole-request failure
  // (App unconfigured, repo not installed), whereas per-manifest outcomes ride
  // back in results.
  gitImport(body: GitImportRequest): Promise<BulkImportResponse> {
    return req<BulkImportResponse>("/api/git/import", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // Link a file, or every Argo resource in a folder, so each stays in step with Git.
  gitLink(body: { repo: string; ref: string; path: string }): Promise<BulkImportResponse> {
    return req<BulkImportResponse>("/api/git/link", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // A workflow's Git link, or null when it has none.
  async workflowGitLink(id: string): Promise<GitLink | null> {
    try {
      return await req<GitLink>(`/api/workflows/${encodeURIComponent(id)}/git`);
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    }
  },

  // Re-read a linked workflow's file at its branch tip.
  syncWorkflowGitLink(id: string): Promise<GitLink> {
    return req<GitLink>(`/api/workflows/${encodeURIComponent(id)}/git/sync`, { method: "POST" });
  },

  // The linked file as Git holds it at the commit Dagweave last read.
  workflowGitFile(id: string): Promise<GitFile> {
    return req<GitFile>(`/api/workflows/${encodeURIComponent(id)}/git/file`);
  },

  // Link a workflow that already exists to one file. Its body becomes the file's.
  linkWorkflowGit(id: string, body: { repo: string; ref: string; path: string }): Promise<GitLink> {
    return req<GitLink>(`/api/workflows/${encodeURIComponent(id)}/git`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
  },

  unlinkWorkflowGit(id: string): Promise<void> {
    return req<void>(`/api/workflows/${encodeURIComponent(id)}/git`, { method: "DELETE" });
  },

  // --- Connectors & runs -------------------------------------------------

  listConnectors(): Promise<Connector[]> {
    return req<Connector[]>("/api/connectors");
  },

  // Enumerate the importable Argo definitions (WorkflowTemplates and
  // CronWorkflows) in one namespace a connector serves. Populates the
  // "From cluster" import picker.
  clusterList(body: ClusterListRequest): Promise<ClusterListResponse> {
    return req<ClusterListResponse>("/api/cluster/list", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // The live WorkflowTemplates, ClusterWorkflowTemplates and CronWorkflows on a served target.
  clusterResources(body: ClusterListRequest): Promise<ClusterResourcesResponse> {
    return req<ClusterResourcesResponse>("/api/cluster/resources", { method: "POST", body: JSON.stringify(body) });
  },

  clusterResourceYaml(ref: ClusterResourceRef): Promise<{ yaml: string }> {
    return req<{ yaml: string }>("/api/cluster/resources/get", { method: "POST", body: JSON.stringify(ref) });
  },

  updateClusterResource(ref: ClusterResourceRef, yaml: string): Promise<void> {
    return req<void>("/api/cluster/resources", { method: "PUT", body: JSON.stringify({ ...ref, yaml }) });
  },

  deleteClusterResource(ref: ClusterResourceRef): Promise<void> {
    return req<void>("/api/cluster/resources", { method: "DELETE", body: JSON.stringify(ref) });
  },

  suspendClusterResource(ref: ClusterResourceRef, suspend: boolean): Promise<void> {
    return req<void>("/api/cluster/resources/suspend", { method: "POST", body: JSON.stringify({ ...ref, suspend }) });
  },

  // Apply a catalogue item's WorkflowTemplate to a served target, under the item's own name.
  installCatalogItem(id: string, target: ClusterListRequest): Promise<{ name: string }> {
    return req<{ name: string }>(`/api/catalog/${encodeURIComponent(id)}/install`, { method: "POST", body: JSON.stringify(target) });
  },

  // Import the named definitions from a served namespace, creating one saved
  // workflow per definition through the same gated create path as bulk import.
  // Returns the identical per-item summary; per-definition outcomes ride back in
  // results while a non-2xx is a whole-request failure.
  clusterImport(body: ClusterImportRequest): Promise<BulkImportResponse> {
    return req<BulkImportResponse>("/api/cluster/import", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // --- Data sources (the test-run source picker) -------------------------

  // The caller's registered data sources. The picker filters these to sources
  // bound to an online connector before offering them.
  listSources(): Promise<Source[]> {
    return req<Source[]>("/api/sources");
  },

  // Register a source on a cluster. The answer carries the label its Secret needs.
  createSource(body: { name: string; type: Source["type"]; connectorId: string }): Promise<Source> {
    return req<Source>("/api/sources", { method: "POST", body: JSON.stringify(body) });
  },

  deleteSource(id: string): Promise<void> {
    return req<void>(`/api/sources/${encodeURIComponent(id)}`, { method: "DELETE" });
  },

  // Enumerate a source's items (paged). cursor "" fetches the first page and the reply's nextCursor drives "Load more". There is no filter: no driver implements one, and the API answers ?query= with a 400.
  sourceItems(id: string, cursor?: string): Promise<SourceItemsResponse> {
    const qs = new URLSearchParams();
    if (cursor) qs.set("cursor", cursor);
    const suffix = qs.toString() ? `?${qs.toString()}` : "";
    return req<SourceItemsResponse>(
      `/api/sources/${encodeURIComponent(id)}/items${suffix}`,
    );
  },

  // Fetch one selected item's full field set, to drop into the test-run param map.
  sourceItem(id: string, itemId: string): Promise<SourceItemResponse> {
    return req<SourceItemResponse>(
      `/api/sources/${encodeURIComponent(id)}/items/${encodeURIComponent(itemId)}`,
    );
  },

  // The reply's enrollmentToken + helmCommand are shown once, so the caller must
  // surface them immediately; they're never returned again.
  createConnector(name: string, replaces?: string): Promise<CreateConnectorResult> {
    return req<CreateConnectorResult>("/api/connectors", {
      method: "POST",
      body: JSON.stringify(replaces ? { name, replaces } : { name }),
    });
  },

  // A tail of the connector's own pod logs. Admin/owner only server-side, so a 403 here is an answer, not a bug.
  connectorLogs(id: string, tail?: number): Promise<ConnectorLogs> {
    const suffix = tail ? `?tail=${tail}` : "";
    return req<ConnectorLogs>(
      `/api/connectors/${encodeURIComponent(id)}/logs${suffix}`,
    );
  },

  // 204 No Content on success, so there is no body to parse.
  async deleteConnector(id: string): Promise<void> {
    const res = await fetch(
      `${BASE}/api/connectors/${encodeURIComponent(id)}`,
      {
        method: "DELETE",
        credentials: "include",
        headers: { [CSRF_HEADER]: CSRF_VALUE },
      },
    );
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  listMachines(): Promise<MachinesResponse> {
    return req<MachinesResponse>("/api/machines");
  },

  // 204 No Content on success. The owner of the machine may, and so may a team owner or admin.
  async deleteMachine(id: string): Promise<void> {
    const res = await fetch(`${BASE}/api/machines/${encodeURIComponent(id)}`, {
      method: "DELETE",
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  // key makes a retry of the same press answer with the run it already started.
  runWorkflow(id: string, body: RunWorkflowRequest, key?: string): Promise<{ runId: string }> {
    return orWorkflowGone(id, req<{ runId: string }>(
      `/api/workflows/${encodeURIComponent(id)}/run`,
      {
        method: "POST",
        body: JSON.stringify(body),
        headers: key ? { "Idempotency-Key": key } : undefined,
      },
    ));
  },

  // Clusters to rank, unavailable ones included with their reason.
  listRunClusters(id: string): Promise<{ clusters: RunClusterOption[] }> {
    return orWorkflowGone(id, req<{ clusters: RunClusterOption[] }>(
      `/api/workflows/${encodeURIComponent(id)}/clusters`,
    ));
  },

  // Deploy a saved CronWorkflow document to a connector-served cluster: applies its
  // backing WorkflowTemplates then the CronWorkflow schedule (Argo's cron controller
  // runs it thereafter). Same request shape as runWorkflow.
  deploySchedule(id: string, body: RunWorkflowRequest): Promise<{ status: string }> {
    return req<{ status: string }>(
      `/api/workflows/${encodeURIComponent(id)}/deploy-schedule`,
      {
        method: "POST",
        body: JSON.stringify(body),
      },
    );
  },

  // Where this CronWorkflow is deployed now.
  listScheduleDeployments(id: string): Promise<ScheduleDeployment[]> {
    return req<{ schedules: ScheduleDeployment[] }>(
      `/api/workflows/${encodeURIComponent(id)}/deploy-schedule`,
    ).then((r) => r.schedules ?? []);
  },

  // Delete the CronWorkflow from its cluster, or from one target when given.
  removeSchedule(
    id: string,
    target?: { namespace: string; argoInstanceId?: string },
  ): Promise<ScheduleDeployment[]> {
    return req<{ schedules: ScheduleDeployment[] }>(
      `/api/workflows/${encodeURIComponent(id)}/deploy-schedule`,
      { method: "DELETE", ...(target ? { body: JSON.stringify(target) } : {}) },
    ).then((r) => r.schedules ?? []);
  },

  // The owner's runs across all workflows, newest first. limit/offset paginate; the
  // server applies a default page size and caps the limit, so a page is always
  // bounded. Backs the global Runs list.
  // filter narrows it the way the Runs screen does: phase (a keyword like "failed"),
  // one cluster or machine, a window start, and whether test runs are wanted.
  listRuns(opts?: { limit?: number; offset?: number } & RunListFilter): Promise<RunSummary[]> {
    const q = runListQuery(opts);
    if (opts?.includeTest) q.set("includeTest", "true");
    const qs = q.toString();
    return req<RunSummary[]>(`/api/runs${qs ? `?${qs}` : ""}`);
  },

  // The runs on the user's clusters dagweave never started, newest first. The
  // server decides which clusters the caller may read and returns nothing for a
  // caller granted none, so an empty list is an answer, not an error.
  listAdoptedRuns(opts?: { limit?: number; offset?: number } & RunListFilter): Promise<RunSummary[]> {
    const q = runListQuery(opts);
    const qs = q.toString();
    return req<RunSummary[]>(`/api/runs/adopted${qs ? `?${qs}` : ""}`);
  },

  // The caller's team audit trail, newest first. action/actor/outcome each
  // filter exactly (actor by user id or email); from/to bound the occurrence
  // window (RFC3339); before is an RFC3339 cursor (the oldest loaded row's
  // occurredAt) for pagination; limit bounds the page. Throws ApiError, which
  // carries the status.
  getAudit(opts?: AuditQuery): Promise<AuditEvent[]> {
    const qs = auditParams(opts).toString();
    return getRaw<AuditEvent[]>(`/api/audit${qs ? `?${qs}` : ""}`);
  },

  // The action names present in this team's trail, for the viewer's filter.
  getAuditActions(): Promise<string[]> {
    return getRaw<string[]>("/api/audit/actions");
  },

  // Download the audit trail as a CSV attachment: every row the filters match,
  // however many pages that is. Same auth/CSRF as getAudit.
  async exportAuditCsv(opts?: AuditQuery): Promise<void> {
    const q = auditParams(opts);
    q.set("format", "csv");
    const res = await fetch(`${BASE}/api/audit?${q.toString()}`, {
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "audit.csv";
    a.click();
    URL.revokeObjectURL(url);
  },

  // One workflow's run history, newest first. phase filters to a single
  // phase (e.g. "FAILED", "RUNNING"); limit/offset paginate. Backs the
  // per-workflow Runs view.
  // since is the metrics response's own lower bound, handed straight back.
  // includeTest asks for the test runs the server holds back by default.
  listWorkflowRuns(
    workflowId: string,
    opts?: {
      phase?: string;
      limit?: number;
      offset?: number;
      since?: string;
      includeTest?: boolean;
    },
  ): Promise<RunSummary[]> {
    const q = new URLSearchParams();
    if (opts?.phase) q.set("phase", opts.phase);
    if (opts?.limit != null) q.set("limit", String(opts.limit));
    if (opts?.offset != null) q.set("offset", String(opts.offset));
    if (opts?.since) q.set("since", opts.since);
    if (opts?.includeTest) q.set("includeTest", "true");
    const qs = q.toString();
    return req<RunSummary[]>(
      `/api/workflows/${encodeURIComponent(workflowId)}/runs${qs ? `?${qs}` : ""}`,
    );
  },

  // Health/trend aggregates for one workflow over a window (default 30 days).
  workflowMetrics(workflowId: string, days?: number): Promise<RunMetrics> {
    const q = days != null ? `?days=${days}` : "";
    return req<RunMetrics>(
      `/api/workflows/${encodeURIComponent(workflowId)}/metrics${q}`,
    );
  },

  // Owner-scoped aggregate health/trend across ALL the caller's workflows over a
  // window (default 30 days). Backs the global Runs summary.
  // A row per workflow over a window, with the window start the server used.
  workflowsHealth(days?: number): Promise<WorkflowsHealth> {
    const q = days != null ? `?days=${days}` : "";
    return req<WorkflowsHealth>(`/api/metrics/workflows${q}`);
  },

  // Slowest and flaky steps, failure clusters, regressions and the runs-by-steps grid.
  analysis(days: number, workflow?: string): Promise<Analysis> {
    const q = new URLSearchParams({ days: String(days) });
    if (workflow) q.set("workflow", workflow);
    return req<Analysis>(`/api/analysis?${q}`);
  },

  // What changed between this run and the last successful run of the same workflow before it.
  runDiff(runId: string): Promise<RunDiff> {
    return req<RunDiff>(`/api/runs/${encodeURIComponent(runId)}/diff`).then(withDiffArrays);
  },

  metrics(days?: number): Promise<RunMetrics> {
    const q = days != null ? `?days=${days}` : "";
    return req<RunMetrics>(`/api/metrics${q}`);
  },

  // The list-level SSE endpoint URL for a workflow's runs. EventSource can't set
  // the CSRF header, but a GET stream doesn't need it, and withCredentials sends
  // the session cookie. Returns the URL so the caller owns the EventSource.
  workflowRunEventsUrl(workflowId: string): string {
    return `${BASE}/api/workflows/${encodeURIComponent(workflowId)}/runs/events`;
  },

  // The single-run SSE endpoint URL: one run's live status frames, in place of the
  // RunViewer 2s poll as the live surface. Same rationale as workflowRunEventsUrl:
  // EventSource can't set the CSRF header, but a GET stream doesn't need it, and
  // withCredentials carries the session cookie. The caller owns the EventSource.
  runEventsUrl(runId: string): string {
    return `${BASE}/api/runs/${encodeURIComponent(runId)}/events`;
  },

  getRun(id: string): Promise<RunDetail> {
    return req<RunDetail>(`/api/runs/${encodeURIComponent(id)}`).then(withPlacementSkips);
  },

  // Re-run a past run: re-dispatch the SAME workflow with the
  // original run's connector, namespace and runtime parameters, returning the fresh
  // run id. Same authz gate as running the workflow. A clear error surfaces if the
  // workflow was deleted (404) or its connector is offline (503).
  // params holds only the values the person changed; the rest are the original run's.
  rerunRun(id: string, params?: Record<string, string>): Promise<{ runId: string }> {
    return req<{ runId: string }>(`/api/runs/${encodeURIComponent(id)}/rerun`, {
      method: "POST",
      ...(params && Object.keys(params).length ? { body: JSON.stringify({ params }) } : {}),
    });
  },

  // A minutes-long URL on the artifact origin naming one object; the object rides in the body because a key has slashes.
  mintArtifactToken(
    runId: string,
    bucket: string,
    key: string,
  ): Promise<{ url: string; expiresAt: string }> {
    return req<{ url: string; expiresAt: string }>(
      `/api/runs/${encodeURIComponent(runId)}/artifacts/token`,
      { method: "POST", body: JSON.stringify({ bucket, key }) },
    );
  },

  // A new download link for one object, signed by the run's connector. 501 when that connector is too old to do it.
  renewArtifactLink(
    runId: string,
    bucket: string,
    key: string,
  ): Promise<{ url: string; expiresAt: string }> {
    return req<{ url: string; expiresAt: string }>(
      `/api/runs/${encodeURIComponent(runId)}/artifacts/link`,
      { method: "POST", body: JSON.stringify({ bucket, key }) },
    );
  },

  // Give up on a run still queued at dagweave; an already-dispatched one 409s. 204 on success.
  async cancelRun(id: string): Promise<void> {
    const res = await fetch(`${BASE}/api/runs/${encodeURIComponent(id)}/cancel`, {
      method: "POST",
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  // Ask the cluster to stop a run already there. 204 once the connector confirms; Argo then reports it Failed.
  // One click from the run view: a template's new resources, saved as a new
  // version, or opened as a pull request when the workflow comes from Git.
  rightsize(
    workflowId: string,
    body: { template: string; requests?: ResourceQty; limits?: ResourceQty; baseVersion: string },
  ): Promise<RightsizeResult> {
    return req<RightsizeResult>(`/api/workflows/${encodeURIComponent(workflowId)}/resources`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  stopRun(id: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/stop`, { method: "POST" });
  },

  // The other actions on a run already on its cluster, each a 204 once the connector confirms.
  // Terminate ends it at once without exit handlers; suspend holds it where it is; resume lets a suspended
  // one go; retry restarts a Failed run's failed steps on the same run.
  // With steps, the caller decided on what the run waited at when they looked: the server answers 409 if that is over.
  terminateRun(id: string, steps?: string, reason?: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/terminate`, { method: "POST", body: steps && JSON.stringify({ steps, reason }) });
  },
  suspendRun(id: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/suspend`, { method: "POST" });
  },
  resumeRun(id: string, steps?: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/resume`, { method: "POST", body: steps && JSON.stringify({ steps }) });
  },
  // Argo retries the failed run with a selector naming this step.
  retryRunNode(id: string, nodeId: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/nodes/${encodeURIComponent(nodeId)}/retry`, {
      method: "POST",
    });
  },
  getNodeEvents(id: string, nodeId: string): Promise<{ events: PodEvent[] }> {
    return req(`/api/runs/${encodeURIComponent(id)}/nodes/${encodeURIComponent(nodeId)}/events`);
  },
  // Pulls Argo's archive into the list; answers 501 on an install whose connector can't.
  syncArchive(): Promise<{ synced: number }> {
    return req(`/api/runs/archived/sync`, { method: "POST" });
  },
  getRunTree(id: string): Promise<RunTree> {
    return req(`/api/runs/${encodeURIComponent(id)}/tree`);
  },
  retryRun(id: string): Promise<void> {
    return req<void>(`/api/runs/${encodeURIComponent(id)}/retry`, { method: "POST" });
  },

  // Let the team see a run from your own machine, or take that back. Only the machine's owner may.
  setRunShared(id: string, shared: boolean): Promise<RunLocal> {
    const path = `/api/runs/${encodeURIComponent(id)}/share`;
    return shared
      ? req<RunLocal>(path, { method: "POST" })
      : req<RunLocal>(path, { method: "DELETE" });
  },

  // The single, source-agnostic log-fetch endpoint. The server owner-scopes the
  // run and picks the backend (artifact pointer today, Loki later); the client
  // only supplies bounded tail/since and never a selector.
  getNodeLogs(
    runId: string,
    nodeId: string,
    opts?: { tail?: number; since?: string; allContainers?: boolean; before?: string },
  ): Promise<NodeLogResult> {
    const q = new URLSearchParams();
    if (opts?.tail != null) q.set("tail", String(opts.tail));
    if (opts?.since) q.set("since", opts.since);
    if (opts?.allContainers) q.set("containers", "all");
    if (opts?.before) q.set("before", opts.before);
    const qs = q.toString();
    return req<NodeLogResult>(
      `/api/runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/logs${qs ? `?${qs}` : ""}`,
    );
  },

  // A range of one step's log, with its search hits, first error and shape computed over the whole log.
  getNodeLogRange(
    runId: string,
    nodeId: string,
    opts: {
      tail?: number;
      from?: number;
      limit?: number;
      openAtError?: boolean;
      q?: string;
      matchCase?: boolean;
      regex?: boolean;
      allContainers?: boolean;
    },
    signal?: AbortSignal,
  ): Promise<NodeLogRange> {
    const q = new URLSearchParams();
    if (opts.tail != null) q.set("tail", String(opts.tail));
    if (opts.from != null) q.set("from", String(opts.from));
    if (opts.limit != null) q.set("limit", String(opts.limit));
    if (opts.openAtError) q.set("open", "error");
    if (opts.q) q.set("q", opts.q);
    if (opts.matchCase) q.set("case", "1");
    if (opts.regex) q.set("regex", "1");
    if (opts.allContainers) q.set("containers", "all");
    return req<NodeLogRange>(
      `/api/runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/log-range?${q}`,
      { signal },
    );
  },

  // Where the whole log of one step downloads from, as a plain text file.
  nodeLogDownloadUrl(runId: string, nodeId: string, allContainers?: boolean): string {
    const q = new URLSearchParams({ download: "1" });
    if (allContainers) q.set("containers", "all");
    return `${BASE}/api/runs/${encodeURIComponent(runId)}/nodes/${encodeURIComponent(nodeId)}/logs?${q}`;
  },

  // --- Triggers ----------------------------------------------------------

  // Does this field parse, and does everything it names exist here?
  checkExpression(e: ExpressionRequest, signal?: AbortSignal): Promise<ExpressionAnswer> {
    return req("/api/expressions/check", { method: "POST", body: JSON.stringify(e), signal });
  },

  // The builder's Try it.
  evaluateExpression(e: ExpressionRequest & { sample: Record<string, string> }): Promise<ExpressionAnswer> {
    return req("/api/expressions/evaluate", { method: "POST", body: JSON.stringify(e) });
  },

  expressionVocabulary(): Promise<ExpressionVocabulary> {
    return req("/api/expressions/vocabulary");
  },

  schedulePreview(spec: string, timezone: string): Promise<{ next: string[] }> {
    return req(
      `/api/schedule-preview?spec=${encodeURIComponent(spec)}&tz=${encodeURIComponent(timezone)}`,
    );
  },

  listTriggers(): Promise<Trigger[]> {
    return req<Trigger[]>("/api/triggers");
  },

  listWorkflowTriggers(workflowId: string): Promise<Trigger[]> {
    return req<Trigger[]>(
      `/api/workflows/${encodeURIComponent(workflowId)}/triggers`,
    );
  },

  // For a webhook trigger the reply carries webhookUrl + secret, shown once, so
  // the caller must surface them immediately; they're never returned again.
  createTrigger(body: CreateTriggerRequest): Promise<CreateTriggerResult> {
    return req<CreateTriggerResult>("/api/triggers", {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // Edit enabled/spec/namespace. rotate gives a webhook a new secret or signing key,
  // returned once in the reply; a new secret on a signed trigger answers 400 instead.
  updateTrigger(
    id: string,
    // An empty prefix or suffix clears it; s3 triggers are made through the API, so only edited here.
    body: Partial<CreateTriggerRequest> & { s3Bucket?: string; s3Prefix?: string; s3Suffix?: string },
    rotate?: "secret" | "signingKey",
  ): Promise<CreateTriggerResult> {
    const q = rotate === "secret" ? "?rotateSecret=1" : rotate === "signingKey" ? "?rotateSigningKey=1" : "";
    return req<CreateTriggerResult>(
      `/api/triggers/${encodeURIComponent(id)}${q}`,
      {
        method: "PUT",
        body: JSON.stringify(body),
      },
    );
  },

  // 204 No Content on success, so there is no body to parse.
  async deleteTrigger(id: string): Promise<void> {
    const res = await fetch(`${BASE}/api/triggers/${encodeURIComponent(id)}`, {
      method: "DELETE",
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  // Manual "Run now": dispatch a run for the trigger and return its id. Optional
  // runtime params are merged into the run's spec.arguments.parameters, so a fire
  // can parameterize the workflow without editing it; omit them
  // for param-free behavior.
  fireTrigger(
    id: string,
    params?: Record<string, string>,
  ): Promise<{ runId: string }> {
    return req<{ runId: string }>(
      `/api/triggers/${encodeURIComponent(id)}/fire`,
      {
        method: "POST",
        ...(params && Object.keys(params).length
          ? { body: JSON.stringify({ params }) }
          : {}),
      },
    );
  },

  // --- Teams -------------------------------------------------------------

  // The teams the caller belongs to, plus the id of the team currently scoping
  // their workspace server-side.
  listTeams(): Promise<{ teams: Team[]; activeTeamId: string }> {
    return req<{ teams: Team[]; activeTeamId: string }>("/api/teams");
  },

  // What is shared with a group, which deleting it takes away.
  getGroupAccess(teamId: string, groupId: string): Promise<{ shares: MemberShare[] }> {
    return req<{ shares: MemberShare[] }>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/access`,
    );
  },

  // The caller's notices that somebody else took them off a team, until dismissed.
  listRemovalNotices(): Promise<RemovalNotice[]> {
    return req<RemovalNotice[]>("/api/removal-notices");
  },

  dismissRemovalNotice(id: string): Promise<void> {
    return req<void>(`/api/removal-notices/${encodeURIComponent(id)}`, { method: "DELETE" });
  },

  // Create a team. Throws ApiError, which carries the status.
  async createTeam(name: string): Promise<{ id: string }> {
    const res = await fetch(`${BASE}/api/teams`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
      body: JSON.stringify({ name }),
    });
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
    return (await res.json()) as { id: string };
  },

  // Owner or admin; a personal team renames too.
  renameTeam(teamId: string, name: string): Promise<{ id: string; name: string }> {
    return req<{ id: string; name: string }>(`/api/teams/${encodeURIComponent(teamId)}`, {
      method: "PATCH",
      body: JSON.stringify({ name }),
    });
  },

  // The active team's organisation, and the organisations that have invited it.
  getOrganisation(): Promise<OrganisationState> {
    return req<OrganisationState>("/api/organisation");
  },

  // The active team's owner makes an organisation and is its first admin.
  createOrganisation(name: string): Promise<{ id: string }> {
    return req<{ id: string }>("/api/organisation", { method: "POST", body: JSON.stringify({ name }) });
  },

  // An admin of the active team's organisation invites another team by its id.
  inviteTeamToOrganisation(teamId: string): Promise<void> {
    return req<void>("/api/organisation/invites", { method: "POST", body: JSON.stringify({ teamId }) });
  },

  // The active team's owner accepts an invitation, and the team joins.
  acceptOrganisation(organisationId: string): Promise<void> {
    return req<void>("/api/organisation/accept", { method: "POST", body: JSON.stringify({ organisationId }) });
  },

  // The active team's owner takes the team out of its organisation.
  leaveOrganisation(): Promise<void> {
    return req<void>("/api/organisation", { method: "DELETE" });
  },

  // Switch the caller's active team, re-scoping their workspace server-side.
  switchTeam(teamId: string): Promise<void> {
    return req<void>("/api/teams/switch", {
      method: "POST",
      body: JSON.stringify({ teamId }),
    });
  },

  listMembers(teamId: string): Promise<TeamMember[]> {
    return req<TeamMember[]>(`/api/teams/${encodeURIComponent(teamId)}/members`);
  },

  // Change the signed-in user's password. Every other session is signed out, and this one is reissued.
  changePassword(currentPassword: string, newPassword: string): Promise<void> {
    return req<void>("/api/auth/password", {
      method: "POST",
      body: JSON.stringify({ currentPassword, newPassword }),
    });
  },

  // A team's run-failure notification settings. Owner/admin only server-side.
  getNotificationSettings(
    teamId: string,
  ): Promise<NotificationSettings & { ownerEmails: string[]; emailSetUp: boolean }> {
    return req<NotificationSettings & { ownerEmails: string[]; emailSetUp: boolean }>(
      `/api/teams/${encodeURIComponent(teamId)}/notifications`,
    );
  },

  // Which alerts are on and by which way. Any member; carries no webhook or address.
  getNotificationSummary(teamId: string): Promise<NotificationSummary> {
    return req<NotificationSummary>(`/api/teams/${encodeURIComponent(teamId)}/notifications/summary`);
  },

  // Replace a team's run-failure notification settings (200 on success).
  updateNotificationSettings(
    teamId: string,
    settings: NotificationSettings,
  ): Promise<void> {
    return req<void>(`/api/teams/${encodeURIComponent(teamId)}/notifications`, {
      method: "PUT",
      body: JSON.stringify(settings),
    });
  },

  // Whether the signed-in member has muted this team's alert emails for themselves. Any role.
  getAlertMute(teamId: string): Promise<{ muted: boolean }> {
    return req<{ muted: boolean }>(`/api/teams/${encodeURIComponent(teamId)}/notifications/mute`);
  },

  setAlertMute(teamId: string, muted: boolean): Promise<void> {
    return req<void>(`/api/teams/${encodeURIComponent(teamId)}/notifications/mute`, {
      method: "PUT",
      body: JSON.stringify({ muted }),
    });
  },

  // A team's SSO connection. Owner/admin only server-side; an unconfigured team answers an empty one.
  getTeamSSO(teamId: string): Promise<SSOConnection> {
    return req<SSOConnection>(`/api/teams/${encodeURIComponent(teamId)}/sso`);
  },

  // A blank subject keeps the stored one, so saving the domain alone leaves the sync on.
  saveTeamSSO(
    teamId: string,
    domain: string,
    adminSubject: string,
    provider = "google",
  ): Promise<SSOConnection> {
    return req<SSOConnection>(`/api/teams/${encodeURIComponent(teamId)}/sso`, {
      method: "PUT",
      body: JSON.stringify({ provider, domain, adminSubject }),
    });
  },

  // Drops the connection, which ends enforcement and frees the domain for another team.
  removeTeamSSO(teamId: string): Promise<void> {
    return req<void>(`/api/teams/${encodeURIComponent(teamId)}/sso`, { method: "DELETE" });
  },

  // Turn enforcement on or off. The server refuses it while the domain is unproved.
  setTeamSSOEnforced(teamId: string, enforced: boolean): Promise<SSOConnection> {
    return req<SSOConnection>(`/api/teams/${encodeURIComponent(teamId)}/sso/enforced`, {
      method: "PUT",
      body: JSON.stringify({ enforced }),
    });
  },

  // 1 to 30 days, or 0 for never.
  setTeamSSOMachineSignIn(teamId: string, days: number): Promise<SSOConnection> {
    return req<SSOConnection>(`/api/teams/${encodeURIComponent(teamId)}/sso/machine-sign-in`, {
      method: "PUT",
      body: JSON.stringify({ days }),
    });
  },

  // The single sign-on of the active team's organisation. Only its admins are answered.
  getOrganisationSSO(): Promise<SSOConnection> {
    return req<SSOConnection>("/api/organisation/sso");
  },

  saveOrganisationSSO(domain: string, adminSubject: string, provider: string): Promise<SSOConnection> {
    return req<SSOConnection>("/api/organisation/sso", {
      method: "PUT",
      body: JSON.stringify({ provider, domain, adminSubject }),
    });
  },

  removeOrganisationSSO(): Promise<void> {
    return req<void>("/api/organisation/sso", { method: "DELETE" });
  },

  setOrganisationSSOEnforced(enforced: boolean): Promise<SSOConnection> {
    return req<SSOConnection>("/api/organisation/sso/enforced", { method: "PUT", body: JSON.stringify({ enforced }) });
  },

  setOrganisationSSOMachineSignIn(days: number): Promise<SSOConnection> {
    return req<SSOConnection>("/api/organisation/sso/machine-sign-in", { method: "PUT", body: JSON.stringify({ days }) });
  },

  // Add a member by email. A non-2xx (404 unknown email, 403 not owner/admin,
  // 429 member cap, 400 bad role) throws Error(serverMessage) to surface inline.
  addMember(teamId: string, email: string, role: TeamRole): Promise<TeamMember> {
    return req<TeamMember>(
      `/api/teams/${encodeURIComponent(teamId)}/members`,
      {
        method: "POST",
        body: JSON.stringify({ email, role }),
      },
    );
  },

  updateMemberRole(teamId: string, userId: string, role: TeamRole): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/members/${encodeURIComponent(userId)}`,
      {
        method: "PATCH",
        body: JSON.stringify({ role }),
      },
    );
  },

  // What removing this member deletes, and what has to be handed over first.
  getMemberRemoval(teamId: string, userId: string): Promise<MemberRemoval> {
    return req<MemberRemoval>(
      `/api/teams/${encodeURIComponent(teamId)}/members/${encodeURIComponent(userId)}/removal`,
    );
  },

  // A 409 is the last owner, or a run permission that still has to be handed over.
  removeMember(teamId: string, userId: string, handOver: HandOver[]): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/members/${encodeURIComponent(userId)}`,
      { method: "DELETE", body: JSON.stringify({ handOver }) },
    );
  },

  // Run permissions kept for triggers after their holder left.
  listWaitingPermissions(teamId: string): Promise<WaitingPermission[]> {
    return req<WaitingPermission[]>(`/api/teams/${encodeURIComponent(teamId)}/waiting-permissions`);
  },

  handOverWaitingPermission(
    teamId: string,
    body: { scopeId: string; fromUserId: string } & ShareTaker,
  ): Promise<void> {
    return req<void>(`/api/teams/${encodeURIComponent(teamId)}/waiting-permissions/hand-over`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // --- Invites -----------------------------------------------------------

  // Create an invite for a team by email + role. Returns the invite plus the
  // accept link to copy/share. owner/admin only (404 otherwise); a bad email or
  // role 400s. Throws Error(serverMessage) to surface inline.
  createInvite(
    teamId: string,
    email: string,
    role: TeamRole,
  ): Promise<{ id: string; email: string; role: TeamRole; link: string; mail: InviteMail }> {
    return req<{ id: string; email: string; role: TeamRole; link: string; mail: InviteMail }>(
      `/api/teams/${encodeURIComponent(teamId)}/invites`,
      {
        method: "POST",
        body: JSON.stringify({ email, role }),
      },
    ).then(withBrowserOrigin);
  },

  // Pending invites for a team, owner/admin only.
  listInvites(teamId: string): Promise<TeamInvite[]> {
    return req<TeamInvite[]>(`/api/teams/${encodeURIComponent(teamId)}/invites`);
  },

  // 204 No Content on success, so there is no body to parse.
  // A new link for a pending invite, emailed again. Every earlier link stops working.
  resendInvite(
    teamId: string,
    inviteId: string,
  ): Promise<{ id: string; email: string; role: TeamRole; link: string; mail: InviteMail }> {
    return req<{ id: string; email: string; role: TeamRole; link: string; mail: InviteMail }>(
      `/api/teams/${encodeURIComponent(teamId)}/invites/${encodeURIComponent(inviteId)}/resend`,
      { method: "POST" },
    ).then(withBrowserOrigin);
  },

  async revokeInvite(teamId: string, inviteId: string): Promise<void> {
    const res = await fetch(
      `${BASE}/api/teams/${encodeURIComponent(teamId)}/invites/${encodeURIComponent(inviteId)}`,
      {
        method: "DELETE",
        credentials: "include",
        headers: { [CSRF_HEADER]: CSRF_VALUE },
      },
    );
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new Error(await errorMessage(res));
  },

  // The machine a dagweave login code belongs to, and the team approving it would put it in.
  lookupDeviceLogin(code: string): Promise<DeviceLogin> {
    return getRaw<DeviceLogin>(`/api/device?code=${encodeURIComponent(code)}`);
  },

  approveDeviceLogin(code: string): Promise<void> {
    return req<void>("/api/device/approve", { method: "POST", body: JSON.stringify({ code }) });
  },

  denyDeviceLogin(code: string): Promise<void> {
    return req<void>("/api/device/deny", { method: "POST", body: JSON.stringify({ code }) });
  },

  // Who an invite link is for, and whether a password on the page can make the account.
  lookupInvite(token: string): Promise<InviteLookup> {
    return authPost<InviteLookup>("/api/invites/lookup", { token });
  },

  // The emailed link's one step: the account, the team and a session.
  joinFromInvite(token: string, password: string): Promise<AuthUser> {
    return authPost<AuthUser>("/api/invites/signup", { token, password });
  },

  // Mails the invited address a link that signs them in and returns them to the invite.
  signupFromInvite(token: string): Promise<void> {
    return authPost<void>("/api/invites/signup", { token });
  },

  // Accept an invite token. Requires the caller to be signed in as the invited
  // email (403 otherwise; 400 if invalid/expired). Throws AuthError on 401 (not
  // signed in) so the accept page can prompt a login.
  acceptInvite(token: string): Promise<{ teamId: string }> {
    return req<{ teamId: string }>("/api/invites/accept", {
      method: "POST",
      body: JSON.stringify({ token }),
    });
  },

  // --- Fine-grained resource grants ------------------------------

  // The explicit grants (per-resource shares) held on one object. Uses getRaw so
  // a failure surfaces as ApiError with its status.
  listGrants(objType: string, id: string): Promise<Grant[]> {
    return getRaw<Grant[]>(
      `/api/${encodeURIComponent(objType)}/${encodeURIComponent(id)}/grants`,
    );
  },

  // Share an object with a teammate or a group. Throws ApiError so the caller can
  // tell a 403 from a 404. Returns the created grant.
  async createGrant(
    objType: string,
    id: string,
    grant: { userId?: string; groupId?: string; relation: GrantRelation },
  ): Promise<Grant> {
    const res = await fetch(
      `${BASE}/api/${encodeURIComponent(objType)}/${encodeURIComponent(id)}/grants`,
      {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
        body: JSON.stringify(grant),
      },
    );
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
    return (await res.json()) as Grant;
  },

  // Revoke a grant (relation is a query param). 204 on success.
  async revokeGrant(
    objType: string,
    id: string,
    grant: Grant,
  ): Promise<void> {
    const base = `${BASE}/api/${encodeURIComponent(objType)}/${encodeURIComponent(id)}/grants`;
    const path = grant.groupId
      ? `${base}/groups/${encodeURIComponent(grant.groupId)}`
      : `${base}/${encodeURIComponent(grant.userId ?? "")}`;
    const res = await fetch(
      `${path}?relation=${encodeURIComponent(grant.relation)}`,
      {
        method: "DELETE",
        credentials: "include",
        headers: { [CSRF_HEADER]: CSRF_VALUE },
      },
    );
    if (res.status === 401) {
      onUnauthorized?.();
      throw new AuthError();
    }
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  },

  // --- Groups ------------------------------------------------------------

  // A team's groups. Any member may read them.
  listGroups(teamId: string): Promise<Group[]> {
    return req<Group[]>(`/api/teams/${encodeURIComponent(teamId)}/groups`);
  },

  // The server refuses half a mapping, so both fields go or neither does.
  createGroup(
    teamId: string,
    name: string,
    mapping?: { idpGroupId: string; ssoRole: SSORole },
  ): Promise<Group> {
    return req<Group>(`/api/teams/${encodeURIComponent(teamId)}/groups`, {
      method: "POST",
      body: JSON.stringify({ name, ...mapping }),
    });
  },

  renameGroup(teamId: string, groupId: string, name: string): Promise<Group> {
    return req<Group>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}`,
      { method: "PATCH", body: JSON.stringify({ name }) },
    );
  },

  deleteGroup(teamId: string, groupId: string): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}`,
      { method: "DELETE" },
    );
  },

  listGroupMembers(teamId: string, groupId: string): Promise<GroupEntry[]> {
    return req<GroupEntry[]>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/members`,
    );
  },

  addGroupMember(teamId: string, groupId: string, userId: string): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/members`,
      { method: "POST", body: JSON.stringify({ userId }) },
    );
  },

  // A pending invite waits in the group and joins it when it is accepted.
  addGroupInvite(teamId: string, groupId: string, inviteId: string): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/members`,
      { method: "POST", body: JSON.stringify({ inviteId }) },
    );
  },

  removeGroupInvite(teamId: string, groupId: string, inviteId: string): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/invites/${encodeURIComponent(inviteId)}`,
      { method: "DELETE" },
    );
  },

  removeGroupMember(teamId: string, groupId: string, userId: string): Promise<void> {
    return req<void>(
      `/api/teams/${encodeURIComponent(teamId)}/groups/${encodeURIComponent(groupId)}/members/${encodeURIComponent(userId)}`,
      { method: "DELETE" },
    );
  },

  // --- Dispatch scoping --------------------------------------------------

  // The team's scopes with the grants held on each. 404 means the seam is off.
  listDispatchScopes(): Promise<DispatchScope[]> {
    return req<DispatchScope[]>(`/api/dispatch-scopes`);
  },

  // Grant dispatch on one target, creating the scope row if this is its first grant.
  grantDispatchScope(target: {
    connectorId: string;
    argoInstanceId: string;
    namespace: string;
    userId?: string;
    groupId?: string;
    role?: DispatchRole;
  }): Promise<DispatchScope> {
    return req<DispatchScope>(`/api/dispatch-scopes/grants`, {
      method: "POST",
      body: JSON.stringify(target),
    });
  },

  // Drop one grant. The scope row stays, so the target keeps its id.
  revokeDispatchScope(scopeId: string, grant: Grant): Promise<void> {
    const base = `/api/dispatch-scopes/${encodeURIComponent(scopeId)}/grants`;
    // Returned on its own: api/client_routes_test.go reads a ternary of two arms, not three.
    if (grant.role) {
      return req<void>(`${base}/roles/${encodeURIComponent(grant.role)}`, { method: "DELETE" });
    }
    const path = grant.groupId
      ? `${base}/groups/${encodeURIComponent(grant.groupId)}`
      : `${base}/${encodeURIComponent(grant.userId ?? "")}`;
    return req<void>(path, { method: "DELETE" });
  },

  // Only a scope nobody holds a grant on and no run identity names; anything else is 409.
  deleteDispatchScope(scopeId: string): Promise<void> {
    return req<void>(`/api/dispatch-scopes/${encodeURIComponent(scopeId)}`, { method: "DELETE" });
  },

  // "run" takes `namespace` as a base name and 409s without a cluster-scoped Argo.
  createEphemeralScope(body: {
    connectorId: string;
    argoInstanceId: string;
    namespace: string;
    groupId?: string;
    mode: EphemeralNamespaceMode;
  }): Promise<DispatchScope> {
    return req<DispatchScope>(`/api/dispatch-scopes/ephemeral`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // Deletes the namespace. The scope row and its grants stay.
  deleteEphemeralScope(scopeId: string): Promise<void> {
    return req<void>(
      `/api/dispatch-scopes/${encodeURIComponent(scopeId)}/ephemeral`,
      { method: "DELETE" },
    );
  },

  getDispatchScoping(): Promise<{ mode: DispatchScopingMode }> {
    return req<{ mode: DispatchScopingMode }>(`/api/dispatch-scoping`);
  },

  setDispatchScoping(mode: DispatchScopingMode): Promise<{ mode: DispatchScopingMode }> {
    return req<{ mode: DispatchScopingMode }>(`/api/dispatch-scoping`, {
      method: "PUT",
      body: JSON.stringify({ mode }),
    });
  },

  // --- Run identity ------------------------------------------------------

  // What each connector's operator turned on. Everywhere empty is a stock install.
  listRunIdentityTemplates(): Promise<ConnectorMenu[]> {
    return req<ConnectorMenu[]>(`/api/run-identity-templates`);
  },

  // The team's specs in every state. 404 means the seam is off.
  listSASpecs(): Promise<SASpec[]> {
    return req<SASpec[]>(`/api/sa-specs`);
  },

  createSASpec(body: SASpecBody): Promise<SASpec> {
    return req<SASpec>(`/api/sa-specs`, {
      method: "POST",
      body: JSON.stringify(body),
    });
  },

  // Rewrite a draft. The body is the one createSASpec takes; anything past draft answers 409.
  updateSASpec(id: string, body: SASpecBody): Promise<SASpec> {
    return req<SASpec>(`/api/sa-specs/${encodeURIComponent(id)}`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
  },

  deleteSASpec(id: string): Promise<void> {
    return req<void>(`/api/sa-specs/${encodeURIComponent(id)}`, { method: "DELETE" });
  },

  // submit | approve | reject | revoke | fork. The note is only read by a decision.
  decideSASpec(id: string, action: string, note?: string): Promise<SASpec> {
    return req<SASpec>(`/api/sa-specs/${encodeURIComponent(id)}/${action}`, {
      method: "POST",
      body: JSON.stringify({ note: note ?? "" }),
    });
  },

  getSAApproval(): Promise<{ autoApprove: boolean }> {
    return req<{ autoApprove: boolean }>(`/api/sa-approval`);
  },

  setSAApproval(autoApprove: boolean): Promise<{ autoApprove: boolean }> {
    return req<{ autoApprove: boolean }>(`/api/sa-approval`, {
      method: "PUT",
      body: JSON.stringify({ autoApprove }),
    });
  },

  // --- API tokens (the public API's credentials) --------------------------

  // The caller's tokens, newest first, revoked ones included.
  listApiTokens(): Promise<ApiToken[]> {
    return req<ApiToken[]>("/api/tokens");
  },

  // Mint a token. Only this 201 carries the plaintext; expiresInDays 0 = never.
  createApiToken(
    name: string,
    scopes: string[],
    expiresInDays: number,
  ): Promise<ApiToken> {
    return req<ApiToken>("/api/tokens", {
      method: "POST",
      body: JSON.stringify({ name, scopes, expiresInDays }),
    });
  },

  // Kill a token. It stops working on its very next use, not on a cache expiry.
  async revokeApiToken(id: string): Promise<void> {
    await req<void>(`/api/tokens/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  // Change a token's scopes in place. It keeps its secret, and its next call gets the new set.
  updateApiTokenScopes(id: string, scopes: string[]): Promise<ApiToken> {
    return req<ApiToken>(`/api/tokens/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ scopes }),
    });
  },

  listTeamTokens(): Promise<ApiToken[]> {
    return req<ApiToken[]>("/api/tokens/team");
  },

  createTeamToken(
    name: string,
    scopes: string[],
    expiresInDays: number,
  ): Promise<ApiToken> {
    return req<ApiToken>("/api/tokens/team", {
      method: "POST",
      body: JSON.stringify({ name, scopes, expiresInDays }),
    });
  },

  async revokeTeamToken(id: string): Promise<void> {
    await req<void>(`/api/tokens/team/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  updateTeamTokenScopes(id: string, scopes: string[]): Promise<ApiToken> {
    return req<ApiToken>(`/api/tokens/team/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ scopes }),
    });
  },

  listGitHubTrust(): Promise<GitHubTrust> {
    return req<GitHubTrust>("/api/tokens/github-trust");
  },

  createGitHubTrust(rule: {
    repository: string;
    ref: string;
    environment: string;
    scopes: string[];
  }): Promise<GitHubTrustRule> {
    return req<GitHubTrustRule>("/api/tokens/github-trust", {
      method: "POST",
      body: JSON.stringify(rule),
    });
  },

  // What the rule's jobs may do from their next exchange. Tokens already minted keep theirs for their 15 minutes.
  updateGitHubTrustScopes(id: string, scopes: string[]): Promise<GitHubTrustRule> {
    return req<GitHubTrustRule>(`/api/tokens/github-trust/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ scopes }),
    });
  },

  async deleteGitHubTrust(id: string): Promise<void> {
    await req<void>(`/api/tokens/github-trust/${encodeURIComponent(id)}`, {
      method: "DELETE",
    });
  },

  // The caller's live rate budget. Reading it does not spend any of it.
  apiTokenUsage(): Promise<ApiUsage> {
    return req<ApiUsage>("/api/tokens/usage");
  },

  // Null on a 404: an install keeping no counters, not a token that read nothing.
  async apiTokenUsageHistory(days: number): Promise<ApiUsageHistory | null> {
    try {
      return await req<ApiUsageHistory>(`/api/tokens/usage/history?days=${days}`);
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    }
  },

  // What the active team has sent to the log ledger, or null where this server keeps no logs for it.
  async logUsage(): Promise<LogUsage | null> {
    try {
      return await req<LogUsage>("/api/usage");
    } catch (e) {
      if (e instanceof ApiError && e.status === 404) return null;
      throw e;
    }
  },

  // --- Auth --------------------------------------------------------------

  // Detect auth mode + current user. Distinguishes 404 (disabled) / 401 (anon)
  // / 200 (authed) and does not throw, so the caller can branch on it.
  async me(): Promise<MeResult> {
    const res = await fetch(`${BASE}/api/auth/me`, { credentials: "include" });
    if (res.status === 404) return { status: "disabled" };
    if (res.status === 401) return { status: "anon" };
    if (res.ok) return { status: "authed", user: (await res.json()) as AuthUser };
    throw new Error(`auth/me: ${res.status} ${res.statusText}`);
  },

  // No user and no session, because signup answers a taken address the same way.
  signup(email: string, password: string): Promise<void> {
    return authPost<void>("/api/auth/signup", { email, password });
  },

  // A correct password may still require a second factor: when the server has MFA
  // on and the account has one enrolled, it replies 200 with {mfaRequired,
  // pendingToken} and no session cookie. This resolves to a discriminated result
  // so the login screen can branch into the code-entry step.
  async login(email: string, password: string): Promise<LoginResult> {
    const res = await authPost<
      AuthUser & { mfaRequired?: boolean; pendingToken?: string }
    >("/api/auth/login", { email, password });
    if (res.mfaRequired && res.pendingToken) {
      return { status: "mfa", pendingToken: res.pendingToken };
    }
    return { status: "ok", user: res };
  },

  // Complete a login that required a second factor: post the pending token plus a
  // TOTP code or a recovery code. On success the session cookie is set and the
  // signed-in user is returned.
  verifyMfa(pendingToken: string, code: string): Promise<AuthUser> {
    return authPost<AuthUser>("/api/auth/login/mfa", { pendingToken, code });
  },

  // Start a TOTP enrollment (authed): returns the shared secret, the otpauth URL,
  // and a server-rendered QR PNG as a data: URL (no client QR library needed).
  enrollTotp(): Promise<{ secret: string; otpauthUrl: string; qr: string }> {
    return authPost<{ secret: string; otpauthUrl: string; qr: string }>(
      "/api/auth/mfa/totp/enroll",
      {},
    );
  },

  // Confirm an enrollment with a code from the authenticator app. On success the
  // factor is activated and the one-time recovery codes are returned ONCE.
  confirmTotp(code: string): Promise<{ recoveryCodes: string[] }> {
    return authPost<{ recoveryCodes: string[] }>("/api/auth/mfa/totp/confirm", {
      code,
    });
  },

  // --- Passkeys / WebAuthn (a second factor alongside TOTP) --------------

  // Register a new passkey for the signed-in user: fetch creation options, run the
  // browser's navigator.credentials.create(), and post the attestation back. On
  // success the passkey is a confirmed factor (two-factor is on). name is the
  // user's label for the authenticator. Throws if the user cancels the prompt.
  async registerPasskey(name: string): Promise<Passkey> {
    const options = await authPost<{ publicKey: OptionsJSON }>(
      "/api/auth/mfa/webauthn/register/begin",
      {},
    );
    const cred = (await navigator.credentials.create({
      publicKey: decodeCreationOptions(options.publicKey),
    })) as PublicKeyCredential | null;
    if (!cred) throw new Error("Passkey registration was cancelled.");
    return authPost<Passkey>("/api/auth/mfa/webauthn/register/finish", {
      name,
      credential: encodeAttestation(cred),
    });
  },

  // The signed-in user's registered passkeys (name + created), for the security
  // panel.
  listPasskeys(): Promise<Passkey[]> {
    return req<Passkey[]>("/api/auth/mfa/webauthn/credentials");
  },

  // Remove one passkey by its credential id. Removing the last factor turns
  // two-factor off; a remaining passkey or TOTP keeps it on. 200 with no body.
  async deletePasskey(id: string): Promise<void> {
    const res = await fetch(
      `${BASE}/api/auth/mfa/webauthn/credentials/${encodeURIComponent(id)}`,
      {
        method: "DELETE",
        credentials: "include",
        headers: { [CSRF_HEADER]: CSRF_VALUE },
      },
    );
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  },

  // Complete a login that required a second factor using a passkey: fetch an
  // assertion challenge keyed on the pending token, run navigator.credentials.get(),
  // and post the assertion back. On success the session cookie is set and the
  // signed-in user is returned. The passkey twin of verifyMfa.
  async stepUpWithPasskey(pendingToken: string): Promise<AuthUser> {
    const options = await authPost<{ publicKey: OptionsJSON }>(
      "/api/auth/login/mfa/webauthn/begin",
      { pendingToken },
    );
    const cred = (await navigator.credentials.get({
      publicKey: decodeRequestOptions(options.publicKey),
    })) as PublicKeyCredential | null;
    if (!cred) throw new Error("Passkey login was cancelled.");
    return authPost<AuthUser>("/api/auth/login/mfa/webauthn/finish", {
      pendingToken,
      credential: encodeAssertion(cred),
    });
  },

  // Turn two-factor off. Requires a current TOTP code. 200 with no body.
  async disableMfa(code: string): Promise<void> {
    const res = await fetch(`${BASE}/api/auth/mfa/disable`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
      body: JSON.stringify({ code }),
    });
    if (!res.ok) throw new ApiError(res.status, await errorMessage(res));
  },

  async logout(): Promise<void> {
    await fetch(`${BASE}/api/auth/logout`, {
      method: "POST",
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
  },

  // --- Email verification + password reset -------------------------------

  // Consume an email-verification token (from the emailed /verify?token= link).
  verifyEmail(token: string): Promise<VerifyResult> {
    return authPost<VerifyResult>("/api/auth/verify", { token });
  },

  // Re-send the verification link to the signed-in user. 200 with no body.
  async resendVerification(): Promise<void> {
    const res = await fetch(`${BASE}/api/auth/verify/resend`, {
      method: "POST",
      credentials: "include",
      headers: { [CSRF_HEADER]: CSRF_VALUE },
    });
    // Unchecked, the banner promised a link the server never sent.
    if (!res.ok) {
      const { message, code } = await errorInfo(res);
      throw code ? new GateError(message, code) : new ApiError(res.status, message);
    }
  },

  // Ask for a fresh verification link without being signed in. The server replies
  // a uniform 200 whatever the address: an unknown address, an already-verified one
  // and an unverified one are indistinguishable, so this cannot be used to find out
  // which addresses have accounts.
  async requestVerificationResend(email: string): Promise<void> {
    await fetch(`${BASE}/api/auth/verify/resend-request`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
      body: JSON.stringify({ email }),
    });
  },

  // Anything other than a clear sso answer falls back to a password box, so a failure never strands anybody.
  // An sso answer names its provider, google, oidc or saml; a server that names none means google.
  async discoverLoginMethod(email: string): Promise<"password" | "google" | "oidc" | "saml"> {
    try {
      const res = await fetch(`${BASE}/api/auth/discover`, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
        body: JSON.stringify({ email }),
      });
      if (!res.ok) return "password";
      const body = (await res.json()) as { method?: string; provider?: string };
      if (body.method !== "sso") return "password";
      return body.provider === "oidc" || body.provider === "saml" ? body.provider : "google";
    } catch {
      return "password";
    }
  },

  async requestPasswordReset(email: string): Promise<void> {
    await fetch(`${BASE}/api/auth/password/reset-request`, {
      method: "POST",
      credentials: "include",
      headers: { "Content-Type": "application/json", [CSRF_HEADER]: CSRF_VALUE },
      body: JSON.stringify({ email }),
    });
  },

  // Set a new password using a reset token (from the emailed /reset?token= link).
  resetPassword(token: string, password: string): Promise<void> {
    return authPost<void>("/api/auth/password/reset", { token, password });
  },
};
