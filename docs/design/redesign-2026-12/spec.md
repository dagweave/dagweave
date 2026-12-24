# Layout redesign, December 2026

Status: proposal for UX review. Spec and static prototypes only; no production code changed.
Scope: information architecture and layout of the web app (web/). Not a new brand: the prototypes use the tokens in web/src/index.css and web/DESIGN.md unchanged.

The previous audit (docs/design/2026-12-app-design-audit.md) polished 18 details and never questioned the layout. This document does. It is built from three things: a measured walk through v0.1.6 at four screen sizes, the owner's verdict, and three user tests by people who had no access to the source.

Owner's verdict on v0.1.6, verbatim:

> Dagweave still feels overall like a ux nightmare. Very busy, no natural flow, doesn't work on anything other than a 4k monitor (due to the aforementioned busyness). Actually useful stuff like the details of a run are in a modal that uses only 1/4 of the screen. I can't even see run logs any more.

## 1. What was measured

Production build, Go API with the in-memory store, 10 imported workflows, 24 mocked runs in every state, one run with 4,200 log lines. Method: web/e2e conventions (standalone build, nix chromium, mocks at the network layer). Tools are in tools/ (fixtures.mjs, capture-before.mjs, capture-after.mjs, make-prototypes.mjs). 19 states at 1280x720, 1366x768, 1440x900 and 1920x1080 are in before/ (76 PNGs, plus metrics.json).

| Finding | 1280x720 | 1366x768 | 1440x900 | 1920x1080 |
|---|---|---|---|---|
| Run modal, share of viewport | 76% | n/a | n/a | 34% to 50% by state |
| Run modal size | 1100x634 | 1100 wide | 1100 wide | 1100x727 |
| Log lines visible on opening a failed run | 0 | 0 | 6 | 15 |
| Scroll needed inside the modal to reach the first log line | 537px | 495px | 378px | 220px |
| Height of the log box once found | 320px, fixed | 320px | 320px | 320px |
| Horizontal scroll anywhere | none | none | none | none |

So the problem is not overflow. It is crowding, and a modal that never grows past 1100px: on a 4K screen it is a postage stamp, on a 1280 laptop it covers three quarters of the screen and the log still sits under the fold. The log box is also a fixed 320px, and all 4,207 lines are in the DOM at once (no windowing).

The settings capture (before/17-settings) shows "Team settings / 404 Not Found" because the seeded server runs with auth off. That is a limit of my environment, not an app finding. Dana's test (auth on) did reach team settings and is used for that area.

### The Git banner, stated plainly

The Git banner can be dismissed and it can be brought back, but only barely. Dismissal is stored per workflow in localStorage (dagweave:git-link-dismissed:<workflowId>), keyed to the link state. After dismissal a 20px pill, "From Git . ci/ci-example.yaml . Show", floats at the top centre of the canvas, under the top bar (before/06-editor-from-git-dismissed). It is not in the header, it is not in any menu, and it sits where the eye does not go. The owner's complaint ("dismissed and never brought back") is right in effect. The redesign puts the indicator in the editor header permanently (section 6).

## 2. Core jobs: clicks and hunting, before and after

"Before" counts are from walking v0.1.6 (my seeded data) or taken from the three testers' reports, marked (T). "After" counts are for the prototypes and the navigation model below. A click that opens a menu counts.

| Job | Before | Where the user hunts | After |
|---|---|---|---|
| Open a workflow you used yesterday | 3: Workflow menu, Workflows, row | The Workflows entry is inside an unlabeled hamburger | 1: Workflows page lists recent first; 2 for an older one (search) |
| Start a workflow | 2: Run, confirm dialog Run | "Run" has a dashed border and a split arrow; the dialog looks like an error | 1 without parameters, 2 with (parameters inline in a popover) |
| Watch it run | 2 (Runs, row), over the editor | Nothing says where the run went | 0 extra: Run lands on the run page |
| See why a run failed | 2: Runs, row, then read the banner | The cause is in the modal only | 0 on the list (cause is a column), 1 to open the page |
| Read the failing step's log | 4+: Runs, row, expand the step, scroll the modal 220 to 537px, then a 320px box | Log is below the fold; "Show all containers", "Download full log" are links, not controls | 1 from the list: the page opens on the failed step, scrolled to the first error |
| Search a log | not possible (T: Marco, "no log viewer") | Only "Filter steps by name" exists | 0 extra: search box in the log toolbar, Enter for next |
| Retry what failed | 3 (T): Runs, row, then pick one of Retry run, Re-run, Retry step | Three near-identical buttons, no explanation | 1 on the list row, or 1 on the page: one primary "Retry from build-image" |
| Find the past runs of one workflow | 4 (T): Runs, By workflow, expand, "Runs for this workflow" | Two places do the same; the second modal resets the date range to 30d | 2: Runs, workflow filter; or 1 from the editor ("Last run failed 12m ago") |
| Compare with the last good run | not possible (T: Marco) | Only a "previous run" chain, diffed as hashes | 1: Changes tab, "Compare with: last successful" |
| Who changed this workflow | 6 (T: Dana) | Answer is in the security audit log; time column cut off | 1: workflow page header and "History" in the workflow menu |
| Run a first workflow with no cluster | 12+ (T: Priya) | Run dialog, helm command to a loopback address, an undocumented CLI | 4: Run, Connect page, copy one command, Run |
| Manage triggers | 2: gear, Triggers; modal 30% of the screen at 1920 | Triggers is under Settings with team items | 1: Triggers in the main navigation |
| Change a team setting (alerts) | 5 (T: Dana) | Gear, Team settings, Notifications is one level deeper than the gear shows | 2: avatar, Settings; Notifications is in the left list |
| Re-open the Git details | 1 but unfindable (tiny pill in the canvas) | See section 1 | 1: chip in the editor header, always there |

## 3. Five biggest changes

1. **Run details become a page, /runs/:id, with a log reader that owns the screen.** At 1280x720 the log pane is 963x512 (53% of the viewport, was 0 visible lines). Steps down the left, logs on the right, the cause on top, one primary retry.
2. **A three-item main navigation: Workflows, Runs, Triggers.** Each is a page with its own URL. Settings, help and theme go behind the avatar. The hamburger Workflow menu and the mixed settings gear are retired.
3. **The editor header loses six things and gains one.** Out: Close, "Opened workflow x", the Test/cluster/Run cluster of dashed buttons (merged into one Run), the theme toggle, the saved indicator as a button, the red badge. In: a Git chip. The inspector opens on the selected step, not on workflow settings.
4. **The runs list answers "what broke and why" without opening anything.** Failure cause is a column, Retry is a row action, filters have counts and survive reloads (in the URL), and grouping by workflow is a toggle, not a second tab.
5. **Land on Workflows, not on a blank canvas.** The first screen says what the product does in a sentence; after sign-in the home is a list of workflows plus what failed lately; the tour becomes an empty state with three starting points and never returns once dismissed.

## 4. Navigation model and screen inventory

### Global header (all pages, 44px)

```
[logo] Workflows  Runs (6)  Triggers                      (cluster chip)  [?]  (avatar)
```

- Three tabs. The red failed count on Runs stays, and is a link to the failed filter.
- The cluster chip shows the active cluster and its health. It opens a small popover (switch cluster, "Manage clusters" links to Settings).
- The avatar menu holds: Settings, Help and tour, Documentation, Theme (light, dark, system), Sign out. Theme moves out of the header: nobody switches it twice a day.
- In the editor the global header stays. The editor has its own page header under it (section 5). Nothing is a "Back to editor" any more, because Runs and Triggers are peers of the editor, not overlays on it.

### What is a page, what is a panel, what is a modal

| Screen | Now | Proposed | URL |
|---|---|---|---|
| Workflows home (list, search, recent, failed lately) | WorkflowsModal | Page | /workflows (and / redirects here after sign-in) |
| Workflow editor | / and /workflows/:id | Page | /workflows/:id |
| Runs list and by-workflow view | page, but entered as "Back to editor" | Page | /runs?status=&range=&workflow=&group= |
| Run details with logs | ExecutionsModal / RunViewer | Page | /runs/:id?step=&q= (anchor #L123) |
| Triggers | TriggersModal | Page (table plus a side panel for edit) | /triggers?workflow= |
| Analysis | page | Merged into Runs, "By workflow" | /analysis redirects to /runs?group=workflow |
| Resources (live cluster objects) | page | Settings, Clusters, "Live objects" | /settings/clusters/live |
| Settings (team, people, notifications, clusters, git, security, tokens, audit, admin, setup) | one modal per item | One page, left list of panes | /settings/:pane (route already exists) |
| Step and workflow inspector | right panel | Stays a panel | none |
| Test run | TestRunPanel | Stays a panel (editor bottom drawer) | none |

### Screen-by-screen verdict on every other modal

| Modal | Verdict | Why |
|---|---|---|
| ExecutionsModal / RunViewer | Page | The reason for this redesign. |
| WorkflowsModal | Page | It is a browse-and-search list; it deserves a URL, a back button and the full width. |
| TriggersModal | Page | A table with five row actions and edit forms; at 1920 it uses 30% of the screen. |
| TeamSettingsModal, SecuritySettingsModal, ApiTokensModal, AuditModal, AdminModal, SetupModal, GitIntegrationModal, ConnectorsModal, ClusterRankModal | Settings pages | Long forms and tables; Audit's time column is clipped at 1280 inside a modal (T: Dana). ClusterRank becomes a section of the Clusters pane. |
| ResourcesModal | Page (Settings, Clusters) | Browse, then open YAML. |
| WorkspaceModal | Page section under Settings, Templates | Same as Workflows. |
| ImportModal | Stays a modal | One decision, then it closes. |
| LibraryModal | Stays a modal for "add step", becomes the empty-state body for "start from a template" | A picker is a modal when it is subordinate to a canvas action. |
| PublishModal (push to Git) | Stays a modal, opened from the Git chip popover | Short, one decision. |
| ShareModal | Stays a modal; fix the raw 404 (section 8) | Short. |
| SubflowModal, WorkflowTemplateModal, CodeModal | Stay modals; CodeModal gains a full-width "Open YAML" side drawer | Read-only or secondary views of the canvas; the YAML view is the same data as the editor. |
| NodeConfigDialog, ConfirmDialog | Stay | One decision. |
| OnboardingModal | Removed as a modal. Becomes the empty state of Workflows, and a Help entry | The tour re-opened for Dana on reload; a tour that returns is a modal nobody can finish. |

Nothing that holds a table, a log or a long form stays a modal. A modal must be dismissable in one decision.

## 5. Per-screen layout and primary action

One primary action per screen, always top right of the page header.

| Screen | Primary | Secondary (visible) | Hidden until needed |
|---|---|---|---|
| Workflows | New workflow | Search, Import | Templates, Library (in New workflow's menu), row menu (rename, duplicate, share, delete) |
| Editor | Run | YAML, Test | Everything else in the inspector's collapsed sections; workflow settings tab |
| Runs | none (it is a list); the row action is Retry on failed rows | filters | Namespace, show test runs, name prefix under "More filters" |
| Run page | Retry from <first failed step>, or Re-run when nothing failed | Re-run, Download | Parameters, Outputs, Changes tabs |
| Triggers | New trigger | row: Run now | Copy URL, signing key, edit (side panel) |

### Prototypes

Static HTML in prototype/ (open directly in a browser). Screenshots at the four sizes are in after/.

- prototype/runs-list.html
- prototype/run-page.html
- prototype/workflow-editor.html

### Runs list (prototype/runs-list.html)

- Filter chips with counts (All, Failed, Running, Queued) replace the four summary tiles that took 140px of height at 720.
- Columns: Status, Workflow, Why it failed (empty for non-failures), Started by, When, Took, row action. The run id is no longer the first thing; it is in the row's tooltip and in the page.
- Retry sits on failed rows. Row click opens the run page.
- Search matches the workflow's display name and the error text. Marco's "Nightly" matching nothing (it matched the Argo generated name) is a bug class: filters must search what the user sees.
- Period: 24h, 7d, 30d, plus a custom range and "since yesterday 18:00". The period lives in the URL and is carried into every drill-down (Marco's per-workflow modal reset to 30d).

### Run page (prototype/run-page.html)

```
Runs / ci-example / run-001  (Failed)  3m24s  started 12m ago by schedule  on prod-eks      [Re-run] [Retry from build-image]
build-image failed   exit code 1: go test ./... failed in pkg/store                          [Jump to error]
+-- Steps ---------+ Logs | Overview | Parameters | Outputs | Changes ----------------------+
| v checkout   38s | build-image  [search 1 of 14] [Errors only] [Timestamps] [Wrap] ...        |
| v unit-tests 38s | 4098 11:18:46.000 ERROR --- FAIL: TestStoreCommit (0.84s)         | mini |
| x build-image    | ...                                                                | map  |
| o push-image     |                                                                     |
+------------------+--------------------------------------------------------------------+
```

- Opens on the failed step (or the running step, or the first step) with the log scrolled to the first error. If the run succeeded, on the last step.
- Steps column: clamp(240px, 24vw, 340px), status, name, duration, a mini bar on the run's timeline. Filter box when more than 8 steps.
- The log fills the rest. It is a dark pane in both themes (a log is read in a terminal-like surface; the contrast is checked in the prototype).
- The old Run Details block (status, parameters, started-by, cluster, "Traces are not set up for this cluster") is a one-line meta strip in the header, and the full list in the Overview tab. "Traces are not set up" is shown on Overview only, with a link, not on every open.
- The Changes tab replaces the "Changes since previous run" section: "Compare with: previous run, last successful run, pick a run". Differences are shown with names (cluster "prod-eks"), not connector hashes.
- Retry words: "Re-run" starts a new run with the same inputs, all steps. "Retry from <step>" continues the run and skips steps that succeeded. "Retry step" (a third button today) is removed: when exactly one step failed it is the same as the primary; with several failed, each failed step row has "Retry from here". Each button has a one-line tooltip stating what it does.
- Result messages from retry (success and failure) appear as a toast above the header, never inside the cause banner (Marco: "easy to mistake for part of it").

### Log reader requirements (first-class, per step)

| Requirement | Detail |
|---|---|
| Monospace, tabular | ui-monospace stack from tokens, 12px, 1.55 line height, line numbers, optional timestamps |
| Windowed | Render only visible lines; 4,200 lines are in the DOM today and that will not scale to 100k |
| Follow mode | On by default while the step runs. Turns itself off when the user scrolls up; a "Jump to latest" button turns it on again. Hotkey f |
| Search | Box in the toolbar, "n of m", Enter next, Shift+Enter previous, / focuses it. Ctrl+F inside the pane focuses it instead of the browser's (the browser cannot find lines that are not rendered) |
| Filters | Errors only (WARN and ERROR), timestamps on/off, wrap on/off |
| Per step | Selecting a step switches the log. "All steps" is one merged stream with a step prefix per line. Containers of a step, "All containers" is a select |
| Error navigation | Highlight of ERROR lines, a minimap beside the scrollbar with error and warning ticks, hotkey e for next error |
| Share | URL holds step, query and line (/runs/:id?step=build-image&q=panic#L4098); a click on a line number copies that link |
| Copy and download | Copy selection, "Download full log" is a toolbar button |
| Dead-end states | Three states instead of one "no logs recorded": the step has not started; the pod is gone and the cluster keeps no log archive (says so, links to the cluster's log setting); the log expired (says when). Each has a next action (Marco's top problem) |
| Size at 1280x720 | At least 50% of the viewport height (prototype: 512px of 720) |

### Workflow editor (prototype/workflow-editor.html)

- Header (under the global one): breadcrumb Workflows / name, saved state as text ("Saved", "Saving", "Unsaved changes"), the Git chip, "Last run failed 12m ago" as a link to that run, then YAML, Test and Run. Close is gone: the breadcrumb is the way out.
- The workflow name is a plain editable title and is never "Untitled workflow" for a saved workflow opened by URL.
- Canvas gets the width. Bottom tray: + Step, + Trigger, Undo. The empty canvas shows the three ways to start.
- Inspector: tabs Step | Workflow. Opens on Step when something is selected, on Workflow when nothing is. The workflow tab leads with Parameters (what a user changes); Output kind, Placement, Pod resources, Resource claims, Metadata and Storage are collapsed under Advanced. The step tab shows name, image, command, then "Last run of this step" (status, time, Open run), then collapsed Inputs and outputs, Retries and timeouts, Resources, Advanced.
- "Info" tab (Dana: "means nothing about the workflow") is gone: its content is the Step tab; the workflow facts (owner, edited by, created, labels) move to the Workflow tab and to the History entry.

## 6. The Git chip

A chip in the editor header, left of the actions. When the workflow is not linked it reads "Not linked" and its popover offers Link to Git (and Push to Git as an export, with a sentence saying it is one-way); Priya never found the feature because it only appeared after an import. When linked it reads: "From Git . acme/flows . main". Dot colours: blue in sync, amber changes not pushed, red conflict or push failed.

Click opens a popover (prototype/workflow-editor.html, state "editor-step-selected-git-details") with: file path and branch and commit, one sentence on what linking means ("Git owns this file, edits here go to Git when you push"), and three buttons: Push to Git (primary), See changes, Unlink. The banner goes away. There is no dismiss because there is nothing to dismiss: the chip costs 160px and is the answer to "what is the status of this file". Out-of-sync and failed states pulse once and add a count ("2 changes") to the chip so the state that used to need a banner is still noticed. The existing localStorage dismissal keys are ignored and may be removed in the same lane.

## 7. Layout rules by breakpoint

1280x720 is the floor that must feel comfortable. Nothing clipped, no horizontal scroll, no vertical scroll of the page chrome; scrolling happens inside the content region (table, log, canvas, inspector).

| Width | Header | Editor | Run page | Lists |
|---|---|---|---|---|
| 1280 to 1439 (min target) | 44px global + 44px page header; labels stay; the cluster chip drops its name to a dot | Inspector 280 to 300px, collapsible with a button; tray stays | Steps 240 to 300px; log gets the rest (963px at 1280) | Hide "Started by" under 1366; keep Status, Workflow, Why, When, Took, action |
| 1440 to 1919 | same | Inspector clamp(280px, 23vw, 340px) | Steps clamp(240px, 24vw, 340px) | All columns |
| 1920 and up | Content max-width 1760px, centred; the header stays full width | Canvas grows, inspector stops at 340px | Log grows (1570px wide, 66% of the viewport); the steps column stops at 340px; do not scale up the text | Table max-width 1760px; extra width goes to the Why column |
| Under 1280 (supported, not designed for) | Nav labels stay, cluster chip collapses into the avatar menu | Inspector becomes a drawer over the canvas | Steps become a select above the log | Table drops to two lines per row |

Rules that apply at all sizes:

- Spacing and radii use the existing tokens (--sp-1 to --sp-7, radii 4, 6, 8, 13px base text). No new font sizes.
- Page header is one line. A second line is allowed only for a notice strip that can be dismissed per session.
- A surface that can be larger than its content (a list, a log) gets the remaining height, not a fixed one. No fixed 320px boxes.
- A table never shows a truncated value without a tooltip, and the identifying column (workflow name) is never the one that truncates first.
- Dialogs have a maximum of one decision. Anything with a scroll bar is a page or a drawer.
- Every control reachable by keyboard; the log reader's hotkeys are listed in a "?" popover.

Measured results for the prototypes (after/metrics.json): no horizontal or vertical page scroll at all four sizes; log pane 963x512 (53%) at 1280x720, 1028x560 (55%) at 1366x768, 1090x692 at 1440x900, 1570x872 (66%) at 1920x1080.

## 8. User tests

Three people (Dana, Marco, Priya) with no source access ran the app on a production build and reported their problems. Real user pain outranks the audit. The complete list, every problem in every report with its evidence, its fix and its lane, is in findings.md (the ledger); the tables below answer each report's own top 5 by name and are only a summary. Round 2 (about 8 more personas on a real cluster) will append rows to the ledger and update this section. Reports are in /home/tim/.local/state/dagweave-user-tests/<persona>/report.md (not part of the repo). findings.md also rates every problem blocker, painful, annoying or cosmetic.

### Dana, team lead, 1280x720

| # | Dana's problem | Change | Lane |
|---|---|---|---|
| 1 | The first screen tells me nothing (sign-in box, no sentence about the product) | Sign-in page gets one sentence under the logo: what dagweave is (edit Argo workflows as a graph, run them, read the logs) and a link to a read-only demo or the docs. | L8 |
| 2 | Everything lands in a workflow editor; I wanted a "how are things" page | Home is /workflows: recent workflows, a strip "Failed in the last 24h" with causes, New workflow. The blank canvas is a destination, not the landing. | L6 |
| 3 | "Who changed it" is only in the security audit log, time cut off | "Edited by" and "Edited" columns in the workflows list; "History" in the workflow menu (the audit log filtered to one workflow, one line per edit, full timestamp). The audit pane's When column gets a fixed width that fits at 1280. | L6, L7 |
| 4 | A raw "404 Not Found" in the Share dialog | Class: raw HTTP status text shown in a dialog. Rule: a dialog says what the feature needs ("Sharing needs teams. Ask an admin to turn them on") or is hidden when the instance cannot do it; never a status line. Sweep every modal's error state for this. | L7 |
| 5 | Settings are buried and named unhelpfully; Info tab means nothing; cramped 1280 top bar | One Settings page with a left list (Team, People, Notifications, Clusters, Git, Security, API tokens, Audit log); the gear menu is gone; the Info tab is removed (section 5); the top bar is the 3-tab header. Notifications is a first-level pane. | L4, L5 |

Honourable mentions: the run-failure alert is off by default in a new team. Proposed: on, to the team owners, as a product decision with a stated reason (it is the one alert managers want and most never find). The tour re-appearing on reload is a defect: the dismissal must be stored per user, not per page load (L8).

### Marco, daily data engineer, 1440x900

| # | Marco's problem | Change | Lane |
|---|---|---|---|
| 1 | The failing step has no logs, no scroll, no search, no explanation | The log reader (section 5): search, follow, errors only, download, and three explained empty states. The run page opens on the failed step. | L1 |
| 2 | No demo data, no make help, cluster needed to see any run | A documented demo path: make help; make demo seeds workflows plus runs of every state and logs (extend cmd/seed-run-demo, which today makes failures only with no logs, and is not in the README); the README has a "see it in 5 minutes" section. | L0 |
| 3 | No "compare with last successful run"; diff of opaque hashes | Changes tab with "Compare with: previous / last successful / pick"; differences use names. | L1 |
| 4 | Retry run, Re-run, Retry step: three near-identical buttons | One primary "Retry from <step>", one secondary "Re-run", each with a one-line tooltip; the third is removed. | L1 |
| 5 | Last week and one workflow's runs are clumsy; Name prefix matches the Argo name | Custom date range, "since" presets, the range in the URL and kept in drill-downs; a workflow filter chip replaces the "Runs for this workflow" modal; search matches display names; Namespace and Name prefix go under "More filters" with labels. | L2 |

### Priya, platform engineer, 1366x768

| # | Priya's problem | Change | Lane |
|---|---|---|---|
| 1 | "No logs, and no idea why": every failure says "no logs recorded", the Logs button reopens the same dialog | Log reader with explained empty states, including "logs need Loki, here is the setting"; the live bar's Logs link goes to the run page (P11, P12) | L1 |
| 2 | "I cannot run anything without a cluster, and connecting one is a maze": loopback endpoint in the helm command, token shown once, an undocumented CLI sequence | A guided Connect page under Settings, Clusters: the command is built from the public URL and refuses a loopback address, the token can be re-created, and "run on this machine" shows the exact copyable sequence (P05 to P07) | L5 |
| 3 | "The error message lies": a bad repo URL is blamed on the cluster, and Retry is greyed out without a reason | The explanation follows the failure reason; every disabled control carries a tooltip with the reason (P09, P10) | L1 |
| 4 | "I can't edit anything comfortably": narrow parameter and Args inputs, Re-run cannot change parameters | Full-width multi-line fields; Re-run opens the parameters popover pre-filled (P14 to P16) | L1, L7 |
| 5 | "Git features are a dead end": From GitHub needs an App the server lacks, the banner is never found, tab labels unreadable | The Git chip exists when a workflow is not linked ("Not linked", with Link to Git), so the feature is discoverable; dead-end dialogs say what is missing; contrast fix (P18 to P23) | L3, L5, L7 |

Also from her report: the tour on every reload (P01), "Choose a cluster" reading as a name (P04), a Library search that finds nothing for "hello" (P02), no workflow id in the URL (P03), a run stuck at "Running" with no steps (P17). All 26 of her rows are in findings.md.

For a platform engineer's first job, "get one workflow running with no cluster", the before count is 12 or more clicks and 7 minutes (T: Priya). After: Run, "Connect a cluster" opens the guided page, one copied command, then Run again: 4 clicks.

## 9. Implementation lanes

Each lane ships alone and leaves the app working. Old modal entry points stay until the lane that replaces them lands; a lane never leaves two ways to do the same thing for more than one release. The e2e specs listed per lane move with it (web/e2e has 120 specs; 34 are named run-* or runs-*, most by role and text, so a page keeps their selectors valid where it can).

| Lane | What | Files | Depends on |
|---|---|---|---|
| L0 | Dev path: make help, make demo, README quickstart, richer seeder | Makefile, README.md, cmd/seed-run-demo/ | none |
| L1 | Run page and log reader at /runs/:id | web/src/RunViewer.tsx (split into RunPage, StepList, LogReader), web/src/ExecutionsModal.tsx (stop hosting the viewer), web/src/route.ts, web/src/App.tsx (mount), web/app/runs/[id]/page.tsx, new LogReader.tsx with windowing, web/e2e/run-*.spec.ts | none |
| L2 | Runs list page: cause column, row retry, URL state, range, filters, group toggle, absorbs Analysis | web/src/ExecutionsModal.tsx (list half), web/src/route.ts, web/app/analysis/page.tsx (redirect), web/e2e/runs-*.spec.ts | L1 (rows link to the page) |
| L3 | Git chip replaces the banner | web/src/GitLinkBanner.tsx, web/src/App.tsx (header slot), web/e2e/git-link*.spec.ts | none |
| L4 | Global header: 3 tabs, cluster chip, avatar menu; retire the hamburger Workflow menu and the gear | web/src/TopBar.tsx, web/src/App.css, web/src/App.tsx, web/e2e/runs-entry.spec.ts and menu specs | L1, L2 (so Runs is a page) |
| L5 | Settings page with a left list of panes | web/src/TeamSettingsModal.tsx, SecuritySettingsModal.tsx, ApiTokensModal.tsx, AuditModal.tsx, AdminModal.tsx, SetupModal.tsx, GitIntegrationModal.tsx, ConnectorsModal.tsx, ClusterRankModal.tsx, ResourcesModal.tsx (rendered as pages), web/app/settings/, web/src/route.ts | L4 |
| L6 | Workflows home page, edited-by, History, landing redirect | web/src/WorkflowsModal.tsx (to a page), web/src/WorkspaceModal.tsx, web/src/route.ts, web/app/workflows/page.tsx (new: only /workflows/[id] exists today), web/app/page.tsx | L4 |
| L7 | Editor header and inspector: breadcrumb, saved text, one Run, Step first, Advanced collapsed; dialog error rule (no raw status text) | web/src/App.tsx, web/src/TopBar.tsx, web/src/Inspector.tsx (5,130 lines: split by tab first), web/src/ShareModal.tsx and the error states of every modal | L3, L4 |
| L8 | First run: sign-in sentence, empty states, tour as empty state, tour dismissal stored | web/src/AuthScreen.tsx, web/src/OnboardingModal.tsx, web/src/useAuth.ts | L6 |
| L9 | Triggers page | web/src/TriggersModal.tsx, web/src/TriggerPanel.tsx, web/src/route.ts, web/app/triggers/page.tsx | L4 |

Suggested order by value over cost: L1 (the owner's main complaint and Marco's top problem), L2, L3 (small, answers a direct complaint), L4 with L5, L6, L7, L9, L8, and L0 any time in parallel because it touches no web code.

Cost notes for the implementers:

- App.tsx is 4,749 lines and hosts every modal; L1, L4 and L6 each remove code from it. Do not add new state to it. Pages should mount from route.ts.
- Inspector.tsx is 5,130 lines. L7 should split it by tab before changing it.
- The log reader is new code and should be written once as a component with its own unit tests (windowing, follow, search) and an e2e spec against a 4,000-line fixture, as the current run-log-full.spec.ts does for the old box.
- New e2e specs must be wired into make e2e, which CI runs in .github/workflows/check.yml.

## 10. What this document does not do

- No production code, no tokens or brand change.
- No mobile layout. StartRun (the phone's Run button) is untouched.
- The prototypes are static, one state per page; the interactions (follow mode, hotkeys, windowing) are specified here but not demonstrated.
- Counts for "before" are one walk through v0.1.6 on seeded data, plus the testers' own counts where marked (T). They are small numbers, not a statistic.

## 11. Files in this directory

- findings.md : the ledger, one row per problem from every report

- before/ : 76 screenshots of v0.1.6, 19 states at four sizes, plus metrics.json
- after/ : 16 screenshots of the prototypes at four sizes, plus metrics.json
- prototype/ : app.css (shared, uses the repo's tokens), runs-list.html, run-page.html, workflow-editor.html
- tools/ : fixtures.mjs (mock data), capture-before.mjs, capture-after.mjs, make-prototypes.mjs
