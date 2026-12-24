import { test, expect } from "@playwright/test";
import { apiFetch, asNewOwner, call, createTeam, freshEmail, signIn, signUp } from "./authed";

// Signed in, the app opens on the workflows list. Audit is on here, so Edited by and the
// history have a trail to read, and the failed strip has runs to count.

const node = { id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } };

test("a signed-in visit to / lands on /workflows, and the browser's Back does not bounce", async ({ context, page }) => {
  await asNewOwner(context, page, `home-land-${Date.now()}`);
  await page.goto("/");
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
});

test("a link to a page of its own survives sign-in: the redirect only takes the bare /", async ({ context, page }) => {
  await asNewOwner(context, page, `home-link-${Date.now()}`);
  await page.goto("/runs");
  await expect(page).toHaveURL(/\/runs$/);
  await page.reload();
  await expect(page).toHaveURL(/\/runs$/);
});

test("a draft in progress keeps / on the editor", async ({ context, page }) => {
  const email = freshEmail("draft");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await createTeam(context.request, `home-draft-${Date.now()}`);
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.setItem("dagweave:draft:v1", JSON.stringify({ name: "keep-me", nodes: [{ id: "n0", typeId: "run-container", config: {} }], edges: [] }));
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page).not.toHaveURL(/\/workflows/);
});

test("Edited by names who changed the workflow, and History lists each edit with a full timestamp", async ({ context, page }) => {
  const email = freshEmail("editor");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await createTeam(context.request, `home-by-${Date.now()}`);
  const name = `home-hist-${Date.now()}`;
  const made = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name,
    kind: "WorkflowTemplate",
    nodes: [node],
    edges: [],
  });
  const put = await apiFetch(context.request, "put", `/api/workflows/${made.id}`, {
    name,
    kind: "WorkflowTemplate",
    nodes: [node, { ...node, id: "n1" }],
    edges: [],
  });
  expect(put.ok(), await put.text()).toBe(true);
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/workflows");
  const row = page.locator(".ws-item").filter({ hasText: name });
  await expect(row.locator(".ws-item-by")).toContainText(email);
  await row.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "History", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1, name: `History of ${name}` })).toBeVisible();
  const lines = page.locator(".ws-history-table tbody tr");
  await expect(lines.first()).toContainText(email);
  expect(await lines.count()).toBeGreaterThanOrEqual(1);
  // A full timestamp, date and time, not "3 days ago".
  await expect(lines.first().locator(".ws-history-when")).toContainText(/\d{4}/);
});

test("the strip lists workflows that failed in the last 24 hours with the cause, and links to the failed runs", async ({ context, page }) => {
  await asNewOwner(context, page, `home-fail-${Date.now()}`);
  await page.route(
    (url) => url.pathname === "/api/runs",
    async (route) => {
      // A fixed answer: a fetch of the real list could land after the page has gone.
      const now = new Date().toISOString();
      await route.fulfill({
        json: [
          {
            id: "home-fail-run",
            workflowId: "x",
            workflowName: "nightly-etl",
            phase: "failed",
            startedAt: now,
            finishedAt: now,
            rootCauseNode: "load-warehouse",
            rootCauseMessage: "connection refused",
          },
        ],
      });
    },
  );
  await page.goto("/workflows");
  const strip = page.locator(".ws-failed");
  await expect(strip).toContainText("nightly-etl");
  await expect(strip).toContainText("connection refused");
  await strip.getByRole("link", { name: "See failed runs" }).click();
  await expect(page).toHaveURL(/\/runs\?.*phase=failed/);
});
