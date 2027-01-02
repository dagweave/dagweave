import { test, expect, type Page } from "@playwright/test";
import { intersects, nodeBoxes, settled } from "./support/canvas-draft";

// Adding, copying and keeping steps on the canvas.

// An id that isn't a generated one is the card's title.
const step = (id: string, y = 0) => ({ id, typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y } });
const after = (from: string, to: string) => ({
  id: `${from}-${to}`,
  kind: "control",
  from: { nodeId: from, port: "run-after" },
  to: { nodeId: to, port: "run-after" },
});

async function open(page: Page, nodes: unknown[], edges: unknown[] = []) {
  const res = await page.request.post("/api/workflows", {
    data: { name: `steps-${Date.now()}`, kind: "WorkflowTemplate", nodes, edges },
  });
  expect(res.ok(), await res.text()).toBe(true);
  const { id } = (await res.json()) as { id: string };
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(nodes.length);
  return id;
}

type Doc = {
  name: string;
  nodes: { config: unknown }[];
  edges: { from: { nodeId: string }; to: { nodeId: string } }[];
};
const stored = async (page: Page, id: string) => (await (await page.request.get(`/api/workflows/${id}`)).json()) as Doc;
const card = (page: Page, title: string) =>
  page.locator(".react-flow__node").filter({ has: page.getByText(title, { exact: true }) });

test("Duplicate step copies the settings and what the step runs after", async ({ page }) => {
  const id = await open(page, [step("extract"), step("load", 200)], [after("extract", "load")]);
  await card(page, "load").click();
  await page.getByRole("button", { name: "Duplicate step" }).click();
  await expect(card(page, "load copy")).toHaveClass(/\bselected\b/);
  await page.getByRole("button", { name: "Duplicate step" }).click();
  await expect(card(page, "load copy copy")).toBeVisible();
  await card(page, "load").click();
  await page.getByRole("button", { name: "Duplicate step" }).click();
  await expect(card(page, "load copy 2")).toBeVisible();

  await expect.poll(async () => (await stored(page, id)).nodes.length).toBe(5);
  const doc = await stored(page, id);
  expect(doc.nodes.every((n) => (n.config as { image: string }).image === "alpine:3.20")).toBe(true);
  expect(doc.edges.length).toBe(4);
  expect(doc.edges.every((e) => e.from.nodeId === "extract")).toBe(true);

  // No copy covers another card.
  await settled(page);
  const boxes = await nodeBoxes(page);
  for (const [i, a] of boxes.entries())
    for (const b of boxes.slice(i + 1)) expect(intersects(a, b), JSON.stringify({ a, b })).toBe(false);
});

test("a step added under a tall card lands clear of it", async ({ page }) => {
  await open(page, [step("tall")]);
  const tall = card(page, "tall");
  // Stands in for a card with many ports: what matters is the height the canvas measured.
  await page.addStyleTag({ content: ".wf-node { min-height: 230px; }" });
  await page.waitForTimeout(200);
  await tall.hover();
  await tall.locator(".wf-node-add").click();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.getByRole("textbox", { name: "Step name" }).fill("next");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(card(page, "next")).toBeVisible();
  await settled(page);
  const [a, b] = [await tall.boundingBox(), await card(page, "next").boundingBox()];
  expect(b!.y).toBeGreaterThan(a!.y + a!.height);
});

test("a copy of a tall card lands clear of a card that starts lower down", async ({ page }) => {
  await open(page, [step("tall"), { ...step("beside"), position: { x: 300, y: 200 } }]);
  await page.addStyleTag({ content: ".wf-node { min-height: 230px; }" });
  await page.waitForTimeout(200);
  await card(page, "tall").click();
  await page.getByRole("button", { name: "Duplicate step" }).click();
  await expect(card(page, "tall copy")).toBeVisible();
  await settled(page);
  const [a, b] = [await card(page, "beside").boundingBox(), await card(page, "tall copy").boundingBox()];
  expect(intersects(a!, b!), JSON.stringify({ a, b })).toBe(false);
});

test("the last step shows its add button without being selected, and one with a step after it does not", async ({ page }) => {
  await open(page, [step("extract"), step("load", 200)], [after("extract", "load")]);
  await page.mouse.move(0, 0);
  await expect(page.locator(".react-flow__node.selected")).toHaveCount(0);
  const last = card(page, "load").getByRole("button", { name: "Add step after load" });
  await expect(last).toBeVisible();
  await expect(card(page, "extract").locator(".wf-node-add")).toBeHidden();
});

test("an edit is kept when the page is reloaded straight after it", async ({ page }) => {
  const id = await open(page, [step("extract")]);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await page.locator(".name-input").fill("renamed just now");
  await page.reload();
  await expect(page.locator(".name-input")).toHaveValue("renamed just now");
  await expect.poll(async () => (await stored(page, id)).name).toBe("renamed just now");
});

test("a first step is kept and saved when the page is reloaded straight after it", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("busybox:1.36");
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await page.reload();
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await expect(page).toHaveURL(/\/workflows\/[^/]+$/);
});

test("the editor's menu shares a saved workflow, and says why an unsaved one can't be", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  const menu = page.getByRole("menu");
  const share = menu.getByRole("menuitem", { name: "Share", exact: true });
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(share).toBeDisabled();
  await expect(menu).toContainText("so it has no runs and can't be shared yet.");

  await open(page, [step("extract")]);
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await share.click();
  await expect(page.getByRole("heading", { name: /^Share · steps-/ })).toBeVisible();
});

const script = (id: string, y = 0, config: Record<string, unknown> = {}) => ({
  id,
  typeId: "run-script",
  config: { language: "sh", source: "ls", ...config },
  position: { x: 0, y },
});

// Adds a Script step with the card's + button, as a user does.
async function addScript(page: Page, from: string, name: string, param?: string) {
  await card(page, from).click();
  await card(page, from).locator(".wf-node-add").click();
  await page.locator(".node-picker-name").filter({ hasText: /^Script$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.getByRole("textbox", { name: "Step name" }).fill(name);
  await dialog.locator("#root_source").fill("ls");
  if (param) {
    await dialog.locator("#root_params .rjsf-array-item-add").click();
    await dialog.locator("#root_params_0").fill(param);
  }
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(card(page, name)).toBeVisible();
}

test("an input declared while adding a step is on its card straight away", async ({ page }) => {
  await open(page, [script("first")]);
  await addScript(page, "first", "second", "msg");
  await expect(card(page, "second").locator(".wf-port-label").getByText("msg", { exact: true })).toBeVisible();
});

test("adding an input to a step puts the cursor in its box", async ({ page }) => {
  await open(page, [script("first")]);
  await card(page, "first").click();
  await card(page, "first").locator(".wf-node-add").click();
  await page.locator(".node-picker-name").filter({ hasText: /^Script$/ }).click();
  await page.locator(".node-config #root_params .rjsf-array-item-add").click();
  await expect(page.locator(".node-config #root_params_0")).toBeFocused();
});

const kinds = async (page: Page, id: string) => (await stored(page, id)).edges.map((e) => (e as { kind?: string }).kind).sort();

test("+ after a script with no files only orders the steps", async ({ page }) => {
  const id = await open(page, [script("first")]);
  await addScript(page, "first", "second");
  await expect.poll(async () => (await stored(page, id)).nodes.length).toBe(2);
  expect(await kinds(page, id)).toEqual(["control"]);
  expect((await stored(page, id)).nodes.find((n) => n.id !== "first")).toMatchObject({ config: { noFiles: true } });

  // Editing the added step's settings keeps the flag.
  await card(page, "second").click();
  await page.locator("#sec-config .cm-content").fill("pwd");
  await expect
    .poll(async () => (await stored(page, id)).nodes.find((n) => n.id !== "first"))
    .toMatchObject({ config: { source: "pwd", noFiles: true } });
  // The flag is no setting, so the form does not refuse it.
  await expect(page.locator("#sec-config")).not.toContainText("isn't a setting");
});

test("+ still hands files on from a checkout, through one script to the next", async ({ page }) => {
  const checkout = { id: "checkout", typeId: "git-checkout", config: { url: "https://example.com/r.git" }, position: { x: 0, y: 0 } };
  const id = await open(page, [checkout]);
  await addScript(page, "checkout", "build");
  await addScript(page, "build", "publish");
  await expect.poll(async () => (await stored(page, id)).nodes.length).toBe(3);
  expect(await kinds(page, id)).toEqual(["control", "control", "data", "data"]);
});

test("a Container step added with + passes no files until an edge says so", async ({ page }) => {
  const id = await open(page, [script("first")]);
  await card(page, "first").click();
  await card(page, "first").locator(".wf-node-add").click();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect
    .poll(async () => (await stored(page, id)).nodes.find((n) => n.id !== "first"))
    .toMatchObject({ typeId: "run-container", config: { noFiles: true } });
});
