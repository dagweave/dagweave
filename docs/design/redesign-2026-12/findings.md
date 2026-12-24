# Findings ledger

One row per problem found, from every user-test report and from my own walk of v0.1.6. Every problem has a fix and a lane (lanes are in spec.md section 9). The top-5 tables in spec.md are a summary; this file is the complete list and the source of truth.

Rules for adding to it: each new report adds rows, never edits an old row's source. A problem a second person hits gets one row with both sources in the Source column. A row is closed only by a merged change, which is recorded in the Fix column when it lands.

Severity: blocker means the user could not finish the job; painful means they finished it with real effort or by luck, or the screen is wrong; annoying means a detour or a confusing moment; cosmetic means polish or a thing that already works. The rating is my judgement from the report text, and a second person hitting the same problem raises it by at most one step. Source reports are in /home/tim/.local/state/dagweave-user-tests/<persona>/report.md. Tester screenshots are in the same place under shots/ (dana-team-lead, marco-daily-data, priya-platform-eng); they are not copied into the repo. Design-lead screenshots are under docs/design/redesign-2026-12/before/.

Reports read so far: dana-team-lead (29 rows), marco-daily-data (26 rows), priya-platform-eng (26 rows), plus 15 rows from my own walk and 13 from the UX review of the run lanes (A16 to A28). Round 2 (about 8 personas on a real cluster) lands in the same directory.

| ID | Source | Severity | Problem | Evidence | Fix | Lane |
|---|---|---|---|---|---|---|
| D01 | Dana | annoying | make help does not exist; make refuses to run outside nix develop | report, Getting it running | make help target listing the real targets; README quickstart names the nix entry | L0 |
| D02 | Dana | painful | README offers only docker compose on fixed ports 8080 and 5173; no demo or seed data mentioned | report, Getting it running | README 'see it in 5 minutes' with make demo; ports overridable by env | L0 |
| D03 | Dana | annoying | Web build bakes the API address in at build time, so a different port needs a rebuild | report, Getting it running | Document it in the quickstart; read the API base at runtime if the rewrite target allows (investigate in L0) | L0 |
| D04 | Dana | cosmetic | Playwright's downloaded browser does not run on NixOS | report, Getting it running | Environment issue, not a product problem. Out of scope; capture tools here use CHROMIUM_BIN | none |
| D05 | Dana | painful | First screen says nothing about what dagweave is | dana-team-lead/shots/01-first-screen.png | One sentence and a docs link on the sign-in screen | L8 |
| D06 | Dana | painful | After sign-in lands on a blank editor, not a how-are-things page | dana-team-lead/shots/03-signup-filled.png | Home is /workflows with recent workflows and a failed-lately strip | L6 |
| D07 | Dana | painful | Crowded top bar; right panel opens on jargon (Output kind, Parameters) | dana-team-lead/shots/03-signup-filled.png | Three-tab header; inspector opens on Step; workflow tab leads with Parameters, rest under Advanced | L4, L7 |
| D08 | Dana | annoying | Four-step tour returns on reload and over a saved workflow | dana-team-lead/shots/04-tour-2.png, 05-tour-4.png | Tour becomes a Workflows empty state; dismissal stored per user | L8 |
| D09 | Dana | annoying | 'How Dagweave works' is last of 11 items in the gear menu | report | Help and tour in the avatar menu, next to Documentation | L4 |
| D10 | Dana | cosmetic | Runs page was easy to find and is what a manager wants (works) | dana-team-lead/shots/06-runs.png | Keep Runs as a first-level tab | L4 |
| D11 | Dana | painful | Empty Runs page cannot show whether the layout works; no sample data | dana-team-lead/shots/06-runs.png | make demo (L0); the empty state offers 'Connect a cluster' and a link to the demo steps. Drawn: runs-list-empty.html (two next actions), -no-results, -loading, -error | L0, L2 |
| D12 | Dana | annoying | Runs page still shows 'Untitled workflow' and a workflow name box in the top bar | dana-team-lead/shots/06-runs.png | Global header carries no editor controls; each page has its own page header | L4 |
| D13 | Dana | annoying | 'Show test runs', 'Namespace', 'Name prefix' mean nothing to a manager | dana-team-lead/shots/06-runs.png | Under 'More filters' with labels and help text. Drawn: Filters drawer (Namespace, Argo name, Show test runs) in runs-list-filters.html | L2 |
| D14 | Dana | painful | No way to mark or see the team's important workflows | dana-team-lead/shots/08-by-workflow.png | Pin (star) a workflow; pinned first on Workflows home and in the Runs workflow filter | L6 |
| D15 | Dana | annoying | Runs starts on 30d; no 7-day default | dana-team-lead/shots/08-by-workflow.png | Default range 7d, kept in the URL | L2 |
| D16 | Dana | cosmetic | Two entries to the same runs history (hamburger and the row menu) | dana-team-lead/shots/10-workflows-list.png | Both link to /runs?workflow=<id>; the hamburger menu is retired | L2, L4 |
| D17 | Dana | painful | Workflow list shows 'edited just now', not who | dana-team-lead/shots/10-workflows-list.png | Edited by and Edited columns | L6 |
| D18 | Dana | painful | Row menu has no history or last-changed-by | dana-team-lead/shots/15-wf-more.png | History entry (audit log filtered to one workflow) | L6 |
| D19 | Dana | annoying | 'Info' tab is about a step, named as if about the workflow | dana-team-lead/shots/13-info.png | Remove the tab; workflow facts go to the Workflow tab | L7 |
| D20 | Dana | painful | Who-changed answer lives in the security audit log: When column cut off, no per-workflow filter | dana-team-lead/shots/18-audit.png | Audit becomes a settings page with a fixed-width When column; filter by object; per-workflow History | L5, L6 |
| D21 | Dana | painful | Share dialog shows raw '404 Not Found' | dana-team-lead/shots/16-share.png | No raw status text in any dialog; say what the feature needs, or hide it | L7 |
| D22 | Dana | painful | Invite link points at the API port, not the app address | dana-team-lead/shots/20-invite.png | Build invite links from the configured public URL; verify outside a local setup | L5 |
| D23 | Dana | annoying | Share (per workflow) and People (per team) are two unlinked places for access | report, Task 4 | Share dialog links to Settings, People and vice versa | L5, L7 |
| D24 | Dana | cosmetic | Team settings reopens on reload via /settings (works) | report, Task 4 | Becomes a normal page at /settings/:pane | L5 |
| D25 | Dana | annoying | Notifications is one level inside Team settings, not in the gear menu | dana-team-lead/shots/21-notifications.png | First-level pane in the Settings left list | L5 |
| D26 | Dana | painful | 'Alert when a run fails' is off by default | dana-team-lead/shots/21-notifications.png | Default on, to the owners (product decision, reason: it is the one alert managers want and most never find) | L5 |
| D27 | Dana | annoying | Alerts page does not say what the alert says or how often | dana-team-lead/shots/21-notifications.png | Preview line of a sample alert, and the rate | L5 |
| D28 | Dana | annoying | At 1280, workflow title and the 'Deploy schedule' button crowd each other | dana-team-lead/shots/12-loaded.png | Editor page header: breadcrumb, state text, chip and actions on one line at 1280 | L7 |
| D29 | Dana | annoying | Nothing says what the Runs numbers count (does failed include retries) | report, Couldn't find | Tooltip on each count with the definition. Drawn: success = succeeded / (succeeded + failed), finished runs only, with a definition tooltip; chips name their period (runs-list.html) | L2 |
| M01 | Marco | annoying | make not on PATH outside the nix shell; make help missing | report, Getting it running | As D01 | L0 |
| M02 | Marco | annoying | direnv exec . fails in a fresh workspace (no .envrc) | report, Getting it running | Quickstart names the one working entry | L0 |
| M03 | Marco | annoying | Fixed ports 8080 and 5173 for docker compose | report, Getting it running | As D02 | L0 |
| M04 | Marco | blocker | A run needs a real Argo cluster and connector; nothing to look at without one | marco-daily-data/shots/02-runs.png, 03-connect.png, 05-added.png | make demo seeds runs of every state with logs without a cluster | L0 |
| M05 | Marco | painful | cmd/seed-run-demo is undocumented, needs auth and an account, makes failures only with no logs | report | Extend it: all states, logs, history spread over days; document it | L0 |
| M06 | Marco | painful | No 'overnight' or 'since yesterday evening'; only 24h, 7d, 30d | marco-daily-data/shots/11-runs.png | Custom range and 'since' presets | L2 |
| M07 | Marco | painful | Workflow name cut off; rows of one workflow differ by a 4-char hash; email column cut | marco-daily-data/shots/11-runs.png | Workflow column never truncates first; a params summary under the name; the id in the tooltip | L2 |
| M08 | Marco | annoying | Editor title and 'Deploy schedule' stay in the top bar of the Runs page | marco-daily-data/shots/11-runs.png | As D12 | L4 |
| M09 | Marco | blocker | Failing step shows no log at all | marco-daily-data/shots/12-run-detail.png, 13-checkout-step.png | Log reader on the run page | L1 |
| M10 | Marco | painful | No search in a step's log; only 'Filter steps by name' | marco-daily-data/shots/13-checkout-step.png | Log search with n of m | L1 |
| M11 | Marco | painful | No download or link to the cluster's own log | marco-daily-data/shots/13-checkout-step.png | Download button; 'Open in Argo' when the cluster has a UI URL | L1 |
| M12 | Marco | painful | 'No logs recorded' does not say gone, never shipped, or demo | marco-daily-data/shots/13-checkout-step.png | Three explained empty states, each with a next action | L1 |
| M13 | Marco | painful | Run opens as a modal over the list with the page greyed | marco-daily-data/shots/12-run-detail.png | Page, not modal | L1 |
| M14 | Marco | painful | Compare is with the previous run, not the last successful one | marco-daily-data/shots/12-run-detail.png | Changes tab selector: previous, last successful, pick | L1 |
| M15 | Marco | painful | The diff is one line of connector hashes | marco-daily-data/shots/12-run-detail.png | Show names; group changes by parameters, image, cluster, workflow content | L1 |
| M16 | Marco | annoying | 'Previous run' swaps the modal contents; only a long id shows it changed | marco-daily-data/shots/15-prev-run.png | Real navigation: URL, title and breadcrumb change | L1 |
| M17 | Marco | painful | Previous run dated 11:32 for a run that started 11:28 | marco-daily-data/shots/15-prev-run.png | Investigate: likely the link uses finish time or a different run; fix in L1 with a test. Cause found by reading the code (not reproduced): api/run_diff.go orders and dates the previous run by CreatedAt (when dagweave read it) while the header shows StartedAt; store/run.go dates archived runs by StartedAt. Fix: PreviousRun orders and dates by the same effective time, in Memory and Postgres, with a test of an archived run read after a newer live one | L1 |
| M18 | Marco | cosmetic | Short id #9b14 in the list, #9b14c37a in the detail | report | One short id length everywhere (8 characters) | L2 |
| M19 | Marco | painful | Retry run, Re-run, Retry step: three similar buttons, none explained | marco-daily-data/shots/16-hover-retry.png | One primary 'Retry from <step>', one 'Re-run', tooltips; third removed | L1 |
| M20 | Marco | annoying | Retry error sits above the red banner and reads as part of it | marco-daily-data/shots/17-after-retry.png | Toast outside the banner | L1 |
| M21 | Marco | annoying | 'Runs for this workflow' second modal duplicates expanding the row | marco-daily-data/shots/19-wf-history.png, 22-runs-for-wf.png | Workflow filter chip on the Runs page; no second modal | L2 |
| M22 | Marco | painful | Per-workflow modal resets the range to 30d after choosing 7d | marco-daily-data/shots/20-7d-prefix.png, 22-runs-for-wf.png | Range lives in the URL and is kept | L2 |
| M23 | Marco | painful | 'Name prefix' matches the Argo name, not the name shown | marco-daily-data/shots/20-7d-prefix.png | Search matches the display name and the error | L2 |
| M24 | Marco | annoying | Namespace and Name prefix have only placeholders as labels | marco-daily-data/shots/20-7d-prefix.png | Visible labels, under More filters | L2 |
| M25 | Marco | painful | No date range picker | report, Couldn't find | As M06 | L2 |
| M26 | Marco | annoying | Main list cannot be sorted or grouped; grouping is another tab | report, Couldn't find | Sortable columns; Newest or By workflow toggle. Drawn: sortable headers (aria-sort) and a By workflow view (runs-list-by-workflow.html) | L2 |
| A01 | Design lead | blocker | Run modal is 76% of the viewport at 1280 and 34% to 50% at 1920 (a 1100px box) | before/11-run-failed-*.png, metrics.json | Run page | L1 |
| A02 | Design lead | blocker | Log lines are below the fold: 0 visible at 1280 and 1366, 6 at 1440, 15 at 1920 | before/12-run-failed-step-logs-*.png | Log pane at least 50% of the viewport, opens at the first error. Drawn: run-page.html lands on the first error (line 4,098) with 3 lines above, no scripted scroll; log pane 47% at 1280, 49% at 1366, 53% at 1440, 64% at 1920 (the review's 50% target is met from 1440; the toolbar takes two rows below 1440) | L1 |
| A03 | Design lead | painful | Log box fixed at 320px; all 4,207 lines in the DOM | before/12-run-failed-step-logs-*.png | Windowed log reader that takes the remaining height | L1 |
| A04 | Design lead | painful | Opening a workflow shows workflow settings in the inspector (about 300px of crowded fields, orange Parameters tint) | before/03-editor-open-workflow-*.png | Inspector opens on Step; Workflow tab leads with Parameters | L7 |
| A05 | Design lead | annoying | Workflow name box shows 'Untitled workflow' after opening by URL | before/03-editor-open-workflow-*.png | Name loads with the workflow; page header shows it | L7 |
| A06 | Design lead | painful | Top bar holds Close, Saved, 'Opened workflow x', Runs, a failed badge, Test, cluster, Run split, gear, theme | before/04-editor-step-selected-*.png | Global header of three tabs; page header of breadcrumb, state, chip, three actions | L4, L7 |
| A07 | Design lead | painful | Gear menu mixes workflow settings with team and admin pages | before/08-settings-menu-*.png | Settings page; workflow settings stay in the inspector | L5 |
| A08 | Design lead | painful | Workflows, Import, Templates, Library hidden in the hamburger | before/07-workflow-menu-*.png | Workflows is a tab; Import, Templates, Library in the New workflow menu | L4, L6 |
| A09 | Design lead | painful | Dismissed Git banner leaves a tiny pill in the canvas, under the top bar | before/06-editor-from-git-dismissed-*.png | Git chip in the editor header | L3 |
| A10 | Design lead | annoying | Runs summary tiles take 140px at 720; run id truncated to '#run-' | before/10-runs-list-*.png | Filter chips with counts; id in tooltip | L2 |
| A11 | Design lead | painful | Triggers modal: five buttons per row, wide ID column, lastError text, 30% of the screen at 1920 | before/16-triggers-*.png | Triggers page with a side panel for edit; row action Run now | L9 |
| A12 | Design lead | annoying | Onboarding tour overlays the editor on first run | before/01-first-run-*.png | As D08 | L8 |
| A13 | Design lead | annoying | /runs/:id opens the editor with a modal over it | before/11-run-failed-*.png | Page route | L1 |
| A14 | Design lead | annoying | Run Details block (status, params, started by, cluster, traces notice) pushes the steps down | before/11-run-failed-*.png | One-line meta strip; Overview tab; traces notice on Overview only | L1 |
| A15 | Design lead | annoying | Editor canvas about 60% empty with a workflow open while the inspector crowds | before/03-editor-open-workflow-*.png | Fit the graph on open; inspector 23vw | L7 |

| P01 | Priya | annoying | Tour reappears on every reload; steps 2 and 3 spotlight nothing | priya-platform-eng/shots/001-004 | Tour becomes an empty state; dismissal stored per user; no spotlight on absent elements | L8 |
| P02 | Priya | painful | Library search for 'hello' finds nothing | priya-platform-eng/shots/006 | Search matches names, tags and descriptions | L6 |
| P03 | Priya | annoying | An opened example has no workflow id in the URL | priya-platform-eng/shots/009 | /workflows/:id as soon as a workflow is created or loaded | L7 |
| P04 | Priya | annoying | 'Runs on Choose a cluster' reads like a cluster name | priya-platform-eng/shots/010 | Run popover says 'No cluster selected' with a Connect action, styled as a state not a value | L7 |
| P05 | Priya | painful | Run with no cluster leads to a 'Connect your cluster' dialog taller than 768px | priya-platform-eng/shots/011-013 | Guided connect page under Settings, Clusters; dialogs never exceed the viewport | L5, L7 |
| P06 | Priya | blocker | The helm command embeds a loopback endpoint (127.0.0.1) the cluster can never reach | priya-platform-eng/shots/012 | Build the command from the configured public URL; warn when it is loopback | L5 |
| P07 | Priya | blocker | The token is shown once; the only working runner path was a local CLI whose login, connect and listen sequence nothing in the UI explains | priya-platform-eng/shots/013 | One page with the exact copyable sequence for a cluster and for this machine, token re-creatable | L5 |
| P08 | Priya | annoying | Test needs a cluster and says nothing | priya-platform-eng/shots/014 | Disabled with the reason and a Connect action | L7 |
| P09 | Priya | painful | A bad repo URL is explained as a pod, volume or controller problem 'not a bug in the step's code' | priya-platform-eng/shots/020 | The explanation comes from the failure reason; the cluster-problem text shows only when the reason is a pod, volume or controller one | L1 |
| P10 | Priya | painful | Retry run is greyed out with no reason | priya-platform-eng/shots/020 | Disabled controls carry a tooltip naming why | L1 |
| P11 | Priya | blocker | No logs anywhere; the Logs button on the live bar reopens the same dialog | priya-platform-eng/shots/026, 027, 030 | Log reader; the live bar's Logs goes to the run page at the running step | L1 |
| P12 | Priya | painful | The UI never says logs need Loki (only the chart README does) | report | The empty log state names the requirement and links to the setting | L1 |
| P13 | Priya | painful | Definition changes between runs show only a hash | priya-platform-eng/shots/031 | As M15: names and grouped changes | L1 |
| P14 | Priya | painful | Re-run starts at once with identical parameters; no chance to edit | priya-platform-eng/shots/021 | Re-run opens the parameters popover, pre-filled | L1 |
| P15 | Priya | painful | Parameter inputs are narrow and truncate the value | priya-platform-eng/shots/022 | Full-width, multi-line capable parameter fields | L7 |
| P16 | Priya | painful | Command and Args fields are narrow and hard to read | priya-platform-eng/shots/033 | Full-width multi-line editor for command and args | L7 |
| P17 | Priya | painful | A run sat at 'Running' with no steps shown for a long time | priya-platform-eng/shots/055 | Run page shows 'Waiting for the cluster', the latest event and elapsed time, and a warning past a threshold | L1 |
| P18 | Priya | painful | Import 'From GitHub' is a dead end when the server has no GitHub App | priya-platform-eng/shots/040-042 | Hide it or explain what is missing, with a link to Settings, Git integration | L7, L5 |
| P19 | Priya | annoying | Active tab label is white on a pale background | priya-platform-eng/shots/042 | Fix the contrast; add the dialog tabs to the contrast e2e | L7 |
| P20 | Priya | painful | Could not find how to link a workflow to a repo file; the From Git banner is not discoverable | priya-platform-eng/shots/038-050 | Git chip also exists when unlinked ('Not linked', with Link to Git); see spec section 6 | L3 |
| P21 | Priya | annoying | Push to Git hides in the Run dropdown, is one-way and unexplained | priya-platform-eng/shots/048-050 | Inside the Git chip popover with one sentence saying it exports | L3 |
| P22 | Priya | painful | The Push to Git form overflows at 768 and its buttons scroll off | priya-platform-eng/shots/050 | Dialogs fit the viewport; actions pinned in a footer | L3, L7 |
| P23 | Priya | annoying | Git integration says 'Not configured' without what is needed | priya-platform-eng/shots/047 | State the requirement and the setup steps | L5 |
| P24 | Priya | annoying | Cron triggers live under the gear and are not related to Output kind CronWorkflow | priya-platform-eng/shots/044, 051 | Triggers is a tab; Output kind gets a one-line explanation and a link to Triggers | L9, L7 |
| P25 | Priya | cosmetic | Default cron is hourly (0 * * * *) | priya-platform-eng/shots/054 | No change; the next-run preview already shows it | none |
| P26 | Priya | cosmetic | The trigger form works well: next-run preview, overlap policy, plain-English help | priya-platform-eng/shots/051-054 | Keep it in the Triggers page | L9 |

Totals: 96 rows. By severity: blocker 7, painful 46, annoying 36, cosmetic 7. Rows with lane none are not product problems or need no change.
| A16 | UX review | blocker | Copy gave table cells, not lines (timestamp and text on separate lines) | review R5 | Copy handler writes whole lines; Copy visible, Copy step log; truncation announced | L1 |
| A17 | UX review | blocker | Step list was not a keyboard control; no real Retry from here button | review R3 | List of buttons, arrow keys, aria-current, per-step button | L1 |
| A18 | UX review | blocker | Search and log load model undefined for large logs | review R7 | Paged tail load, server search with hit count, memory cap 5,000 lines, 500 MB notice; 4k, 50k, 1M fixtures | L1 |
| A19 | UX review | blocker | Long lines and Wrap undefined | review R6 | Wrap rule, 4,000 char cap, sticky line number | L1 |
| A20 | UX review | blocker | Only the failed state was drawn | review R12 | One file per state: running, queued, waiting for the cluster, succeeded, cancelled, expired, no archive, step not started, no logs, loading, load failed, partial | L1 |
| A21 | UX review | blocker | Compare tab not drawn | review R30 | run-page-changes (+ -empty, -none) with log diff of the first failed step | L1 |
| A22 | UX review | blocker | Rows were not links; Retry had no accessible name | review R15 | Workflow name links to the run; Retry named with workflow and age | L2 |
| A23 | UX review | painful | Retry gave no state or result link; list could reorder under the pointer | review R16, R17 | Retrying..., Retried: id link, toast alert on failure, 3 new runs button | L2 |
| A24 | UX review | painful | Running and Queued rows had an empty Why | review R18 | Active step with Logs link; queue reason | L2 |
| A25 | UX review | painful | Runs list was 626px too wide at 390px | review R23 | Card list at 390; run page and editor say they need 1024px | L2 |
| A26 | UX review | blocker | Git popover said edits are not saved while the header said Saved | review R34 | One rule: saved here, not in Git; same words in header, chip and popover | L3 |
| A27 | UX review | painful | Git chip: one state drawn, 207px wide against a 160px spec, no Unlink confirm or Pull | review R33, R35 to R37 | Five states with icons, 240px cap with ellipsis, Pull, Unlink confirm, reduced motion | L3 |
| A28 | UX review | painful | Log faint text 4.0:1; disabled buttons used no aria-disabled | review R14, R28 | Faint #8a93a4 is 6.1:1; aria-disabled plus reason text | L1 |
