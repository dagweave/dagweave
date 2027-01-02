import { readFile } from "node:fs/promises";
import { test, expect, type Page } from "@playwright/test";

// What the editor shows as Saved is what a reload reads back.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function addContainer(page: Page, stepName: string) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.getByRole("textbox", { name: "Step name" }).fill(stepName);
  await dialog.locator("#root_image").fill("busybox:1.36");
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(page.locator(".wf-node")).toHaveCount(1);
}

async function savedId(page: Page) {
  await expect(page).toHaveURL(/\/workflows\/[^/]+$/);
  return new URL(page.url()).pathname.split("/").pop()!;
}

async function stored(page: Page, id: string) {
  return (await (await page.request.get(`/api/workflows/${id}`)).json()) as { nodes: { label?: string }[] };
}

test("the step name typed when adding it survives a reload", async ({ page }) => {
  await openBlank(page);
  await addContainer(page, "extract");
  const id = await savedId(page);
  await expect.poll(async () => (await stored(page, id)).nodes[0]?.label).toBe("extract");
  await page.reload();
  await expect(page.locator(".wf-node")).toContainText("extract");
});

test("removing the last step of a saved workflow is saved", async ({ page }) => {
  await openBlank(page);
  await addContainer(page, "extract");
  const id = await savedId(page);
  await page.locator(".wf-node").click();
  await page.keyboard.press("Delete");
  await expect(page.locator(".wf-node")).toHaveCount(0);
  await expect.poll(async () => (await stored(page, id)).nodes.length).toBe(0);
  await page.reload();
  await expect(page.locator(".canvas-empty")).toBeVisible();
  await expect(page.locator(".wf-node")).toHaveCount(0);
});

test("undoing the only step of a saved workflow is saved", async ({ page }) => {
  await openBlank(page);
  await addContainer(page, "extract");
  const id = await savedId(page);
  await page.locator(".react-flow__pane").click({ position: { x: 20, y: 20 } });
  await page.keyboard.press("Control+z");
  await expect(page.locator(".wf-node")).toHaveCount(0);
  await expect.poll(async () => (await stored(page, id)).nodes.length).toBe(0);
});

// Only a person removing steps may empty a stored workflow.
test("opening a slow workflow never saves an empty document", async ({ page }) => {
  const res = await page.request.post("/api/workflows", {
    data: { name: "slow", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await res.json()) as { id: string };
  const puts: string[] = [];
  page.on("request", (r) => r.method() === "PUT" && puts.push(r.url()));
  await page.route(`**/api/workflows/${id}`, async (route) => {
    await new Promise((done) => setTimeout(done, 2000));
    await route.continue();
  });
  await openBlank(page);
  await addContainer(page, "extract");
  await savedId(page);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue("slow");
  await page.waitForTimeout(2000);
  expect(puts.filter((u) => u.includes(id))).toEqual([]);
  expect((await stored(page, id)).nodes).toHaveLength(1);
});

test("New while the first save is in flight leaves that workflow its steps", async ({ page }) => {
  let release = () => {};
  const held = new Promise<void>((done) => (release = done));
  let id = "";
  await page.route("**/api/workflows", async (route) => {
    if (route.request().method() !== "POST") return route.continue();
    const response = await route.fetch();
    id = ((await response.json()) as { id: string }).id;
    await held;
    await route.fulfill({ response });
  });
  const puts: string[] = [];
  page.on("request", (r) => r.method() === "PUT" && puts.push(r.url()));
  await openBlank(page);
  await addContainer(page, "extract");
  await expect.poll(() => id).not.toBe("");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("menuitem", { name: "Blank workflow" }).click();
  await page.getByRole("button", { name: "Start new", exact: true }).click();
  await expect(page.locator(".wf-node")).toHaveCount(0);
  release();
  await page.waitForTimeout(2500);
  expect(puts).toEqual([]);
  expect((await stored(page, id)).nodes).toHaveLength(1);
});

test("an edit the server has not taken survives a reload, and is saved", async ({ page }) => {
  await openBlank(page);
  await addContainer(page, "extract");
  const id = await savedId(page);
  await expect.poll(async () => (await stored(page, id)).nodes[0]?.label).toBe("extract");
  await page.route(`**/api/workflows/${id}`, (route) =>
    route.request().method() === "PUT" ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fallback(),
  );
  await page.locator(".name-input").fill("renamed while down");
  await expect.poll(() => page.evaluate(() => localStorage.getItem("dagweave:draft:unsaved:v1"))).toBe("1");
  await page.reload();
  await expect(page.locator(".name-input")).toHaveValue("renamed while down");
  // A second reload before any save has landed keeps it too.
  await page.waitForTimeout(1000);
  await page.reload();
  await expect(page.locator(".name-input")).toHaveValue("renamed while down");
  await page.unroute(`**/api/workflows/${id}`);
  await page.reload();
  await expect
    .poll(async () => ((await (await page.request.get(`/api/workflows/${id}`)).json()) as { name: string }).name)
    .toBe("renamed while down");
});

for (const answer of [200, 409]) {
  test(`a save answering ${answer} after New says nothing about the new canvas`, async ({ page }) => {
    await openBlank(page);
    await addContainer(page, "extract");
    const id = await savedId(page);
    await expect.poll(async () => (await stored(page, id)).nodes[0]?.label).toBe("extract");
    let release = () => {};
    const held = new Promise<void>((done) => (release = done));
    let asked = false;
    await page.route(`**/api/workflows/${id}`, async (route) => {
      if (route.request().method() !== "PUT") return route.fallback();
      asked = true;
      await held;
      if (answer === 200) return route.continue();
      await route.fulfill({ status: 409, json: { error: "changed elsewhere" } });
    });
    await page.locator(".name-input").fill("slow to save");
    await expect.poll(() => asked).toBe(true);
    await page.getByRole("button", { name: "New workflow" }).click();
    await page.getByRole("menuitem", { name: "Blank workflow" }).click();
    await page.getByRole("button", { name: "Start new", exact: true }).click();
    await expect(page.locator(".wf-node")).toHaveCount(0);
    const answered = page.waitForResponse((r) => r.request().method() === "PUT");
    release();
    await answered;
    await page.waitForTimeout(500);
    await expect(page.locator(".app")).not.toContainText(/Saved|changed somewhere else|Save failed/);
    // The new canvas's first save is its own.
    await addContainer(page, "load");
    await expect(page).toHaveURL(/\/workflows\/[^/]+$/);
    expect(await savedId(page)).not.toBe(id);
  });
}

test("Back to another workflow asks before dropping an unsaved edit", async ({ page }) => {
  const other = await page.request.post("/api/workflows", {
    data: { name: "the-other", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const first = ((await other.json()) as { id: string }).id;
  const second = await page.request.post("/api/workflows", {
    data: { name: "the-edited", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const id = ((await second.json()) as { id: string }).id;
  await openBlank(page);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue("the-edited");
  await page.route(`**/api/workflows/${id}`, (route) =>
    route.request().method() === "PUT" ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fallback(),
  );
  await page.locator(".name-input").fill("not yet saved");
  const ask = page.getByRole("alertdialog", { name: "Leave without saving?" });
  const back = () => page.evaluate((to) => {
    window.history.pushState(null, "", to);
    window.dispatchEvent(new PopStateEvent("popstate"));
  }, `/workflows/${first}`);
  await back();
  await ask.getByRole("button", { name: "Cancel" }).click();
  await expect(page).toHaveURL(new RegExp(`/workflows/${id}$`));
  await expect(page.locator(".name-input")).toHaveValue("not yet saved");
  await back();
  await ask.getByRole("button", { name: "Leave" }).click();
  await expect(page.locator(".name-input")).toHaveValue("the-other");
  await expect(page).toHaveURL(new RegExp(`/workflows/${first}$`));
});

test("Download to run saves a Workflow, and waits for unapplied YAML edits", async ({ page }) => {
  await openBlank(page);
  await addContainer(page, "extract");
  await page.getByRole("button", { name: "YAML", exact: true }).click();
  const drawer = page.getByRole("dialog", { name: "Workflow YAML" });
  await expect(drawer).toContainText("This is a WorkflowTemplate, which dagweave run can't run.");
  const download = page.waitForEvent("download");
  await drawer.getByRole("button", { name: "Download to run" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toMatch(/-run\.yaml$/);
  expect(await readFile(await file.path(), "utf8")).toMatch(/^kind: Workflow$/m);
  await expect(drawer).toContainText(`Run it with: dagweave run ${file.suggestedFilename()}`);

  await drawer.getByRole("button", { name: "Open full editor" }).click();
  const code = page.locator(".modal.code");
  const run = code.getByRole("button", { name: "Download to run" });
  await expect(run).not.toHaveAttribute("aria-disabled", "true");
  await code.locator(".cm-content").click();
  await page.keyboard.press("Control+a");
  await page.keyboard.insertText("a: b\nc: d: e\n");
  await expect(run).toHaveAttribute("aria-disabled", "true");
  await expect(code).toContainText("Apply your changes first.");
});
