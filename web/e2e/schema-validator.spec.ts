import { test, expect } from "@playwright/test";
import type { RJSFSchema } from "@rjsf/utils";
import { validator } from "../src/rjsfValidator";

// The Add button in NodeConfigDialog is disabled while validateFormData returns
// errors, so a validator that finds fewer problems silently lets broken
// config onto the canvas. These pin the checks that gate it. The last two run
// against the schemas the server really serves, both the built-in node types
// and the vendored catalog, so they cannot drift from a copy. The
// $defs case is the shape the Inspector's advanced form arrives in: nodeAdvanced
// lifted out of the IR schema with the whole $defs block still attached.

const schema: RJSFSchema = {
  $schema: "https://json-schema.org/draft/2020-12/schema",
  type: "object",
  additionalProperties: false,
  required: ["url", "method"],
  properties: {
    url: { type: "string", title: "URL", minLength: 1 },
    method: { type: "string", enum: ["GET", "POST", "PUT", "DELETE", "PATCH"] },
    timeoutSeconds: { type: "integer", minimum: 1 },
    body: { type: "string", format: "textarea" },
    env: {
      type: "array",
      items: {
        type: "object",
        additionalProperties: false,
        required: ["name", "value"],
        properties: { name: { type: "string" }, value: { type: "string" } },
      },
    },
  },
};

const filled = { url: "https://example.test", method: "GET" };

function fieldsInError(formData: Record<string, unknown>): string[] {
  const { errors } = validator.validateFormData(formData, schema);
  return [...new Set(errors.map((e) => e.property))].sort();
}

test("a complete form reports nothing", () => {
  expect(validator.validateFormData(filled, schema).errors).toEqual([]);
  expect(
    validator.validateFormData({ ...filled, timeoutSeconds: 30, body: "hi" }, schema).errors,
  ).toEqual([]);
});

test("a missing required field is named", () => {
  expect(fieldsInError({})).toEqual(["method", "url"]);
  expect(fieldsInError({ url: "https://example.test" })).toEqual(["method"]);
});

test("a type mismatch is caught on the field that has it", () => {
  expect(fieldsInError({ ...filled, url: 42 })).toEqual([".url"]);
  expect(fieldsInError({ ...filled, timeoutSeconds: "soon" })).toEqual([".timeoutSeconds"]);
  expect(fieldsInError({ ...filled, env: "nope" })).toEqual([".env"]);
});

test("a value outside the enum is caught", () => {
  expect(fieldsInError({ ...filled, method: "TRACE" })).toEqual([".method"]);
  expect(fieldsInError({ ...filled, method: "" })).toEqual([".method"]);
});

test("bounds and undeclared keys are caught", () => {
  expect(fieldsInError({ ...filled, url: "" })).toEqual([".url"]);
  expect(fieldsInError({ ...filled, timeoutSeconds: 0 })).toEqual([".timeoutSeconds"]);
  expect(fieldsInError({ ...filled, surprise: true })).toEqual([""]);
});

test("a failure inside an array item points at the item", () => {
  expect(fieldsInError({ ...filled, env: [{ name: "A", value: "1" }] })).toEqual([]);
  expect(fieldsInError({ ...filled, env: [{ name: "A" }] })).toEqual([".env.0.value"]);
  expect(fieldsInError({ ...filled, env: [{ name: "A", value: 1 }] })).toEqual([".env.0.value"]);
});

test("errors read as sentences, not schema keywords", () => {
  const messages = (formData: Record<string, unknown>) =>
    validator.validateFormData(formData, schema).errors.map((e) => e.message);
  expect(messages({ method: "GET" })).toEqual(["URL is required."]);
  expect(messages({ ...filled, timeoutSeconds: "soon" })).toEqual([
    "Timeout seconds must be a whole number.",
  ]);
  expect(messages({ ...filled, timeoutSeconds: 0 })).toEqual(["Timeout seconds must be 1 or more."]);
  expect(messages({ ...filled, method: "TRACE" })).toEqual([
    "Pick one of: GET, POST, PUT, DELETE, PATCH.",
  ]);
  expect(messages({ ...filled, url: "" })).toEqual(["URL can't be empty."]);
  expect(messages({ ...filled, env: [{ name: "A" }] })).toEqual(["Value is required."]);
  expect(messages({ ...filled, surprise: true })).toEqual([
    '"surprise" isn\'t a setting this step has.',
  ]);
  for (const m of messages({ ...filled, url: 1, env: [{}], surprise: 1 })) {
    expect(m).not.toMatch(/Instance|schema/);
  }
});

test("a $ref into $defs resolves", () => {
  const root: RJSFSchema = {
    type: "object",
    additionalProperties: false,
    properties: { env: { type: "array", items: { $ref: "#/$defs/envVar" } } },
    $defs: {
      envVar: {
        type: "object",
        additionalProperties: false,
        required: ["name"],
        properties: { name: { type: "string" }, value: { type: "string" } },
      },
    },
  };
  expect(validator.validateFormData({ env: [{ name: "A" }] }, root).errors).toEqual([]);
  expect(validator.validateFormData({ env: [{ value: "1" }] }, root).errors).not.toEqual([]);
  expect(validator.isValid(root.properties!.env as RJSFSchema, [{ name: "A" }], root)).toBe(true);
  expect(validator.isValid(root.properties!.env as RJSFSchema, [{ value: "1" }], root)).toBe(false);
});

test("every served node type still gates on its required fields", async ({ request }) => {
  const types = await (await request.get("/api/node-types")).json();
  expect(types.length).toBeGreaterThan(0);

  for (const type of types) {
    const config = type.configSchema as RJSFSchema;
    const required = (config.required ?? []) as string[];
    const blocked = validator
      .validateFormData({}, config)
      .errors.map((e) => e.property)
      .sort();
    expect(blocked, `${type.typeId} on an empty form`).toEqual([...required].sort());
  }
});

test("every catalog item still gates on its required fields", async ({ request }) => {
  const items = await (await request.get("/api/catalog")).json();
  expect(items.length).toBeGreaterThan(0);

  for (const item of items) {
    const config = item.configSchema as RJSFSchema;
    const required = (config.required ?? []) as string[];
    const blocked = validator
      .validateFormData({}, config)
      .errors.map((e) => e.property)
      .sort();
    expect(blocked, `${item.typeId} on an empty form`).toEqual([...required].sort());
  }
});
