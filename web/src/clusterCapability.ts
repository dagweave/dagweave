import type { Connector } from "./types";

// What one cluster reports about itself, read off the first online connector, so
// the editor's warnings describe that one and name it and do not blend every
// enrolled cluster into one verdict. It is the cluster the run lands on only when
// the workflow has no ranking: dispatchCanvasRun sends a ranked workflow to
// the first namespace in it that can take the run, and a named verdict here can
// end up describing a cluster the run never touches.
export type ClusterReport = {
  connectorName: string;
  argoVersion: string;
  // Which route produced argoVersion: "controller-metric" or "image-tag".
  argoVersionSource: string;
  kubernetesVersion: string;
  // A controller answered and served no version metric. Argo has served that
  // metric since v3.6.0, so this is a bound and not a number.
  argoBeforeMetric: boolean;
  // What the cluster said about resource.k8s.io: "served", "absent", or "" for
  // nothing read. draApiVersion is the version it serves, empty unless "served".
  draApiState: string;
  draApiVersion: string;
};

// Whether the cluster can honour a version-gated field, plus the sentence that
// says so. "unknown" is an answer of its own: nothing reported is not an old
// cluster, and must never be shown as one.
export type Verdict = { level: "ok" | "warn" | "unknown"; text: string };

export function clusterReport(connectors: Connector[]): ClusterReport | null {
  const online = connectors.find((c) => c.status === "online");
  if (!online) return null;
  const served = online.servedInstances ?? [];
  const dated = served.find((s) => s.argoVersion);
  // Both off one instance: the version means nothing without the state beside it.
  const dra = served.find((s) => s.draApiState);
  return {
    connectorName: online.name,
    argoVersion: dated?.argoVersion ?? "",
    argoVersionSource: dated?.argoVersionSource ?? "",
    kubernetesVersion:
      served.find((s) => s.kubernetesVersion)?.kubernetesVersion ?? "",
    argoBeforeMetric: served.some((s) => s.argoVersionSource === "pre-metric"),
    draApiState: dra?.draApiState ?? "",
    draApiVersion: dra?.draApiVersion ?? "",
  };
}

// The features the connector's chart ships on. The rest are off in a stock
// install, so badging those would mark every card in a healthy fleet.
const SHIPS_ON = ["submit", "status", "logs", "artifacts"];

// What goes quiet when one is off. Said before a run; the refusal still says it after.
const FEATURE_COST: Record<string, string> = {
  submit: "the cluster refuses the runs Dagweave sends it",
  status: "runs are sent but never report back, so they stay stuck here",
  logs: "step logs stay empty, because nothing on the cluster collects them",
  // The refs still go out with name, bucket and key; the toggle gates the presign.
  artifacts: "a run's artifacts are listed but cannot be opened or downloaded",
};

// One shipped-on feature a connector says it is not serving.
export type FeatureOff = { name: string; cost: string };

// The shipped-on features a connector reports off. A feature it said nothing
// about is absent: not reported is not off, and older connectors say nothing.
export function featuresOff(c: Connector): FeatureOff[] {
  const off = new Set<string>();
  for (const s of c.servedInstances ?? []) {
    for (const f of s.features ?? []) {
      if (!f.enabled) off.add(f.name);
    }
  }
  return SHIPS_ON.filter((n) => off.has(n)).map((n) => ({
    name: n,
    cost: FEATURE_COST[n],
  }));
}

// One connector's answer about artifactUploads: true off, false on, null unsaid.
// An instance that says yes settles the connector, because dispatch can land there.
function uploadsOff(c: Connector): boolean | null {
  let said = false;
  for (const s of c.servedInstances ?? []) {
    for (const f of s.features ?? []) {
      if (f.name !== "artifactUploads") continue;
      if (f.enabled) return false;
      said = true;
    }
  }
  return said ? true : null;
}

// Whether every online cluster has said outright that it will not take an upload,
// which is the only state where a refusal is certain: dispatch ranks the clusters
// and settles on one at the moment it runs, so no single connector is "the" target
// beforehand. Not featuresOff and not SHIPS_ON above: this asks about
// one imminent file and does not badge a fleet, and the chart ships the toggle off.
//
// Silence permits, as needsBlocked in api/placement.go puts it. A connector that
// never mentioned the feature leaves the file able to land somewhere that takes it.
export function uploadsRefused(connectors: Connector[]): boolean {
  const online = connectors.filter((c) => c.status === "online");
  return online.length > 0 && online.every((c) => uploadsOff(c) === true);
}

// What it costs and what to change. Since chart 0.9.0 one Helm value sets both the
// ArgoConnection toggle and the RBAC behind it.
export function featuresOffNote(off: FeatureOff[]): string {
  const costs = off.map((f) => f.cost).join("; ");
  const keys = off.map((f) => `features.${f.name}=true`).join(" and ");
  return `${costs.charAt(0).toUpperCase()}${costs.slice(1)}. Set ${keys} in this cluster's Helm values, then apply them with helm.`;
}

// Is a reported version at or above major.minor? Null when the string carries no
// leading major.minor to read: a digest pin, a floating tag, nothing at all.
// Only 4.0 vs 4.1 and 1.34 vs older are ever asked, so nothing more is parsed.
function atLeast(reported: string, major: number, minor: number): boolean | null {
  const m = /^v?(\d+)\.(\d+)/.exec(reported.trim());
  if (!m) return null;
  const maj = Number(m[1]);
  const min = Number(m[2]);
  return maj === major ? min >= minor : maj > major;
}

// Does the cluster run Argo 4.1 or later? Null when nothing read says either way.
// The pre-metric bound answers no without a number: v3.6.0 is below 4.1.
function hasArgo41(r: ClusterReport): boolean | null {
  if (r.argoVersion) return atLeast(r.argoVersion, 4, 1);
  return r.argoBeforeMetric ? false : null;
}

// How to name the Argo we found. The controller's own metric is believed; the
// pre-metric bound is the only claim made without a number.
function argoPhrase(r: ClusterReport): string {
  if (r.argoVersion) return `Argo ${r.argoVersion}`;
  return "an Argo controller older than v3.6.0";
}

const NO_CLUSTER = "No cluster is connected.";

// The controller states its own build; the argoexec tag is a fallback worth only
// what the tags on the cluster are worth, so a verdict resting on it says so.
function note(r: ClusterReport, level: Verdict["level"], text: string): Verdict {
  if (r.argoVersion && r.argoVersionSource === "image-tag") {
    return {
      level,
      text: `${text} That version comes from the argoexec image tag, so it's only right if the cluster runs upstream release images.`,
    };
  }
  return { level, text };
}

// template.pendingTimeout, which a 4.0 API server drops on the way in.
export function pendingTimeoutVerdict(r: ClusterReport | null): Verdict {
  const needs =
    "pendingTimeout needs Argo 4.1. A 4.0 API server drops it and nothing times the pod out of Pending.";
  if (!r) return { level: "unknown", text: `${NO_CLUSTER} ${needs}` };
  const argo41 = hasArgo41(r);
  if (argo41 === null) {
    return note(r, "unknown", `${r.connectorName} reported no Argo version. ${needs}`);
  }
  if (!argo41) {
    return note(
      r,
      "warn",
      `${r.connectorName} runs ${argoPhrase(r)}, which drops pendingTimeout. It needs 4.1, so nothing times the pod out of Pending.`,
    );
  }
  return note(
    r,
    "ok",
    `${r.connectorName} runs ${argoPhrase(r)}, which fails a pod left Pending past this.`,
  );
}

// podResources is gated twice: Argo 4.1 to carry the field, and the Kubernetes
// PodLevelResources gate for the API server to keep it.
export function podResourcesVerdict(r: ClusterReport | null): Verdict {
  const needs =
    "Pod-level resources need Argo 4.1 and the Kubernetes PodLevelResources gate, on by default from 1.34.";
  if (!r) return { level: "unknown", text: `${NO_CLUSTER} ${needs}` };
  const argo41 = hasArgo41(r);
  if (argo41 === null) {
    return note(r, "unknown", `${r.connectorName} reported no Argo version. ${needs}`);
  }
  if (!argo41) {
    return note(
      r,
      "warn",
      `${r.connectorName} runs ${argoPhrase(r)}, which drops podResources. It needs 4.1, so each container keeps only its own requests and limits.`,
    );
  }
  const kube134 = atLeast(r.kubernetesVersion, 1, 34);
  if (kube134 === null) {
    return note(
      r,
      "unknown",
      `${r.connectorName} runs ${argoPhrase(r)} and reported no Kubernetes version. Without the PodLevelResources gate, on by default from 1.34, the API server drops this budget and Argo reports PodLevelResourcesDropped.`,
    );
  }
  if (!kube134) {
    return note(
      r,
      "warn",
      `${r.connectorName} runs Kubernetes ${r.kubernetesVersion}, where PodLevelResources is off unless the cluster turns the gate on. Without it the API server drops this budget and Argo reports PodLevelResourcesDropped.`,
    );
  }
  return note(
    r,
    "ok",
    `${r.connectorName} runs ${argoPhrase(r)} on Kubernetes ${r.kubernetesVersion}, where PodLevelResources is on by default. The budget reaches the pod.`,
  );
}

// The device half of the claim, and the sentence that closes it: nothing reports
// whether a DRA driver has published a device, so every yes below stops short.
const DRA_DRIVER_CAVEAT =
  "The pod stays Pending unless a DRA driver publishes the device and the claim or template named here exists in the run's namespace. Dagweave can't check those.";

// resourceClaims is gated twice over: Argo 4.1 to carry the field, and the
// Kubernetes DynamicResourceAllocation gate for the API server to keep it. What
// allocates the device (a DRA driver, and the claim named here) is not
// reported by anything, so no verdict below says the device arrives.
//
// The second gate is read where the connector reports it and inferred from the
// Kubernetes version otherwise. Inference is right for a stock cluster and wrong
// for the two that were configured: a pre-1.34 cluster with the gate turned on,
// and a 1.34 one that switched the group off with --runtime-config. So the
// reported state is taken first, and only silence falls through to the version.
export function resourceClaimsVerdict(r: ClusterReport | null): Verdict {
  const needs =
    "Resource claims need Argo 4.1 and the Kubernetes DynamicResourceAllocation gate, on by default from 1.34. Allocating the device also needs a DRA driver installed on the cluster.";
  if (!r) return { level: "unknown", text: `${NO_CLUSTER} ${needs}` };
  const argo41 = hasArgo41(r);
  if (argo41 === null) {
    return note(r, "unknown", `${r.connectorName} reported no Argo version. ${needs}`);
  }
  if (!argo41) {
    return note(
      r,
      "warn",
      `${r.connectorName} runs ${argoPhrase(r)}, which drops resourceClaims. It needs 4.1, so the pod runs with no device attached.`,
    );
  }
  if (r.draApiState === "absent") {
    return note(
      r,
      "warn",
      `${r.connectorName} serves no resource.k8s.io API, so nothing there can create the claim this names and the pod runs without the device. Turn on the DynamicResourceAllocation gate and serve the resource.k8s.io API to fix this.`,
    );
  }
  // A state with no version is as good as no state: it settles nothing on its own.
  if (r.draApiState === "served" && r.draApiVersion) {
    // The version is named, not judged: Argo sets a core/v1 pod field and never calls the group.
    return note(
      r,
      "ok",
      `${r.connectorName} runs ${argoPhrase(r)} and serves resource.k8s.io/${r.draApiVersion}, so the claim reaches the pod. ${DRA_DRIVER_CAVEAT}`,
    );
  }
  const kube134 = atLeast(r.kubernetesVersion, 1, 34);
  if (kube134 === null) {
    return note(
      r,
      "unknown",
      `${r.connectorName} runs ${argoPhrase(r)} and reported no Kubernetes version. DynamicResourceAllocation is on by default from 1.34. Before that, the API server strips these claims and the pod runs without the device, and nothing in the run says so.`,
    );
  }
  if (!kube134) {
    return note(
      r,
      "warn",
      `${r.connectorName} runs Kubernetes ${r.kubernetesVersion}, where DynamicResourceAllocation is off unless the cluster turns the gate on and serves the resource.k8s.io API. Without the gate the API server strips these claims and the pod runs without the device, and nothing in the run says so.`,
    );
  }
  return note(
    r,
    "ok",
    `${r.connectorName} runs ${argoPhrase(r)} on Kubernetes ${r.kubernetesVersion}, where DynamicResourceAllocation is on by default, so the claim reaches the pod. ${DRA_DRIVER_CAVEAT}`,
  );
}

// The container half stops short on the device too, but on a different unknown:
// what it names is the pod's claim, not a ResourceClaim object, so the object's
// existence is the pod-level note's question and only the device is left here.
const CONTAINER_DEVICE_CAVEAT =
  "Dagweave can't check whether a DRA driver has published a device for that claim.";

// container.resources.claims[] is gated once where resourceClaims is gated
// twice. It sits on Argo's plain corev1.Container, so it is core/v1
// and not an Argo field and no Argo version drops it. Reusing
// resourceClaimsVerdict here would test Argo 4.1 first and blame this control on
// a 4.0 cluster for a field that survives 4.0 intact.
//
// So the gate is read first, the reverse of resourceClaimsVerdict, because it is
// the only thing that decides whether the API server keeps the field. Off, and
// dropDisabledDynamicResourceAllocationFields strips this name and the pod's
// claim together, which no Argo version changes. On, and the name survives and
// has to resolve against pod.spec.resourceClaims, which is where the Argo
// version starts to matter, the opposite way round and for the opposite reason.
//
// The served version is not read, unlike the pod-level verdict: keeping the field
// asks only whether the gate is on, and no version of the group reaches a plain
// string the API server resolves against the pod's own list.
export function containerClaimsVerdict(r: ClusterReport | null): Verdict {
  const needs =
    "A container names a claim its pod declares. That needs the Kubernetes DynamicResourceAllocation gate, on by default from 1.34, and a matching pod-level resourceClaims entry. No Argo version gates the field itself.";
  if (!r) return { level: "unknown", text: `${NO_CLUSTER} ${needs}` };

  const stripped =
    "the API server strips this name and the pod's claim together, and the container runs without the device";
  if (r.draApiState === "absent") {
    return {
      level: "warn",
      text: `${r.connectorName} serves no resource.k8s.io API, so ${stripped}. Turn on the DynamicResourceAllocation gate and serve the resource.k8s.io API to fix this.`,
    };
  }
  if (r.draApiState !== "served") {
    const kube134 = atLeast(r.kubernetesVersion, 1, 34);
    if (kube134 === null) {
      return {
        level: "unknown",
        text: `${r.connectorName} reported no Kubernetes version. DynamicResourceAllocation is on by default from 1.34. Before that, ${stripped}, and nothing in the run says so.`,
      };
    }
    if (!kube134) {
      return {
        level: "warn",
        text: `${r.connectorName} runs Kubernetes ${r.kubernetesVersion}, where DynamicResourceAllocation is off unless the cluster turns the gate on. Without it ${stripped}, and nothing in the run says so.`,
      };
    }
  }

  // Past here the gate is on, so only a declared claim is still in doubt.
  const gateOn =
    r.draApiState === "served"
      ? r.draApiVersion
        ? `serves resource.k8s.io/${r.draApiVersion}`
        : "serves the resource.k8s.io API"
      : `runs Kubernetes ${r.kubernetesVersion}, where DynamicResourceAllocation is on by default`;
  const argo41 = hasArgo41(r);
  if (argo41 === null) {
    return note(
      r,
      "unknown",
      `${r.connectorName} ${gateOn} but reported no Argo version. This name needs a pod-level resourceClaims entry, and Argo before 4.1 drops that field.`,
    );
  }
  if (!argo41) {
    return note(
      r,
      "warn",
      `${r.connectorName} ${gateOn}, so this name is kept, but ${argoPhrase(r)} drops the pod's resourceClaims that would declare it. The API server then rejects the whole pod ("must be one of the names in pod.spec.resourceClaims which is empty").`,
    );
  }
  return note(
    r,
    "ok",
    `${r.connectorName} runs ${argoPhrase(r)} and ${gateOn}, so this container asks its pod for the device by name. ${CONTAINER_DEVICE_CAVEAT}`,
  );
}
