import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import { addMember, asNewOwner, call, freshEmail, openEditor, openTeamPane, signIn, signUp, switchTeam } from "./authed";

type Cluster = { name: string; status?: string; lastSeenAt?: string; instances?: string[] };

// Nothing here enrols a cluster, so what each one reports is laid over the real rows.
async function withClusters(page: Page, clusters: Cluster[]) {
  for (const c of clusters) await call(page.context().request, "post", "/api/connectors", { name: c.name });
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const list = (await res.json()) as { name: string }[];
    await route.fulfill({
      response: res,
      json: list.map((row) => {
        const { instances, ...c } = clusters.find((x) => x.name === row.name) ?? { name: row.name };
        return {
          ...row,
          ...c,
          servedInstances: (instances ?? ["local"]).map((argoInstanceId) => ({ argoInstanceId, namespace: "argo", healthy: true })),
        };
      }),
    });
  });
  await page.reload();
}

// openTeamPane lays its own cluster over these, so this pane is opened by hand.
async function openScoping(page: Page) {
  await openHeaderItem(page, "Team settings");
  await page.locator(".settings-item", { hasText: "Dispatch scoping" }).click();
  return page.locator(".team-pane");
}

test.afterEach(({ page }) => page.unrouteAll({ behavior: "ignoreErrors" }));

const grant = (page: Page, name: string, body: Record<string, string>) =>
  call<{ id: string; name: string }[]>(page.context().request, "get", "/api/connectors").then((list) =>
    call(page.context().request, "post", "/api/dispatch-scopes/grants", {
      connectorId: list.find((c) => c.name === name)!.id,
      ...body,
    }),
  );

test("a run permission names its Argo instance only where there are two, and asks before it goes", async ({ context, page }) => {
  await asNewOwner(context, page, `places-${Date.now()}`);
  await withClusters(page, [{ name: "one" }, { name: "two", instances: ["local", "blue"] }]);
  await grant(page, "one", { argoInstanceId: "local", namespace: "argo", role: "editor" });
  await grant(page, "two", { argoInstanceId: "local", namespace: "argo", role: "editor" });
  const pane = await openScoping(page);
  const names = pane.locator(".team-card-name");
  await expect.poll(async () => (await names.allTextContents()).sort()).toEqual(["one / argo", "two / argo (Argo instance local)"]);

  const revoke = pane.getByRole("button", { name: "Revoke Editors and above from one / argo", exact: true });
  await revoke.click();
  const ask = page.getByRole("alertdialog");
  await expect(ask).toContainText("Revoke Editors and above from one / argo?");
  await expect(ask).toContainText("Nothing changes yet");
  await ask.getByRole("button", { name: "Cancel" }).click();
  await expect(names).toHaveCount(2);
  await revoke.click();
  await ask.getByRole("button", { name: "Revoke" }).click();
  await expect(names).toHaveText(["two / argo (Argo instance local)"]);
});

test("two run permissions on a cluster that reports no Argo instance keep their own names", async ({ context, page }) => {
  await asNewOwner(context, page, `unreported-${Date.now()}`);
  await withClusters(page, [{ name: "new", status: "pending", instances: [] }]);
  for (const argoInstanceId of ["local", "blue"]) await grant(page, "new", { argoInstanceId, namespace: "argo", role: "editor" });
  await grant(page, "new", { argoInstanceId: "", namespace: "", role: "admin" });
  const names = (await openScoping(page)).locator(".team-card-name");
  await expect
    .poll(async () => (await names.allTextContents()).sort())
    .toEqual(["new / argo (Argo instance blue)", "new / argo (Argo instance local)", "new / the whole cluster"]);
});

test("a run permission that a wider one covers says so", async ({ context, page }) => {
  const person = freshEmail("covered");
  const viewer = freshEmail("covered-viewer");
  const { email: owner, teamId } = await asNewOwner(context, page, `covered-${Date.now()}`);
  await signUp(context.request, person);
  await signUp(context.request, viewer);
  await signIn(context.request, owner);
  await switchTeam(context.request, teamId);
  await addMember(context.request, teamId, person, "editor");
  await addMember(context.request, teamId, viewer, "viewer");
  const members = await call<{ userId: string; email: string }[]>(context.request, "get", `/api/teams/${teamId}/members`);
  const userId = members.find((m) => m.email === person)!.userId;
  const viewerId = members.find((m) => m.email === viewer)!.userId;
  await withClusters(page, [{ name: "prod" }, { name: "other" }]);
  await grant(page, "prod", { argoInstanceId: "", namespace: "", role: "editor" });
  await grant(page, "prod", { argoInstanceId: "local", namespace: "argo", role: "admin" });
  await grant(page, "prod", { argoInstanceId: "local", namespace: "argo", userId });
  await grant(page, "other", { argoInstanceId: "local", namespace: "argo", role: "admin" });
  const pane = await openScoping(page);
  const card = (name: string) => pane.locator(".team-card", { has: page.getByText(name, { exact: true }) });
  const note = "already covered by Editors and above on the whole cluster";
  await expect(card("prod / argo").locator(".team-grant", { hasText: "Admins and above" })).toContainText(note);
  await expect(card("prod / argo").locator(".team-grant", { hasText: person })).toContainText(note);
  // The wider one is covered by nothing, and a grant on another cluster covers nothing here.
  await expect(pane.getByText("already covered by")).toHaveCount(2);

  // Unticked, a revoke stops nobody and says so. Ticked, it says who still can and who cannot.
  const refuse = pane.getByLabel("Refuse dispatches nobody has been granted");
  const ask = page.getByRole("alertdialog");
  await refuse.click();
  await ask.getByRole("button", { name: "Turn on" }).click();
  await expect(refuse).toBeChecked();
  for (const [name, says] of [
    [`Revoke ${person} from prod / argo`, "They can still start runs there, because Editors and above on the whole cluster covers them."],
    ["Revoke Admins and above from other / argo", "They can no longer start runs there, unless another permission or a group covers them."],
  ]) {
    await page.getByRole("button", { name, exact: true }).click();
    await expect(ask).toContainText(says);
    await ask.getByRole("button", { name: "Cancel" }).click();
  }

  // Triggers there are checked against the row, so it stays while the whole cluster is granted.
  for (const who of ["Admins and above", person]) {
    await page.getByRole("button", { name: `Revoke ${who} from prod / argo`, exact: true }).click();
    await ask.getByRole("button", { name: "Revoke" }).click();
    await expect(ask).toHaveCount(0);
  }
  const empty = card("prod / argo");
  await expect(empty).toContainText("Editors and above, from the whole cluster");
  await expect(empty).not.toContainText("Nobody yet.");
  await expect(empty).not.toContainText("Viewer:");
  await grant(page, "prod", { argoInstanceId: "", namespace: "", userId: viewerId });
  await page.reload();
  // The server lists the two in no fixed order.
  await expect(empty).toContainText(
    new RegExp(`(${viewer}, Editors and above|Editors and above, ${viewer}), from the whole cluster`),
  );
  await expect(empty).toContainText("from the whole cluster. Viewer: can only start workflows shared with them as Can run.");

  // The dialog says nobody holds a grant only when that is so.
  const remove = empty.getByRole("button", { name: /^Remove( namespace)?$/ });
  await expect(remove).toHaveText("Remove namespace");
  const says = async (text: string) => {
    await remove.click();
    await expect(ask).toContainText(text);
    await ask.getByRole("button", { name: "Cancel" }).click();
  };
  await says("People allowed on the whole cluster can still run there. Triggers there stop.");
  await refuse.click();
  await expect(refuse).not.toBeChecked();
  await says("This namespace has no permission of its own, so nothing that runs today changes.");
  await refuse.click();
  await ask.getByRole("button", { name: "Turn on" }).click();
  await expect(refuse).toBeChecked();

  for (const who of [viewer, "Editors and above"]) {
    await page.getByRole("button", { name: `Revoke ${who} from prod / the whole cluster`, exact: true }).click();
    await ask.getByRole("button", { name: "Revoke" }).click();
    await expect(ask).toHaveCount(0);
  }
  await expect(card("prod / the whole cluster")).toHaveCount(0);
  await expect(empty).toContainText("Nobody yet.");
  await expect(empty).not.toContainText("from the whole cluster");
  await expect(remove).toHaveText("Remove");
  await says("Nobody holds a grant on it, so nothing that runs today changes.");
});

test("the cluster button says what it waits for, in words, at laptop width", async ({ context, page }) => {
  await page.setViewportSize({ width: 1366, height: 768 });
  await asNewOwner(context, page, `chip-${Date.now()}`);
  const words = page.locator(".topbar .tb-where-name");
  const dot = page.locator(".topbar .tb-where .tb-dot");
  await expect(words).toHaveText("Connect a cluster");
  const state: Cluster = { name: "prod", status: "pending" };
  await withClusters(page, [state]);
  for (const [status, says] of [["pending", "Waiting for prod"], ["offline", "Offline: prod"], ["online", "prod"]]) {
    state.status = status;
    await page.reload();
    await expect(words).toHaveText(says);
    await expect(words).toBeVisible();
    await expect(dot).toHaveAttribute("data-health", status);
  }
});

test("an offline cluster says what happens to runs and links to the alert", async ({ context, page }) => {
  await asNewOwner(context, page, `offline-${Date.now()}`);
  await withClusters(page, [{ name: "prod", status: "offline", lastSeenAt: new Date(Date.now() - 3 * 3600_000).toISOString() }]);
  await openHeaderItem(page, "Clusters");
  const hint = page.locator(".connector-hint-offline");
  await expect(hint).toContainText("cannot start new runs here until it is back");
  await hint.getByRole("button", { name: "Choose who is alerted when a cluster goes offline" }).click();
  await expect(page).toHaveURL(/\/settings\/notifications$/);
  await expect(page.getByText("Alert when a cluster goes offline")).toBeVisible();
});

test("Run with no cluster tells an editor who can add one, and Team settings how to join a team", async ({ context, page }) => {
  const editor = freshEmail("editor");
  const { email: owner, teamId } = await asNewOwner(context, page, `joins-${Date.now()}`);
  await signUp(context.request, editor);
  await signIn(context.request, owner);
  await addMember(context.request, teamId, editor, "editor");
  await signIn(context.request, editor);
  await switchTeam(context.request, teamId);
  await openEditor(page);
  await page.locator(".topbar .tb-where").click();
  const banner = page.locator(".connector-run-intent");
  await expect(banner).toContainText("Ask an owner or admin of this team to add one, then press Run. Your workflow is kept.");
  await expect(banner).not.toContainText("below");

  await openHeaderItem(page, "Team settings");
  await openTeamPane(page, "Team");
  await expect(page.locator(".team-rail")).toContainText(`ask one of its owners or admins to invite ${editor}`);
});
