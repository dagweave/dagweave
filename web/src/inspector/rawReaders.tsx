"use client";

import { OVERLAY_KEYS } from "./configSchema";

// Count the verbatim-template keys that have no typed control yet: the
// "coverage meter" badge on the Advanced (raw) section. It shrinks as overlays
// cover more of the template.
export function rawUncoveredCount(raw: unknown): number {
  if (!raw || typeof raw !== "object") return 0;
  // `inputs` counts as covered only when the Inputs overlay actually renders
  // (i.e. it has parameters); inputs with only artifacts stay raw.
  const inputsCovered = rawInputParams(raw) !== null;
  return Object.keys(raw as Record<string, unknown>).filter(
    (k) => !OVERLAY_KEYS.has(k) && !(k === "inputs" && inputsCovered),
  ).length;
}

// Coverage of a raw node's top-level template keys: how many are surfaced by a
// visual control (covered) out of the total, plus the leftover raw count. Feeds
// the Advanced (raw) meter; covered = total - uncovered.
export function rawCoverage(raw: unknown): {
  covered: number;
  total: number;
  uncovered: number;
} {
  if (!raw || typeof raw !== "object")
    return { covered: 0, total: 0, uncovered: 0 };
  const total = Object.keys(raw as Record<string, unknown>).length;
  const uncovered = rawUncoveredCount(raw);
  return { covered: total - uncovered, total, uncovered };
}

// Whether a raw node runs a pod (declares a container, script or resource
// template), so pod-scoped scheduling/identity overlays are worth offering.
export function rawIsPodBased(raw: unknown): boolean {
  if (!raw || typeof raw !== "object") return false;
  const r = raw as Record<string, unknown>;
  return "container" in r || "script" in r || "resource" in r;
}

// A raw node's verbatim container, if it has one. The quick-edit controls patch
// this in place so the node stays a faithful passthrough while common fields
// (image, command, args) get real controls instead of only the YAML blob.
export function rawContainer(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const c = (raw as Record<string, unknown>).container;
  return c && typeof c === "object" && !Array.isArray(c)
    ? (c as Record<string, unknown>)
    : null;
}

// A raw node's verbatim script block (an inline-source template), if it has one.
export function rawScript(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const s = (raw as Record<string, unknown>).script;
  return s && typeof s === "object" && !Array.isArray(s)
    ? (s as Record<string, unknown>)
    : null;
}

// A raw node's verbatim resource block (a k8s-manifest template), if it has one.
export function rawResource(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = (raw as Record<string, unknown>).resource;
  return r && typeof r === "object" && !Array.isArray(r)
    ? (r as Record<string, unknown>)
    : null;
}

// A raw node's verbatim suspend block, if it has one. Argo uses `suspend: {}`
// for an indefinite pause and `suspend: {duration: ...}` for a timed one, so the
// key's mere presence (even empty/null) makes this a suspend template.
export function rawSuspend(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  if (!("suspend" in r)) return null;
  const s = r.suspend;
  if (s === null || s === undefined) return {};
  return typeof s === "object" && !Array.isArray(s)
    ? (s as Record<string, unknown>)
    : null;
}

// A raw node's nodeSelector as a string map, if it declares one.
export function rawNodeSelector(raw: unknown): Record<string, string> | null {
  if (!raw || typeof raw !== "object") return null;
  const ns = (raw as Record<string, unknown>).nodeSelector;
  if (!ns || typeof ns !== "object") return null;
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(ns as Record<string, unknown>))
    if (typeof v === "string") out[k] = v;
  return out;
}

// A raw node's pod metadata (labels/annotations), if it declares any. Reads the
// two string maps for the MapRows editors.
export function rawPodMeta(
  raw: unknown,
): { labels: Record<string, string>; annotations: Record<string, string> } | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).metadata;
  if (!m || typeof m !== "object") return null;
  const strMap = (v: unknown) => {
    const out: Record<string, string> = {};
    if (v && typeof v === "object")
      for (const [k, val] of Object.entries(v as Record<string, unknown>))
        if (typeof val === "string") out[k] = val;
    return out;
  };
  const mo = m as Record<string, unknown>;
  return { labels: strMap(mo.labels), annotations: strMap(mo.annotations) };
}

// A raw node's template-level execution limits. Returns the raw record when it
// carries any of them, so the Execution overlay renders and can edit all three.
export function rawExec(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  return "activeDeadlineSeconds" in r || "parallelism" in r || "timeout" in r
    ? r
    : null;
}

// A raw node's podSpecPatch: a JSON/YAML string merged onto the pod spec.
export function rawPodSpecPatch(raw: unknown): string | null {
  if (!raw || typeof raw !== "object") return null;
  const p = (raw as Record<string, unknown>).podSpecPatch;
  return typeof p === "string" ? p : null;
}

// A raw node's synchronization mutex names, if it declares any. Semaphores and
// other fields stay in the raw manifest.
export function rawSyncMutexes(raw: unknown): string[] | null {
  if (!raw || typeof raw !== "object") return null;
  const s = (raw as Record<string, unknown>).synchronization;
  const mutexes =
    s && typeof s === "object"
      ? (s as Record<string, unknown>).mutexes
      : undefined;
  if (!Array.isArray(mutexes) || mutexes.length === 0) return null;
  return mutexes.map((m) => {
    const o = (m ?? {}) as Record<string, unknown>;
    return typeof o.name === "string" ? o.name : "";
  });
}

// A raw node's memoize block, if it declares one. key/maxAge and the cache
// ConfigMap name get controls; the rest stays in the raw manifest.
export function rawMemoize(
  raw: unknown,
): { key: string; maxAge: string; cacheName: string } | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).memoize;
  if (!m || typeof m !== "object") return null;
  const mo = m as Record<string, unknown>;
  const cache = mo.cache as Record<string, unknown> | undefined;
  const cm = cache?.configMap as Record<string, unknown> | undefined;
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  return { key: str(mo.key), maxAge: str(mo.maxAge), cacheName: str(cm?.name) };
}

// A raw node's prometheus metrics (name + help), if it declares any. The metric
// kind and buckets stay in the raw manifest; name and help get controls.
export function rawMetrics(
  raw: unknown,
): Array<{ name: string; help: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const m = (raw as Record<string, unknown>).metrics;
  const prom =
    m && typeof m === "object"
      ? (m as Record<string, unknown>).prometheus
      : undefined;
  if (!Array.isArray(prom) || prom.length === 0) return null;
  return prom.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      help: typeof o.help === "string" ? o.help : "",
    };
  });
}

// Whether a raw node declares daemon (a long-running template), or null if it
// has no daemon key at all.
export function rawDaemon(raw: unknown): boolean | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  return "daemon" in r ? r.daemon === true : null;
}

// A raw node's template-level retryStrategy, if it declares one. limit,
// retryPolicy, the nested backoff (duration/factor/maxDuration) and expression
// all get controls, so the whole retryStrategy key round-trips through the overlay.
export function rawRetry(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const r = (raw as Record<string, unknown>).retryStrategy;
  return r && typeof r === "object" && !Array.isArray(r)
    ? (r as Record<string, unknown>)
    : null;
}

// A raw node's verbatim http block (an Argo http template), if it has one.
export function rawHttp(raw: unknown): Record<string, unknown> | null {
  if (!raw || typeof raw !== "object") return null;
  const h = (raw as Record<string, unknown>).http;
  return h && typeof h === "object" && !Array.isArray(h)
    ? (h as Record<string, unknown>)
    : null;
}

// A raw node's input parameters (name + default), if it declares any. Editing
// is limited to each parameter's default; artifacts and other fields stay raw.
export function rawInputParams(
  raw: unknown,
): Array<{ name: string; default: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const inputs = (raw as Record<string, unknown>).inputs;
  if (!inputs || typeof inputs !== "object") return null;
  const params = (inputs as Record<string, unknown>).parameters;
  if (!Array.isArray(params) || params.length === 0) return null;
  return params.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      default: typeof o.default === "string" ? o.default : "",
    };
  });
}

// A raw node's output parameters (name + valueFrom.path), if it declares any.
// Only the common file-path source is editable; params computed another way
// (jsonPath/expression/...) surface read-only so nothing is silently dropped.
export function rawOutputParams(
  raw: unknown,
): Array<{ name: string; path: string | null }> | null {
  if (!raw || typeof raw !== "object") return null;
  const outputs = (raw as Record<string, unknown>).outputs;
  if (!outputs || typeof outputs !== "object") return null;
  const params = (outputs as Record<string, unknown>).parameters;
  if (!Array.isArray(params) || params.length === 0) return null;
  return params.map((p) => {
    const o = (p ?? {}) as Record<string, unknown>;
    const vf = o.valueFrom;
    const path =
      vf && typeof vf === "object" &&
      typeof (vf as Record<string, unknown>).path === "string"
        ? ((vf as Record<string, unknown>).path as string)
        : null;
    return { name: typeof o.name === "string" ? o.name : "", path };
  });
}

// A raw node's data-template transformation expressions, if it wraps one. The
// source (artifact query) stays in the raw YAML; the transformation is a list
// of {expression} steps, which is the part worth editing inline.
export function rawDataExpressions(raw: unknown): string[] | null {
  if (!raw || typeof raw !== "object") return null;
  const d = (raw as Record<string, unknown>).data;
  if (!d || typeof d !== "object") return null;
  const t = (d as Record<string, unknown>).transformation;
  if (!Array.isArray(t)) return [];
  return t.map((s) => {
    const o = (s ?? {}) as Record<string, unknown>;
    return typeof o.expression === "string" ? o.expression : "";
  });
}

// A raw node's top-level container list under `key` (sidecars / initContainers),
// if any. Each entry's image is editable; the rest stays in the raw manifest.
export function rawContainerList(
  raw: unknown,
  key: string,
): Array<{ name: string; image: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const list = (raw as Record<string, unknown>)[key];
  if (!Array.isArray(list) || list.length === 0) return null;
  return list.map((c) => {
    const o = (c ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      image: typeof o.image === "string" ? o.image : "",
    };
  });
}

// A raw node's verbatim containerSet containers, if it wraps one. Each entry
// carries its index so the image can be patched back in place.
export function rawContainerSet(
  raw: unknown,
): Array<{ name: string; image: string }> | null {
  if (!raw || typeof raw !== "object") return null;
  const cs = (raw as Record<string, unknown>).containerSet;
  if (!cs || typeof cs !== "object") return null;
  const containers = (cs as Record<string, unknown>).containers;
  if (!Array.isArray(containers)) return null;
  return containers.map((c) => {
    const o = (c ?? {}) as Record<string, unknown>;
    return {
      name: typeof o.name === "string" ? o.name : "",
      image: typeof o.image === "string" ? o.image : "",
    };
  });
}

// A flat view of a raw steps/dag node's children for the structure overlay: each
// entry locates a step/task so its `when` guard can be patched back in place.
export type RawChild = {
  name: string;
  template: string;
  when: string;
  depends: string;
  // continueOn.failed: let the workflow proceed even if this child fails.
  continueOnFailed: boolean;
  // Path into data.raw for patching: steps use [groupIdx, stepIdx], dag [taskIdx].
  path: number[];
};

export function rawChildren(raw: unknown): { kind: "steps" | "dag"; items: RawChild[] } | null {
  if (!raw || typeof raw !== "object") return null;
  const r = raw as Record<string, unknown>;
  const read = (o: unknown, k: string) =>
    o && typeof o === "object" ? String((o as Record<string, unknown>)[k] ?? "") : "";
  const contOnFailed = (o: unknown) => {
    const c = o && typeof o === "object" ? (o as Record<string, unknown>).continueOn : undefined;
    return !!(c && typeof c === "object" && (c as Record<string, unknown>).failed === true);
  };
  if (Array.isArray(r.steps)) {
    const items: RawChild[] = [];
    (r.steps as unknown[]).forEach((group, gi) => {
      if (Array.isArray(group))
        group.forEach((step, si) =>
          items.push({
            name: read(step, "name"),
            template: read(step, "template"),
            when: read(step, "when"),
            depends: "",
            continueOnFailed: contOnFailed(step),
            path: [gi, si],
          }),
        );
    });
    return { kind: "steps", items };
  }
  const dag = r.dag;
  if (dag && typeof dag === "object" && Array.isArray((dag as Record<string, unknown>).tasks)) {
    const items = ((dag as Record<string, unknown>).tasks as unknown[]).map((task, ti) => ({
      name: read(task, "name"),
      template: read(task, "template"),
      when: read(task, "when"),
      depends: read(task, "depends"),
      continueOnFailed: contOnFailed(task),
      path: [ti],
    }));
    return { kind: "dag", items };
  }
  return null;
}

// rawEnvLiterals pulls the plain name/value env entries out of a container's env
// array as a map for the quick-edit MapRows. Entries sourced from a Secret or
// ConfigMap (valueFrom) are left out; mergeRawEnv preserves them untouched.
export function rawEnvLiterals(env: unknown): Record<string, string> {
  const out: Record<string, string> = {};
  if (!Array.isArray(env)) return out;
  for (const e of env) {
    if (
      e &&
      typeof e === "object" &&
      typeof (e as Record<string, unknown>).name === "string" &&
      typeof (e as Record<string, unknown>).value === "string" &&
      !("valueFrom" in (e as Record<string, unknown>))
    ) {
      out[(e as Record<string, string>).name] = (e as Record<string, string>).value;
    }
  }
  return out;
}

// mergeRawEnv rebuilds a container's env array from the edited literal map plus
// any non-literal (valueFrom) entries preserved verbatim. Returns undefined when
// the result is empty so the key drops.
export function mergeRawEnv(
  env: unknown,
  literals: Record<string, string> | undefined,
): unknown {
  const preserved = Array.isArray(env)
    ? env.filter(
        (e) =>
          !(
            e &&
            typeof e === "object" &&
            typeof (e as Record<string, unknown>).name === "string" &&
            typeof (e as Record<string, unknown>).value === "string" &&
            !("valueFrom" in (e as Record<string, unknown>))
          ),
      )
    : [];
  const edited = Object.entries(literals ?? {}).map(([name, value]) => ({
    name,
    value,
  }));
  const merged = [...preserved, ...edited];
  return merged.length ? merged : undefined;
}

// patchBlockRes sets block.resources[bucket][key] on a raw node's verbatim
// template (block = "container" | "script"), pruning empty buckets so an
// untouched block never gains a stray resources: {}. Returns a new raw object.
export function patchBlockRes(
  raw: Record<string, unknown>,
  block: string,
  bucket: "requests" | "limits",
  key: string,
  value: string,
): Record<string, unknown> {
  const next = { ...(raw[block] as Record<string, unknown>) };
  const res = { ...(next.resources as Record<string, unknown>) };
  const b = { ...(res[bucket] as Record<string, unknown>) };
  if (value) b[key] = value;
  else delete b[key];
  if (Object.keys(b).length) res[bucket] = b;
  else delete res[bucket];
  if (Object.keys(res).length) next.resources = res;
  else delete next.resources;
  return { ...raw, [block]: next };
}

// patchPodRes sets podResources[bucket][key] on a raw node's verbatim template:
// the whole-pod budget, one level shallower than a container's own resources.
// Empty buckets are pruned, so clearing the last box drops the key instead of
// leaving a stray podResources: {}. Returns a new raw object.
export function patchPodRes(
  raw: Record<string, unknown>,
  bucket: "requests" | "limits",
  key: string,
  value: string,
): Record<string, unknown> {
  const next = { ...raw };
  const res = { ...(next.podResources as Record<string, unknown>) };
  const b = { ...(res[bucket] as Record<string, unknown>) };
  if (value) b[key] = value;
  else delete b[key];
  if (Object.keys(b).length) res[bucket] = b;
  else delete res[bucket];
  if (Object.keys(res).length) next.podResources = res;
  else delete next.podResources;
  return next;
}
