// How a trigger reads in a list or a sentence, shared by the Triggers panel and the run view.
import type { Trigger } from "./types";

// Whatever the operator set for this source: cron, branch, topic, or signing.
export function triggerSpec(t: Pick<Trigger, "type" | "cronSpec" | "signed" | "gitRepo" | "gitBranch" | "config">): string {
  if (t.type === "cron") return t.cronSpec ?? "";
  if (t.type === "webhook") return t.signed ? "signed" : "";
  if (t.type === "github") return t.gitRepo ? `${t.gitRepo} @ ${t.gitBranch}` : "";
  if (t.type === "sns") return t.config?.topicArn ?? "";
  return "";
}

// The part of a trigger's id both screens print, so a run's trigger can be found in the list.
export function shortTriggerId(id: string): string {
  return id.slice(0, 8);
}
