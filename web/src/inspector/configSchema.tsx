"use client";

import type { RJSFSchema, UiSchema, WidgetProps } from "@rjsf/utils";
import { type Verdict } from "../clusterCapability";
import { unusedClaimNote } from "../resourceClaimUse";
import { type SectionSpec } from "../sectionTemplate";

// One line under a version-gated field saying what the connected cluster does
// with it. Rendered in every state, including the ones we cannot resolve, so the
// answer always lives in the same place.
export function ClusterNote({ verdict }: { verdict: Verdict }) {
  return (
    <p className={`cluster-note cluster-note-${verdict.level}`}>
      {verdict.text}
    </p>
  );
}

// A declared device nothing hands to a container. Kept off .cluster-note, which
// answers a question about the cluster and which the capability e2e locates by
// that class alone.
export function OrphanClaimNote({
  names,
  subject,
}: {
  names: readonly string[];
  subject: "workflow" | "step";
}) {
  const text = unusedClaimNote(names, subject);
  return text ? <p className="claim-orphan-note">⚠ {text}</p> : null;
}

// Build a uiSchema for one node's config schema: hide the submit button and
// route "format": "textarea" string fields through the CodeEditor widget.
export function buildUiSchema(schema: RJSFSchema | null): UiSchema {
  const ui: UiSchema = { "ui:submitButtonOptions": { norender: true } };
  const props = schema?.properties;
  if (!props) return ui;
  for (const [key, prop] of Object.entries(props)) {
    if (
      prop &&
      typeof prop === "object" &&
      (prop as RJSFSchema).type === "string" &&
      (prop as RJSFSchema).format === "textarea"
    ) {
      ui[key] = { "ui:widget": "code" };
    }
  }
  return ui;
}

// An input's name is plain text. The base input ties its note to the field, which the expression box does not.
function PlainText(props: WidgetProps) {
  const Input = props.registry.templates.BaseInputTemplate;
  return <Input {...props} />;
}

// The names a step takes its inputs by: numbered when there are several, each saying when nothing feeds it.
export function inputNameUi(names: unknown, connected: Record<string, string> | undefined) {
  const count = Array.isArray(names) ? names.length : 0;
  return (name: unknown, index: number): UiSchema => ({
    "ui:widget": PlainText,
    "ui:title": count > 1 ? `Input name ${index + 1}` : "Input name",
    "ui:placeholder": "e.g. rows",
    ...(typeof name === "string" && connected?.[name] ? {} : { "ui:help": "Not connected yet" }),
  });
}

// A node's config schema has no grouping metadata today, so put every top-level
// property into one "Options" section. The framework's leftover
// bucket keeps this correct if a schema later adds properties.
export function nodeConfigSections(schema: RJSFSchema | null): SectionSpec[] {
  const names = schema?.properties ? Object.keys(schema.properties) : [];
  return [{ id: "config", title: "Options", fields: names }];
}

// Top-level template keys that a typed overlay above the raw editor makes
// editable. `name` is covered too: it shows in the node header. Everything else
// is only reachable through the raw YAML blob.
export const OVERLAY_KEYS = new Set([
  "name",
  "container",
  "script",
  "resource",
  "suspend",
  "http",
  "containerSet",
  "data",
  "steps",
  "dag",
  "sidecars",
  "initContainers",
  "retryStrategy",
  "activeDeadlineSeconds",
  "parallelism",
  "timeout",
  "metadata",
  "nodeSelector",
  "podResources",
  "resourceClaims",
  "podSpecPatch",
  "metrics",
  "memoize",
  "synchronization",
  "daemon",
  "serviceAccountName",
  "tolerations",
  "affinity",
  "volumes",
]);
