import { test, expect, type Page } from "@playwright/test";
import {
  emptyHistory,
  graphKey,
  record,
  redo,
  resetTo,
  restoreDeleted,
  undo,
  undoKey,
  type GraphSnapshot,
} from "../src/undoHistory";
import type { RFEdge, RFNode } from "../src/graph";

const node = (id: string, x = 0, extra: Partial<RFNode> = {}): RFNode => ({
  id,
  type: "workflow",
  position: { x, y: 0 },
  data: { typeId: "container", label: id, ports: { inputs: [], outputs: [] }, config: {} },
  ...extra,
});
const edge = (source: string, target: string): RFEdge => ({
  id: `${source}-${target}`,
  source,
  target,
});
const snap = (nodes: RFNode[], edges: RFEdge[] = []): GraphSnapshot => ({ nodes, edges });

test.describe("undo history", () => {
  test("undo walks back through edits and redo walks forward", () => {
    let h = resetTo(snap([]));
    h = record(h, snap([node("a")]));
    h = record(h, snap([node("a"), node("b")]));
    const u1 = undo(h)!;
    expect(u1.present!.nodes.map((n) => n.id)).toEqual(["a"]);
    const u2 = undo(u1)!;
    expect(u2.present!.nodes).toEqual([]);
    expect(undo(u2)).toBeNull();
    const r1 = redo(u2)!;
    expect(r1.present!.nodes.map((n) => n.id)).toEqual(["a"]);
    const r2 = redo(r1)!;
    expect(r2.present!.nodes.map((n) => n.id)).toEqual(["a", "b"]);
    expect(redo(r2)).toBeNull();
  });

  test("a new edit after an undo drops the redo stack", () => {
    let h = resetTo(snap([node("a")]));
    h = record(h, snap([node("a", 50)]));
    h = undo(h)!;
    h = record(h, snap([node("a"), node("c")]));
    expect(redo(h)).toBeNull();
    expect(undo(h)!.present!.nodes.map((n) => n.id)).toEqual(["a"]);
  });

  test("selection, size and drag state make no entry", () => {
    let h = resetTo(snap([node("a")], [edge("a", "a")]));
    h = record(
      h,
      snap(
        [node("a", 0, { selected: true, measured: { width: 200, height: 80 }, dragging: false })],
        [{ ...edge("a", "a"), selected: true }],
      ),
    );
    expect(h.past).toHaveLength(0);
    expect(graphKey(snap([node("a")]))).toBe(graphKey(snap([node("a", 0, { selected: true })])));
  });

  test("moves, wiring and config changes each make an entry", () => {
    let h = resetTo(snap([node("a"), node("b")]));
    h = record(h, snap([node("a", 40), node("b")]));
    h = record(h, snap([node("a", 40), node("b")], [edge("a", "b")]));
    const configured = node("a", 40);
    configured.data = { ...configured.data, config: { image: "alpine" } };
    h = record(h, snap([configured, node("b")], [edge("a", "b")]));
    expect(h.past).toHaveLength(3);
  });

  test("the history is bounded", () => {
    let h = emptyHistory();
    for (let i = 0; i < 20; i++) h = record(h, snap([node("a", i)]), 5);
    expect(h.past).toHaveLength(5);
    expect(h.past[0].nodes[0].position.x).toBe(14);
  });

  test("restoring a delete puts the step and its wires back and keeps later edits", () => {
    const a = node("a");
    const b = node("b");
    const later = node("c");
    const g = restoreDeleted([a, later], [], [b], [edge("a", "b"), edge("b", "gone")]);
    expect(g.nodes.map((n) => n.id)).toEqual(["a", "c", "b"]);
    expect(g.edges.map((e) => e.id)).toEqual(["a-b"]);
    // A second restore is a no-op, so a keyboard undo and the toast can't double it.
    const again = restoreDeleted(g.nodes, g.edges, [b], [edge("a", "b")]);
    expect(again.nodes).toHaveLength(3);
    expect(again.edges).toHaveLength(1);
  });

  test("the undo and redo shortcuts", () => {
    const k = (key: string, mods: { ctrl?: boolean; meta?: boolean; shift?: boolean; alt?: boolean } = {}) =>
      undoKey({
        key,
        ctrlKey: !!mods.ctrl,
        metaKey: !!mods.meta,
        shiftKey: !!mods.shift,
        altKey: !!mods.alt,
      });
    expect(k("z", { ctrl: true })).toBe("undo");
    expect(k("z", { meta: true })).toBe("undo");
    expect(k("Z", { ctrl: true, shift: true })).toBe("redo");
    expect(k("z", { meta: true, shift: true })).toBe("redo");
    expect(k("y", { ctrl: true })).toBe("redo");
    expect(k("z")).toBeNull();
    expect(k("z", { ctrl: true, alt: true })).toBeNull();
  });
});

async function openWithTwoSteps(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  const yaml = await page.evaluate(async () => {
    const res = await fetch("/api/examples");
    const list = (await res.json()) as { name: string; yaml: string }[];
    return list.find((e) => e.name.toLowerCase().includes("dag"))?.yaml ?? null;
  });
  if (!yaml) throw new Error("no DAG example");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(yaml);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
}

const cards = (page: Page) => page.locator(".canvas-wrap .react-flow__node");

test("a deleted step comes back from the toast, and from Ctrl+Z", async ({ page }) => {
  await openWithTwoSteps(page);
  const before = await cards(page).count();
  expect(before).toBeGreaterThan(1);

  await cards(page).first().click();
  await page.keyboard.press("Delete");
  await expect(cards(page)).toHaveCount(before - 1);
  const toast = page.locator(".undo-toast");
  await expect(toast).toContainText("Deleted");
  await toast.getByRole("button", { name: "Undo" }).click();
  await expect(cards(page)).toHaveCount(before);
  await expect(toast).toHaveCount(0);

  await cards(page).first().click();
  await page.keyboard.press("Delete");
  await expect(cards(page)).toHaveCount(before - 1);
  await page.keyboard.press("Control+z");
  await expect(cards(page)).toHaveCount(before);
  await page.keyboard.press("Control+Shift+z");
  await expect(cards(page)).toHaveCount(before - 1);
  await page.keyboard.press("Control+y");
  await expect(cards(page)).toHaveCount(before - 1);
  await page.keyboard.press("Control+z");
  await expect(cards(page)).toHaveCount(before);
});

test("Ctrl+Z in a text field is the field's, not the canvas's", async ({ page }) => {
  await openWithTwoSteps(page);
  const before = await cards(page).count();
  await cards(page).first().click();
  await page.keyboard.press("Delete");
  await expect(cards(page)).toHaveCount(before - 1);
  await page.locator(".name-input").click();
  await page.keyboard.press("Control+z");
  // Give a stray canvas undo the frames it would need to land.
  await page.waitForTimeout(500);
  await expect(cards(page)).toHaveCount(before - 1);
});

test("the full editor opens editable, and Discard my YAML edits puts the canvas back", async ({
  page,
}) => {
  await openWithTwoSteps(page);
  const before = await cards(page).count();
  await page.getByRole("button", { name: "More actions" }).click();
  await page.getByRole("menuitem", { name: "Get YAML", exact: true }).click();
  await page.locator(".yaml-drawer-editor").click();
  const code = page.locator(".modal.code");
  await expect(code.getByRole("button", { name: "Single file (editable)" })).toHaveClass(/active/);

  await code.locator(".cm-content").click();
  await page.keyboard.press("Control+a");
  await page.keyboard.insertText(
    [
      "apiVersion: argoproj.io/v1alpha1",
      "kind: WorkflowTemplate",
      "metadata:",
      "  name: replaced",
      "spec:",
      "  entrypoint: main",
      "  templates:",
      "    - name: main",
      "      container:",
      "        image: alpine",
      "",
    ].join("\n"),
  );
  await expect(cards(page)).toHaveCount(1);
  await code.getByRole("button", { name: "Discard my YAML edits" }).click();
  await expect(cards(page)).toHaveCount(before);
});
