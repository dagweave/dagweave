# Findings ledger

One row per problem found, from every user-test report and from my own walk of v0.1.6. Every problem has a fix and a lane (lanes are in spec.md section 9). The top-5 tables in spec.md are a summary; this file is the complete list and the source of truth.

Rules for adding to it: each new report adds rows, never edits an old row's source. A problem a second person hits gets one row with both sources in the Source column. A row is closed only by a merged change, which is recorded in the Fix column when it lands.

Source reports are in /home/tim/.local/state/dagweave-user-tests/<persona>/report.md. Tester screenshots are in the same place under shots/ (dana-team-lead, marco-daily-data); they are not copied into the repo. Design-lead screenshots are under docs/design/redesign-2026-12/before/.

Reports read so far: dana-team-lead (29 rows), marco-daily-data (26 rows). Not yet read: priya-platform-eng (not written at the time of this commit). Round 2 (about 8 personas on a real cluster) lands in the same directory.

| ID | Source | Problem | Evidence | Fix | Lane |
|---|---|---|---|---|---|
| D01 | Dana | make help does not exist; make refuses to run outside nix develop | report, Getting it running | make help target listing the real targets; README quickstart names the nix entry | L0 |
| D02 | Dana | README offers only docker compose on fixed ports 8080 and 5173; no demo or seed data mentioned | report, Getting it running | README 'see it in 5 minutes' with make demo; ports overridable by env | L0 |
| D03 | Dana | Web build bakes the API address in at build time, so a different port needs a rebuild | report, Getting it running | Document it in the quickstart; read the API base at runtime if the rewrite target allows (investigate in L0) | L0 |
| D04 | Dana | Playwright's downloaded browser does not run on NixOS | report, Getting it running | Environment issue, not a product problem. Out of scope; capture tools here use CHROMIUM_BIN | none |
| D05 | Dana | First screen says nothing about what dagweave is | dana-team-lead/shots/01-first-screen.png | One sentence and a docs link on the sign-in screen | L8 |
| D06 | Dana | After sign-in lands on a blank editor, not a how-are-things page | dana-team-lead/shots/03-signup-filled.png | Home is /workflows with recent workflows and a failed-lately strip | L6 |
| D07 | Dana | Crowded top bar; right panel opens on jargon (Output kind, Parameters) | dana-team-lead/shots/03-signup-filled.png | Three-tab header; inspector opens on Step; workflow tab leads with Parameters, rest under Advanced | L4, L7 |
| D08 | Dana | Four-step tour returns on reload and over a saved workflow | dana-team-lead/shots/04-tour-2.png, 05-tour-4.png | Tour becomes a Workflows empty state; dismissal stored per user | L8 |
| D09 | Dana | 'How Dagweave works' is last of 11 items in the gear menu | report | Help and tour in the avatar menu, next to Documentation | L4 |
| D10 | Dana | Runs page was easy to find and is what a manager wants (works) | dana-team-lead/shots/06-runs.png | Keep Runs as a first-level tab | L4 |
| D11 | Dana | Empty Runs page cannot show whether the layout works; no sample data | dana-team-lead/shots/06-runs.png | make demo (L0); the empty state offers 'Connect a cluster' and a link to the demo steps | L0, L2 |
| D12 | Dana | Runs page still shows 'Untitled workflow' and a workflow name box in the top bar | dana-team-lead/shots/06-runs.png | Global header carries no editor controls; each page has its own page header | L4 |
| D13 | Dana | 'Show test runs', 'Namespace', 'Name prefix' mean nothing to a manager | dana-team-lead/shots/06-runs.png | Under 'More filters' with labels and help text | L2 |
| D14 | Dana | No way to mark or see the team's important workflows | dana-team-lead/shots/08-by-workflow.png | Pin (star) a workflow; pinned first on Workflows home and in the Runs workflow filter | L6 |
| D15 | Dana | Runs starts on 30d; no 7-day default | dana-team-lead/shots/08-by-workflow.png | Default range 7d, kept in the URL | L2 |
| D16 | Dana | Two entries to the same runs history (hamburger and the row menu) | dana-team-lead/shots/10-workflows-list.png | Both link to /runs?workflow=<id>; the hamburger menu is retired | L2, L4 |
| D17 | Dana | Workflow list shows 'edited just now', not who | dana-team-lead/shots/10-workflows-list.png | Edited by and Edited columns | L6 |
| D18 | Dana | Row menu has no history or last-changed-by | dana-team-lead/shots/15-wf-more.png | History entry (audit log filtered to one workflow) | L6 |
| D19 | Dana | 'Info' tab is about a step, named as if about the workflow | dana-team-lead/shots/13-info.png | Remove the tab; workflow facts go to the Workflow tab | L7 |
| D20 | Dana | Who-changed answer lives in the security audit log: When column cut off, no per-workflow filter | dana-team-lead/shots/18-audit.png | Audit becomes a settings page with a fixed-width When column; filter by object; per-workflow History | L5, L6 |
| D21 | Dana | Share dialog shows raw '404 Not Found' | dana-team-lead/shots/16-share.png | No raw status text in any dialog; say what the feature needs, or hide it | L7 |
| D22 | Dana | Invite link points at the API port, not the app address | dana-team-lead/shots/20-invite.png | Build invite links from the configured public URL; verify outside a local setup | L5 |
| D23 | Dana | Share (per workflow) and People (per team) are two unlinked places for access | report, Task 4 | Share dialog links to Settings, People and vice versa | L5, L7 |
| D24 | Dana | Team settings reopens on reload via /settings (works) | report, Task 4 | Becomes a normal page at /settings/:pane | L5 |
| D25 | Dana | Notifications is one level inside Team settings, not in the gear menu | dana-team-lead/shots/21-notifications.png | First-level pane in the Settings left list | L5 |
| D26 | Dana | 'Alert when a run fails' is off by default | dana-team-lead/shots/21-notifications.png | Default on, to the owners (product decision, reason: it is the one alert managers want and most never find) | L5 |
| D27 | Dana | Alerts page does not say what the alert says or how often | dana-team-lead/shots/21-notifications.png | Preview line of a sample alert, and the rate | L5 |
| D28 | Dana | At 1280, workflow title and the 'Deploy schedule' button crowd each other | dana-team-lead/shots/12-loaded.png | Editor page header: breadcrumb, state text, chip and actions on one line at 1280 | L7 |
| D29 | Dana | Nothing says what the Runs numbers count (does failed include retries) | report, Couldn't find | Tooltip on each count with the definition | L2 |
| M01 | Marco | make not on PATH outside the nix shell; make help missing | report, Getting it running | As D01 | L0 |
| M02 | Marco | direnv exec . fails in a fresh workspace (no .envrc) | report, Getting it running | Quickstart names the one working entry | L0 |
| M03 | Marco | Fixed ports 8080 and 5173 for docker compose | report, Getting it running | As D02 | L0 |
| M04 | Marco | A run needs a real Argo cluster and connector; nothing to look at without one | marco-daily-data/shots/02-runs.png, 03-connect.png, 05-added.png | make demo seeds runs of every state with logs without a cluster | L0 |
| M05 | Marco | cmd/seed-run-demo is undocumented, needs auth and an account, makes failures only with no logs | report | Extend it: all states, logs, history spread over days; document it | L0 |
| M06 | Marco | No 'overnight' or 'since yesterday evening'; only 24h, 7d, 30d | marco-daily-data/shots/11-runs.png | Custom range and 'since' presets | L2 |
| M07 | Marco | Workflow name cut off; rows of one workflow differ by a 4-char hash; email column cut | marco-daily-data/shots/11-runs.png | Workflow column never truncates first; a params summary under the name; the id in the tooltip | L2 |
| M08 | Marco | Editor title and 'Deploy schedule' stay in the top bar of the Runs page | marco-daily-data/shots/11-runs.png | As D12 | L4 |
| M09 | Marco | Failing step shows no log at all | marco-daily-data/shots/12-run-detail.png, 13-checkout-step.png | Log reader on the run page | L1 |
| M10 | Marco | No search in a step's log; only 'Filter steps by name' | marco-daily-data/shots/13-checkout-step.png | Log search with n of m | L1 |
| M11 | Marco | No download or link to the cluster's own log | marco-daily-data/shots/13-checkout-step.png | Download button; 'Open in Argo' when the cluster has a UI URL | L1 |
| M12 | Marco | 'No logs recorded' does not say gone, never shipped, or demo | marco-daily-data/shots/13-checkout-step.png | Three explained empty states, each with a next action | L1 |
| M13 | Marco | Run opens as a modal over the list with the page greyed | marco-daily-data/shots/12-run-detail.png | Page, not modal | L1 |
| M14 | Marco | Compare is with the previous run, not the last successful one | marco-daily-data/shots/12-run-detail.png | Changes tab selector: previous, last successful, pick | L1 |
| M15 | Marco | The diff is one line of connector hashes | marco-daily-data/shots/12-run-detail.png | Show names; group changes by parameters, image, cluster, workflow content | L1 |
| M16 | Marco | 'Previous run' swaps the modal contents; only a long id shows it changed | marco-daily-data/shots/15-prev-run.png | Real navigation: URL, title and breadcrumb change | L1 |
| M17 | Marco | Previous run dated 11:32 for a run that started 11:28 | marco-daily-data/shots/15-prev-run.png | Investigate: likely the link uses finish time or a different run; fix in L1 with a test | L1 |
| M18 | Marco | Short id #9b14 in the list, #9b14c37a in the detail | report | One short id length everywhere (8 characters) | L2 |
| M19 | Marco | Retry run, Re-run, Retry step: three similar buttons, none explained | marco-daily-data/shots/16-hover-retry.png | One primary 'Retry from <step>', one 'Re-run', tooltips; third removed | L1 |
| M20 | Marco | Retry error sits above the red banner and reads as part of it | marco-daily-data/shots/17-after-retry.png | Toast outside the banner | L1 |
| M21 | Marco | 'Runs for this workflow' second modal duplicates expanding the row | marco-daily-data/shots/19-wf-history.png, 22-runs-for-wf.png | Workflow filter chip on the Runs page; no second modal | L2 |
| M22 | Marco | Per-workflow modal resets the range to 30d after choosing 7d | marco-daily-data/shots/20-7d-prefix.png, 22-runs-for-wf.png | Range lives in the URL and is kept | L2 |
| M23 | Marco | 'Name prefix' matches the Argo name, not the name shown | marco-daily-data/shots/20-7d-prefix.png | Search matches the display name and the error | L2 |
| M24 | Marco | Namespace and Name prefix have only placeholders as labels | marco-daily-data/shots/20-7d-prefix.png | Visible labels, under More filters | L2 |
| M25 | Marco | No date range picker | report, Couldn't find | As M06 | L2 |
| M26 | Marco | Main list cannot be sorted or grouped; grouping is another tab | report, Couldn't find | Sortable columns; Newest or By workflow toggle | L2 |
| A01 | Design lead | Run modal is 76% of the viewport at 1280 and 34% to 50% at 1920 (a 1100px box) | before/11-run-failed-*.png, metrics.json | Run page | L1 |
| A02 | Design lead | Log lines are below the fold: 0 visible at 1280 and 1366, 6 at 1440, 15 at 1920 | before/12-run-failed-step-logs-*.png | Log pane at least 50% of the viewport, opens at the first error | L1 |
| A03 | Design lead | Log box fixed at 320px; all 4,207 lines in the DOM | before/12-run-failed-step-logs-*.png | Windowed log reader that takes the remaining height | L1 |
| A04 | Design lead | Opening a workflow shows workflow settings in the inspector (about 300px of crowded fields, orange Parameters tint) | before/03-editor-open-workflow-*.png | Inspector opens on Step; Workflow tab leads with Parameters | L7 |
| A05 | Design lead | Workflow name box shows 'Untitled workflow' after opening by URL | before/03-editor-open-workflow-*.png | Name loads with the workflow; page header shows it | L7 |
| A06 | Design lead | Top bar holds Close, Saved, 'Opened workflow x', Runs, a failed badge, Test, cluster, Run split, gear, theme | before/04-editor-step-selected-*.png | Global header of three tabs; page header of breadcrumb, state, chip, three actions | L4, L7 |
| A07 | Design lead | Gear menu mixes workflow settings with team and admin pages | before/08-settings-menu-*.png | Settings page; workflow settings stay in the inspector | L5 |
| A08 | Design lead | Workflows, Import, Templates, Library hidden in the hamburger | before/07-workflow-menu-*.png | Workflows is a tab; Import, Templates, Library in the New workflow menu | L4, L6 |
| A09 | Design lead | Dismissed Git banner leaves a tiny pill in the canvas, under the top bar | before/06-editor-from-git-dismissed-*.png | Git chip in the editor header | L3 |
| A10 | Design lead | Runs summary tiles take 140px at 720; run id truncated to '#run-' | before/10-runs-list-*.png | Filter chips with counts; id in tooltip | L2 |
| A11 | Design lead | Triggers modal: five buttons per row, wide ID column, lastError text, 30% of the screen at 1920 | before/16-triggers-*.png | Triggers page with a side panel for edit; row action Run now | L9 |
| A12 | Design lead | Onboarding tour overlays the editor on first run | before/01-first-run-*.png | As D08 | L8 |
| A13 | Design lead | /runs/:id opens the editor with a modal over it | before/11-run-failed-*.png | Page route | L1 |
| A14 | Design lead | Run Details block (status, params, started by, cluster, traces notice) pushes the steps down | before/11-run-failed-*.png | One-line meta strip; Overview tab; traces notice on Overview only | L1 |
| A15 | Design lead | Editor canvas about 60% empty with a workflow open while the inspector crowds | before/03-editor-open-workflow-*.png | Fit the graph on open; inspector 23vw | L7 |

Totals: 70 rows. Rows with lane none are not product problems.
