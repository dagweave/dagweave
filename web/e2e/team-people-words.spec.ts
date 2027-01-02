// What the People pane says when an account or a role change gets in the way.
import { test, expect, type Page } from "@playwright/test";

const TEAM = { id: "t1", name: "Acme", personal: false };
const MEMBERS = [
  { userId: "u-me", email: "me@example.com", role: "owner" },
  { userId: "u-ada", email: "ada@example.com", role: "editor" },
];

async function openTeam(page: Page) {
  await page.route(
    (url) => url.pathname === "/api/teams",
    (route) => route.fulfill({ json: { teams: [{ ...TEAM, role: "owner", can: { create: true, write: true, run: true, delete: true, manage: true } }], activeTeamId: TEAM.id } }),
  );
  await page.route(
    (url) => url.pathname === "/api/teams/t1/members",
    (route) => {
      if (route.request().method() === "POST") {
        return route.fulfill({ status: 404, json: { error: "No Dagweave account uses that email. Invite them instead." } });
      }
      return route.fulfill({ json: MEMBERS });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/teams/t1/invites",
    (route) => {
      return route.fulfill({
        json: [{ id: "i1", email: "bob@example.com", role: "viewer", expiresAt: "2099-01-01T00:00:00Z" }],
      });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/settings/people");
  const dialog = page.getByRole("region", { name: "Team settings" });
  await expect(dialog).toBeVisible();
  return dialog;
}

test("Invite for someone with no account sends them an invite instead", async ({ page }) => {
  const dialog = await openTeam(page);
  const posted: string[] = [];
  await page.route(
    (url) => url.pathname === "/api/teams/t1/invites",
    (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      posted.push(route.request().postDataJSON().email);
      return route.fulfill({
        json: { id: "i2", email: "new@example.com", role: "editor", link: "http://x/invite?token=t", mail: "sent" },
      });
    },
  );
  await expect(dialog.getByRole("button", { name: "Invite", exact: true })).toBeDisabled();
  await dialog.getByPlaceholder("Email address").fill("new@example.com");
  await dialog.getByRole("button", { name: "Invite", exact: true }).click();
  await expect(dialog.getByRole("status")).toContainText("Invitation emailed to new@example.com.");
  await expect(dialog).not.toContainText("No Dagweave account");
  expect(posted).toEqual(["new@example.com"]);
});

test("roles say what they can do, and making someone an owner asks first", async ({ page }) => {
  const dialog = await openTeam(page);
  await expect(dialog.locator(".team-role-notes")).toContainText("Builds, saves and runs workflows");
  let changed = 0;
  await page.route(
    (url) => url.pathname === "/api/teams/t1/members/u-ada",
    (route) => {
      changed++;
      return route.fulfill({ status: 204, body: "" });
    },
  );
  await dialog.getByLabel("Role for ada@example.com").selectOption("owner");
  const confirm = page.getByRole("alertdialog", { name: "Make ada@example.com an owner?" });
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "Cancel" }).click();
  expect(changed).toBe(0);
});

const ASK = "Remove ada@example.com?";
const RUN = { objectType: "namespace", objectId: "s1", name: "argo", relation: "dispatcher", clusterName: "prod", namespace: "argo" };
const WHOLE = { objectType: "connector", objectId: "c1", name: "prod", relation: "dispatcher", clusterName: "prod" };
const NEEDS = [
  { id: "t1", type: "webhook", workflowId: "w1", workflowName: "deploy-site" },
  { id: "t2", type: "s3", workflowId: "w2", workflowName: "nightly-etl" },
  { id: "t3", type: "sns", workflowId: "w3", workflowName: "page-oncall" },
  { id: "t4", type: "github", workflowId: "w4", workflowName: "build-image" },
];
const TEMPLATE = { objectType: "template", objectId: "base", name: "base", relation: "deleter" };
const EMPTY = { shares: [], blocking: [], tokens: [] };
const REMOVAL = {
  shares: [RUN, WHOLE, TEMPLATE],
  blocking: [{ ...RUN, triggers: NEEDS }],
  tokens: [{ id: "k1", name: "ci" }],
};
const GROUPS = [{ id: "g1", teamId: "t1", name: "ops", source: "manual", memberCount: 1 }];

type Reply = { status?: number; json: unknown };

// Answers what the dialog reads and sends. now can be changed while it is open.
async function openRemoval(page: Page, first: { removal: Reply; groups?: Reply; members?: typeof MEMBERS }) {
  const dialog = await openTeam(page);
  const now = { groups: { json: GROUPS } as Reply, members: MEMBERS, remove: { status: 204, json: "" } as Reply, ...first };
  const sent: unknown[] = [];
  await page.route((url) => url.pathname === "/api/teams/t1/members/u-ada/removal", (r) => r.fulfill(now.removal));
  await page.route((url) => url.pathname === "/api/teams/t1/groups", (r) => r.fulfill(now.groups));
  await page.route((url) => url.pathname === "/api/teams/t1/members", (r) => r.fulfill({ json: now.members }));
  await page.route(
    (url) => url.pathname === "/api/teams/t1/members/u-ada",
    (r) => {
      sent.push(r.request().postDataJSON());
      return r.fulfill(now.remove);
    },
  );
  await dialog.locator(".team-person", { hasText: "ada@example.com" }).getByRole("button", { name: "Remove" }).click();
  const ask = page.getByRole("alertdialog", { name: ASK });
  return { dialog, ask, remove: ask.getByRole("button", { name: "Remove", exact: true }), now, sent };
}

test("a removal sends what was handed over, to people and to groups", async ({ page }) => {
  const { ask, remove, sent } = await openRemoval(page, { removal: { json: REMOVAL } });
  await expect(ask.locator(".removal-required")).toContainText("These triggers run with this person's permission.");
  await expect(ask.locator(".removal-required .removal-triggers li")).toHaveText([
    "Webhook for deploy-site",
    "S3 trigger for nightly-etl",
    "SNS trigger for page-oncall",
    "GitHub trigger for build-image",
  ]);
  await expect(ask.locator(".removal-row", { hasText: "the whole cluster" })).toContainText("Permission to run");
  // What blocks is listed once.
  await expect(ask.locator(".removal-row", { hasText: "prod / argo" })).toHaveCount(1);
  await ask.getByLabel("Hand over permission to run in prod / argo to").selectOption({ label: "ops" });
  await ask.getByLabel("Hand over template base (Can delete) to").selectOption({ label: "me@example.com" });
  await remove.click();
  await expect(ask).toHaveCount(0);
  await expect(page.getByText("ada@example.com was removed.")).toBeVisible();
  expect(sent).toEqual([{ handOver: [
    { objectType: "namespace", objectId: "s1", relation: "dispatcher", groupId: "g1" },
    { objectType: "template", objectId: "base", relation: "deleter", userId: "u-me" },
  ] }]);
});

for (const [what, broken] of [
  ["what they hold", { removal: { status: 500, json: { error: "store is down" } } }],
  ["the groups", { removal: { json: EMPTY }, groups: { status: 500, json: { error: "store is down" } } }],
] as const) {
  test(`nobody is removed while ${what} can't be read`, async ({ page }) => {
    const { ask, remove, now, sent } = await openRemoval(page, broken);
    await expect(ask.getByRole("alert")).toContainText("store is down");
    await expect(remove).toBeDisabled();
    await remove.click({ force: true });
    expect(sent).toEqual([]);
    now.removal = { json: EMPTY };
    now.groups = { status: 404, json: { error: "no groups here" } };
    await ask.getByRole("button", { name: "Try again" }).click();
    await expect(remove).toBeEnabled();
    await expect(ask.getByRole("alert")).toHaveCount(0);
  });
}

test("while it reads or removes, the dialog says so and sends one request", async ({ page }) => {
  const { ask, remove, sent } = await openRemoval(page, { removal: { json: EMPTY } });
  await expect(remove).toBeEnabled();
  await ask.getByRole("button", { name: "Cancel" }).click();
  await expect(ask).toHaveCount(0);

  let answer = () => {};
  const held = new Promise<void>((done) => (answer = done));
  await page.route((url) => url.pathname === "/api/teams/t1/members/u-ada/removal", async (r) => {
    await held;
    await r.fallback();
  });
  await page.route((url) => url.pathname === "/api/teams/t1/members/u-ada", (r) => void sent.push(r.request().method()));
  await page.locator(".team-person", { hasText: "ada@example.com" }).getByRole("button", { name: "Remove" }).click();
  await expect(ask.getByRole("status")).toHaveText("Checking what needs handing over…");
  await expect(remove).toBeDisabled();
  answer();
  await expect(remove).toBeEnabled();
  await remove.click();
  await expect(ask.getByRole("status")).toHaveText("Removing…");
  await remove.click({ force: true });
  await page.keyboard.press("Escape");
  await expect(ask).toBeVisible();
  expect(sent).toEqual(["DELETE"]);
});

test("someone chosen who leaves meanwhile has to be replaced, even on an optional share", async ({ page }) => {
  const zoe = { userId: "u-zoe", email: "zoe@example.com", role: "editor" };
  const { ask, remove, now, sent } = await openRemoval(page, {
    removal: { json: { ...EMPTY, shares: [TEMPLATE] } }, members: [...MEMBERS, zoe],
  });
  const picker = ask.getByLabel("Hand over template base (Can delete) to");
  await picker.selectOption({ label: "zoe@example.com" });
  now.members = MEMBERS;
  now.remove = { status: 404, json: { error: "handOver: that user or group is not part of this team" } };
  await remove.click();
  await expect(ask.getByRole("alert")).toContainText("Something changed while this was open");
  await expect(picker.locator("option:checked")).toHaveText("zoe@example.com can no longer take this over. Choose again…");
  await expect(remove).toBeDisabled();
  now.remove = { status: 204, json: "" };
  await picker.selectOption({ label: "Nobody (delete it)" });
  await remove.click();
  await expect(ask).toHaveCount(0);
  expect(sent.at(-1)).toEqual({ handOver: [] });
});

test("another refusal is shown in the server's words, and the choices stay", async ({ page }) => {
  const { ask, remove, now } = await openRemoval(page, { removal: { json: REMOVAL } });
  const picker = ask.getByLabel("Hand over permission to run in prod / argo to");
  await picker.selectOption({ label: "ops" });
  now.remove = { status: 409, json: { error: "a team must keep at least one owner" } };
  await remove.click();
  await expect(ask.getByRole("alert")).toHaveText("a team must keep at least one owner");
  await expect(picker).toHaveValue("group:g1");
  await expect(remove).toBeEnabled();

  // What they handed over was taken back meanwhile. The list is shorter, and Remove is one press away.
  now.remove = { status: 400, json: { error: "handOver: the person being removed doesn't hold dispatcher on namespace" } };
  now.removal = { json: { ...EMPTY, shares: [TEMPLATE] } };
  await remove.click();
  await expect(ask.getByRole("alert")).toContainText("Something changed while this was open");
  await expect(picker).toHaveCount(0);
  await expect(remove).toBeEnabled();
});

test("a trigger paused in another tab stops blocking", async ({ page }) => {
  const { ask, remove, now } = await openRemoval(page, { removal: { json: REMOVAL } });
  // Read once already: before that, nothing is listening for the way back.
  await expect(ask.locator(".removal-required")).toBeVisible();
  await expect(remove).toBeDisabled();
  now.removal = { json: { ...REMOVAL, blocking: [] } };
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await expect(remove).toBeEnabled();
  await expect(ask.locator(".removal-required")).toHaveCount(0);
});

test("with nobody to take over, the dialog says so", async ({ page }) => {
  const { ask, remove, sent } = await openRemoval(page, {
    removal: { json: REMOVAL }, groups: { json: [] }, members: [MEMBERS[1]],
  });
  await expect(ask).toContainText("Nobody else is on this team to take them over. Invite someone first.");
  await expect(ask.getByRole("combobox")).toHaveCount(0);
  await expect(remove).toBeDisabled();
  await remove.click({ force: true });
  await expect(ask.getByRole("status")).toContainText("choose who takes over 1 more permission");
  expect(sent).toEqual([]);
});

test("a waiting list that can't be read says so, and a refused hand-over keeps the entry", async ({ page }) => {
  const entry = { scopeId: "s1", userId: "u-old", email: "", clusterName: "prod", namespace: "", triggers: NEEDS };
  let list: Reply = { status: 500, json: { error: "store is down" } };
  await page.route((url) => url.pathname === "/api/teams/t1/waiting-permissions", (r) => r.fulfill(list));
  await page.route((url) => url.pathname === "/api/teams/t1/waiting-permissions/hand-over", (r) =>
    r.fulfill({ status: 409, json: { error: "they are back on the team" } }),
  );
  const dialog = await openTeam(page);
  const notice = dialog.getByRole("region", { name: "Permissions waiting for a new holder" });
  await expect(notice.getByRole("alert")).toContainText("store is down");
  list = { json: [entry] };
  await notice.getByRole("button", { name: "Try again" }).click();
  await expect(notice).toContainText("triggers still run with their permission");
  await expect(notice).toContainText("prod / the whole cluster");
  await expect(notice).toContainText("Someone whose account is gone left the team");
  await notice.getByRole("combobox").selectOption({ label: "ada@example.com" });
  await notice.getByRole("button", { name: "Hand over" }).click();
  await expect(notice.getByRole("alert")).toHaveText("they are back on the team");
  await expect(notice.getByRole("combobox")).toHaveValue("user:u-ada");
});

test("the removal dialog says triggers stay on, and warns when the taker is a Viewer", async ({ page }) => {
  const vic = { userId: "u-vic", email: "vic@example.com", role: "viewer" };
  const { ask } = await openRemoval(page, { removal: { json: REMOVAL }, members: [...MEMBERS, vic] });
  await expect(ask).toContainText("Triggers belong to the team, so any they created stay on.");
  await expect(ask.getByRole("link", { name: "Triggers page" })).toHaveAttribute("href", "/triggers");
  const picker = ask.getByLabel("Hand over permission to run in prod / argo to");
  await picker.selectOption({ label: "vic@example.com" });
  await expect(ask.locator(".removal-required")).toContainText(
    "vic@example.com is a Viewer, so they can only start runs on workflows shared with them as Can run or Can edit. Triggers keep running.",
  );
  await ask.getByLabel("Hand over permission to run in prod / the whole cluster to").selectOption({ label: "vic@example.com" });
  await expect(ask.locator(".removal-others")).toContainText(
    "vic@example.com is a Viewer, so they can only start runs on workflows shared with them as Can run or Can edit.",
  );
  // Only a run permission is held back by the role.
  await ask.getByLabel("Hand over template base (Can delete) to").selectOption({ label: "vic@example.com" });
  await expect(ask.getByText("is a Viewer")).toHaveCount(2);
  await picker.selectOption({ label: "me@example.com" });
  await expect(ask.getByText("is a Viewer")).toHaveCount(1);
});
