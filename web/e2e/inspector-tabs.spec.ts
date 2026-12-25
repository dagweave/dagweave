import { test, expect, type Page } from "@playwright/test";

// The inspector opens on Step when something is selected and on Workflow when nothing is.
// Settings most people never touch sit under a collapsed Advanced.

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

async function openSaved(page: Page) {
  const res = await page.request.post("/api/workflows", {
    data: {
      name: `insp-${Date.now()}`,
      nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }],
      edges: [],
    },
  });
  const { id } = (await res.json()) as { id: string };
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(1);
}

const head = (page: Page, title: RegExp) =>
  page
    .locator("aside.inspector .insp-section-head")
    .filter({ has: page.locator(".insp-section-title", { hasText: title }) });

test("the tabs are Step and Workflow, and Step is first once a step is selected", async ({ page }) => {
  await openSaved(page);
  const tabs = page.locator("aside.inspector .insp-head .tabs button");
  await expect(tabs).toHaveText(["Step", "Workflow"]);
  await expect(page.locator("aside.inspector .insp-head .tabs button.active")).toHaveText("Workflow");

  await page.locator(".wf-node").first().click();
  await expect(page.locator("aside.inspector .insp-head .tabs button.active")).toHaveText("Step");
  await page.locator(".react-flow__pane").click({ position: { x: 12, y: 12 } });
  await expect(page.locator("aside.inspector .insp-head .tabs button.active")).toHaveText("Workflow");
});

test("the Workflow tab keeps Parameters up front and Advanced collapsed", async ({ page }) => {
  await openSaved(page);
  const advanced = head(page, /^Advanced$/);
  await expect(advanced).toHaveAttribute("aria-expanded", "false");
  const sections = page.locator("aside.inspector .insp-section-title");
  await expect(sections.first()).toHaveText(/^Parameters$/);
  await advanced.click();
  await expect(advanced).toHaveAttribute("aria-expanded", "true");
});

test("a step's Inputs and outputs, Retries and the rest start collapsed", async ({ page }) => {
  await openSaved(page);
  await page.locator(".wf-node").first().click();
  await expect(head(page, /^YAML$/)).toHaveAttribute("aria-expanded", "false");
  await expect(head(page, /^About this step$/)).toHaveAttribute("aria-expanded", "false");
  await expect(page.locator("aside.inspector .tabs").getByRole("button", { name: "Info" })).toHaveCount(0);
  await expect(page.locator("aside.inspector .tabs").getByRole("button", { name: "YAML" })).toHaveCount(0);
});
test("the Workflow tab shows the workflow's sections while a step is selected", async ({ page }) => {
  await openSaved(page);
  await page.locator(".wf-node").first().click();
  await page.locator("aside.inspector .insp-head .tabs").getByRole("button", { name: "Workflow", exact: true }).click();
  await expect(page.locator("aside.inspector .insp-section-title").first()).toHaveText(/^Parameters$/);
  await expect(head(page, /^Advanced$/)).toHaveAttribute("aria-expanded", "false");
});

test("a step opens with the conditions folded and its name placeholder is not the type", async ({ page }) => {
  await openSaved(page);
  await page.locator(".wf-node").first().click();
  await expect(head(page, /^Only run this when/)).toHaveAttribute("aria-expanded", "false");
  await expect(head(page, /^Run this once per item/)).toHaveAttribute("aria-expanded", "false");
  await expect(page.locator("aside.inspector .node-name-field input")).not.toHaveAttribute("placeholder", "Container");
  // Options holds the image, which is set, so it opens.
  await expect(head(page, /^Options$/)).toHaveAttribute("aria-expanded", "true");
});

test("the inspector collapses to a rail and comes back, and remembers it", async ({ page }) => {
  await openSaved(page);
  const insp = page.locator("aside.inspector");
  const before = (await insp.boundingBox())!.width;
  await page.getByRole("button", { name: "Collapse inspector" }).click();
  await expect.poll(async () => (await insp.boundingBox())!.width).toBeLessThan(before / 2);
  expect(await page.evaluate(() => localStorage.getItem("dagweave:inspector:collapsed:v1"))).toBe("1");
  await expect(page.getByRole("button", { name: "Expand inspector" })).toBeVisible();
  await page.getByRole("button", { name: "Expand inspector" }).click();
  await expect(page.locator("aside.inspector .insp-head .tabs")).toBeVisible();
  expect((await insp.boundingBox())!.width).toBeGreaterThan(before / 2);
});
