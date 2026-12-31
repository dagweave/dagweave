import { test, expect } from "@playwright/test";
import {
  nodesMissingRequired,
  requiredFieldMessage,
} from "../src/requiredFields";
import {
  CATALOG_REF_TYPE,
  TRIGGER_NODE_TYPE,
  type NodeTypeMap,
  type RFNode,
} from "../src/graph";
import type { NodeType } from "../src/types";

// Pure-logic unit tests (no page/browser) for the schema-driven required-field
// check behind the canvas validity pill. A step that compiles fine but leaves a
// schema-required field empty (a container with no image) must be flagged, since
// the compiler alone never catches it.

function nodeType(typeId: string, configSchema: Record<string, unknown>): NodeType {
  return {
    typeId,
    label: typeId,
    ports: { inputs: [], outputs: [] },
    configSchema,
  };
}

function stepNode(
  id: string,
  typeId: string,
  config: Record<string, unknown>,
  label = "",
): RFNode {
  return {
    id,
    type: "workflow",
    position: { x: 0, y: 0 },
    data: { typeId, label, ports: { inputs: [], outputs: [] }, config },
  };
}

// run-container marks image required via a `required` array; container marks it
// required via minLength:1 (no `required` entry). Both must be caught.
const requiredArraySchema = {
  type: "object",
  properties: { image: { type: "string", title: "Image", minLength: 1 } },
  required: ["image"],
};
const minLengthOnlySchema = {
  type: "object",
  properties: { image: { type: "string", title: "Image", minLength: 1 } },
};

const types: NodeTypeMap = {
  "run-container": nodeType("run-container", requiredArraySchema),
  container: nodeType("container", minLengthOnlySchema),
  "git-checkout": nodeType("git-checkout", {
    type: "object",
    properties: {
      repoUrl: { type: "string", title: "Repository URL" },
      revision: { type: "string", title: "Revision" },
    },
    required: ["repoUrl", "revision"],
  }),
};

// A catalog item's schema lives in the catalog map, keyed by ITEM id, and never in
// the registry map: a catalog node's typeId is the shared "catalog-ref".
const catalog: NodeTypeMap = {
  "notify-item": nodeType("notify-item", {
    type: "object",
    properties: {
      channel: { type: "string", title: "Channel" },
      message: { type: "string", title: "Message" },
      "token-secret-name": { type: "string", title: "Token secret name" },
    },
    required: ["channel", "message"],
  }),
};

// A catalog-ref node keeps the authored identity (itemId/semver) at the top of
// config and the values the author types under config.params.
function catalogNode(
  id: string,
  itemId: string,
  params: Record<string, unknown>,
  label = "",
): RFNode {
  return stepNode(id, CATALOG_REF_TYPE, { itemId, semver: "1.0.0", params }, label);
}

// An imported step's id is its name, and that beats the type label.
test("flags a container node with an empty image (required array)", () => {
  const missing = nodesMissingRequired(
    [stepNode("build", "run-container", {}, "Run container")],
    types,
    catalog,
  );
  expect(missing).toEqual([
    { nodeId: "build", label: "build", field: "image", fieldTitle: "Image" },
  ]);
});

// Two unnamed steps of one type would read the same, so a name given on the canvas wins.
test("names a step by the name given on the canvas, not its type", () => {
  const named = stepNode("node_mf3k2a_1", "run-container", {}, "Run container");
  named.data.name = "deploy";
  const unnamed = stepNode("node_mf3k2a_2", "run-container", {}, "Run container");
  const missing = nodesMissingRequired([named, unnamed], types, catalog);
  expect(missing.map((m) => m.label)).toEqual(["deploy", "Run container"]);
});

test("flags an empty image declared only via minLength (no required array)", () => {
  const missing = nodesMissingRequired(
    [stepNode("n1", "container", { image: "  " }, "build")],
    types,
    catalog,
  );
  expect(missing.map((m) => m.field)).toEqual(["image"]);
});

test("passes a complete container node", () => {
  const missing = nodesMissingRequired(
    [stepNode("n1", "run-container", { image: "alpine:3.20" }, "build")],
    types,
    catalog,
  );
  expect(missing).toEqual([]);
});

test("flags every missing field the schema declares required", () => {
  const missing = nodesMissingRequired(
    [stepNode("n1", "git-checkout", { repoUrl: "" }, "checkout")],
    types,
    catalog,
  );
  expect(missing.map((m) => m.field).sort()).toEqual(["repoUrl", "revision"]);
});

// Read only the registry map and every catalog node on the canvas gets skipped.
test("flags a catalog node whose required params are empty, from the item's own schema", () => {
  const missing = nodesMissingRequired(
    [catalogNode("node_mf3k2a_1", "notify-item", {}, "Post a message to Slack")],
    types,
    catalog,
  );
  expect(missing).toEqual([
    {
      nodeId: "node_mf3k2a_1",
      label: "Post a message to Slack",
      field: "channel",
      fieldTitle: "Channel",
    },
    {
      nodeId: "node_mf3k2a_1",
      label: "Post a message to Slack",
      field: "message",
      fieldTitle: "Message",
    },
  ]);
});

// Read the top of config and not config.params and a filled-in node comes back flagged.
test("passes a catalog node whose required params are filled under config.params", () => {
  const filled = nodesMissingRequired(
    [catalogNode("n1", "notify-item", { channel: "#alerts", message: "hi" })],
    types,
    catalog,
  );
  expect(filled).toEqual([]);
  const topLevel = nodesMissingRequired(
    [
      stepNode("n1", CATALOG_REF_TYPE, {
        itemId: "notify-item",
        channel: "#alerts",
        message: "hi",
      }),
    ],
    types,
    catalog,
  );
  expect(topLevel.map((m) => m.field)).toEqual(["channel", "message"]);
});

test("skips a catalog node whose item is not in the catalog", () => {
  const missing = nodesMissingRequired(
    [catalogNode("n1", "no-such-item", {}, "mystery")],
    types,
    catalog,
  );
  expect(missing).toEqual([]);
});

test("skips trigger nodes and nodes with no registered schema", () => {
  const trigger: RFNode = {
    id: "t1",
    type: TRIGGER_NODE_TYPE,
    position: { x: 0, y: 0 },
    data: { typeId: "manual", label: "Start", ports: { inputs: [], outputs: [] }, config: {} },
  };
  const unknown = stepNode("u1", "not-in-map", {}, "mystery");
  expect(nodesMissingRequired([trigger, unknown], types, catalog)).toEqual([]);
});

test("requiredFieldMessage names the offending step + field, null when clean", () => {
  expect(requiredFieldMessage([])).toBeNull();
  expect(
    requiredFieldMessage([
      { nodeId: "n1", label: "build", field: "image", fieldTitle: "Image" },
    ]),
  ).toBe('Add image to the "build" step.');
  const multi = requiredFieldMessage([
    { nodeId: "n1", label: "checkout", field: "repoUrl", fieldTitle: "Repository URL" },
    { nodeId: "n1", label: "checkout", field: "revision", fieldTitle: "Revision" },
  ]);
  expect(multi).toContain('Add repository url to the "checkout" step');
  expect(multi).toContain("and fill 1 more required field.");
  const unfed = { nodeId: "n1", label: "join", field: "params", unfed: true };
  expect(requiredFieldMessage([{ ...unfed, fieldTitle: "a" }, { ...unfed, fieldTitle: "b" }])).toBe(
    'Connect a to the "join" step, and connect or fill 1 more required field.',
  );
});
