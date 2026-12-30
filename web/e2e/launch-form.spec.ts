import { test, expect, type Page } from "@playwright/test";

// The launch form builds its fields from the workflow's parameters: an enum is a
// dropdown, an array of choices is a multi-select, and a required or pattern-bound
// value is refused before submit. LAUNCH_SHOTS=<dir> saves light and dark captures.

async function shot(page: Page, name: string) {
  const dir = process.env.LAUNCH_SHOTS;
  if (!dir) return;
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect(page.locator("html")).toHaveAttribute("data-theme", scheme);
    await page.screenshot({ path: `${dir}/${name}-${scheme}.png` });
  }
  await page.emulateMedia({ colorScheme: "light" });
}

const WORKFLOW = {
  workflowId: "wf-launch",
  name: "regional-export",
  nodes: [],
  edges: [],
  params: [
    { name: "env", description: "Where it runs", value: "dev", enum: ["dev", "staging", "prod"] },
    { name: "regions", description: "Which regions", value: "[\"eu\"]", enum: ["eu", "us", "apac"] },
    { name: "ticket", description: "Change ticket" },
    { name: "limit", value: "100" },
  ],
  settings: { annotations: { "ui.dagweave.com/pattern.ticket": "[A-Z]+-[0-9]+" } },
};

async function openForm(page: Page) {
  const runBodies: Record<string, unknown>[] = [];
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route(
    (url) => url.pathname.startsWith("/api/"),
    async (route) => {
      const req = route.request();
      const path = new URL(req.url()).pathname;
      const json = (body: unknown) => route.fulfill({ json: body });
      if (path === "/api/connectors") return json([{ id: "c1", name: "k3d-demo", status: "online" }]);
      if (path === "/api/workflows" && req.method() === "GET") return json([{ id: "wf-launch", name: "regional-export" }]);
      if (path === "/api/workflows/wf-launch" && req.method() === "GET") return json(WORKFLOW);
      if (path === "/api/workflows/wf-launch/triggers") return json([]);
      if (path === "/api/workflows/wf-launch/clusters") return json({ clusters: [] });
      if (path === "/api/workflows/wf-launch/run") {
        runBodies.push(req.postDataJSON() as Record<string, unknown>);
        return json({ runId: "run-1" });
      }
      if (path === "/api/runs") return json([]);
      if (path === "/api/runs/adopted") return json([]);
      return route.fallback();
    },
  );
  await page.goto("/runs");
  await page.getByRole("button", { name: "Start a run" }).click();
  const sheet = page.getByRole("dialog", { name: "Start a run" });
  await sheet.getByRole("button", { name: /regional-export/ }).click();
  return { sheet, runBodies };
}

test.use({ viewport: { width: 390, height: 844 } });

test("an enum is a dropdown and an array of choices is a multi-select", async ({ page }) => {
  const { sheet } = await openForm(page);
  const env = sheet.getByLabel("env");
  await expect(env).toHaveJSProperty("tagName", "SELECT");
  await expect(env.locator("option")).toHaveText(["dev", "staging", "prod"]);
  await expect(env).toHaveValue("dev");
  const regions = sheet.getByLabel("regions");
  await expect(regions).toHaveJSProperty("multiple", true);
  await expect(regions.locator("option")).toHaveText(["eu", "us", "apac"]);
  // A plain parameter with a default is listed too, at that default.
  await expect(sheet.getByLabel("limit")).toHaveValue("100");
  await shot(page, "launch-form");
});

test("a required or pattern-bound value is refused before submit", async ({ page }) => {
  const { sheet, runBodies } = await openForm(page);
  const go = sheet.getByRole("button", { name: "Run", exact: true });
  const ticket = sheet.getByLabel("ticket");
  await expect(go).toBeDisabled();
  await expect(sheet.getByText("Fill in ticket first.")).toBeVisible();
  await expect(go).toHaveAccessibleDescription("Fill in ticket first.");

  await ticket.fill("not a ticket");
  await expect(sheet.getByRole("alert")).toContainText("Has to match [A-Z]+-[0-9]+");
  await expect(go).toBeDisabled();
  await shot(page, "launch-form-refused");

  await ticket.fill("OPS-42");
  await expect(sheet.getByRole("alert")).toHaveCount(0);
  await expect(go).toBeEnabled();
  await expect(go).toHaveAccessibleDescription("");

  await sheet.getByLabel("env").selectOption("prod");
  await sheet.getByLabel("regions").selectOption(["eu", "apac"]);
  await go.click();
  await expect(page).toHaveURL(/\/runs\/run-1$/);
  expect(runBodies[0]?.params).toEqual({ env: "prod", regions: '["eu","apac"]', ticket: "OPS-42", limit: "100" });
});
