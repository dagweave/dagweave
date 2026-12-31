import { expect, test, type Page } from "@playwright/test";

// The exit code on the run view. It arrives as an optional field, so the states
// the storage keeps apart have to stay apart on screen too: a code worth reading,
// a clean zero, and a step nobody reported a code for. Only three codes get a word
// put to them.

const RUN_ID = "exit-code-run";

type Step = { id: string; name: string; phase: string; message?: string; exitCode?: number };

async function openRun(page: Page, nodes: Step[]) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "FAILED", nodes },
    }),
  );
  await page.route(`**/api/runs/${RUN_ID}/nodes/**`, (route) =>
    route.fulfill({ json: { kind: "content", nodeId: "pod-1", content: "" } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  const dialog = page.locator(".rp");
  await expect(dialog.getByRole("heading", { name: /^Run / })).toBeAttached();
  return dialog;
}

// The case the whole feature is for: a bare 137 teaches nobody why their step died.
test("names the signal behind 137 rather than printing the number alone", async ({ page }) => {
  const dialog = await openRun(page, [
    { id: "pod-1", name: "train", phase: "FAILED", exitCode: 137 },
  ]);

  const line = dialog.locator(".run-node-exit");
  await expect(line).toHaveText("exit 137 · killed (SIGKILL), usually out of memory");
  await expect(line).toHaveAttribute("title", /was killed/);
  await expect(line).toHaveAttribute("title", /ran out of memory/);
});

// The two other signals 128+N justifies, and the one number it says nothing about.
test("names SIGSEGV and SIGTERM and leaves an application's own code bare", async ({ page }) => {
  const dialog = await openRun(page, [
    { id: "pod-1", name: "compile", phase: "FAILED", exitCode: 1 },
    { id: "pod-2", name: "crash", phase: "FAILED", exitCode: 139 },
    { id: "pod-3", name: "cancelled", phase: "FAILED", exitCode: 143 },
  ]);

  const lines = dialog.locator(".run-node-exit");
  await expect(lines).toHaveCount(3);
  // Steps with no start time are listed by name.
  await expect(lines.nth(0)).toHaveText("exit 143 · stopped (SIGTERM)");
  await expect(lines.nth(1)).toHaveText("exit 1");
  await expect(lines.nth(2)).toHaveText("exit 139 · segmentation fault (SIGSEGV)");
  // No word is put to 1, because only the program that returned it knows one.
  await expect(lines.nth(1)).toHaveAttribute("title", /depends on the program/);
});

// What every run recorded before the contract change looks like: prose, no field.
test("shows nothing for a step nobody reported a code for", async ({ page }) => {
  const dialog = await openRun(page, [
    { id: "pod-1", name: "go-vet", phase: "FAILED", message: "main: Error (exit code 1)" },
  ]);

  await expect(dialog.locator(".run-node-msg")).toContainText("main: Error (exit code 1)");
  await expect(dialog.locator(".run-node-exit")).toHaveCount(0);
});

// A reported zero is stored, because silence is a different fact, but the ✓ said it already.
test("keeps a clean zero off the row and still shows the step beside it", async ({ page }) => {
  const dialog = await openRun(page, [
    { id: "pod-1", name: "fetch", phase: "SUCCEEDED", exitCode: 0 },
    { id: "pod-2", name: "train", phase: "FAILED", exitCode: 2 },
  ]);

  const lines = dialog.locator(".run-node-exit");
  await expect(lines).toHaveCount(1);
  await expect(lines.nth(0)).toHaveText("exit 2");
});
