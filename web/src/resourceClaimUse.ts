// A pod reserves a device through `resourceClaims`, and only a container's
// `resources.claims` hands it over. Fill in one half and the pod waits for the
// device, then runs every container without it. Nothing downstream complains:
// Argo removed this check, and the API server only rejects the reverse. So the
// editor says it, and says it as a warning, because a claim nothing names yet is
// ordinary on a graph still being built. Read both places a container's names
// can live, Advanced and the verbatim container an imported step carries.

import type { RFNode } from "./graph";
import { TRIGGER_NODE_TYPE } from "./graph";
import type { ResourceClaim } from "./types";

// Walks for the `resources.claims` shape and not for known keys, so a
// container, a script, a containerSet member and a verbatim sidecar all count.
function collectAskedFor(value: unknown, into: Set<string>): void {
  if (Array.isArray(value)) {
    for (const v of value) collectAskedFor(v, into);
    return;
  }
  if (!value || typeof value !== "object") return;
  const obj = value as Record<string, unknown>;
  const res = obj.resources;
  if (res && typeof res === "object") {
    const claims = (res as { claims?: unknown }).claims;
    if (Array.isArray(claims)) {
      for (const c of claims) {
        const name = (c as { name?: unknown } | null)?.name;
        if (typeof name === "string" && name.trim()) into.add(name.trim());
      }
    }
  }
  for (const v of Object.values(obj)) collectAskedFor(v, into);
}

// The names this step's containers ask for, from Advanced and from any verbatim
// container it carries. The decompiler leaves imported names out of Advanced.
export function claimsAskedForBy(node: RFNode): Set<string> {
  const names = new Set<string>();
  for (const n of node.data.advanced?.containerClaims ?? []) {
    if (typeof n === "string" && n.trim()) names.add(n.trim());
  }
  collectAskedFor(node.data.config, names);
  collectAskedFor(node.data.raw, names);
  return names;
}

function nonBlank(v: unknown): boolean {
  return typeof v === "string" && v.trim() !== "";
}

// True when this step's containers cannot be read from here, so "nothing asks
// for it" would be a guess: a podSpecPatch rewrites the pod after the fact, and
// a typed step's sidecars and init containers are opaque YAML text.
export function devicesAreHidden(node: RFNode): boolean {
  const a = node.data.advanced;
  if (
    a &&
    (nonBlank(a.podSpecPatch) || nonBlank(a.sidecars) || nonBlank(a.initContainers))
  ) {
    return true;
  }
  const raw = node.data.raw as Record<string, unknown> | undefined;
  return !!raw && nonBlank(raw.podSpecPatch);
}

function declaredNames(claims: readonly ResourceClaim[] | undefined): string[] {
  const seen = new Set<string>();
  for (const c of claims ?? []) {
    const name = c?.name?.trim();
    if (name) seen.add(name);
  }
  return [...seen];
}

// Workflow-level claims no step's container asks for. The list applies to every
// pod, so one step naming a device is enough to make it used. Gives up entirely
// while any step hides its containers, since the answer is unknown, not no.
export function unusedWorkflowClaims(
  claims: readonly ResourceClaim[] | undefined,
  nodes: readonly RFNode[],
  podSpecPatch?: string,
): string[] {
  const declared = declaredNames(claims);
  if (declared.length === 0 || nonBlank(podSpecPatch)) return [];
  const asked = new Set<string>();
  for (const node of nodes) {
    if (node.type === TRIGGER_NODE_TYPE) continue;
    if (devicesAreHidden(node)) return [];
    for (const n of claimsAskedForBy(node)) asked.add(n);
  }
  return declared.filter((n) => !asked.has(n));
}

// Claims this step declares for its own pod that its own containers never ask
// for. A step's list replaces the workflow's outright, so only it can use them.
export function unusedNodeClaims(node: RFNode): string[] {
  const raw = node.data.raw as { resourceClaims?: ResourceClaim[] } | undefined;
  const declared = declaredNames(
    node.data.advanced?.resourceClaims ?? raw?.resourceClaims,
  );
  if (declared.length === 0 || devicesAreHidden(node)) return [];
  const asked = claimsAskedForBy(node);
  return declared.filter((n) => !asked.has(n));
}

// The sentence under the claims list, or null when there is nothing to say.
export function unusedClaimNote(
  names: readonly string[],
  subject: "workflow" | "step",
): string | null {
  if (names.length === 0) return null;
  const one = names.length === 1;
  const which = one
    ? names[0]
    : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
  const who = subject === "workflow" ? "No step uses" : "This step's container doesn't use";
  const it = one ? "it" : "them";
  return `${who} ${which}. The pod still waits for ${it}, then runs without ${it}.`;
}
