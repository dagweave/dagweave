// Author-facing required-field validation.
//
// The live compiler only rejects structural problems: cycles, duplicate ids,
// unknown edge refs. A workflow that compiles but leaves a node's required field
// empty (a container step with no image) produces no compile error, so the author
// gets no warning before Run. This module derives the missing-required signal from
// each node type's config schema, so the canvas validity pill and pre-run block
// can name the offending step and field.
//
// A field counts as required when the node's config schema says so: it is listed
// in the schema's `required` array, or the property declares `minLength >= 1`
// (how container.image marks itself mandatory without a `required` entry). This
// is a light presence check and not a full JSON-Schema validator.

import type { NodeTypeMap, RFEdge, RFNode } from "./graph";
import { CATALOG_REF_TYPE, portName, stepDisplayName, TRIGGER_NODE_TYPE } from "./graph";

export type MissingRequired = {
  nodeId: string;
  // The step's name as the canvas shows it ("build"), used to name the offending step.
  label: string;
  // The schema property name ("image").
  field: string;
  // The schema's human title for that field ("Image"), for messaging.
  fieldTitle: string;
  // An input no wire feeds: it is connected, not filled in.
  unfed?: boolean;
};

type JSONSchema = {
  required?: unknown;
  properties?: Record<string, { title?: unknown; minLength?: unknown } | undefined>;
};

// A config value is "empty" (counts as a missing required field) when it is
// absent, null, a blank string, or an empty array. Anything else is present.
function isEmptyValue(v: unknown): boolean {
  if (v == null) return true;
  if (typeof v === "string") return v.trim() === "";
  if (Array.isArray(v)) return v.length === 0;
  return false;
}

// The set of property names a schema marks as required-non-empty: everything in
// its `required` array, plus every string property with a minLength >= 1.
function requiredFieldNames(schema: JSONSchema): string[] {
  const names = new Set<string>();
  if (Array.isArray(schema.required)) {
    for (const r of schema.required) {
      if (typeof r === "string") names.add(r);
    }
  }
  const props = schema.properties ?? {};
  for (const [name, prop] of Object.entries(props)) {
    if (prop && typeof prop.minLength === "number" && prop.minLength >= 1) {
      names.add(name);
    }
  }
  return [...names];
}

// Where a node's schema and its author-entered values live. A registry step
// looks its schema up by typeId and keeps values at the top of config; a
// catalog-ref node has no registry blueprint, so its schema is the catalog
// item's (named by config.itemId) and its values sit under config.params,
// below the itemId/semver identity the author never edits.
function schemaAndValues(
  node: RFNode,
  types: NodeTypeMap,
  catalog: NodeTypeMap,
): { schema: JSONSchema; values: Record<string, unknown> } | null {
  const config = node.data.config ?? {};
  if (node.data.typeId === CATALOG_REF_TYPE) {
    const itemId = (config as { itemId?: unknown }).itemId;
    const meta = typeof itemId === "string" ? catalog[itemId] : undefined;
    const schema = meta?.configSchema as JSONSchema | undefined;
    if (!schema) return null;
    const params = (config as { params?: unknown }).params;
    return {
      schema,
      values: (params as Record<string, unknown> | undefined) ?? {},
    };
  }
  const schema = types[node.data.typeId]?.configSchema as JSONSchema | undefined;
  return schema ? { schema, values: config } : null;
}

// Scan the canvas for step nodes whose config leaves a schema-required field
// empty. `catalog` is the catalog items indexed by item id, the only place a
// catalog-ref node's schema lives. Trigger nodes (UI-only, stripped from the
// IR) and nodes with no config schema on either map (raw/subflow passthroughs,
// a catalog ref whose item is unknown) are skipped, since there is no author
// schema to hold them to. One entry per missing field, in node then field order.
export function nodesMissingRequired(
  nodes: readonly RFNode[],
  types: NodeTypeMap,
  catalog: NodeTypeMap,
  edges: readonly RFEdge[] = [],
): MissingRequired[] {
  const missing: MissingRequired[] = [];
  for (const node of nodes) {
    if (node.type === TRIGGER_NODE_TYPE) continue;
    const found = schemaAndValues(node, types, catalog);
    if (!found) continue;
    const { schema, values } = found;
    for (const field of requiredFieldNames(schema)) {
      if (!isEmptyValue(values[field])) continue;
      const prop = schema.properties?.[field];
      const fieldTitle =
        prop && typeof prop.title === "string" && prop.title ? prop.title : field;
      missing.push({
        nodeId: node.id,
        label: stepDisplayName(node.id, node.data, node.data.label || node.data.typeId),
        field,
        fieldTitle,
      });
    }
    // A named input with no wire would run with an empty value.
    const params = node.data.config?.params;
    for (const name of Array.isArray(params) ? params : []) {
      if (typeof name !== "string" || !name) continue;
      if (edges.some((e) => e.target === node.id && portName(e.targetHandle) === name)) continue;
      missing.push({
        nodeId: node.id,
        label: stepDisplayName(node.id, node.data, node.data.label || node.data.typeId),
        field: "params",
        fieldTitle: name,
        unfed: true,
      });
    }
  }
  return missing;
}

// A one-line, author-facing message for the validity pill / run-error banner,
// naming the first offending step + field ("Add image to the "build" step").
// Returns null when nothing is missing. Extra missing fields are summarized so
// the pill stays un-noisy while still telling the author more work remains.
export function requiredFieldMessage(
  missing: readonly MissingRequired[],
): string | null {
  if (missing.length === 0) return null;
  const [first, ...rest] = missing;
  const base = first.unfed
    ? `Connect ${first.fieldTitle} to the "${first.label}" step`
    : `Add ${first.fieldTitle.toLowerCase()} to the "${first.label}" step`;
  if (rest.length === 0) return `${base}.`;
  const more = rest.length;
  return `${base}, and ${rest.some((m) => m.unfed) ? "connect or fill" : "fill"} ${more} more required field${more > 1 ? "s" : ""}.`;
}
