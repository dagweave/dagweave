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
