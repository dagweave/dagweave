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

test("a step's wait is a plain choice that follows the lines drawn into it", async ({ page }) => {
  const step = (id: string, x: number, y: number) => ({
    id,
    name: id,
    typeId: "run-container",
    config: { image: "alpine:3.20" },
    position: { x, y },
  });
  const res = await page.request.post("/api/workflows", {
    data: {
      name: `wait-${Date.now()}`,
      nodes: [step("fetch", 0, 0), step("check", 0, 200), step("report", 320, 100)],
      edges: [
        { id: "e-fetch", kind: "control", from: { nodeId: "fetch", port: "run-after" }, to: { nodeId: "report", port: "run-after" } },
        { id: "e-check", kind: "control", from: { nodeId: "check", port: "run-after" }, to: { nodeId: "report", port: "run-after" } },
      ],
    },
  });
  expect(res.ok(), await res.text()).toBe(true);
  const { id } = (await res.json()) as { id: string };
  const stored = async () => (await (await page.request.get(`/api/workflows/${id}`)).json()) as {
    nodes: { id: string; depends?: string }[];
  };
  const depends = async () => (await stored()).nodes.find((n) => n.id === "report")?.depends ?? "";
  await page.goto(`/workflows/${id}`);
  await page.locator(".wf-node").filter({ hasText: "report" }).click();
  const choice = page.getByRole("combobox", { name: "Run this step after" });
  await expect(choice.locator("option:checked")).toHaveText("Every connected step succeeded or was skipped");
  await expect(page.getByRole("textbox", { name: "Run this step after" })).toHaveCount(0);

  await choice.selectOption({ label: "Any connected step failed" });
  await expect.poll(depends).toBe("(check.Failed || check.Errored) || (fetch.Failed || fetch.Errored)");
  const compiled = await page.request.post("/api/compile", { data: await stored() });
  expect(await compiled.text()).toContain("(check.Failed || check.Errored) || (fetch.Failed || fetch.Errored)");

  await choice.selectOption({ label: "Every connected step finished, whatever the result" });
  const done = (s: string) => `(${s}.Succeeded || ${s}.Failed || ${s}.Errored || ${s}.Skipped || ${s}.Omitted)`;
  await expect.poll(depends).toBe(`${done("check")} && ${done("fetch")}`);

  // Removing a connected step rewrites the saved choice for the lines that are left.
  await page.locator(".wf-node").filter({ hasText: "check" }).click();
  await page.keyboard.press("Backspace");
  await expect(page.locator(".wf-node")).toHaveCount(2);
  await expect.poll(depends).toBe(done("fetch"));

  // With the last line gone the choice stays for the next one drawn.
  await page.locator(".wf-node").filter({ hasText: "fetch" }).click();
  await page.keyboard.press("Backspace");
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await page.waitForTimeout(1500);
  expect(await depends()).toBe(done("fetch"));
  await page.keyboard.press("Control+z");
  await expect(page.locator(".wf-node")).toHaveCount(2);

  await page.locator(".wf-node").filter({ hasText: "report" }).click();
  await choice.selectOption({ label: "Something else (write an expression)" });
  const box = page.getByRole("textbox", { name: "Run this step after" });
  // Half an expression that reads as one of the choices is not rewritten under the cursor.
  await box.fill("");
  await box.pressSequentially("fetch.Failed || fetch.Errored");
  await expect(box).toHaveValue("fetch.Failed || fetch.Errored");
  await box.fill("fetch.Succeeded");
  await expect.poll(depends).toBe("fetch.Succeeded");
  await page.reload();
  await page.locator(".wf-node").filter({ hasText: "report" }).click();
  await expect(choice.locator("option:checked")).toHaveText("Something else (write an expression)");
  await expect(box).toHaveValue("fetch.Succeeded");
});

test("a description is kept in the manifest's own annotation", async ({ page }) => {
  await openSaved(page);
  const url = page.url();
  const id = url.split("/").pop()!;
  const box = page.getByRole("textbox", { name: "Description" });
  await box.fill("Copies the orders\nevery night.");
  const stored = async () => (await (await page.request.get(`/api/workflows/${id}`)).json()) as {
    settings?: { annotations?: Record<string, string> };
  };
  await expect
    .poll(async () => (await stored()).settings?.annotations?.["workflows.argoproj.io/description"])
    .toBe("Copies the orders\nevery night.");
  const compiled = await page.request.post("/api/compile", { data: await stored() });
  expect(await compiled.text()).toContain("workflows.argoproj.io/description");
  await page.reload();
  await expect(box).toHaveValue("Copies the orders\nevery night.");

  await page.setViewportSize({ width: 390, height: 800 });
  await expect(page.locator(".phone-wf")).toContainText("Copies the orders");

  await page.setViewportSize({ width: 1280, height: 800 });
  await box.fill("");
  await expect.poll(async () => (await stored()).settings?.annotations).toBeUndefined();
});

test("an imported manifest's own description shows", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: described-
  annotations:
    workflows.argoproj.io/description: Sends the weekly report.
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.20
`);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Description" })).toHaveValue("Sends the weekly report.");
});
