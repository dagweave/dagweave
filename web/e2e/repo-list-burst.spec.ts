// GET /api/git/repos is a fan-out over every GitHub account the team has
// connected, and four screens ask for it. The first two arrange the case where
// more than one of them asks while a load is still running, which is the only
// case a shared in-flight promise can help with: at a person's pace
// against a healthy account the three modal opens do not overlap at all and
// still cost three loads. The last two are the case that answers before the next
// ask. The list is answered from page.route, so none of this depends on the e2e
// server's auth.
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

const REPO = { owner: "acme", name: "widget", fullName: "acme/widget", defaultBranch: "main" };

type Loads = { asked: number };

// Hold the fan-out open until the journey is over, so machine speed cannot end
// it early, and count at the request and not in the route handler, which
// Playwright will not even enter while an earlier one is still being held.
async function holdRepoLoad(page: Page, loads: Loads): Promise<() => void> {
  let answer = () => {};
  const held = new Promise<void>((resolve) => {
    answer = () => resolve();
  });
  page.on("request", (r) => {
    if (r.method() === "GET" && r.url().includes("/api/git/repos")) loads.asked++;
  });
  await page.route("**/api/git/repos", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await held;
    await route.fulfill({ json: { repos: [REPO], unreachable: [] } });
  });
  await page.route("**/api/git/status", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: { configured: true } })
      : route.fallback(),
  );
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({
          json: [
            {
              id: "conn-a",
              name: "prod-cluster",
              status: "online",
              servedInstances: [
                { argoInstanceId: "default", namespace: "argo", healthy: true },
              ],
            },
          ],
        })
      : route.fallback(),
  );
  return answer;
}

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${label}$`) });
}

// A canvas with something on it, which is what enables the Publish action.
async function addRunContainer(page: Page) {
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a trigger" })
    .click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Manually").click();
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill("alpine:3.20");
  await dialog.getByRole("button", { name: "Add step" }).click();
}

async function closeModal(page: Page) {
  await page.locator(".modal").getByRole("button", { name: "Close" }).first().click();
  await expect(page.locator(".modal")).toHaveCount(0);
}

async function closeTriggerForm(page: Page) {
  await page.locator(".trig-side").getByRole("button", { name: "Close" }).click();
  await expect(page.locator(".trig-side")).toHaveCount(0);
}

async function openTriggerForm(page: Page) {
  await openHeaderItem(page, "Triggers");
  const modal = page.locator(".trig-panel");
  await expect(modal.getByRole("heading", { name: "Triggers" })).toBeVisible();
  await modal.getByRole("button", { name: "New trigger" }).click();
  return modal;
}

// Nobody clicks this fast, but a fan-out slower than a person's own pace does not care.
test("Import, Publish and Triggers opened over one running load share it", async ({
  page,
}) => {
  const loads: Loads = { asked: 0 };
  const answer = await holdRepoLoad(page, loads);
  await openBlank(page);
  await addRunContainer(page);
  await page.locator(".name-input").fill(`burst-${Date.now()}`);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  await expect(page.locator(".modal")).toBeVisible();
  await expect.poll(() => loads.asked).toBeGreaterThan(0);
  await closeModal(page);

  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Push to Git", exact: true })
    .click();
  await expect(
    page.locator(".modal").getByRole("heading", { name: "Push to Git" }),
  ).toBeVisible();
  await closeModal(page);

  const modal = await openTriggerForm(page);
  await modal.getByLabel("Type").selectOption("github");

  // The third screen is filled by the load the first one started, not by its own.
  answer();
  await expect(modal.getByRole("option", { name: REPO.fullName })).toBeAttached();
  expect(
    loads.asked,
    "three screens mounted inside one running fan-out and asked GitHub for the same repositories that many times over",
  ).toBe(1);
});

// The empty list the effect guards on cannot fill until the first load answers.
test("the trigger type switched back before the first load answers", async ({
  page,
}) => {
  const loads: Loads = { asked: 0 };
  const answer = await holdRepoLoad(page, loads);
  await openBlank(page);

  const modal = await openTriggerForm(page);
  const type = modal.getByLabel("Type");
  await type.selectOption("github");
  await type.selectOption("webhook");
  await type.selectOption("github");

  answer();
  await expect(modal.getByRole("option", { name: REPO.fullName })).toBeAttached();
  expect(
    loads.asked,
    "switching back to GitHub push while the first load was still in flight paid the fan-out twice",
  ).toBe(1);
});

// Answer at once instead of holding, for the two shapes that leave the list empty.
async function answerRepoLoad(
  page: Page,
  loads: Loads,
  answer: { json: unknown } | { status: number; body: string },
) {
  page.on("request", (r) => {
    if (r.method() === "GET" && r.url().includes("/api/git/repos")) loads.asked++;
  });
  await page.route("**/api/git/repos", (route) =>
    route.request().method() === "GET" ? route.fulfill(answer) : route.fallback(),
  );
  await page.route("**/api/git/status", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: { configured: true } })
      : route.fallback(),
  );
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({
          json: [
            {
              id: "conn-a",
              name: "prod-cluster",
              status: "online",
              servedInstances: [
                { argoInstanceId: "default", namespace: "argo", healthy: true },
              ],
            },
          ],
        })
      : route.fallback(),
  );
}

// An empty list is the truth about this team, and asking again cannot make it fuller.
test("the type switched back after the list answered with no repositories", async ({
  page,
}) => {
  const loads: Loads = { asked: 0 };
  await answerRepoLoad(page, loads, {
    json: { repos: [], unreachable: [{ account: "acme", reason: "uninstalled" }] },
  });
  await openBlank(page);

  const modal = await openTriggerForm(page);
  const type = modal.getByLabel("Type");
  await type.selectOption("github");
  // The notice is the answer arriving; without it the switches below race the load.
  await expect(modal.locator(".modal-error")).toContainText("no longer installed");

  await type.selectOption("webhook");
  await type.selectOption("github");
  await type.selectOption("webhook");
  await type.selectOption("github");

  expect(
    loads.asked,
    "an empty list left the guard false, so every switch back to GitHub push asked GitHub for it again",
  ).toBe(1);
});

// The notice already says to try in a minute, and reopening the form is that retry.
test("the type switched back after the list failed to load", async ({ page }) => {
  const loads: Loads = { asked: 0 };
  await answerRepoLoad(page, loads, { status: 500, body: "github is having a day" });
  await openBlank(page);

  const modal = await openTriggerForm(page);
  const type = modal.getByLabel("Type");
  await type.selectOption("github");
  await expect(modal.locator(".modal-error")).toContainText("The problem is on our side");

  await type.selectOption("webhook");
  await type.selectOption("github");
  await type.selectOption("webhook");
  await type.selectOption("github");

  expect(
    loads.asked,
    "a failed load left the guard false, so every switch back to GitHub push paid the whole fan-out again",
  ).toBe(1);
});

// What does clear it, and the whole of what does.
test("closing and reopening the new-trigger panel asks again", async ({ page }) => {
  const loads: Loads = { asked: 0 };
  await answerRepoLoad(page, loads, {
    json: { repos: [], unreachable: [{ account: "acme", reason: "uninstalled" }] },
  });
  await openBlank(page);

  const first = await openTriggerForm(page);
  await first.getByLabel("Type").selectOption("github");
  await expect(first.locator(".modal-error")).toContainText("no longer installed");
  await closeTriggerForm(page);

  const second = await openTriggerForm(page);
  await second.getByLabel("Type").selectOption("github");
  await expect(second.locator(".modal-error")).toContainText("no longer installed");
  expect(
    loads.asked,
    "a reopened form kept the answer from last time, so a repository granted in between is missing from it",
  ).toBe(2);
});
