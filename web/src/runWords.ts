// How a run's phase and its starter read to a person. Argo's own phase stays on hover.
import type { RunDecision, RunPhase } from "./types";

const PHASE_WORD: Record<RunPhase, string> = {
  QUEUED: "Queued",
  PENDING: "Pending",
  RUNNING: "Running",
  SUCCEEDED: "Succeeded",
  FAILED: "Failed",
  ERROR: "Error",
  SUPERSEDED: "Superseded",
};

const PHASE_NOTE: Record<RunPhase, string> = {
  QUEUED: "Waiting in Dagweave's queue. Nothing has been sent to a cluster yet.",
  PENDING: "Sent to the cluster and waiting for its first step to start.",
  RUNNING: "Steps are running on the cluster.",
  SUCCEEDED: "Every step finished without an error.",
  FAILED: "A step ran and failed. Check that step's logs to see why.",
  ERROR:
    "Argo couldn't run a step because of a pod, volume or controller problem on the cluster, not an error in the step itself.",
  SUPERSEDED: "A newer push to the same branch replaced this run before any step started.",
};

export function phaseWord(phase: RunPhase): string {
  // A step Argo skipped or left out is reported with no phase.
  return phase ? (PHASE_WORD[phase] ?? phase) : "Skipped";
}

export function phaseTitle(phase: RunPhase): string {
  const note = PHASE_NOTE[phase];
  if (!note) return phase;
  // QUEUED and SUPERSEDED are Dagweave's, not Argo's, so there is no Argo phase to name.
  return phase === "QUEUED" || phase === "SUPERSEDED" ? note : `${note} Argo phase: ${phase}.`;
}

const SOURCE_WORD: Record<string, string> = {
  manual: "Manual",
  test: "Test run",
  cron: "Schedule",
  webhook: "Webhook",
  github: "GitHub",
  s3: "S3 event",
  sns: "SNS message",
  api: "API",
};

// A short label for a runs list cell or a source breakdown.
export function sourceWord(source: string | undefined): string {
  if (!source) return "Unknown";
  return SOURCE_WORD[source] ?? source;
}

const STARTED_BY: Record<string, string> = {
  cron: "Started by a schedule",
  webhook: "Started by a webhook",
  github: "Started by a GitHub event",
  s3: "Started by an S3 event",
  sns: "Started by an SNS message",
  api: "Started through the API",
};

// The sentence for a run view: who or what started this run.
// Who is looking: signed in as an address, or auth is off and everyone is the same person.
export type Viewer = { status: "disabled" } | { status: "authed"; email: string };

// An API token's actor is stored with this suffix (a name no person's address can end in); it reads as the token.
const TOKEN_SUFFIX = " (team token)";
export function actorWords(actor: string): string {
  return actor.endsWith(TOKEN_SUFFIX) ? `API token "${actor.slice(0, -TOKEN_SUFFIX.length)}"` : actor;
}

// The token a person's run was started with. A run of a team token is already named after it.
export function withToken(actor: string | undefined, token: string | undefined): string {
  return token && !actor?.endsWith(TOKEN_SUFFIX) ? ` with API token "${token}"` : "";
}

export function startedBy(source: string | undefined, actorEmail: string | undefined, me: Viewer): string {
  const mine = !!actorEmail && me.status === "authed" && actorEmail.toLowerCase() === me.email.toLowerCase();
  if (source === "test") {
    if (!actorEmail) return "Test run";
    return mine ? "Test run started by you" : `Test run started by ${actorWords(actorEmail)}`;
  }
  if (!source || source === "manual") {
    if (mine) return "Started by you";
    if (actorEmail) return `Started by ${actorWords(actorEmail)}`;
    return me.status === "authed" ? "Started manually" : "Started by you";
  }
  return STARTED_BY[source] ?? `Started by ${source}`;
}

// "Approved by you", or "Rejected by dana@example.com"; with no recorded name, the word alone.
export function decidedBy(word: "Approved" | "Rejected", d: RunDecision, me: Viewer): string {
  if (!d.by) return word;
  const mine = me.status === "authed" && d.by.toLowerCase() === me.email.toLowerCase();
  return `${word} by ${mine ? "you" : actorWords(d.by)}`;
}

// "Stopped by you" or "Stopped by dana@example.com"; with no recorded name, the word alone.
export function stoppedBy(stop: { by: string }, me: Viewer): string {
  if (!stop.by) return "Stopped";
  const mine = me.status === "authed" && stop.by.toLowerCase() === me.email.toLowerCase();
  return `Stopped by ${mine ? "you" : actorWords(stop.by)}`;
}

// A date and time such as "22 Sep, 14:03 BST" in the viewer's own locale and time zone.
export function fmtAt(iso: string | undefined, seconds = false): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    day: "numeric",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    ...(seconds ? { second: "2-digit" } : {}),
    timeZoneName: "short",
  });
}

// What stands in for the name of a workflow that is not there to open: it was deleted, or the run was a test of one not kept.
export function noNameWords(source?: string, deletedName?: string): string {
  if (deletedName) return `${deletedName} (deleted)`;
  return source === "test" ? "Unsaved workflow" : "Deleted workflow";
}
