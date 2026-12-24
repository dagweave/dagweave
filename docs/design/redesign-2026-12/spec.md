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
| Retry what failed | 3 (T): Runs, row, then pick one of Retry run, Re-run, Retry step | Three near-identical buttons, no explanation | 1 on the list row, or 1 on the page: one primary "Retry failed steps" |
| Find the past runs of one workflow | 4 (T): Runs, By workflow, expand, "Runs for this workflow" | Two places do the same; the second modal resets the date range to 30d | 2: Runs, workflow filter; or 1 from the editor ("Last run failed 12m ago") |
| Compare with the last good run | not possible (T: Marco) | Only a "previous run" chain, diffed as hashes | 1: Changes tab, "Compare with: last successful" |
| Who changed this workflow | 6 (T: Dana) | Answer is in the security audit log; time column cut off | 1: workflow page header and "History" in the workflow menu |
| Run a first workflow with no cluster | 12+ (T: Priya) | Run dialog, helm command to a loopback address, an undocumented CLI | 4: Run, Connect page, copy one command, Run |
| Manage triggers | 2: gear, Triggers; modal 30% of the screen at 1920 | Triggers is under Settings with team items | 1: Triggers in the main navigation |
| Change a team setting (alerts) | 5 (T: Dana) | Gear, Team settings, Notifications is one level deeper than the gear shows | 2: avatar, Settings; Notifications is in the left list |
| Re-open the Git details | 1 but unfindable (tiny pill in the canvas) | See section 1 | 1: chip in the editor header, always there |

## 3. Five biggest changes

1. **Run details become a page, /runs/:id, with a log reader that owns the screen.** At 1280x720 the log pane is 963x438 (46% of the viewport, was 0 visible lines) and opens on the first error. Steps down the left, logs on the right, the cause on top, one primary retry.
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
| Runs | none (it is a list); the row action is Retry on failed rows | filters | Namespace, Argo name and Show test runs in the Filters drawer |
| Run page | Retry failed steps (Failed, Errored), Stop run (Running, Queued), Re-run (Succeeded, Cancelled), Resume (Suspended) | Re-run, Open in Argo | Parameters, Outputs, Changes tabs |
| Triggers | New trigger | row: Run now | Copy URL, signing key, edit (side panel) |

### Prototypes

Static HTML in prototype/ (open directly in a browser; proto.js adds the landing scroll, step-list arrow keys, the copy rule, the "?" hotkey and Esc with focus return, nothing else). prototype/app.css holds the shared tokens. The pages are generated by tools/make-prototypes.mjs. Screenshots in after/ are taken by tools/capture-after.mjs with no scripted scrolling, clicking or hiding: each shows the state the user lands on. They predate the last revision of the pages and were not retaken. tools/prove-prototypes.mjs is the check that matches the current pages: in one headless browser at 1280x720 and 1440x900 it opens every page, fails on any console error, and exercises each behaviour proto.js claims. Its output is after/proof-prototypes.txt.

Every state is its own file, so a reviewer can open it:

| Screen | Files |
|---|---|
| Run page, failed (default landing) | run-page.html (first error line 4,098, 3 lines of context above it) |
| Run page, other run states | run-page-running (with the paused banner), run-page-stop-confirm, run-page-queued, run-page-waiting-cluster, run-page-succeeded, run-page-cancelled |
| Log states | run-page-loading, run-page-load-failed, run-page-partial, run-page-expired, run-page-no-archive, run-page-step-not-started, run-page-step-no-logs |
| Log tools | run-page-search (marked hits, current hit), run-page-search-none ("No matches"), run-page-errors-only, run-page-wrap, run-page-hotkeys |
| Compare | run-page-changes, run-page-changes-empty, run-page-changes-none |
| Re-run | run-page-rerun (side drawer and a status toast) |
| Runs list | runs-list, runs-list-new-runs, runs-list-retry, runs-list-filters, runs-list-since, runs-list-workflow-filter, runs-list-by-workflow, runs-list-empty, runs-list-no-results, runs-list-loading, runs-list-error; runs-list-cards-390 (screenshot of runs-list.html at 390px) |
| Editor and Git chip | workflow-editor, workflow-editor-git-details (changes), -git-sync, -git-conflict, -git-push-failed, -git-unlinked, -git-unlink-confirm, -git-long (long repo and branch, pulse once) |

### Who decided what

Every open point of the run-lanes review is settled here so L1 to L3 can be built without asking. Each row says whose call it is. "Coordinator" calls were given with the brief and are followed as given. "Design lead" calls are mine, made to close the review's open questions; the owner can overrule any of them.

| Decision | Call | By |
|---|---|---|
| First error: the first line of the first failed step that matches ERROR, FATAL, panic, Traceback or a non-zero exit code. With no match, the last 50 lines of that step. The log opens there with 3 lines of context above. This replaces the review's "at least 8 lines of context" (R1) and "last 20 lines" (R2) | as stated | Coordinator |
| Large logs load in pages from the tail. Search runs on the server over the whole log and shows the hit count | as stated | Coordinator |
| Compare means: compare with the last successful run of the same workflow. It shows changed parameters, changed steps and a log diff of the first failed step. The user can pick another run | as stated | Coordinator |
| Dropped runs-list filters are kept. Namespace, Argo name (was Name prefix) and Show test runs sit in a Filters drawer; the main bar has no room for them at 1280 | drawer | Coordinator (where each went: design lead, see the list filters section) |
| Success rate counts finished runs only: succeeded / (succeeded + failed) | as stated | Coordinator |
| Retry vocabulary: primary "Retry failed steps" ("Retry 2 failed steps" with several); per failed step "Retry from here"; "Re-run" starts a new run from step one | see Retry | Design lead |
| A retried run counts once, by its final outcome, in the success rate | once | Design lead |
| Git edit rule: edits in dagweave are saved here as a draft. Git sees them only after Push. One phrase everywhere: "saved here, not in Git" | draft | Design lead |
| Search: case-insensitive plain text by default; "Aa" toggles case, ".*" toggles regular expression (invalid expressions say so under the box). Search covers the whole log, not only the filtered view; Errors only does not narrow it | as stated | Design lead |
| Wrap: on by default for lines over 240 characters (the line number stays sticky), off otherwise. A rendered line is cut at 4,000 characters with "show N more characters". The minimap and "n of m" count log lines, not wrapped rows | as stated | Design lead |
| ANSI colours are rendered; a carriage return keeps the last frame of a progress line; the copy and download paths keep the raw text | as stated | Design lead |
| Timestamps are the container's own (RFC 3339 from the runtime log), shown in the browser's time zone, millisecond precision; hover shows UTC | as stated | Design lead |
| Follow: only on a running step, off when the user scrolls up, with a "Paused, 214 new lines, Jump to latest" banner. The selected step never changes on its own unless the separate "Follow the run" box is ticked | as stated | Design lead |
| One id form everywhere: the first 8 characters (a3f9c2d1) in the list tooltip, breadcrumb, tab title, toasts and "Copy link"; the full id is the breadcrumb's tooltip | 8 chars | Design lead |
| The "Runs" nav badge counts runs that failed in the last 24 hours. It has an accessible name and tooltip saying so; the list's chips use the list's own period and say so in their tooltip | 24h | Design lead |
| 390px: the runs list becomes a card list. The run page and the editor are desktop screens (1024px and up); below that they show one sentence saying so | cards + notice | Design lead |
| Log retention: finished logs are kept 14 days; older logs show the "deleted" state with the step status kept | 14 days | Design lead |
| 1,000,000-line limit: the tail opens at once; the browser keeps at most 5,000 lines in memory (older pages drop as the user scrolls away); a log over 500 MB shows its size before loading and offers Download | as stated | Design lead |
| Stop needs a confirm. A suspended run's primary is Resume. An errored run (the system failed, not the step) has Retry failed steps as primary | as stated | Design lead |
| "Open in Argo" is a secondary link in every run header | link | Design lead |

### Runs list (prototype/runs-list.html and its state files)

- Rows are real links: the workflow name links to /runs/:id; a click anywhere else on the row also opens it. The row is not the only way in (R15).
- Columns: Status (132px, so "Succeeded" fits), Workflow with a second line "params summary, id" (so two failed ci-example rows differ: "branch=main" and "branch=feature/db-pool"), Why, Started by, When, Took, row action. Every truncatable cell has a title. Sortable headers (When, Took) are buttons with aria-sort (R21, R22).
- Why column: Failed shows the first error with the failing step; Running shows "running: build-image 2/5" and a Logs link; Queued shows the reason ("waiting: 3 runs ahead on prod-eks") and a Details link to the queued run page (R18).
- Retry has the accessible name "Retry ci-example, run 12m ago" and the tooltip "Retry from build-image". After the click: "Retrying..." (busy, aria-disabled), then "Retried: 7e21c0aa" as a link; the old row keeps it. A failure is a toast with role=alert, the reason, a Details link, and stays until dismissed; a success toast has role=status and a link to the new run (R16, R29). See runs-list-retry.
- No reordering while the pointer or focus is in the table. New runs wait behind "3 new runs, show" next to the title (R17).
- Filters, all labelled: Status (counts use the chosen period), Workflow (a combobox with search, because there are 100+ workflows), Search (workflow name and error text), Period (24h, 7d, 30d, "Since..." with presets 1h, 6h, 24h, 7d, 30d and a custom range), View (All runs, By workflow), and Filters (the drawer, with the count of active items) (R19, R21).
- Filters drawer: Namespace, Argo name (the old "Name prefix": matches the start of the generated name, as in Argo), Show test runs, Custom range. Where each went: Namespace to the drawer, Name prefix to the drawer renamed Argo name, Show test runs to the drawer (default off), the custom range to both the drawer and "Since...". Marco's "Nightly" bug class stays closed because Search matches the display name.
- By workflow view: Workflow, Runs, Success (finished only), p50, p95, 7-day trend, Last run. Sortable. A workflow link goes to the list filtered to it.
- Success rate: "11 finished, 64% success (7 of 11)" with a "?" that says succeeded / (succeeded + failed), running, queued and cancelled are not counted, a retried run counts once. The chips and this line use the same period (R20; the old 75% counted 18 of 24 with 3 still running or queued).
- States: loading (skeleton, aria-busy), empty (no runs ever, with two next actions), no results (shows the filters and a Clear filters action), error ("Could not load runs", Retry, a details line, no raw status).
- 390px: a card list (workflow, status, first error, When, took, id). The header collapses to the three tabs.
- The nav badge "3" has the label "3 runs failed in the last 24 hours" (R24).

### Run page (prototype/run-page.html and its state files)

```
Skip to content
Runs / ci-example / a3f9c2d1  (Failed) 3m24s  started 12m ago ...   [Open in Argo] [Re-run] [Retry failed steps]
[status strip, always 40px]  build-image failed  exit code 1: go test ./... failed in pkg/store   [Jump to first error] [Compare with last success]
+-- Steps ------------+ Logs | Overview | Parameters | Outputs | Changes --------------------------+
| Order [Run order v] | build-image [Search whole log][Aa][.*] 2 of 9 [Errors only][Timestamps][Wrap]|
| All steps           | 4,000 earlier lines · Load earlier                                           |
| checkout        4s  | 4001 ... compiled package ...                                                |
| build-image   1m02s | 4098 11:18:46.000 ERROR --- FAIL: TestStoreCommit   <- opens here, 3 lines above |
|  [Retry from here]  | ...                                                                          |
|  Attempt 2 / 1      | status line (aria-live): Opened at the first error: line 4,098 of 4,205 ...   |
+---------------------+------------------------------------------------------------------------------+
```

- The page opens with the log at the first error, in view, with 3 lines of context above it. The prototype loads 4,001 to 4,205 and proto.js scrolls the real log pane to line 4,098 with 3 lines above it (R1). Opening is defined in "First error" below. A succeeded or cancelled run opens at the end of the log.
- The status strip row is reserved at 40px in every state, so the layout never shifts. It reads "Running, 2m19s" while running, becomes the cause when the run fails, and carries the queued reason, the cancel note or the reason a button is off (R11, R28).
- Primary button by state (R25, R26): Failed: Retry failed steps. Errored: Retry failed steps. Running: Stop run (confirm: "Stop this run?"). Queued or waiting for the cluster: Stop run. Succeeded: Re-run. Cancelled: Re-run. Suspended: Resume. Retry failed steps is shown but aria-disabled with the reason as text in the strip ("Retry is off: nothing failed", "cancelled steps are not retried, use Re-run") whenever it does not apply (R28).
- A running run shows a ticking elapsed time in the strip, the badge and the browser tab title ("ci-example · Running 2m19s · 7e21c0aa"); the tab title of a finished run shows its outcome (R12).
- Steps column (R13): "All steps" is the first row; an Order select (Run order, Failed first); repeated steps are grouped ("scan-images, 214 steps, 3 failed") and expand to the failed ones first; a step that ran more than once shows an Attempts list with one log per attempt; the order is the run's. The rows are buttons in one list: Up and Down move between them, Enter opens one, the current one has aria-current="step" (R3). Each failed step has a real "Retry from here" button, named "Retry from build-image" (R3, R25).
- Containers: a labelled Container select in the log tools, default "main", listing init, wait and sidecars (R13).
- The "Follow the run" box in the steps header is off by default (R10).
- Skip link "Skip to content" is the first tab stop. The log is a region labelled "Log of build-image" with one polite status line under it (it says where the log opened, how many hits, and what is hidden). The tabs are links to real URLs (?tab=changes), no href="#" (R4).
- Hotkeys work when the log has focus, never while typing in a box; "?" opens the list (run-page-hotkeys). Clicking a line number copies a link to the line and shows a toast "Copied link to line 4098" (R14).
- Breadcrumb: "Runs" goes to the list, the workflow name goes to that workflow's runs (not to the editor), and the id is the 8-character form. "Open in Argo" is a header link (R38 part, M11).
- "Traces are not set up" stays on Overview only. The Parameters, Outputs and Overview tabs keep today's content and are not redrawn.
- Re-run opens a side drawer (not a dialog box over the page): full-width multi-line fields, a "changed from ..." marker on each edited value, two buttons (Re-run with changes, Re-run with the same inputs). Focus returns to Re-run on close (R27). The result is a toast with role=status and a link to the new run; a failure is role=alert and stays; retry messages are never put in the status strip (R29).
- Moving to another run (from a Compare pick or a toast link) changes the URL, the tab title and the breadcrumb together (R32).

### Log reader requirements (first-class, per step)

| Requirement | Detail |
|---|---|
| Monospace, tabular | ui-monospace stack from tokens, 12.5px on 19px rows, line numbers, optional timestamps; timestamp and level are separate columns on screen but one line when copied |
| Contrast | The faint colour (line numbers, timestamps) is #8a93a4 on #0f1218, 6.1:1 (the first design's #6b7483 was 4.0:1) (R14) |
| Load model (R7) | API: GET /runs/:id/steps/:step/log?from=&limit= by line range and from the tail (tail=500), returning total line count, first line index and a truncated flag. The first 200 lines of the tail show in under 1 second; earlier pages (500 lines) load on scroll up or "Load earlier". The browser holds at most 5,000 lines. While a step runs the total shows as "4,312 and growing" and the hit count as "14+" |
| Search | Runs on the server across the whole log, returns the hit count and line numbers, and the UI jumps to the hit and loads that page. Hits are drawn with mark elements, the current hit is stronger, "No matches in the whole log" is its own text, Enter and Shift+Enter or the arrow buttons move. The query is not put in the URL; only "Copy link" adds q= (R9) |
| Ctrl+F | The pane takes Ctrl+F only when it has focus; Esc gives the browser its search back (R9) |
| Copy | The pane intercepts the copy event and writes whole lines from its data, "timestamp LEVEL text", one line per row, never table cells. Buttons: Copy visible, Copy step log (the whole log, streamed from the server), and a click on a line number copies a link. When a copy is cut (over 5,000 lines in memory) it says so in a toast (R5) |
| Long lines | See the wrap decision: sticky line number, hard cap per line of 4,000 characters with "show N more characters", highlight spans the full width, row height varies (R6) |
| Errors only | Shows ERROR lines with 3 lines of context each side, a "... 212 lines hidden (4,099 to 4,310) · click to show" button between groups, original line numbers kept, and continuation lines (stack traces) belong to the previous line's level (R8) |
| Follow | Hidden on finished steps. On a running step it is a toggle; scrolling up pauses it and shows the banner "Paused: you scrolled up. 214 new lines. [Jump to latest]" (R10) |
| Minimap | Ticks for errors, warnings and the current hit, one pixel per slice of the whole log (from the server's index, not only the loaded pages) |
| Per step | "All steps" is one merged stream with a step prefix per line |
| Share | A line number copies /runs/:id?step=build-image#L4098 |
| Tests listed for L1 (R5, R6, R10, R2, R28) | Unit tests: copy writes one line per row and truncation is announced (R5); a 6,000-character line is cut at 4,000 and expands, and the wrapped row keeps one line number (R6); Follow is hidden on a finished step, pauses on scroll up and never changes the selected step by itself (R10); the first-error finder returns the first of ERROR, FATAL, panic, Traceback or a non-zero exit, else the last 50 lines (R2); a disabled button has aria-disabled, stays focusable and the reason appears as text (R28). e2e fixtures of 4,000, 50,000 and 1,000,000 lines check time to first line and memory (R7) |

### First error

The first error of a run is found on the server (so every client agrees) and returned with the run: the step, the line number and a one-line summary. Rule (the coordinator's call): in the first failed step in run order, the first line matching ERROR, FATAL, panic, Traceback or an exit code that is not zero; with no match, that step's last 50 lines. The log opens with that line 3 lines below the top of the pane. "Jump to first error" returns to it. With several failed steps the first one in run order is opened and the others are one click away in the steps list.

### Retry vocabulary

- Retry failed steps (primary): continues the same run. Failed steps run again, steps after them re-run, steps that passed are kept and their outputs reused. The tooltip names the steps ("Retries build-image. notify re-runs after it. Output from checkout and unit-tests is reused."). With two failed steps it reads "Retry 2 failed steps".
- Retry from here (on a failed step row): the same, but only from that step.
- Re-run: a new run from step one with the same or edited inputs.
- Not retryable: succeeded (nothing failed), cancelled (use Re-run) and queued runs show the button as aria-disabled with the reason as text.

### Compare (the Changes tab)

Prototype: run-page-changes, -empty, -none. The coordinator's call: compare with the last successful run of the same workflow; the user can pick another run. The selector shows the picked run's id, status and time ("Last successful run: 3f2a91bc, succeeded 3h ago"); options are "Last successful run", "Previous run" and "Pick another run...". The result is four groups: Parameters (each name, both values, a "changed" marker), Image and code (image digests, commit), Cluster (cluster, service account), Workflow definition (a step-level diff: "build-image command changed", "notify added"). Below them is a side by side log diff of the first failed step, showing only differing lines. When nothing changed it says "Nothing changed between these runs. The failure is not caused by a definition or parameter change." with a link to the first error. With no earlier success it says so and offers "Pick a run to compare with". L1 includes the log diff (R31).

The "previous run" link bug (Marco M17, a previous run dated later than the run): found by reading the code, not reproduced. api/run_diff.go picks the previous run with PreviousRun(owner, workflow, run.CreatedAt), which orders by created_at, and reports previousAt as that run's CreatedAt. The run header shows run.startedAt (when the run really started). store/run.go line 368 notes that an archived run is dated by StartedAt "so the list sorts it where it ran, not where it was read"; CreatedAt of an adopted or archived run is when dagweave read it, so it can be later than another run's StartedAt. The header and the link use two different clocks. Fix in L1: order and date by the same effective time as the list (StartedAt when set, else CreatedAt), in both Memory and Postgres PreviousRun, with a test of an archived run read after a newer live one. Recorded as M17 in findings.md.

### List filters and where each went

See the Runs list section. Filters dropped by the first design (Namespace, Name prefix, Show test runs) are back in the Filters drawer (the coordinator's call (d)); their placement was chosen by the design lead.

### Workflow editor (prototype/workflow-editor.html)

- Header (under the global one): breadcrumb Workflows / name, saved state as text ("Saved", "Saving", "Unsaved changes"), the Git chip, "Last run failed 12m ago" as a link to that run, then YAML, Test and Run. Close is gone: the breadcrumb is the way out.
- The workflow name is a plain editable title and is never "Untitled workflow" for a saved workflow opened by URL.
- Canvas gets the width. Bottom tray: + Step, + Trigger, Undo. The empty canvas shows the three ways to start.
- Inspector: tabs Step | Workflow. Opens on Step when something is selected, on Workflow when nothing is. The workflow tab leads with Parameters (what a user changes); Output kind, Placement, Pod resources, Resource claims, Metadata and Storage are collapsed under Advanced. The step tab shows name, image, command, then "Last run of this step" (status, time, Open run), then collapsed Inputs and outputs, Retries and timeouts, Resources, Advanced.
- "Info" tab (Dana: "means nothing about the workflow") is gone: its content is the Step tab; the workflow facts (owner, edited by, created, labels) move to the Workflow tab and to the History entry.


## 6. The Git chip

Prototype: workflow-editor-git-*.html. The chip is a button (aria-haspopup="dialog", aria-expanded, Esc closes, focus returns to it, the popover is not modal) that replaces the banner. It always has an icon and text, so colour is never the only cue (R33, R37).

| State | Chip | Header state text | Popover |
|---|---|---|---|
| In sync | check, "In sync", repo and branch | In sync with Git | "This workflow matches Git. Nothing to push." Push is aria-disabled with the reason "Push is off: this file matches Git." |
| Local changes | dot, "Changes" | Changes saved here, not in Git | "Your changes are saved here, not in Git yet. Git sees them when you push." Push to Git is the primary |
| Conflict | warning, "Conflict" | Conflict with Git | "Git has a newer version (d41e8aa) and so do you. Pull and compare before you push." Pull latest from Git is primary, Push is off with a reason |
| Push failed | cross, "Push failed" | Changes saved here, not in Git: the push failed | the cause ("branch main is protected"), Retry push as primary, the changes are still saved here |
| Not linked | dashed, "Not linked" | Saved | "This workflow is not linked to Git. It is saved in dagweave only." Link to a Git repo... |
| In a pull request | check, "In a pull request" | Changes are in a pull request | "Your changes are in that pull request. The file gets them when it merges." with the PR link. Push is off: "Push is off: your changes are already in the pull request." An edit after the push goes back to Changes |
| Git is newer | dot, "Git is newer" | Git has a newer version | Git moved on and there are no local changes. Pull latest from Git is primary, Push is off: "Push is off: you have no changes here." |
| File missing | warning, "File missing" | File missing in Git | says the file is gone from the branch. Unlink to keep it here, or Push to write it back |
| Unreadable | warning, "Unreadable" | Unreadable in Git | says Git has a version dagweave cannot read. Push replaces it, or Unlink |

- The rule (design lead's call, R34): dagweave keeps edits as a draft saved here. Git sees them only after Push. The old text ("Git owns this file, so edits here are not saved") contradicted the header's "Saved" and is gone. The same phrase, "saved here, not in Git", is in the header and the popover.
- Push to Git is the primary button only when there are local changes; otherwise it is aria-disabled and the reason is text (R35). "Pull latest from Git" is always there (R35). "See changes" opens the Changes diff.
- Unlink asks first: "Unlink from Git? The file stays here as it is now, with its run history. dagweave stops reading and writing acme/flows. You can link it again later." (R36; workflow-editor-git-unlink-confirm).
- Width: max 240px. The repo and the branch each shrink with an ellipsis and the full text is in the tooltip and the popover, so a name like acme-platform/data-pipelines · feature/DAG-1234-add-nightly-compaction cannot push YAML, Test and Run off the line (workflow-editor-git-long). The first design's 160px was wrong: the drawn chip was 207px (R37).
- The chip says "Changes", not a count: the app tracks whether the file was edited, not how many edits. A new local change pulses the chip once; with prefers-reduced-motion the pulse is skipped (R37).
- For a linked workflow the header state sentence is visually hidden (it stays as a live region for screen readers). The chip carries the state word, its tooltip is the sentence followed by repo and branch, and the popover heading repeats it. This keeps the header inside 1280px with a long name; the name box may shrink to 96px and its tooltip is the full name.
- After Pull latest from Git, focus returns to the chip.
- "Last run failed 12m ago" links to that run (R38).
- There is no dismiss: the chip is the answer to "what is the status of this file". The existing localStorage dismissal key is dropped.
- Unlinked workflows show "Not linked" so the feature can be found before an import (Priya).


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

Measured results for the prototypes (after/metrics.json): no horizontal or vertical page scroll at all four sizes; log pane 963x454 (47%) at 1280x720, 1028x502 (49%) at 1366x768, 1090x634 (53%) at 1440x900, 1570x848 (64%) at 1920x1080 (the reserved status strip, the two-row log toolbar and the status line take the height the first design gave the log; the 50% target is met from 1440), and at each size the first error is in view with 3 lines above it. The state files at 1280x720 and the 390px shots have the same check.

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
| 4 | Retry run, Re-run, Retry step: three near-identical buttons | One primary "Retry failed steps" with a per-step "Retry from here", one secondary "Re-run", each with a one-line tooltip; the third is removed. | L1 |
| 5 | Last week and one workflow's runs are clumsy; Name prefix matches the Argo name | Custom date range, "since" presets, the range in the URL and kept in drill-downs; a workflow filter chip replaces the "Runs for this workflow" modal; search matches display names; Namespace, Argo name (was Name prefix) and Show test runs go in the Filters drawer with labels. | L2 |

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
| L1 | Run page, log reader (load model, search, copy, wrap, states), Changes tab with log diff, M17 fix (PreviousRun ordering) at /runs/:id | web/src/RunViewer.tsx (split into RunPage, StepList, LogReader), web/src/ExecutionsModal.tsx (stop hosting the viewer), web/src/route.ts, web/src/App.tsx (mount), web/app/runs/[id]/page.tsx, new LogReader.tsx with windowing, web/e2e/run-*.spec.ts | none |
| L2 | Runs list page: row links, cause and Running/Queued Why, retry states, no reorder under the pointer, Filters drawer, By workflow, sortable headers, success rate over finished runs, card list at 390px, nav badge label, absorbs Analysis | web/src/ExecutionsModal.tsx (list half), web/src/route.ts, web/app/analysis/page.tsx (redirect), web/e2e/runs-*.spec.ts | none for the keyboard, retry and filter work (build it on the old modal's route if L1 slips); the row link needs L1's route |
| L3 | Git chip (five states, Pull, Unlink confirm, width cap) replaces the banner | web/src/GitLinkBanner.tsx, web/src/App.tsx (header slot), web/e2e/git-link*.spec.ts | none |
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
- The prototypes are static, one state per file. proto.js demonstrates only the landing scroll to the first error, arrow-key movement in the steps list, copying whole lines, "?" to open the shortcuts popover, and Esc closing a popover (the Git chip's or the shortcuts) and returning focus to its button; the letter hotkeys it lists, follow mode, windowing and server search are specified here, not demonstrated.
- Counts for "before" are one walk through v0.1.6 on seeded data, plus the testers' own counts where marked (T). They are small numbers, not a statistic.

## 11. Files in this directory

- findings.md : the ledger, one row per problem from every report

- before/ : 76 screenshots of v0.1.6, 19 states at four sizes, plus metrics.json
- after/ : screenshots of the prototypes, no scripted scrolling: the four core pages at four sizes, every state file at 1280x720, the card list and the desktop-only notice at 390x844, plus metrics.json
- prototype/ : app.css (shared, uses the repo's tokens), proto.js (landing scroll, keyboard, copy), and one HTML file per state (see Prototypes in section 5)
- tools/ : fixtures.mjs (mock data), capture-before.mjs, capture-after.mjs, make-prototypes.mjs

## 12. Run-lanes review traceability (L1 to L3)

The independent review is review-run-lanes.md. Each required change and where it is met. Items marked "spec" are rules for the build, listed with their tests.

| Item | Met in |
|---|---|
| R1 first error in view | run-page.html: proto.js scrolls the real log (4,001 to 4,205 loaded) so line 4,098 is in view with 3 lines above; proof-prototypes.txt "first error scrolled into view". after/ shots predate this and were not retaken |
| R2 first-error definition | First error (the coordinator's call, replaces the review's 8 lines and 20 lines) |
| R3 keyboard step list, real retry buttons | Run page, steps column; proto.js arrow keys (proof: "arrow keys") |
| R4 skip link, region, live status, real tabs | Run page; all pages carry the skip link |
| R5 copy one line | proto.js copy handler (proof: "copy 3 lines" gives 3 lines, timestamp, level and text together); spec table; unit test listed |
| R6 long lines and wrap | run-page-wrap.html; wrap decision; unit test listed |
| R7 load model | Log reader table (the coordinator's calls on paging and server search; limits are the design lead's) |
| R8 errors only | run-page-errors-only.html |
| R9 search | run-page-search.html, run-page-search-none.html |
| R10 follow | run-page-running.html; unit test listed |
| R11 reserved status row | the 40px strip in every state |
| R12 states | the Log states and Run states files in section 5 |
| R13 steps column scale, containers | Run page, steps column |
| R14 ANSI, timestamps, contrast, hotkeys, ids | Who decided what; run-page-hotkeys.html; "?" opens the popover and Esc closes it (proof: "? opens"); one id and one workflow name per run page, in the title, breadcrumb and header, in all 23 states (proof: "one id and workflow"). Only "?" works in the prototype: the letter hotkeys in the popover are build rules |
| R15 to R18 list rows, retry, no reorder, Why | Runs list section; runs-list-retry.html, runs-list-new-runs.html |
| R19 to R22 filters, rate, sort, title, width | runs-list-filters/-since/-workflow-filter/-by-workflow.html; Started by hidden under 1366, titles on "Retried: ..." and the group row (proof lines of the same names) |
| R23 390px | runs-list at 390 (cards), run page and editor desktop-only notice |
| R24 badge | Who decided what; the label in every page header |
| R25 to R29 retry, stop, re-run, disabled, toast | Retry vocabulary; run-page-stop-confirm.html, run-page-rerun.html, run-page-succeeded.html, run-page-cancelled.html |
| R30 to R32 compare, M17 | Compare; run-page-changes*.html |
| R33 to R38 Git chip | Section 6; workflow-editor-git-*.html. R35: the Conflict popover says "Push is off: Git has a newer version. Pull first." R36: Unlink... opens the confirm (role alertdialog, aria-modal true) with focus on Cancel; Tab stays inside it; Esc closes it and returns focus to Unlink..., the popover stays open (proof: "unlink confirm", "Unlink... opens"). R37: the popover sits right after its chip in the DOM, its left edge on the chip's left edge and 4px below it on all 8 editor files (the chip's own x differs by state, so the popover does too; proof: "popover left edge"); Tab from the open chip lands on the first popover control, the repo link (proof: "Tab from the open chip"); a click outside closes it (proof: "click outside"); Esc closes it and focuses the chip (proof: "Git chip"); the chip tooltip is the state sentence followed by the chip's repo and branch on every editor page (proof: "chip tooltip"); the long fixture names one repo and one branch in chip, tooltip and popover, the popover line wraps (proof: "long fixture"). Not claimed: Esc from the popover while the confirm is closed is proven only for the chip; the after/ screenshots of the editor predate these changes and were not retaken |

Ledger rows the review marked "not fixed" (A02, D11, D13, D29, M26) are now drawn; see findings.md.
