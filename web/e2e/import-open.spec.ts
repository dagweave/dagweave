import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

async function openImport(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
  const modal = page.locator(".modal.code");
  await expect(modal).toBeVisible();
  return modal;
}

test("an imported workflow opens from the results", async ({ page }) => {
  const name = `imported-${Date.now()}`;
  const modal = await openImport(page);
  await modal.getByRole("button", { name: "Save many as workflows" }).click();
  await modal.locator("textarea").fill(
    [
      "apiVersion: argoproj.io/v1alpha1",
      "kind: WorkflowTemplate",
      "metadata:",
      `  name: ${name}`,
      "spec:",
      "  entrypoint: main",
      "  templates:",
      "    - name: main",
      "      container:",
      "        image: alpine:3.20",
      "",
    ].join("\n"),
  );
  await modal.getByRole("button", { name: "Import all" }).click();
  await modal.locator(".import-result.import-imported").getByRole("button", { name }).click();

  await expect(modal).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue(name);
});

test("From GitHub is always there, and offers to connect GitHub when nothing is connected", async ({ page }) => {
  const INSTALL = "https://github.com/apps/dagweave/installations/new";
  await page.route("**/api/git/repos", (route) => route.fulfill({ json: { repos: [], unreachable: [] } }));
  await page.route("**/api/git/status", (route) =>
    route.fulfill({ json: { configured: true, claimable: true, canConnect: true, accounts: [], installUrl: INSTALL } }),
  );
  await page.route("**/api/teams", (route) =>
    route.fulfill({
      json: { teams: [{ id: "t1", name: "Mine", role: "owner", personal: true, can: { create: true, write: true, run: true, delete: true, manage: true } }], activeTeamId: "t1" },
    }),
  );
  const modal = await openImport(page);
  await modal.getByRole("button", { name: "From GitHub" }).click();
  await expect(modal.getByRole("link", { name: "Connect GitHub" })).toHaveAttribute("href", INSTALL);
  await expect(modal).toContainText("Connect GitHub to import or link files from your repositories.");
});

const manifest = (name: string, extra = "") =>
  `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: ${name}
${extra}spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.20
`;

test("importing from another page opens the canvas, and names the keys it left out", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/workflows");
  await openHeaderItem(page, "Import");
  const modal = page.locator(".modal.code");
  const name = `dropped-${Date.now()}`;
  await modal.locator("textarea").fill(manifest(name, '  colour: ""\nbad: [1]\n'));
  await modal.getByRole("button", { name: "Import", exact: true }).click();

  await expect(modal).toHaveCount(0);
  await expect(page.locator(".wf-node")).toBeVisible();
  await expect(page.locator(".name-input")).toHaveValue(name);
  const notice = page.getByTestId("import-dropped");
  await expect(notice).toContainText("These keys weren't kept: bad, metadata.colour");
  await notice.getByRole("button", { name: "Dismiss" }).click();
  await expect(notice).toHaveCount(0);
});

test("an import that keeps everything says nothing about keys, and New clears what the last one said", async ({ page }) => {
  const modal = await openImport(page);
  await modal.locator("textarea").fill(manifest(`kept-${Date.now()}`));
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.locator(".wf-node")).toBeVisible();
  await expect(page.getByTestId("import-dropped")).toHaveCount(0);

  await expect(page.locator(".tb-save")).toContainText("Saved");
  await openHeaderItem(page, "Import");
  await modal.locator("textarea").fill(manifest(`lost-${Date.now()}`, "bad: 1\n"));
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.getByTestId("import-dropped")).toBeVisible();
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await openHeaderItem(page, "New");
  await expect(page.getByTestId("import-dropped")).toHaveCount(0);
});

test("editing the YAML takes back the error it was given", async ({ page }) => {
  const modal = await openImport(page);
  await modal.locator("textarea").fill("a: b\nc: d: e\n");
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  const error = modal.getByRole("alert");
  await expect(error).toContainText("This isn't valid YAML.");
  // The parser's own words wait behind Details.
  const details = page.locator(".modal details.raw-detail");
  await expect(details.locator("pre")).toBeHidden();
  await expect(details.locator("pre")).toContainText("line");
  await expect(error).toContainText(/Check line \d+/);
  await modal.locator("textarea").fill("a: b\n");
  await expect(error).toHaveCount(0);
});

test("the YAML editor names the keys it did not keep", async ({ page }) => {
  const modal = await openImport(page);
  const name = `yaml-${Date.now()}`;
  await modal.locator("textarea").fill(manifest(name));
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.locator(".wf-node")).toBeVisible();

  await page.getByRole("button", { name: "YAML", exact: true }).click();
  await page.getByRole("button", { name: "Open full editor" }).click();
  const code = page.locator(".modal .cm-content").first();
  await expect(code).toContainText("apiVersion");
  const type = async (text: string) => {
    await code.click();
    await page.keyboard.press("Control+a");
    await page.keyboard.insertText(text);
  };
  await type(manifest(name, "bad: false\n"));
  const said = page.locator(".modal .modal-notice").filter({ hasText: "doesn't keep these keys" });
  await expect(said).toContainText("gone from the workflow: bad");
  await type("a: b\nc: d: e\n");
  await expect(page.locator(".modal")).toContainText("This isn't valid YAML.");
  await expect(said).toHaveCount(0);
});

test("a phone names the dropped keys too", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/workflows");
  await openHeaderItem(page, "Import");
  const modal = page.locator(".modal.code");
  await modal.locator("textarea").fill(manifest(`phone-${Date.now()}`, "bad: 1\n"));
  await modal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(page.locator(".wf-node")).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator(".phone-wf").getByTestId("import-dropped")).toContainText("These keys weren't kept: bad");
});

for (const [status, card] of [
  [404, "We couldn't find that workflow"],
  [500, "Couldn't open that workflow"],
] as const)
  test(`a ${status} card gives way to an import, which is saved, to a new workflow and to an example`, async ({ page }) => {
    await page.route(/\/api\/workflows\/abc$/, (r) => r.fulfill({ status, json: { error: "no" } }));
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/workflows/abc");
    const shown = page.locator(".state-card").filter({ hasText: card });
    await expect(shown).toBeVisible();
    await openHeaderItem(page, "Import");
    const modal = page.locator(".modal.code");
    await modal.locator("textarea").fill(manifest(`after-${status}-${Date.now()}`));
    await modal.getByRole("button", { name: "Import", exact: true }).click();
    await expect(page.locator(".wf-node")).toBeVisible();
    await expect(shown).toHaveCount(0);
    await expect(page.locator(".tb-save")).toContainText("Saved");

    await page.goto("/workflows/abc");
    await expect(shown).toBeVisible();
    await openHeaderItem(page, "New");
    await expect(shown).toHaveCount(0);

    await page.goto("/workflows/abc");
    await expect(shown).toBeVisible();
    await openHeaderItem(page, "Library");
    await page.locator(".example-item").first().click();
    await expect(page.locator(".wf-node").first()).toBeVisible();
    await expect(shown).toHaveCount(0);
  });
