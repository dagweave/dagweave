// The Triggers list is a data row grid: one column edge per cell, whatever the
// row happens to carry. These tests measure the edges off the DOM rather than
// trusting a screenshot, and they pin the manual-row collapse that drove
// the target column to zero width.
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// Four kinds, one of them the manual row that can collapse.
const TRIGGERS = [
  {
    id: "t1",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "prod-eu-west",
    namespace: "data-platform",
    type: "cron",
    enabled: true,
    cronSpec: "0 2 * * *",
    nextFireAt: "2026-08-02T02:00:00.000Z",
    lastFiredAt: "2026-08-01T02:00:00.000Z",
  },
  {
    id: "t2",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "prod-us-east",
    namespace: "data-platform",
    type: "manual",
    enabled: true,
    lastFiredAt: "2026-08-01T08:00:00.000Z",
  },
  {
    id: "t3",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "staging-eu-west",
    namespace: "data-platform",
    type: "webhook",
    enabled: false,
    signed: true,
  },
  {
    id: "t4",
    workflowId: "w",
    workflowName: "nightly-etl",
    connectorId: "sandbox-us-east",
    namespace: "data-platform",
    type: "github",
    enabled: true,
    gitRepo: "data-platform/pipelines",
    gitBranch: "main",
    lastError: "connector offline",
  },
];

// The shape api/connectors.go sends: 48 bits of sha256, cut into groups of four.
const FINGERPRINTS = ["9c1d 47f0 2ab6", "b02e 41c7 6a8d"];

async function openTriggers(page: Page, rows: Record<string, unknown>[] = TRIGGERS) {
  page.on("dialog", (d) => void d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  // Every trigger the team has, which the page groups by workflow.
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: rows }) : route.fallback(),
  );
  // A trigger belongs to a SAVED workflow, and the modal asks for none when
  // there is no id, so this has to reach a state the product can actually be in.
  // Opening on a blank canvas would request /api/workflows//triggers, which 404s
  // in real life and only returned rows here because the mock matched the broken
  // URL too.
  await page.route(/\/api\/workflows$/, (route) =>
    route.request().method() === "POST"
      ? route.fulfill({ json: { id: "w" } })
      : route.fallback(),
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await page.locator(".node-picker-item").first().click();
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  // Autosave is debounced a second; the id it mints is what the modal fetches on.
  await page.waitForTimeout(1800);
  await openHeaderItem(page, "Triggers");
  const modal = page.locator(".trig-panel");
  await expect(modal.getByRole("heading", { name: "Triggers" })).toBeVisible();
  return modal;
}

// Left edges of one cell across every row, to the half pixel a ruler would read.
async function lefts(page: Page, sel: string): Promise<number[]> {
  return page
    .locator(sel)
    .evaluateAll((els) =>
      els.map((e) => Math.round(e.getBoundingClientRect().left * 2) / 2),
    );
}

test("every trigger cell sits on one column edge, whatever the row carries", async ({
  page,
}) => {
  const modal = await openTriggers(page);
  await expect(modal.locator(".trigger-row")).toHaveCount(4);

  for (const cell of [
    ".trigger-state",
    ".trigger-target",
    ".trigger-source",
    ".trigger-detail",
    ".trigger-last",
    ".trigger-next",
  ]) {
    const xs = await lefts(page, `.trigger-row ${cell}`);
    expect(xs).toHaveLength(4);
    expect(new Set(xs).size, `${cell} left edges: ${xs.join(", ")}`).toBe(1);
  }

  // Same template on the header, so its captions land on the body's edges.
  for (const cell of [".trigger-state", ".trigger-target", ".trigger-next"]) {
    const [h] = await lefts(page, `.trigger-list .data-head ${cell}`);
    const [b] = await lefts(page, `.trigger-list .trigger-row ${cell}`);
    expect(h, `head vs body ${cell}: ${h} vs ${b}`).toBe(b);
    expect(h, `no ${cell} header found`).toBeGreaterThan(0);
  }
});

// Regression: four buttons on a manual row drove the target cell to zero.
test("a manual trigger's extra buttons do not squeeze the target column", async ({
  page,
}) => {
  const modal = await openTriggers(page);
  const manual = modal.locator(".trigger-row", { hasText: "prod-us-east" });
  await expect(manual.getByRole("button", { name: "Run now" })).toBeVisible();

  const cells = await modal
    .locator(".trigger-row .trigger-target")
    .evaluateAll((els) =>
      els.map((e) => {
        const r = e.getBoundingClientRect();
        return { w: r.width, h: r.height };
      }),
    );
  const widest = Math.max(...cells.map((c) => c.w));
  for (const c of cells) {
    expect(c.w).toBe(widest);
    expect(c.w).toBeGreaterThan(80);
    // A name broken a character per line would run far taller than one line.
    expect(c.h).toBeLessThan(24);
  }
});

// Connectors is the same grid, so it gets the same measurement.
test("every connector cell sits on one column edge", async ({ page }) => {
  page.on("dialog", (d) => void d.accept());
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route(/\/api\/connectors(\?|$)/, (route) =>
    route.fulfill({
      json: [
        {
          id: "c1",
          name: "prod-eu-west",
          status: "online",
          connectorVersion: "v1.4.2",
          keyFingerprint: FINGERPRINTS[0],
          lastSeenAt: new Date().toISOString(),
        },
        { id: "c2", name: "a", status: "pending" },
        {
          id: "c3",
          name: "sandbox-us-east-with-a-long-name",
          status: "offline",
          connectorVersion: "v1.3.8",
          keyFingerprint: FINGERPRINTS[1],
          lastSeenAt: new Date(Date.now() - 3 * 3600_000).toISOString(),
        },
      ],
    }),
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Clusters");
  const modal = page.locator(".modal");
  await expect(modal.locator(".connector-item")).toHaveCount(3);

  for (const cell of [
    ".conn-state",
    ".conn-name",
    ".conn-key",
    ".conn-versions",
    ".conn-seen",
  ]) {
    const xs = await lefts(page, `.connector-item ${cell}`);
    expect(xs).toHaveLength(3);
    expect(new Set(xs).size, `${cell} left edges: ${xs.join(", ")}`).toBe(1);
  }

  // A pending connector has no key, and a dash says that where a blank would not.
  const keys = modal.locator(".connector-item .conn-key");
  await expect(keys).toHaveText([FINGERPRINTS[0], "—", FINGERPRINTS[1]]);

  // Half a digest compares against its neighbour about as well as no digest.
  const cut = await keys.evaluateAll((els) =>
    els.map((e) => e.scrollWidth - e.clientWidth),
  );
  expect(Math.max(...cut), `fingerprint cells clipped by ${cut.join(", ")}px`).toBe(0);

  // The sixth column comes out of the name, which still has to hold a real one.
  const nameW = await modal
    .locator(".connector-item .conn-name")
    .first()
    .evaluate((e) => e.getBoundingClientRect().width);
  expect(nameW, "the cluster name column").toBeGreaterThan(140);

  // One state vocabulary across both modals: a mark, then the word.
  await expect(modal.locator(".row-state-on")).toHaveCount(1);
  await expect(modal.locator(".row-state-wait")).toHaveCount(1);
  await expect(modal.locator(".row-state-bad")).toHaveCount(1);
  await expect(
    modal.locator(".connector-item", { hasText: "sandbox" }).locator(".conn-state"),
  ).toHaveText(/OFFLINE/);
});

test("state reads without colour and only a failing trigger is red", async ({
  page,
}) => {
  const modal = await openTriggers(page);
  await expect(
    modal.locator(".trigger-row").first().locator(".trigger-state"),
  ).toHaveText(/ENABLED/);
  await expect(
    modal
      .locator(".trigger-row", { hasText: "staging-eu-west" })
      .locator(".trigger-state"),
  ).toHaveText(/DISABLED/);
  // A mark as well as a word, so the state survives a greyscale print.
  await expect(modal.locator(".trigger-state-mark")).toHaveCount(4);

  await expect(modal.locator(".trigger-error")).toHaveCount(1);
  await expect(modal.locator(".trigger-error")).toContainText("connector offline");
});

test("a new webhook's secret can't be dismissed uncopied without a warning", async ({
  page,
}) => {
  await page.route("**/api/connectors", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [{ id: "conn-a", name: "prod", status: "online" }] })
      : route.fallback(),
  );
  await page.route("**/api/triggers", (route) =>
    route.request().method() === "POST"
      ? route.fulfill({
          json: { id: "t9", webhookUrl: "https://hooks.example/t9", secret: "only-copy-s3cret" },
        })
      : route.fallback(),
  );
  const modal = await openTriggers(page);
  await modal.getByRole("button", { name: "New trigger" }).click();
  await modal.getByLabel("Type").selectOption("webhook");
  await modal.getByRole("button", { name: "Create trigger" }).click();
  await expect(modal).toContainText("only-copy-s3cret");

  await modal.getByRole("button", { name: "Dismiss" }).click();
  const confirm = page.locator(".confirm-overlay");
  await expect(confirm).toContainText("You haven't copied the secret");
  await confirm.getByRole("button", { name: "Cancel" }).click();
  await expect(modal).toContainText("only-copy-s3cret");

  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await modal.getByRole("button", { name: "Copy secret" }).click();
  await modal.getByRole("button", { name: "Done" }).click();
  await expect(confirm).toHaveCount(0);
  await expect(modal).not.toContainText("only-copy-s3cret");
});

// The webhook and SNS URLs stay visible on both rows, and a
// webhook's credential can be replaced where it lives, shown once like the first.
test("a trigger's URL can be copied again, its secret replaced, and its last run opened", async ({ page }) => {
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  const hookUrl = "https://hooks.example/api/triggers/t-hook-0001/webhook";
  const rows = [
    {
      id: "t-hook-0001",
      workflowId: "w",
      workflowName: "nightly-etl",
      connectorId: "prod",
      namespace: "argo",
      type: "webhook",
      enabled: true,
      webhookUrl: hookUrl,
      lastFiredAt: new Date(Date.now() - 120000).toISOString(),
      lastRunId: "run-last",
    },
    {
      id: "t-sns-0002",
      workflowId: "w2",
      workflowName: "customer-export",
      connectorId: "prod",
      namespace: "argo",
      type: "sns",
      enabled: true,
      config: { topicArn: "arn:aws:sns:eu-west-1:1:t" },
      snsUrl: "https://hooks.example/api/triggers/t-sns-0002/sns",
    },
  ];
  let rotation = "";
  await page.route(/\/api\/triggers\/t-hook-0001(\?.*)?$/, (route) => {
    rotation = new URL(route.request().url()).search;
    return route.fulfill({ json: { ...rows[0], secret: "fresh-s3cret" } });
  });
  const modal = await openTriggers(page, rows);

  // Grouped by the workflow each one fires, and filterable to one.
  await expect(modal.locator(".trigger-group")).toHaveText(["customer-export", "nightly-etl"]);
  await modal.getByLabel("Workflow").selectOption({ label: "nightly-etl" });
  await expect(modal.locator(".trigger-row")).toHaveCount(1);
  const hook = modal.locator(".trigger-row").first();
  await hook.getByRole("button", { name: "Edit" }).click();
  const side = modal.locator(".trig-side");
  await expect(side).toContainText("Edit trigger #t-hook-0");

  await side.getByRole("button", { name: "Copy URL" }).click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(hookUrl);

  await side.getByRole("button", { name: "New secret" }).click();
  const confirm = page.locator(".confirm-overlay");
  await expect(confirm).toContainText("stops working now");
  await confirm.getByRole("button", { name: "New secret" }).click();
  await expect(modal).toContainText("fresh-s3cret");
  expect(rotation).toBe("?rotateSecret=1");

  // The last-run column makes room for the panel while it is open. The secret is copied first, so closing asks nothing.
  await modal.getByRole("button", { name: "Copy secret" }).click();
  await side.getByRole("button", { name: "Close" }).first().click();
  await hook.locator(".trigger-last-run").click();
  await expect(page).toHaveURL(/\/runs\/run-last$/);
});

// A manual trigger has Run now, and every trigger can be edited in place.
test("any trigger runs now, and its settings edit in the form that made it", async ({ page }) => {
  let fired = "";
  let put: Record<string, unknown> | null = null;
  await page.route("**/api/triggers/t1/fire", (route) => {
    fired = "t1";
    return route.fulfill({ json: { runId: "run-now" } });
  });
  await page.route(/\/api\/triggers\/t1$/, (route) => {
    if (route.request().method() !== "PUT") return route.fallback();
    put = route.request().postDataJSON();
    return route.fulfill({ json: { ...TRIGGERS[0], cronSpec: "0 4 * * *" } });
  });
  const modal = await openTriggers(page);
  const cron = modal.locator(".trigger-row", { hasText: "prod-eu-west" });
  await expect(cron.getByRole("button", { name: "Run now" })).toBeVisible();
  await expect(modal.locator(".trigger-row").getByRole("button", { name: "Run now" })).toHaveCount(4);

  await cron.getByRole("button", { name: "Edit" }).click();
  await expect(modal).toContainText("Edit trigger #t1");
  await expect(modal.getByLabel("Type")).toBeDisabled();
  await modal.getByLabel("Cron spec").fill("0 4 * * *");
  await modal.getByRole("button", { name: "Save changes" }).click();
  await expect.poll(() => put?.cronSpec).toBe("0 4 * * *");
  expect(put).toMatchObject({ namespace: "data-platform", enabled: true });

  await cron.getByRole("button", { name: "Run now" }).click();
  await expect(page).toHaveURL(/\/runs\/run-now$/);
  expect(fired).toBe("t1");
});

// The API returns S3 triggers, which the form can't create but every screen has to name.
test("an S3 trigger is named as S3, and the new-trigger form doesn't offer it", async ({ page }) => {
  // The new-trigger form only shows its fields with a cluster online.
  await page.route("**/api/connectors", (route) =>
    route.fulfill({ json: [{ id: "prod", name: "prod", status: "online" }] }),
  );
  // And with a saved workflow to pick, which must not depend on the canvas autosave.
  await page.route("**/api/workflows", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: [{ id: "w", name: "nightly-etl" }] })
      : route.fallback(),
  );
  const modal = await openTriggers(page, [
    {
      id: "t-s3-0001",
      workflowId: "w",
      workflowName: "nightly-etl",
      connectorId: "prod",
      namespace: "argo",
      type: "s3",
      enabled: true,
      config: { bucket: "raw-uploads", topicArn: "arn:aws:sns:eu-west-1:1:t" },
      snsUrl: "https://hooks.example/api/triggers/t-s3-0001/sns",
    },
  ]);
  const row = modal.locator(".trigger-row");
  await expect(row.locator(".trigger-detail")).toHaveText("s3://raw-uploads");

  await row.getByRole("button", { name: "Edit" }).click();
  await expect(modal.getByLabel("Type").locator("option:checked")).toHaveText("AWS S3");
  await modal.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(page.getByText("Delete this S3 trigger?")).toBeVisible();
  await page.getByRole("button", { name: "Cancel" }).last().click();

  await modal.getByRole("button", { name: "Close" }).first().click();
  await modal.getByRole("button", { name: "New trigger" }).click();
  await expect(modal.getByLabel("Type")).toBeEnabled();
  await expect(modal.getByLabel("Type").locator('option[value="s3"]')).toHaveCount(0);
});

// "connector offline" said what was wrong and nothing about where to fix it.
test("a trigger's last error links to Clusters", async ({ page }) => {
  const modal = await openTriggers(page);
  await modal.locator(".trigger-error").getByRole("button", { name: "Clusters" }).click();
  await expect(page).toHaveURL(/\/settings\/clusters$/);
});
