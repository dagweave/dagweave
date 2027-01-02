// How a trigger reads in a list or a sentence, shared by the Triggers panel and the run view.
import { timeAgo } from "./timeAgo";
import type { Trigger, TriggerType } from "./types";

// Whatever the operator set for this source: cron, branch, topic, or signing.
export function triggerSpec(t: Pick<Trigger, "type" | "cronSpec" | "signed" | "gitRepo" | "gitBranch" | "config">): string {
  if (t.type === "cron") return t.cronSpec ?? "";
  if (t.type === "webhook") return t.signed ? "signed" : "";
  if (t.type === "github") return t.gitRepo ? `${t.gitRepo} @ ${t.gitBranch}` : "";
  if (t.type === "sns") return t.config?.topicArn ?? "";
  if (t.type === "s3") {
    const { bucket, prefix, suffix } = t.config ?? {};
    return bucket ? [`s3://${bucket}`, prefix && `prefix ${prefix}`, suffix && `suffix ${suffix}`].filter(Boolean).join(", ") : "";
  }
  return "";
}

// What the sns or s3 receiver last heard, as the row says it.
export function lastEventLine(t: Pick<Trigger, "lastEventAt" | "lastEventOutcome" | "lastEventDetail">): string {
  if (!t.lastEventAt) return "Last event: none recorded";
  const detail = t.lastEventDetail ?? "";
  const said =
    t.lastEventOutcome === "confirmed"
      ? "subscription confirmed"
      : t.lastEventOutcome === "started"
        ? `started ${detail}`
        : `${t.lastEventOutcome}. ${detail}`;
  return `Last event ${timeAgo(t.lastEventAt)}: ${said}`;
}

// The type as a sentence names it: the AWS ones are capitalised.
export function triggerTypeName(type: TriggerType): string {
  return type === "s3" || type === "sns" ? type.toUpperCase() : type;
}

// The part of a trigger's id both screens print, so a run's trigger can be found in the list.
export function shortTriggerId(id: string): string {
  return id.slice(0, 8);
}
