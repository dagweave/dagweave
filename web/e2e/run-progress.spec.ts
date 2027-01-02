import { expect, test } from "@playwright/test";
import { progressOf } from "../src/CanvasRun";
import { countRetriesOnce, progressLabel } from "../src/stepGroups";
import type { RunNode } from "../src/types";

// A retried step counts once in "N/M steps", although Argo counts each attempt. No browser page is used.

const node = (id: string, type: string, phase: RunNode["phase"], children?: string[]): RunNode => ({ id, name: id, type, phase, children });

// The live run bar and the run page, for a run with every step already named on the canvas.
const both = (progress: string, nodes: RunNode[]) => [
  progressOf(progress, [], nodes, true),
  progressLabel(countRetriesOnce(progress, nodes), [], false),
];

const threeSteps = (second: RunNode["phase"]) => [
  node("a", "Pod", "SUCCEEDED", ["b"]),
  node("b", "Pod", "SUCCEEDED", ["c"]),
  node("c", "Retry", second, ["c(0)", "c(1)"]),
  node("c(0)", "Pod", "FAILED"),
  node("c(1)", "Pod", second),
];

test("a retried step counts once while it runs and when it succeeds", () => {
  expect(both("2/4", threeSteps("RUNNING"))).toEqual(["2/3 steps", "2/3 steps"]);
  expect(both("3/4", threeSteps("SUCCEEDED"))).toEqual(["3/3 steps", "3/3 steps"]);
});

test("a run without retries reads as before", () => {
  const notStarted = { id: "later", type: "step", position: { x: 0, y: 0 }, data: { typeId: "script", label: "later" } };
  expect(progressOf("1/2", [notStarted as never], [node("a", "Pod", "SUCCEEDED"), node("b", "Pod", "RUNNING")], true)).toBe("1/3 steps");
  const nodes = [
    node("a", "Pod", "SUCCEEDED", ["b", "c"]),
    node("b", "Skipped", "" as RunNode["phase"]),
    { ...node("c", "Skipped", "" as RunNode["phase"]), message: "omitted: depends condition not met" },
  ];
  expect(progressOf("1/1", [], nodes, false)).toBe("2/3 steps");
  expect(progressLabel(countRetriesOnce("1/2", nodes), [{}], false)).toBe("1/3 steps");
  expect(both("0/1", [node("r", "Retry", "RUNNING", ["r(0)"]), node("r(0)", "Pod", "RUNNING")])).toEqual(["0/1 steps", "0/1 steps"]);
  // An older connector sends no type or children.
  expect(both("1/3", [{ id: "a", name: "a", phase: "SUCCEEDED" }, { id: "b", name: "b", phase: "RUNNING" }])).toEqual(["1/3 steps", "1/3 steps"]);
  expect(countRetriesOnce(undefined, threeSteps("RUNNING"))).toBeUndefined();
  expect(countRetriesOnce("", threeSteps("RUNNING"))).toBe("");
  expect(countRetriesOnce("2/4", undefined)).toBe("2/4");
});

test("an exit handler or hook under a retried step is not taken for its last try", () => {
  const hooked = (...tries: RunNode[]) => [
    node("c", "Retry", "SUCCEEDED", [...tries.map((t) => t.id), "c.hooks.done", "c.onExit"]),
    ...tries,
    node("c.hooks.done", "Pod", "SUCCEEDED"),
    node("c.onExit", "Pod", "SUCCEEDED", ["next"]),
    node("next", "Pod", "RUNNING"),
  ];
  // The step, its hook, its exit handler and the step after them.
  expect(both("3/4", hooked(node("c(0)", "Pod", "SUCCEEDED")))).toEqual(["3/4 steps", "3/4 steps"]);
  expect(both("3/5", hooked(node("c(0)", "Pod", "FAILED"), node("c(1)", "Pod", "SUCCEEDED")))).toEqual(["3/4 steps", "3/4 steps"]);
});

test("a retried group drops its first attempt's inner steps, and keeps what follows the last", () => {
  const nodes = [
    node("g", "Retry", "SUCCEEDED", ["g(0)", "g(1)"]),
    node("g(0)", "DAG", "FAILED", ["x0"]),
    node("x0", "Pod", "SUCCEEDED", ["y0", "s0"]),
    node("y0", "Retry", "FAILED", ["y0(0)", "y0(1)"]),
    node("y0(0)", "Pod", "FAILED"),
    node("y0(1)", "Pod", "FAILED"),
    node("s0", "Skipped", "" as RunNode["phase"]),
    node("g(1)", "DAG", "SUCCEEDED", ["x1"]),
    node("x1", "Pod", "SUCCEEDED", ["y1"]),
    node("y1", "Pod", "SUCCEEDED", ["after"]),
    node("after", "Pod", "SUCCEEDED"),
  ];
  // Argo: x0 1/1, y0(0) and y0(1) 0/1 each, then x1, y1 and after.
  expect(both("4/6", nodes)).toEqual(["3/3 steps", "3/3 steps"]);
});
