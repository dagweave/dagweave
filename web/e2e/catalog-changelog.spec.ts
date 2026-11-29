import { test, expect } from "@playwright/test";

test("a catalog step's Info tab shows its release notes", async ({ page }) => {
  const items = (await (await page.request.get("/api/catalog")).json()) as { typeId: string; version: string }[];
  const curl = items.find((i) => i.typeId === "http-request-curl");
  expect(curl, "http-request-curl missing from /api/catalog").toBeTruthy();
  const name = `changelog-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: {
      name,
      nodes: [
        {
          id: "fetch",
          typeId: "catalog-ref",
          config: { itemId: "http-request-curl", semver: curl!.version, params: { url: "https://example.com" } },
        },
      ],
      edges: [],
    },
  });
  expect(res.ok()).toBe(true);

  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();

  await page.locator(".wf-node").click();
  await page.locator("aside .tabs").getByRole("button", { name: "Info" }).click();
  await expect(page.locator(".node-info-sub")).toHaveText("Changelog");
  await expect(page.locator(".changelog .changelog-h").first()).toContainText(curl!.version);
});
