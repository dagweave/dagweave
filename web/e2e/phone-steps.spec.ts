import { test, expect } from "@playwright/test";

// A workflow imported from YAML has no stored name (only generateName) and its steps carry
// their names as ids. The phone step list must show what the canvas shows.

const YAML = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: phone-demo-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: fetch-data
            template: step
          - name: build-report
            template: step
            dependencies: [fetch-data]
    - name: step
      container:
        image: alpine:3.20
`;

test("a phone shows an imported workflow's name and its real step names", async ({ page }, info) => {
  await page.setViewportSize({ width: 1366, height: 768 });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await modal.locator(".import-input").fill(YAML);
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(modal).toHaveCount(0);
  // Autosave stores it; the phone then opens it from the list by id, as the demo's does.
  await expect(page.locator(".react-flow__node").first()).toBeVisible();
  let id = "";
  await expect
    .poll(async () => {
      const list = (await (await page.request.get("/api/workflows")).json()) as { id: string; name: string }[];
      id = list.find((w) => w.name === "phone-demo")?.id ?? "";
      return id;
    }, { timeout: 30_000 })
    .not.toBe("");
  const canvasTitles = await page.locator(".react-flow__node").allInnerTexts();
  expect(canvasTitles.join(" ")).toContain("fetch-data");

  // The demo's workflows have no stored name, only generateName.
  const stored = (await (await page.request.get(`/api/workflows/${id}`)).json()) as Record<string, unknown>;
  const put = await page.request.put(`/api/workflows/${id}`, {
    headers: { "X-Requested-With": "dagweave" },
    data: { ...stored, name: "" },
  });
  expect(put.ok(), await put.text()).toBe(true);

  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(`/workflows/${id}`);
  const view = page.locator(".phone-wf");
  await expect(view).toBeVisible();
  await page.screenshot({ path: info.outputPath("phone-390.png") });
  await expect(view.getByRole("heading", { level: 1 })).toHaveText("phone-demo");
  const items = view.getByRole("listitem");
  await expect(items).toHaveCount(2);
  await expect(items.nth(0).locator(".phone-wf-step-name")).toHaveText("fetch-data");
  await expect(items.nth(1).locator(".phone-wf-step-name")).toHaveText("build-report");
  await expect(items.nth(1).locator(".phone-wf-step-after")).toHaveText("After: fetch-data");
  // The type is a second line only when it says something the name does not.
  for (const i of [0, 1]) await expect(items.nth(i).locator(".phone-wf-step-type")).not.toHaveText(/^(fetch-data|build-report)$/);
  await expect(view).not.toContainText(/Workflow [0-9a-f]{8}/);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
});
