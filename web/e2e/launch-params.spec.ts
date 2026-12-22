import { test, expect } from "@playwright/test";
import { launchDefaults, launchFields, launchValues } from "../src/launchParams";

const params = [
  { name: "region", value: "us-east-1" },
  { name: "mode", value: "fast", enum: ["fast", "slow"] },
  { name: "tags", value: '["a"]', enum: ["a", "b"] },
  { name: "token" },
  { name: "cfg", valueFrom: { configMap: "c", key: "k" } },
];

test("launchFields lists every parameter, with its kind", () => {
  const fields = launchFields(params, { "ui.dagweave.com/pattern.region": "[a-z]+-[a-z]+-\\d" });
  expect(fields.map((f) => [f.param.name, f.kind, f.required])).toEqual([
    ["region", "text", false],
    ["mode", "enum", false],
    ["tags", "array", false],
    ["token", "text", true],
    ["cfg", "text", false],
  ]);
  expect(fields[0].pattern).toBe("[a-z]+-[a-z]+-\\d");
});

test("launchDefaults prefills each field with the workflow's default", () => {
  expect(launchDefaults(launchFields(params))).toEqual({
    region: "us-east-1",
    mode: "fast",
    tags: '["a"]',
    token: "",
    cfg: "",
  });
});

test("launchValues drops an empty field that has no default", () => {
  const fields = launchFields(params);
  const sent = launchValues(fields, { ...launchDefaults(fields), region: "" });
  expect(sent).toEqual({ region: "", mode: "fast", tags: '["a"]' });
});
