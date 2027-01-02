// The Sign-in pane reads the connection again whenever the window gets focus. A read that
// started before a change and lands after it holds the old connection, which must not come back.
import { test, expect, type Locator, type Page } from "@playwright/test";
import { asNewOwner, apiFetch, openTeamPane } from "./authed";

const path = (suffix: string) => (url: URL) => new RegExp(`/api/teams/[^/]+/${suffix}$`).test(url.pathname);

function gate() {
  let open = () => {};
  const opened = new Promise<void>((resolve) => (open = resolve));
  return { open, opened };
}

// Takes the answer to the next read of the connection and keeps it back until release, which
// returns once the pane is through with that read.
async function holdRead(page: Page) {
  const { open, opened } = gate();
  const { open: take, opened: taken } = gate();
  let held = false;
  await page.route(path("sso"), async (route) => {
    if (held || route.request().method() !== "GET") return route.fallback();
    held = true;
    const response = await route.fetch();
    take();
    await opened;
    await route.fulfill({ response });
  });
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await taken;
  return async () => {
    // The pane reads the groups when it is done with the connection.
    const done = page.waitForResponse((r) => path("groups")(new URL(r.url())));
    open();
    await (await done).finished();
  };
}

async function connected(page: Page, teamId: string, domain: string): Promise<Locator> {
  const saved = await apiFetch(page.context().request, "put", `/api/teams/${teamId}/sso`, { domain });
  expect(saved.status(), await saved.text()).toBe(200);
  const pane = await openTeamPane(page, "Sign-in");
  await expect(pane.getByLabel("Workspace domain")).toHaveValue(domain);
  return pane;
}

test("a read from before a save does not bring the old domain back", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Saves over a read");
  const pane = await connected(page, teamId, `old-${teamId}.test`);
  const domain = pane.getByLabel("Workspace domain");

  const release = await holdRead(page);
  await domain.fill(`new-${teamId}.test`);
  await pane.getByRole("button", { name: "Save domain" }).click();
  await expect(pane.getByRole("button", { name: "Remove Google sign-in" })).toBeVisible();
  await expect(pane.getByText(`@new-${teamId}.test address`)).toBeVisible();
  await release();
  await expect(pane.getByText(`@new-${teamId}.test address`)).toBeVisible();
  await expect(domain).toHaveValue(`new-${teamId}.test`);

  const release2 = await holdRead(page);
  await pane.getByLabel("Disconnect machines after").selectOption("14");
  await expect(pane.getByLabel("Disconnect machines after")).toHaveValue("14");
  await release2();
  await expect(pane.getByLabel("Disconnect machines after")).toHaveValue("14");
});

test("a read from before a removal does not bring the connection back", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Removes over a read");
  const pane = await connected(page, teamId, `gone-${teamId}.test`);

  const release = await holdRead(page);
  const remove = pane.getByRole("button", { name: "Remove Google sign-in" });
  await remove.click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(remove).toHaveCount(0);
  await release();
  await expect(remove).toHaveCount(0);
  await expect(pane.getByLabel("Workspace domain")).toHaveValue("");
});

// Nothing here can prove a domain, so the server's part is played for the switch.
test("a read from before the switch does not turn it back", async ({ context, page }) => {
  await asNewOwner(context, page, "Switches over a read");
  const connection = {
    provider: "google", domain: "acme.example", adminSubject: "", verified: true, enforced: false,
    machineSignInDays: 7, providers: [{ id: "google", name: "Google Workspace" }],
  };
  await page.route(path("sso"), (route) => route.fulfill({ json: connection }));
  await page.route(path("sso/enforced"), (route) => {
    connection.enforced = true;
    return route.fulfill({ json: connection });
  });
  const pane = await openTeamPane(page, "Sign-in");
  const required = pane.getByRole("checkbox", { name: "Require Google sign-in for this team" });
  await expect(required).toBeEnabled();
  const old = { ...connection };
  const { open, opened } = gate();
  let held = false;
  await page.route(path("sso"), async (route) => {
    if (held) return route.fallback();
    held = true;
    await opened;
    await route.fulfill({ json: old });
  });
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect.poll(() => held).toBe(true);
  await required.click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Require and sign out" }).click();
  await expect(required).toBeChecked();
  const done = page.waitForResponse((r) => path("groups")(new URL(r.url())));
  open();
  await (await done).finished();
  await expect(required).toBeChecked();
});

test("a read that lands during a save that fails keeps the message and the saved domain", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Fails over a read");
  const pane = await connected(page, teamId, `kept-${teamId}.test`);
  const { open, opened } = gate();
  await page.route(path("sso"), async (route) => {
    if (route.request().method() !== "PUT") return route.fallback();
    await opened;
    await route.fulfill({ status: 409, json: { error: "Another team has that domain." } });
  });

  const release = await holdRead(page);
  const put = page.waitForRequest((r) => r.method() === "PUT");
  await pane.getByLabel("Workspace domain").fill("taken.test");
  await pane.getByRole("button", { name: "Save domain" }).click();
  await put;
  const settled = release();
  open();
  await settled;
  await expect(pane.getByText("Another team has that domain.")).toBeVisible();
  await expect(pane.getByText(`@kept-${teamId}.test address`)).toBeVisible();
  await expect(pane.getByLabel("Workspace domain")).toHaveValue("taken.test");
});
