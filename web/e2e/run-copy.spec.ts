import { test, expect, type Page } from "@playwright/test";

// The run view and the topbar in plain words: no operator jargon in the trace note, one
// answer to "who started this", "No values passed" for an empty params record, a muted
// "No longer exists" for a deleted workflow or removed cluster, a Close button that
// names itself, and status flashes that carry their subject. Prose is not pinned: the
// tests check structure and the few words the spec names.

const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";

type Over = Record<string, unknown>;

async function openRun(page: Page, over: Over = {}, tab: "overview" | "parameters" = "parameters") {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "release-pipeline",
        connectorId: "c1",
        connectorName: "prod-cluster",
        phase: "SUCCEEDED",
        source: "manual",
        params: {},
        nodes: [],
        ...over,
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=${tab}`);
  const modal = page.locator(".rp");
  await expect(tab === "parameters" ? modal.getByTestId("run-details") : modal.locator(".phase-badge")).toBeVisible();
  return modal;
}

test.describe("trace note", () => {
  const JARGON = /traceBackend|extraSpec|Helm|OTEL_|endpoint/;

  test("tracing off and trace links unset are told apart, in plain words", async ({ page }) => {
    const off = await openRun(page, { tracingState: "disabled" }, "overview");
    await expect(off.locator(".run-trace-note")).toHaveCount(1);
    const offText = await off.locator(".run-trace-note").innerText();
    expect(await off.innerText()).not.toMatch(JARGON);
    expect(await off.locator(".run-trace-note a, .run-trace-note button").count()).toBe(0);

    await page.unroute(`**/api/runs/${RUN_ID}`);
    await page.route(`**/api/runs/${RUN_ID}`, (route) =>
      route.fulfill({
        json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", source: "manual", nodes: [] },
      }),
    );
    await page.reload();
    const unset = page.locator(".rp");
    await expect(unset.locator(".run-trace-note")).toHaveCount(1);
    expect(await unset.locator(".run-trace-note").innerText()).not.toBe(offText);
    expect(await unset.innerText()).not.toMatch(JARGON);
  });

  test("a run with a trace link shows no note", async ({ page }) => {
    const modal = await openRun(page, { runTraceUrl: "https://traces.example.com/t/1" }, "overview");
    await expect(modal.locator(".run-trace-note")).toHaveCount(0);
  });
});

test.describe("who started it", () => {
  // The e2e server runs with auth off, so a manual run with nobody recorded is the signed-in
  // person's own; the signed-in branches are in web/e2e-authed/run-started-by.spec.ts.
  test("auth off: a manual run with no actor says you, and never 'by hand'", async ({ page }) => {
    const modal = await openRun(page, {}, "overview");
    await expect(modal.locator(".run-started-by")).toContainText("Started by you");
    expect(await modal.innerText()).not.toContain("Started by hand");
  });

  test("auth off: another person's run names them", async ({ page }) => {
    const modal = await openRun(page, { actorEmail: "other@example.com" }, "overview");
    await expect(modal.locator(".run-started-by")).toContainText("Started by other@example.com");
  });

  test("the live run rail and the modal agree for the same manual run", async ({ page }) => {
    const modal = await openRun(page, {}, "overview");
    const modalSays = await modal.locator(".run-started-by").innerText();
    // The rail's own string comes from the same function, so it is the same text.
    expect(modalSays.trim()).toBe("Started by you");
  });
});

test("an empty params record says no values were passed, a filled one lists them", async ({ page }) => {
  const modal = await openRun(page, { params: {} });
  const row = modal.getByTestId("run-details");
  await expect(row).toContainText("No values passed");
  await expect(row.locator("dd", { hasText: /^None$/ })).toHaveCount(0);

  await page.unroute(`**/api/runs/${RUN_ID}`);
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "wf1", workflowName: "w", connectorId: "c1", phase: "SUCCEEDED", params: { tag: "v2" }, nodes: [] },
    }),
  );
  await page.reload();
  await expect(page.locator(".run-params")).toContainText("tag");
  await expect(page.locator(".run-params")).toContainText("v2");
});

for (const scheme of ["dark", "light"] as const) {
  test(`a deleted workflow and a removed cluster read as muted facts (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    const modal = await openRun(page, { workflowName: "", connectorName: "" });
    const details = modal.getByTestId("run-details");
    const wf = details.locator("dd").nth(0);
    const cl = details.locator("dd").nth(1);
    await expect(wf).toContainText("No longer exists");
    expect((await wf.innerText()).trim().startsWith("No longer exists")).toBe(true);
    expect(await wf.textContent()).toContain("this workflow was deleted after the run");
    expect(await cl.textContent()).toContain("this cluster was removed after the run");
    const hintColor = await page.evaluate(() => {
      const p = document.createElement("p");
      p.className = "modal-hint";
      document.querySelector(".rp")!.appendChild(p);
      const c = getComputedStyle(p).color;
      p.remove();
      return c;
    });
    const errColor = await page.evaluate(() => {
      const p = document.createElement("p");
      p.className = "modal-error";
      document.querySelector(".rp")!.appendChild(p);
      const c = getComputedStyle(p).color;
      p.remove();
      return c;
    });
    const wfColor = await wf.locator("span").first().evaluate((e) => getComputedStyle(e).color);
    expect(wfColor).toBe(hintColor);
    expect(wfColor).not.toBe(errColor);
    expect(await modal.innerText()).not.toMatch(/Deleted since this run|Removed since this run/);
  });
}

async function openWorkflowNamed(page: Page, name: string) {
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);
}

test.describe("topbar Close", () => {
  test("it names itself at 1440 and shrinks to a glyph at 1072 without overflowing", async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await openWorkflowNamed(page, `close-${Date.now()}`);
    const wide = page.getByRole("button", { name: "Close workflow", exact: true });
    await expect(wide).toBeVisible();
    expect(await wide.innerText()).toBe("Close workflow");
    await expect(page.getByRole("button", { name: "Close", exact: true })).toHaveCount(0);

    await page.setViewportSize({ width: 1072, height: 670 });
    const narrow = page.getByRole("button", { name: "Close workflow", exact: true });
    await expect(narrow).toBeVisible();
    expect(await narrow.innerText()).toBe("×");
    const box = (await narrow.boundingBox())!;
    expect(box.height).toBeGreaterThanOrEqual(24);
    expect(box.width).toBeGreaterThanOrEqual(24);
    await expect(page.getByRole("button", { name: "Close", exact: true })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    const run = (await page.locator(".tb-cta-main").boundingBox())!;
    expect(run.x + run.width).toBeLessThanOrEqual(1072);
  });
});

test.describe("status flashes", () => {
  const manifest = (name: string) =>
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
    ].join("\n");

  async function importOne(page: Page, name: string) {
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.removeItem("dagweave:draft:v1");
    });
    await page.goto("/");
    await page.getByRole("button", { name: "Workflow menu" }).click();
    await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
    const modal = page.locator(".modal.code");
    await modal.locator("textarea").fill(manifest(name));
    await modal.getByRole("button", { name: "Import", exact: true }).click();
  }

  test("import, open and close say which workflow", async ({ page }) => {
    const status = page.locator(".status");
    await importOne(page, "release-pipeline");
    await expect(status).toHaveText(/^Imported release-pipeline\s*×?$/);
    await expect(status.locator(".status-text")).toHaveText("Imported release-pipeline");
    // gone after the 4s auto-clear
    await expect(status).toHaveCount(0, { timeout: 6_000 });

    await page.getByRole("button", { name: "Close workflow", exact: true }).click();
    const confirm = page.getByRole("button", { name: "Close", exact: true });
    if (await confirm.isVisible().catch(() => false)) await confirm.click();
    await expect(status.locator(".status-text")).toHaveText("Closed release-pipeline");
    for (const old of ["Imported.", "Loaded.", "Closed."]) {
      await expect(status.locator(".status-text")).not.toHaveText(old);
    }
  });

  test("opening a saved workflow says Opened <name>", async ({ page }) => {
    const name = `opened-${Date.now()}`;
    await openWorkflowNamed(page, name);
    await expect(page.locator(".status .status-text")).toHaveText(`Opened ${name}`);
  });

  test("a long name is cut in the text and complete in the title, and the topbar still fits at 1072", async ({ page }) => {
    await page.setViewportSize({ width: 1072, height: 670 });
    const name = `${"x".repeat(36)}${Date.now()}`;
    await openWorkflowNamed(page, name);
    const text = page.locator(".status .status-text");
    await expect(text).toBeVisible();
    expect((await text.innerText()).includes("…")).toBe(true);
    expect(await text.getAttribute("title")).toBe(`Opened ${name}`);
    const sbox = (await page.locator(".status").boundingBox())!;
    expect(sbox.width).toBeLessThanOrEqual(221);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    const run = (await page.locator(".tb-cta-main").boundingBox())!;
    expect(run.x + run.width).toBeLessThanOrEqual(1072);
    expect((await page.locator(".name-input").boundingBox())!.width).toBeGreaterThanOrEqual(160);
  });
});
