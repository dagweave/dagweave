import { readFile } from "node:fs/promises";
import { test, expect } from "@playwright/test";
import { AUTHED_API_ORIGIN, apiFetch, call, freshEmail, openEditor, signIn, signUp } from "./authed";

// A token's read shows up in the audit log. The Reads filter can show only reads
// or hide them, and the export uses the same filter.
test("a token's read is in the audit log, and the Reads filter finds it", async ({
  page,
  context,
}) => {
  const email = freshEmail("reads");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { token } = await call<{ token: string }>(context.request, "post", "/api/tokens", {
    name: "ci poller",
    scopes: ["workflows:read"],
  });
  const read = await context.request.get(`${AUTHED_API_ORIGIN}/api/v1/workflows`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  expect(read.status()).toBe(200);

  await openEditor(page);
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Audit log", exact: true }).click();
  const log = page.getByRole("dialog", { name: "Audit log" });
  const readRow = log.locator(".audit-row", { hasText: "workflow.list" });
  const createRow = log.locator(".audit-row", { hasText: "apitoken.create" });

  await log.getByLabel("Reads").selectOption("only");
  await expect(readRow).toHaveCount(1);
  await expect(readRow).toContainText('via token "ci poller"');
  await expect(createRow).toHaveCount(0);

  await log.getByLabel("Reads").selectOption("hide");
  await expect(createRow).toHaveCount(1);
  await expect(readRow).toHaveCount(0);

  const exported = page.waitForRequest((r) => r.url().includes("format=csv"));
  await log.getByRole("button", { name: "Export CSV" }).click();
  expect(new URL((await exported).url()).searchParams.get("reads")).toBe("hide");
});

// A row must not be a dead end: it shows details, the IP and the full id, and the
// export covers more than the fifty rows on screen. A deleted workflow still
// names itself.
test("a row opens to its details, and the export is every row", async ({ page, context }) => {
  const email = freshEmail("rows");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { id } = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: "nightly etl",
    nodes: [],
    edges: [],
  });
  expect((await apiFetch(context.request, "delete", `/api/workflows/${id}`)).status()).toBe(204);
  for (let i = 0; i < 55; i++) {
    await call(context.request, "post", "/api/workflows", { name: `filler ${i}`, nodes: [], edges: [] });
  }

  await openEditor(page);
  await page.getByRole("button", { name: "Settings" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Audit log", exact: true }).click();
  const log = page.getByRole("dialog", { name: "Audit log" });
  await log.getByLabel("Action").selectOption("workflow.delete");
  const row = log.locator(".audit-row", { hasText: "workflow.delete" });
  await expect(row).toContainText("workflow nightly etl");
  await row.click();
  const detail = log.locator(".audit-detail");
  await expect(detail).toContainText(id);
  await expect(detail).toContainText("From IP");
  await expect(detail.getByRole("button", { name: "Open workflow" })).toHaveCount(0);

  await detail.getByRole("button", { name: "Every event about it" }).click();
  await log.getByLabel("Action").selectOption("");
  await expect(log.getByText("Only events about workflow nightly etl.")).toBeVisible();
  await expect(log.locator(".audit-row:not(.audit-head)")).toHaveCount(2);
  await log.getByRole("button", { name: "Show everything" }).click();

  await log.getByLabel("Action").selectOption("workflow.create");
  await expect(log.getByRole("button", { name: "Load more" })).toBeVisible();
  const download = page.waitForEvent("download");
  await log.getByRole("button", { name: "Export CSV" }).click();
  const csv = await readFile((await (await download).path())!, "utf8");
  const rows = csv.trim().split("\n").slice(1);
  expect(rows, "the export stopped at one page").toHaveLength(56);
});
