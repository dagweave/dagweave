"use client";

import { argoInstance } from "./auditSentence";
import { routePath } from "./route";
import type { DependentTrigger, Group, ShareTaker, TeamMember, TriggerType } from "./types";

// What the removal dialog and the waiting permissions share: who can take something over, and
// how a place and what depends on it are named.

// A picked option: "user:<id>" or "group:<id>", and the name it was picked by.
export type Taker = { value: string; label: string; viewer?: boolean };

export function takersFrom(members: TeamMember[], groups: Group[]): Taker[] {
  return [
    ...members.map((m) => ({ value: `user:${m.userId}`, label: m.email, viewer: m.role === "viewer" })),
    ...groups.map((g) => ({ value: `group:${g.id}`, label: g.name })),
  ];
}

export function shareTaker(value: string): ShareTaker {
  const id = value.slice(value.indexOf(":") + 1);
  return value.startsWith("group:") ? { groupId: id } : { userId: id };
}

export function TakerOptions({ takers }: { takers: Taker[] }) {
  return [["Members", "user:"], ["Groups", "group:"]].map(([label, kind]) => {
    const some = takers.filter((t) => t.value.startsWith(kind));
    return some.length > 0 && (
      <optgroup key={kind} label={label}>
        {some.map((t) => (
          <option key={t.value} value={t.value}>
            {t.label}
          </option>
        ))}
      </optgroup>
    );
  });
}

// Said under a run permission picker: the permission keeps triggers firing, the role still stops starts by hand.
export function ViewerNote({ taker, triggers }: { taker?: Taker; triggers: boolean }) {
  if (!taker?.viewer) return null;
  return (
    <p className="modal-hint viewer-note" role="status">
      {taker.label} is a Viewer, so they can only start runs on workflows shared with them as Can run or Can edit.
      {triggers && " Triggers keep running."}
    </p>
  );
}

export function runPlace(p: { clusterName?: string; argoInstanceId?: string; namespace?: string }): string {
  return `${p.clusterName} / ${p.namespace || "the whole cluster"}${argoInstance(p.argoInstanceId)}`;
}

const TRIGGER_WORD: Record<TriggerType, string> = {
  manual: "Trigger",
  cron: "Schedule",
  webhook: "Webhook",
  github: "GitHub trigger",
  sns: "SNS trigger",
  s3: "S3 trigger",
};

// Each opens the trigger in a new tab, where it can be paused or deleted instead.
export function DependentTriggers({ triggers }: { triggers: DependentTrigger[] }) {
  return (
    <ul className="removal-triggers">
      {triggers.map((t) => (
        <li key={t.id}>
          <a href={routePath({ page: "triggers", trigger: t.id })} target="_blank" rel="noreferrer">
            {TRIGGER_WORD[t.type]} for {t.workflowName}
          </a>
        </li>
      ))}
    </ul>
  );
}
