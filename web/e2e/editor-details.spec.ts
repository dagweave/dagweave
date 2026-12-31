import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

async function open(page: Page, path = "/") {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(path);
}

async function create(page: Page, extra: Record<string, unknown> = {}) {
  const res = await page.request.post("/api/workflows", {
    data: {
      name: `details-${Date.now()}`,
      nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 0 } }],
      edges: [],
      ...extra,
    },
  });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

test("a scheduled workflow says when it runs and has Run beside Deploy schedule", async ({ page }) => {
  const id = await create(page, { kind: "CronWorkflow", cron: { schedule: "0 2 * * *" } });
  await open(page, `/workflows/${id}`);
  await expect(page.locator(".starts-line")).toHaveText("Runs at 02:00 every day (UTC) once deployed.");
  await expect(page.getByRole("button", { name: "Deploy schedule" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Run", exact: true })).toHaveAccessibleDescription(
    /schedule is not changed/,
  );
});

// What the server says is deployed: 05:00 UTC and running, but for what a test changes.
const deployedAs = (extra: Record<string, unknown> = {}) => ({
  connectorId: "c1",
  namespace: "argo",
  name: "nightly",
  schedules: ["0 5 * * *"],
  runsPerMonth: 30,
  timezone: "",
  suspended: false,
  installedAt: new Date().toISOString(),
  ...extra,
});
const next5 = /^Runs at 05:00 every day \(UTC\)\. Next: .*05:00$/;

for (const [what, cron, deployed, says] of [
  ["the same schedule", {}, [{}], next5],
  ["UTC by name", { timezone: "UTC" }, [{}], next5],
  ["a stray space", { schedule: " 0 5 * * * ", timezone: " " }, [{}], next5],
  ["a blank row beside the schedule", { schedules: [" "] }, [{}], next5],
  ["another time", {}, [{ schedules: ["0 2 * * *"] }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["another timezone", { timezone: "Europe/Paris" }, [{}], "Runs at 05:00 every day (Europe/Paris) once deployed again."],
  ["a timezone taken away", {}, [{ timezone: "Europe/Paris" }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["resumed since", {}, [{ suspended: true }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["suspended since", { suspend: true }, [{}], "Schedule is turned off once deployed again"],
  ["suspended in both", { suspend: true }, [{ suspended: true }], "Schedule is turned off"],
  ["one of two clusters behind", {}, [{}, { timezone: "Asia/Tokyo" }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["a timezone nobody recorded", {}, [{ timezone: null }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["a suspend nobody recorded", {}, [{ suspended: null }], "Runs at 05:00 every day (UTC) once deployed again."],
  ["turned off, and nobody recorded what is deployed", { suspend: true }, [{ suspended: null }], "Schedule is turned off once deployed again"],
  ["a schedule cleared since", { schedule: "" }, [{}], "No schedule once deployed again"],
  ["no schedule in either", { schedule: "" }, [{ schedules: null }], "No schedule set"],
  ["no schedule, not deployed", { schedule: "" }, [], "Schedule not deployed"],
  ["turned off, not deployed", { suspend: true }, [], "Schedule is turned off"],
] as [string, Record<string, unknown>, Record<string, unknown>[], string | RegExp][]) {
  test(`what starts a schedule is told by what is deployed: ${what}`, async ({ page }) => {
    await page.route("**/api/workflows/*/deploy-schedule", (route) =>
      route.fulfill({ json: { schedules: deployed.map(deployedAs) } }),
    );
    const id = await create(page, { kind: "CronWorkflow", cron: { schedule: "0 5 * * *", ...cron } });
    await open(page, `/workflows/${id}`);
    await expect(page.locator(".starts-line")).toHaveText(says);
  });
}

test("a schedule is read again after settings, and not guessed when the read fails", async ({ page }) => {
  let suspended = false;
  let down = false;
  await page.route("**/api/workflows/*/deploy-schedule", (route) =>
    down ? route.fulfill({ status: 500, json: { error: "down" } }) : route.fulfill({ json: { schedules: [deployedAs({ suspended })] } }),
  );
  const id = await create(page, { kind: "CronWorkflow", cron: { schedule: "0 5 * * *" } });
  await open(page, `/workflows/${id}`);
  const line = page.locator(".starts-line");
  await expect(line).toHaveText(next5);
  await openHeaderItem(page, "Resources");
  await expect(page).toHaveURL(/\/settings/);
  await page.waitForLoadState("networkidle");
  suspended = true;
  await page.goBack();
  await expect(line).toHaveText("Runs at 05:00 every day (UTC) once deployed again.");
  down = true;
  await page.reload();
  await expect(line).toHaveText("Couldn't check where this schedule is deployed");
});

test("the phone view says what starts the workflow", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  const id = await create(page);
  await open(page, `/workflows/${id}`);
  await expect(page.locator(".phone-wf .starts-line")).toHaveText("Runs when someone starts it");
  await expect(page.locator(".starts-line:visible")).toHaveCount(1);
});

test("with no workflow open, leaving settings goes to Workflows", async ({ page }) => {
  await open(page, "/settings");
  await page.getByRole("button", { name: "Back to Workflows" }).press("Enter");
  await expect(page).toHaveURL(/\/workflows$/);
});

test("an empty list row blocks Add step and says so", async ({ page }) => {
  await open(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await page.locator(".node-picker-name").filter({ hasText: /^Container$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill("busybox:1.36");
  const add = dialog.getByRole("button", { name: "Add step" });
  await expect(add).toBeEnabled();
  await dialog.locator("#root_args .rjsf-array-add, #root_args__add, .btn-add").first().click();
  await expect(dialog.getByText("Fill in or remove the empty row").first()).toBeVisible();
  await expect(dialog.locator("#root_args_0")).toHaveAttribute("aria-invalid", "true");
  await expect(add).toBeDisabled();
  await dialog.locator("#root_args_0").fill("-c");
  await expect(add).toBeEnabled();
});

test("the empty-canvas hint leaves the trigger panel once there is a step", async ({ page }) => {
  const id = await create(page, { trigger: { kind: "manual", position: { x: 0, y: -200 } } });
  await open(page, `/workflows/${id}`);
  await page.locator(".wf-trigger-node").click();
  await expect(page.locator(".trigger-panel")).toBeVisible();
  await expect(page.locator(".trigger-panel")).not.toContainText("Add the first step");
});

test("with no cluster, Test and the header say to connect one", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const id = await create(page);
  await open(page, `/workflows/${id}`);
  await expect(page.locator(".tb-where-name")).toBeVisible();
  await expect(page.locator(".tb-where-name")).toHaveText("Connect a cluster");
  await page.locator(".tb-test").click();
  const panel = page.locator(".trp-target");
  await expect(panel).toContainText("Connect a cluster to run this.");
  await expect(panel.getByRole("button", { name: "Connect a cluster" })).toBeVisible();
  await expect(page.locator(".trp-run")).toBeDisabled();
});

test("the repo port says what it is for", async ({ page }) => {
  const id = await create(page, {
    nodes: [{ id: "n1", typeId: "run-script", config: { image: "alpine:3.20", source: "ls" }, position: { x: 0, y: 0 } }],
  });
  await open(page, `/workflows/${id}`);
  await expect(
    page.getByLabel("Repository files, optional. Connect a checkout step here."),
  ).toBeAttached();
});

const script = (id: string, x: number, config: Record<string, unknown> = {}) => ({
  id,
  typeId: "run-script",
  name: id,
  config: { language: "sh", source: "ls", ...config },
  position: { x, y: 0 },
});
const after = (a: string, b: string) => ({
  id: `${a}-${b}`,
  kind: "control",
  from: { nodeId: a, port: "run-after" },
  to: { nodeId: b, port: "run-after" },
});
const section = (page: Page, title: string) =>
  page.locator("aside.inspector .insp-section").filter({ has: page.locator(".insp-section-title", { hasText: title }) });
const select = (page: Page, id: string) => page.locator(`.react-flow__node[data-id="${id}"] .wf-node`).click();

test("a condition offers only the outputs of steps that run before this one", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 800 });
  const id = await create(page, {
    nodes: [script("first", 0), script("second", 320), script("third", 640, {}), script("apart", 960)],
    edges: [after("first", "second"), after("second", "third")],
  });
  await open(page, `/workflows/${id}`);
  await select(page, "third");
  await section(page, "Only run this when").locator(".insp-section-title").click();
  const options = page.getByLabel("Use the output of a previous step").locator("option");
  await expect(options.filter({ hasText: "first →" })).not.toHaveCount(0);
  await expect(options.filter({ hasText: "second →" })).not.toHaveCount(0);
  await expect(options.filter({ hasText: "apart →" })).toHaveCount(0);

  // The section stays open from one step to the next.
  await select(page, "first");
  await expect(section(page, "Only run this when")).toContainText("No step runs before this one. Connect one first.");
  await expect(page.getByLabel("Use the output of a previous step")).toHaveCount(0);
});

test("an input from another step is called an input name and says when nothing feeds it", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 800 });
  const id = await create(page, {
    nodes: [script("first", 0), script("second", 320, { params: ["rows", "other"] })],
    edges: [{ id: "d", kind: "data", from: { nodeId: "first", port: "result" }, to: { nodeId: "second", port: "rows" } }],
  });
  await open(page, `/workflows/${id}`);
  await select(page, "second");
  const inspector = page.locator("aside.inspector");
  await expect(inspector).toContainText("Inputs from other steps");
  await expect(inspector).toContainText("drag from the result dot of the step that makes it to this input");
  const fed = inspector.getByRole("textbox", { name: "Input name 1" });
  const unfed = inspector.getByRole("textbox", { name: "Input name 2" });
  await expect(fed).toHaveAttribute("placeholder", "e.g. rows");
  await expect(unfed).toHaveAccessibleDescription(/Not connected yet/);
  await expect(fed).not.toHaveAccessibleDescription(/Not connected yet/);
});

test("the workflow menu opens the triggers for this workflow", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 800 });
  const id = await create(page);
  await open(page, `/workflows/${id}`);
  await expect(page.locator(".name-input")).toHaveValue(/details-/);
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await page.getByRole("menuitem", { name: "Triggers for this workflow" }).click();
  await expect(page).toHaveURL(new RegExp(`/triggers\\?workflow=${id}$`));

  await open(page, "/");
  await page.evaluate(() => localStorage.removeItem("dagweave:draft:v1"));
  await page.reload();
  await page.getByRole("button", { name: "Workflow actions" }).click();
  await expect(page.getByRole("menuitem", { name: "Runs" }).first()).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Triggers for this workflow" })).toHaveCount(0);
});

test("an empty input row is named in words", async ({ page }) => {
  await open(page);
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
  await page.locator(".node-picker-name").filter({ hasText: /^Script$/ }).click();
  const dialog = page.locator(".node-config");
  await dialog.locator("fieldset#root_params .rjsf-array-add, #root_params__add, #root_params .btn-add").first().click();
  await expect(dialog.getByText("Input 1: give it a name or remove it.").first()).toBeVisible();
  await expect(dialog).not.toContainText(".params.0");
});

test("deleting a step another one reads says what lost its input, and Run asks for it", async ({ page }) => {
  const script = { language: "sh", source: "echo hi" };
  const id = await create(page, {
    nodes: [
      { id: "a", typeId: "run-script", name: "gen-orders", config: script, position: { x: 0, y: 0 } },
      { id: "b", typeId: "run-script", name: "join-report", config: { ...script, params: ["payload"] }, position: { x: 320, y: 0 } },
      { id: "c", typeId: "run-script", name: "sum-orders", config: script, position: { x: 0, y: 160 } },
    ],
    edges: [{ id: "e", kind: "data", from: { nodeId: "a", port: "result" }, to: { nodeId: "b", port: "payload" } }],
  });
  await open(page, `/workflows/${id}`);
  const validity = page.locator(".canvas-validity");
  await expect(page.locator('.react-flow__node[data-id="b"]')).toBeVisible();
  await expect(validity).toHaveCount(0);
  await page.locator('.react-flow__node[data-id="a"]').click();
  await page.keyboard.press("Delete");
  const toast = page.locator(".undo-toast");
  await expect(toast).toContainText("Deleted gen-orders. join-report used its result as payload, and now gets nothing.");
  await validity.click();
  const asked = page.getByText('Connect payload to the "join-report" step.');
  await expect(asked).toBeVisible();
  await toast.getByRole("button", { name: "Undo" }).click();
  await expect(asked).toHaveCount(0);
  await expect(validity).toHaveCount(0);
});
