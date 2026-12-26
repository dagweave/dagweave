import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// The claim journey, from the settings screen a team lands on when the GitHub
// installation is bound, to the page GitHub sends them back to afterwards. Auth is
// off in these runs, so the team roster and the git status both come from
// page.route; what is under test here is the wiring and the guard, not the
// server's own gate, which api/git_installations_test.go covers.

const INSTALL_URL = "https://github.com/apps/dagweave/installations/new";

// GET /api/git/repos: what answered, and the connected accounts that did not.
type RepoList = {
  repos: { owner: string; name: string; fullName: string; defaultBranch?: string }[];
  unreachable: { account: string; reason: "uninstalled" | "refused" }[];
};

type Status = {
  configured: boolean;
  claimable?: boolean;
  canConnect?: boolean;
  accounts?: string[];
  installations?: { id: number; account: string }[];
  installUrl?: string;
};

// Answer the three endpoints the Git-integration modal reads. repos defaults to
// a healthy empty list; pass a body or a status to say what GitHub did instead.
// What GET /api/teams reports for a role (api canFor); the UI gates on this, not on the role name.
function canFor(role: string) {
  const level = ["viewer", "editor", "admin", "owner"].indexOf(role);
  return { create: level >= 1, write: level >= 1, run: level >= 1, delete: level >= 2, manage: level >= 2 };
}

async function mockGit(
  page: Page,
  status: Status,
  role: string,
  repos: RepoList | number = { repos: [], unreachable: [] },
) {
  await page.route("**/api/git/status", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({ json: status })
      : route.fallback(),
  );
  await page.route("**/api/git/repos", (route) =>
    route.request().method() === "GET"
      ? route.fulfill(
          typeof repos === "number"
            ? { status: repos, json: { error: "github said no" } }
            : { json: repos },
        )
      : route.fallback(),
  );
  await page.route("**/api/teams", (route) =>
    route.request().method() === "GET"
      ? route.fulfill({
          json: {
            activeTeamId: "acme",
            teams: [{ id: "acme", name: "Acme", role, personal: false, can: canFor(role) }],
          },
        })
      : route.fallback(),
  );
}

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function gearMenu(page: Page, label: string) {
  await openHeaderItem(page, label);
}

async function openGitIntegration(page: Page) {
  await openBlank(page);
  await gearMenu(page, "Git integration");
  const modal = page.locator(".modal");
  await expect(modal.getByRole("heading", { name: "Git integration" })).toBeVisible();
  return modal;
}

test("an unclaimed team is told what is broken and given the link that fixes it", async ({
  page,
}) => {
  await mockGit(
    page,
    {
      configured: true,
      claimable: true,
      canConnect: true,
      accounts: [],
      installUrl: INSTALL_URL,
    },
    "owner",
  );
  const modal = await openGitIntegration(page);

  // The modal must not say Connected here.
  await expect(modal).toContainText("Not connected");
  await expect(modal).toContainText("to fire GitHub triggers");
  await expect(
    modal.getByRole("link", { name: "Connect a GitHub account" }),
  ).toHaveAttribute("href", INSTALL_URL);
});

// A button that always 403s is worse than no button, so the UI draws the same line.
test("a member without member:manage is not offered the claim", async ({ page }) => {
  await mockGit(
    page,
    {
      configured: true,
      claimable: true,
      canConnect: true,
      accounts: [],
      installUrl: INSTALL_URL,
    },
    "editor",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Not connected");
  await expect(
    modal.getByRole("link", { name: "Connect a GitHub account" }),
  ).toHaveCount(0);
  await expect(modal).toContainText("Only an owner or admin can connect a GitHub account");
});

// Withholding the link beats apologising at the far end of it.
test("a deployment that cannot finish a claim offers no way to start one", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, canConnect: false, accounts: [] },
    "owner",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Not connected");
  await expect(modal).toContainText("isn't set up on our side");
  await expect(modal).toContainText("on our side");
  await expect(
    modal.getByRole("link", { name: "Connect a GitHub account" }),
  ).toHaveCount(0);
  // "Try again in a minute" belongs to a GitHub that went quiet, and GitHub is fine here.
  await expect(modal).not.toContainText("Try again in a minute");
});

// An admin they go and find is just as stuck, so the box speaks before the roster does.
test("a member on a deployment that cannot connect is told that, not to go and ask", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, canConnect: false, accounts: [] },
    "editor",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("isn't set up on our side");
  await expect(modal).not.toContainText("Only an owner or admin");
});

test("a claimed team sees the account it is bound to", async ({ page }) => {
  await mockGit(page, { configured: true, claimable: true, accounts: ["acme"] }, "owner");
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Connected");
  await expect(modal).toContainText("The Dagweave app is installed on acme");
  await expect(
    modal.getByRole("link", { name: "Connect a GitHub account" }),
  ).toHaveCount(0);
  // GitHub would not say where the app lives, so there is nowhere to send anybody.
  await expect(modal.getByRole("link", { name: "Connect another account" })).toHaveCount(
    0,
  );
});

// A team with repos under a second org needs a way back to GitHub.
test("a connected team is offered a second account, and told it keeps the first", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme"], installUrl: INSTALL_URL },
    "owner",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Connected");
  await expect(
    modal.getByRole("link", { name: "Connect another account" }),
  ).toHaveAttribute("href", INSTALL_URL);
  await expect(modal).toContainText("Your other accounts stay connected");
});

test("a team on two accounts is told about both", async ({ page }) => {
  await mockGit(
    page,
    {
      configured: true,
      claimable: true,
      accounts: ["acme", "acme-labs"],
      installUrl: INSTALL_URL,
    },
    "owner",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("The Dagweave app is installed on acme, acme-labs");
});

// Same line as the first claim: adding an account is still member:manage.
test("a member without member:manage is not offered a second account", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme"], installUrl: INSTALL_URL },
    "editor",
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Connected");
  await expect(
    modal.getByRole("link", { name: "Connect another account" }),
  ).toHaveCount(0);
});

test("the whole journey, from the unclaimed settings screen to a bound installation", async ({
  page,
}) => {
  await mockGit(
    page,
    {
      configured: true,
      claimable: true,
      canConnect: true,
      accounts: [],
      installUrl: INSTALL_URL,
    },
    "owner",
  );
  let claimed: { installationId?: number; code?: string } | null = null;
  await page.route("**/api/git/installations/claim", async (route) => {
    claimed = route.request().postDataJSON();
    await route.fulfill({ json: { installationId: 12345678, account: "acme" } });
  });

  const modal = await openGitIntegration(page);
  const origin = new URL(page.url()).origin;
  // Stand in for GitHub, sending them back the way the install flow does.
  await page.route(`${INSTALL_URL}**`, (route) =>
    route.fulfill({
      status: 302,
      headers: {
        location: `${origin}/github/setup?installation_id=12345678&code=gho_frm_github&setup_action=install`,
      },
    }),
  );

  await modal.getByRole("link", { name: "Connect a GitHub account" }).click();
  const card = page.locator(".auth-card");
  await expect(card).toContainText("GitHub sent you back for installation 12345678");
  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("Connected to acme");

  expect(claimed).toEqual({ installationId: 12345678, code: "gho_frm_github" });
});

test("the claim round trip forwards GitHub's installation id and code", async ({
  page,
}) => {
  let claimed: { installationId?: number; code?: string } | null = null;
  await page.route("**/api/git/installations/claim", async (route) => {
    if (route.request().method() !== "POST") {
      await route.fallback();
      return;
    }
    claimed = route.request().postDataJSON();
    await route.fulfill({ json: { installationId: 12345678, account: "acme" } });
  });

  await page.goto(
    "/github/setup?installation_id=12345678&code=gho_frm_github&setup_action=install",
  );
  const card = page.locator(".auth-card");
  await expect(card).toContainText("GitHub sent you back for installation 12345678");

  // Nothing is claimed until somebody presses it: a bare URL must not bind a team.
  expect(claimed).toBeNull();

  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("Connected to acme");

  expect(claimed).toEqual({ installationId: 12345678, code: "gho_frm_github" });
});

test("a redirect with no installation id asks for one and still claims", async ({
  page,
}) => {
  let claimed: { installationId?: number; code?: string } | null = null;
  await page.route("**/api/git/installations/claim", async (route) => {
    claimed = route.request().postDataJSON();
    await route.fulfill({ json: { installationId: 99, account: "acme" } });
  });

  await page.goto("/github/setup?code=gho_frm_github");
  const card = page.locator(".auth-card");
  await expect(card).toContainText("GitHub didn't say which installation you just set up");

  // The id is the tail of the settings URL, so pasting the whole thing works.
  await card
    .getByLabel("Installation")
    .fill("https://github.com/settings/installations/99");
  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("Connected to acme");

  expect(claimed).toEqual({ installationId: 99, code: "gho_frm_github" });
});

test("a redirect with no code says why nothing can be claimed", async ({ page }) => {
  await page.goto("/github/setup?installation_id=12345678&setup_action=update");
  const card = page.locator(".auth-card");
  await expect(card).toContainText("didn't send back an authorization code");
  await expect(card.getByRole("button", { name: "Connect installation" })).toHaveCount(0);
});

test("the claim's refusals are explained in the words of whoever has to act", async ({
  page,
}) => {
  await page.route("**/api/git/installations/claim", (route) =>
    route.fulfill({
      status: 409,
      json: { error: "another team has already claimed this installation" },
    }),
  );

  await page.goto("/github/setup?installation_id=12345678&code=gho_frm_github");
  const card = page.locator(".auth-card");
  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("Another team has already connected that installation");
});

// The cap: its own status, and the way out is a disconnect.
test("a team already at the account cap is told so, and where to disconnect one", async ({
  page,
}) => {
  await page.route("**/api/git/installations/claim", (route) =>
    route.fulfill({
      status: 429,
      json: {
        error:
          "this team already has 10 GitHub accounts connected, which is the most it can have",
      },
    }),
  );

  await page.goto("/github/setup?installation_id=12345678&code=gho_frm_github");
  const card = page.locator(".auth-card");
  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("10 GitHub accounts");
  await expect(card).toContainText("Disconnect one under Git integration in settings");
});

// Whoever reaches this page anyway: off the App's own listing, or from a link sent before the gate.
test("a claim this deployment cannot finish says so without blaming GitHub", async ({
  page,
}) => {
  await page.route("**/api/git/installations/claim", (route) =>
    route.fulfill({
      status: 503,
      json: {
        error:
          "this server isn't set up to connect GitHub accounts yet",
      },
    }),
  );

  await page.goto("/github/setup?installation_id=12345678&code=gho_frm_github");
  const card = page.locator(".auth-card");
  await card.getByRole("button", { name: "Connect installation" }).click();
  await expect(card).toContainText("That's on us, not you");
  await expect(card).toContainText("GitHub kept the access you granted");
  // What a user reads here when GitHub answers 502.
  await expect(card).not.toContainText("GITHUB_APP_CLIENT_ID");
});

// One account answers and one does not.
test("a repo list missing an account names it instead of looking complete", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme", "acme-labs"] },
    "owner",
    {
      repos: [{ owner: "acme", name: "widget", fullName: "acme/widget" }],
      unreachable: [{ account: "acme-labs", reason: "uninstalled" }],
    },
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("acme/widget");
  await expect(modal).toContainText("no longer installed on acme-labs");
  await expect(modal).toContainText("Reconnect it under Git integration");
});

// Nothing came back, and the screen answers for the user's GitHub.
test("a repo list that failed whole is not reported as having no repositories", async ({
  page,
}) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme"] },
    "owner",
    500,
  );
  const modal = await openGitIntegration(page);

  await expect(modal).toContainText("Couldn't load your repositories");
  await expect(modal).not.toContainText("No repositories yet");
});

test("the connect page names the team the installation goes to", async ({ page }) => {
  await mockGit(page, { configured: true }, "owner");
  await page.goto("/github/setup?installation_id=12345678&code=gho_frm_github");
  const card = page.locator(".auth-card");
  await expect(card).toContainText("Connect it to Acme");
  await expect(card.getByTestId("claim-team")).toContainText("It connects to Acme, the team you're working in.");
});

test("a server with no GitHub App says so and links the token route", async ({ page }) => {
  await mockGit(page, { configured: false }, "owner");
  const modal = await openGitIntegration(page);
  await expect(modal).toContainText("This server has no Dagweave GitHub App");
  await expect(modal.getByRole("link", { name: "Pushing with a token" })).toHaveAttribute(
    "href",
    "https://docs.dagweave.com/publishing-to-git/#choose-a-repository",
  );
});

test("each connected repository opens Import on its files", async ({ page }) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme"], installUrl: INSTALL_URL },
    "owner",
    {
      repos: [
        { owner: "acme", name: "flows", fullName: "acme/flows", defaultBranch: "main" },
        { owner: "acme", name: "infra", fullName: "acme/infra", defaultBranch: "trunk" },
      ],
      unreachable: [],
    },
  );
  const modal = await openGitIntegration(page);
  const row = modal.locator(".git-repo-row").filter({ hasText: "acme/infra" });
  await expect(row.getByRole("link", { name: "Open on GitHub" })).toHaveAttribute("href", "https://github.com/acme/infra");
  await row.getByRole("button", { name: "Import" }).click();

  const importer = page.locator(".modal.code");
  await expect(importer.getByRole("button", { name: "From GitHub" })).toHaveClass(/active/);
  await expect(importer.getByLabel("Repository")).toHaveValue("acme/infra");
  await expect(importer.getByLabel("Branch")).toHaveValue("trunk");
});

test("an owner can disconnect an account after seeing which workflows it unlinks", async ({ page }) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["wrong-org"], installations: [{ id: 7, account: "wrong-org" }], installUrl: INSTALL_URL },
    "owner",
  );
  await page.route(
    (url) => url.pathname === "/api/workflows",
    async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      await route.fulfill({
        json: [
          { id: "w1", name: "nightly", git: { repo: "Wrong-Org/flows", path: "wft/nightly.yaml", ref: "main" } },
          { id: "w2", name: "elsewhere", git: { repo: "acme/flows", path: "wft/x.yaml", ref: "main" } },
        ],
      });
    },
  );
  let released = false;
  await page.route("**/api/git/installations/7", async (route) => {
    released = route.request().method() === "DELETE";
    await route.fulfill({ json: { unlinked: 1 } });
  });
  const modal = await openGitIntegration(page);
  await modal.locator(".git-repo-row").filter({ hasText: "wrong-org" }).getByRole("button", { name: "Disconnect" }).click();
  const confirm = modal.locator(".git-disconnect");
  await expect(confirm).toContainText("1 workflow is linked to files on wrong-org");
  await expect(confirm).toContainText("nightly");
  await expect(confirm).not.toContainText("elsewhere");
  await confirm.getByRole("button", { name: "Disconnect wrong-org" }).click();
  await expect(modal).toContainText("Disconnected wrong-org and unlinked 1 workflow.");
  expect(released).toBe(true);
});

test("only an owner is offered Disconnect", async ({ page }) => {
  await mockGit(
    page,
    { configured: true, claimable: true, accounts: ["acme"], installations: [{ id: 7, account: "acme" }] },
    "admin",
  );
  const modal = await openGitIntegration(page);
  const row = modal.locator(".git-repo-row").filter({ hasText: "acme" });
  await expect(row.getByRole("button", { name: "Disconnect" })).toHaveCount(0);
  await expect(row).toContainText("Only an owner can disconnect an account.");
});
