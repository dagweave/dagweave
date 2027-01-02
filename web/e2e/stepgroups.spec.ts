import { expect, test } from "@playwright/test";
import { failedStepCount, groupSteps, stepTitle } from "../src/stepGroups";
import type { RunNode } from "../src/types";

// Which steps fold into one row: a fan-out, and the tries of one step. No browser page is used.

const node = (name: string, phase: RunNode["phase"] = "SUCCEEDED"): RunNode => ({ id: "id-" + name, name, phase });

test("a fan-out folds into one entry that counts its steps and its failures", () => {
  const nodes = [
    node("fetch"),
    node("scan-images(0:alpine)"),
    node("scan-images(1:debian)", "FAILED"),
    node("scan-images(2:ubuntu)", "FAILED"),
    node("report"),
  ];
  const got = groupSteps(nodes);
  expect(got.map((g) => g.kind)).toEqual(["step", "group", "step"]);
  expect(got[1]).toMatchObject({ kind: "group", what: "fan-out", label: "scan-images, 3 steps, 2 failed" });
});

test("the tries of a retried step fold into attempts, in the order they ran", () => {
  const got = groupSteps([node("build(0)", "FAILED"), node("build(1)", "FAILED"), node("build(2)")]);
  expect(got).toHaveLength(1);
  expect(got[0]).toMatchObject({ kind: "group", what: "attempts", label: "build, 3 attempts, 2 failed" });
  expect(got[0].kind === "group" && got[0].nodes.map((n) => n.name)).toEqual(["build(0)", "build(1)", "build(2)"]);
});

test("a single step with a bracket in its name is not a group", () => {
  const got = groupSteps([node("build(0)"), node("test(a)"), node("deploy")]);
  expect(got.every((g) => g.kind === "step")).toBe(true);
});

test("the tries are numbered by their own number, whatever order the server lists them in", () => {
  const nodes = [node("build(1)"), node("build(0)", "FAILED")];
  const got = groupSteps(nodes);
  expect(got[0].kind === "group" && got[0].nodes.map((n) => n.name)).toEqual(["build(0)", "build(1)"]);
  expect(stepTitle(nodes, nodes[0])).toBe("build, attempt 2 of 2");
  expect(stepTitle(nodes, nodes[1])).toBe("build, attempt 1 of 2");
  expect(failedStepCount(nodes)).toBe(0);
});
