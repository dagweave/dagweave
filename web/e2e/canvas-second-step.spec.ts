import { test, expect, type Page } from "@playwright/test";

// fitView runs once at init and frames the first trigger at maxZoom, so the step
// added after it lands 160 flow units lower, which is 320px at that zoom, well
// below a 670px pane. The card is drawn and wired and the user cannot see it.
// Adding a step is a request to see it, so a card that
// would land outside the pane pulls the viewport the shortest distance that
// shows it; one that is already on screen leaves the viewport alone.

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

async function addRunContainer(page: Page, image: string) {
  if ((await page.locator(".wf-trigger-node").count()) === 0) {
    await page
      .locator(".canvas-empty")
      .getByRole("button", { name: "Add a trigger" })
      .click();
    await expect(page.locator(".node-picker")).toBeVisible();
    await pickItem(page, "Manually").click();
    await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  }
  const before = await page.locator(".react-flow__node").count();
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await expect(page.locator(".node-picker")).toBeVisible();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await expect(dialog).toBeVisible();
  await dialog.locator("#root_image").fill(image);
  await dialog.getByRole("button", { name: "Add step" }).click();
  await expect(page.locator(".react-flow__node")).toHaveCount(before + 1);
  // The reveal pan is one frame behind the card; settle before measuring it.
  await page.waitForTimeout(300);
}

function lastCard(page: Page) {
  return page.locator(".react-flow__node").last();
}

// The transform React Flow writes for the current pan/zoom, as the user left it.
function viewportTransform(page: Page) {
  return page
    .locator(".react-flow__viewport")
    .evaluate((el) => getComputedStyle(el).transform);
}

test("a second step added through the UI is inside the visible pane", async ({
  page,
}) => {
  await openBlank(page);
  await addRunContainer(page, "alpine:1");
  await addRunContainer(page, "alpine:2");

  await expect(page.locator(".wf-node")).toHaveCount(2);
  const card = await lastCard(page).boundingBox();
  const pane = await page.locator(".canvas-wrap").boundingBox();
  if (!card || !pane) throw new Error("no card or no pane");

  // What the user can actually see, not what the DOM contains.
  expect(card.y).toBeGreaterThanOrEqual(pane.y);
  expect(card.y + card.height).toBeLessThanOrEqual(pane.y + pane.height);
  expect(card.x).toBeGreaterThanOrEqual(pane.x);
  expect(card.x + card.width).toBeLessThanOrEqual(pane.x + pane.width);
});

test("a fifth step is inside the pane too, so the fix is not sized for step two", async ({
  page,
}) => {
  await openBlank(page);
  for (const image of ["alpine:1", "alpine:2", "alpine:3", "alpine:4", "alpine:5"]) {
    await addRunContainer(page, image);
  }

  await expect(page.locator(".wf-node")).toHaveCount(5);
  const card = await lastCard(page).boundingBox();
  const pane = await page.locator(".canvas-wrap").boundingBox();
  if (!card || !pane) throw new Error("no card or no pane");

  expect(card.y).toBeGreaterThanOrEqual(pane.y);
  expect(card.y + card.height).toBeLessThanOrEqual(pane.y + pane.height);
});

// Somewhere on this screen that is bare canvas: grabbing a card would drag the card.
async function paneGrip(page: Page) {
  const box = await page.locator(".react-flow__pane").boundingBox();
  if (!box) throw new Error("no canvas");
  const grip = await page.evaluate(
    ({ x, y, w, h }) => {
      for (let dy = h - 80; dy > 80; dy -= 9) {
        for (let dx = 60; dx < w - 60; dx += 9) {
          const el = document.elementFromPoint(x + dx, y + dy);
          if (el?.classList.contains("react-flow__pane")) return { x: x + dx, y: y + dy };
        }
      }
      return null;
    },
    { x: box.x, y: box.y, w: box.width, h: box.height },
  );
  if (!grip) throw new Error("no bare canvas to grab");
  return grip;
}

test("a step that lands on screen leaves a viewport the user chose alone", async ({
  page,
}) => {
  await openBlank(page);
  await addRunContainer(page, "alpine:1");

  // Zoomed out and dragged up, there is room below the last card for the next one.
  const zoomOut = page.locator(".react-flow__controls-zoomout");
  for (let i = 0; i < 4; i++) await zoomOut.click();
  await page.waitForTimeout(400);
  const grip = await paneGrip(page);
  await page.mouse.move(grip.x, grip.y);
  await page.mouse.down();
  await page.mouse.move(grip.x, grip.y - 220, { steps: 8 });
  await page.mouse.up();
  await page.waitForTimeout(400);
  const before = await viewportTransform(page);

  await addRunContainer(page, "alpine:2");
  await expect(page.locator(".wf-node")).toHaveCount(2);

  const card = await lastCard(page).boundingBox();
  const pane = await page.locator(".canvas-wrap").boundingBox();
  if (!card || !pane) throw new Error("no card or no pane");
  expect(card.y + card.height).toBeLessThanOrEqual(pane.y + pane.height);
  expect(await viewportTransform(page)).toBe(before);
});
