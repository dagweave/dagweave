// Volume source kinds the editor models with a friendly kind + reference. Any
// imported source outside this set is preserved verbatim and shown as "custom".
export type VolKind =
  | "emptyDir"
  | "configMap"
  | "secret"
  | "persistentVolumeClaim"
  | "custom";

export const VOLUME_KINDS: { id: Exclude<VolKind, "custom">; label: string }[] = [
  { id: "emptyDir", label: "emptyDir (scratch)" },
  { id: "configMap", label: "ConfigMap" },
  { id: "secret", label: "Secret" },
  { id: "persistentVolumeClaim", label: "PVC" },
];

// volKind reads which source a volume carries. A single known source key maps to
// that kind; anything else (empty, multi-key, or unmodeled) is "custom".
export function volKind(source?: Record<string, unknown>): VolKind {
  if (!source) return "emptyDir";
  const keys = Object.keys(source);
  if (keys.length === 1) {
    const k = keys[0];
    if (
      k === "emptyDir" ||
      k === "configMap" ||
      k === "secret" ||
      k === "persistentVolumeClaim"
    )
      return k;
  }
  return "custom";
}

// volRef reads the reference name out of a modeled source: configMap.name,
// secret.secretName or persistentVolumeClaim.claimName (emptyDir has none).
export function volRef(source: Record<string, unknown> | undefined, kind: VolKind): string {
  const inner = source?.[kind] as Record<string, unknown> | undefined;
  if (!inner) return "";
  if (kind === "secret") return String(inner.secretName ?? "");
  if (kind === "persistentVolumeClaim") return String(inner.claimName ?? "");
  if (kind === "configMap") return String(inner.name ?? "");
  return "";
}

// buildVolumeSource assembles the k8s source object for a modeled kind + ref.
export function buildVolumeSource(
  kind: Exclude<VolKind, "custom">,
  ref: string,
): Record<string, unknown> {
  switch (kind) {
    case "emptyDir":
      return { emptyDir: {} };
    case "configMap":
      return { configMap: { name: ref } };
    case "secret":
      return { secret: { secretName: ref } };
    case "persistentVolumeClaim":
      return { persistentVolumeClaim: { claimName: ref } };
  }
}

// PVC access modes (Argo volumeClaimTemplates[].spec.accessModes).
export const PVC_ACCESS_MODES = [
  "ReadWriteOnce",
  "ReadWriteMany",
  "ReadOnlyMany",
  "ReadWriteOncePod",
];

export function pvcRequests(spec?: Record<string, unknown>): Record<string, unknown> {
  const res = spec?.resources as Record<string, unknown> | undefined;
  return (res?.requests as Record<string, unknown>) ?? {};
}

export function pvcSize(spec?: Record<string, unknown>): string {
  return String(pvcRequests(spec).storage ?? "");
}

export function pvcAccessMode(spec?: Record<string, unknown>): string {
  const modes = spec?.accessModes as string[] | undefined;
  return modes?.[0] ?? "ReadWriteOnce";
}

export function pvcClass(spec?: Record<string, unknown>): string {
  return String(spec?.storageClassName ?? "");
}

// buildPvcSpec patches one friendly field onto a PVC spec while preserving every
// other key already present (so an imported spec keeps its extra options).
export function buildPvcSpec(
  prev: Record<string, unknown> | undefined,
  patch: { size?: string; mode?: string; cls?: string },
): Record<string, unknown> {
  const size = patch.size ?? pvcSize(prev);
  const mode = patch.mode ?? pvcAccessMode(prev);
  const cls = patch.cls ?? pvcClass(prev);
  const res = (prev?.resources as Record<string, unknown>) ?? {};
  const spec: Record<string, unknown> = {
    ...(prev ?? {}),
    accessModes: [mode],
    resources: { ...res, requests: { ...pvcRequests(prev), storage: size } },
  };
  if (cls) spec.storageClassName = cls;
  else delete spec.storageClassName;
  return spec;
}

export function num(v: string): number | undefined {
  if (v.trim() === "") return undefined;
  const n = Number(v);
  return Number.isFinite(n) ? n : undefined;
}
