import { test, expect, type Page } from "@playwright/test";

// Opening a workflow is not an edit, so it must not write it. An agent saving over
// the API quotes the version it read, and a write from a canvas it never saw
// would make its saves stale.

async function createOverApi(page: Page, name: string) {
  // No params key and no workflowId, the way an API caller writes it.
  const doc = {
    name,
    nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }],
    edges: [],
  };
  const res = await page.request.post("/api/workflows", { data: doc });
  expect(res.ok()).toBe(true);
  const { id } = (await res.json()) as { id: string };
  return { id, doc };
}

async function openInCanvas(page: Page, name: string) {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
}

test("opening a workflow written over the API does not save it", async ({ page }) => {
  const name = `api-made-${Date.now()}`;
  const { id } = await createOverApi(page, name);
  const before = await (await page.request.get(`/api/workflows/${id}`)).text();

  const puts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "PUT" && r.url().includes(`/api/workflows/${id}`)) puts.push(r.url());
  });
  await openInCanvas(page, name);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  // The autosave waits a second after the canvas settles.
  await page.waitForTimeout(3000);

  expect(puts).toEqual([]);
  expect(await (await page.request.get(`/api/workflows/${id}`)).text()).toBe(before);
});

test("an edit on top of a change made over the API asks before writing over it", async ({ page }) => {
  const name = `api-changed-${Date.now()}`;
  const { id, doc } = await createOverApi(page, name);
  await openInCanvas(page, name);

  const changed = await page.request.put(`/api/workflows/${id}`, {
    data: { ...doc, name: "changed over the api" },
  });
  expect(changed.ok()).toBe(true);

  await page.locator(".name-input").fill("changed in the canvas");
  const conflict = page.getByTestId("save-conflict");
  await expect(conflict).toContainText("This workflow changed somewhere else");

  const stored = (await (await page.request.get(`/api/workflows/${id}`)).json()) as { name: string };
  expect(stored.name).toBe("changed over the api");

  await conflict.getByRole("button", { name: "Reload" }).click();
  await expect(page.locator(".name-input")).toHaveValue("changed over the api");
  await expect(conflict).toHaveCount(0);
});
