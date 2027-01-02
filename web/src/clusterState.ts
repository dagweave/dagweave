// A cluster that has stopped answering, in the words every screen uses for it. Team clusters only: a laptop being
// asleep or shut is not a fault, and a cluster still waiting to connect has its own words.
import { createContext } from "react";
import { fmtWhen } from "./timeAgo";
import type { Connector } from "./types";

// The team's clusters, for rows that sit too deep to be handed them.
export const ClustersContext = createContext<Connector[]>([]);

export type ClusterTrouble = { name: string; offline: boolean; lastSeenAt?: string };

// Null while it answers, and for a run whose cluster the reader cannot list.
export function clusterTrouble(c: Connector | undefined): ClusterTrouble | null {
  if (!c || c.kind === "local") return null;
  const offline = c.status === "offline";
  return offline || c.unresponsive ? { name: c.name, offline, lastSeenAt: c.lastSeenAt } : null;
}

export const troubleOf = (clusters: Connector[], id: string | undefined) => clusterTrouble(clusters.find((c) => c.id === id));

const what = (t: ClusterTrouble) => (t.offline ? "is offline" : "isn't responding");

export const troubleWords = (t: ClusterTrouble) => `${t.name} ${what(t)}`;

export const waitingWords = (t: ClusterTrouble) => `Waiting for ${t.name}, which ${what(t)}`;

// The time of the cluster's last message, with the date when that was not today.
export function seenAt(iso: string): string {
  const d = new Date(iso);
  return d.toDateString() === new Date().toDateString()
    ? d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })
    : fmtWhen(iso);
}

// What the Run dialogs add. Nothing once it is offline: the server refuses new runs there and says so itself.
export function runNote(clusters: Connector[], id: string | undefined): string {
  const t = troubleOf(clusters, id);
  return t && !t.offline ? `${troubleWords(t)}. The run starts when it is back.` : "";
}

// The one line above a list of runs, about the clusters its unfinished runs are on.
export function listNote(clusters: Connector[], runs: { phase: string; connectorId: string }[]): string {
  const ids = new Set(runs.filter((r) => r.phase === "RUNNING" || r.phase === "PENDING").map((r) => r.connectorId));
  const hit = [...ids].map((id) => troubleOf(clusters, id)).filter((t) => t !== null);
  if (hit.length === 0) return "";
  if (hit.length === 1) {
    const t = hit[0];
    return `${troubleWords(t)}. Its runs show their last known status${t.lastSeenAt ? `, from ${seenAt(t.lastSeenAt)}` : ""}.`;
  }
  const how = hit.every((t) => t.offline) ? "are offline" : "aren't responding";
  return `Some clusters ${how}: ${hit.map((t) => t.name).join(", ")}. Their runs show their last known status.`;
}
