# Independent UX review: run lanes

Reviewer: independent, did not write the spec. Scope: L1 (run page and log reader at /runs/:id), L2 (runs list), retry and compare (part of L1, reviewed separately here), L3 (Git chip). Other lanes wait for round 2.

Method: prototype/run-page.html, runs-list.html and workflow-editor.html opened in headless Chromium 159 via Playwright at 1280x720, 1366x768, 1440x900, 1920x1080 and 390x844, plus a keyboard-only tab walk, DOM probes (copy selection, a 20,000-character line, computed contrast, focusability) and a replay of the three testers' tasks. The three reports in ~/.local/state/dagweave-user-tests were read in full. Probe scripts and screenshots are not committed.

## Verdicts

| Lane | Verdict |
|---|---|
| L1 run page and log reader | Change these things. The layout is right and the size claims hold. The log reader as drawn cannot do what the spec says it does (R1 to R14). |
| L2 runs list | Change these things (R15 to R24). The cause column and row Retry are good; the list is not keyboard-operable and drops filters people use. |
| Retry | Change these things (R25 to R29). Two buttons is right; the labels, the DAG meaning and the disabled-state rule are not. |
| Compare (Changes tab) | Rethink before building. Nothing of it is prototyped, and Marco's task 3 and Priya's P13 hang on it (R30 to R32). |
| L3 Git chip | Change these things (R33 to R38). The placement is right; the states, the copy and the destructive button need work. |

## What holds

- At all four sizes there is no page scroll; the log pane is 963x512 (1280), 1028x560 (1366), 1090x692 (1440) and 1570x872 (1920), as metrics.json says.
- Run page header is one line at 1280. Failed rows in the runs list carry the step and the error text. A1, A13, A10, D12, M08, D15 are fixed in the prototype.
- Dark log pane, aria-pressed on toggles, a labelled search box and filter groups, native focus rings on every control.

## Ledger rows: claimed fixed vs shown in the prototype

"Shown" means a reviewer can see it in the prototype. "Spec only" means the spec says it and the prototype cannot show it. "Not fixed" means the prototype contradicts the claim.

| Rows | Status |
|---|---|
| A01, A13, A14 (meta strip), D10, D12, M08, D15, A10, M13 | Shown |
| M09 (a failing step has a log) | Shown, but see R1: the log does not open on the error |
| A02 (log opens at first error) | **Not fixed.** On load the log is scrolled to line 3980; the first error (4098) is 2,248px below the top of a 512px pane. The after/ screenshots were taken after capture-after.mjs scrolled the log to the bottom, so they show something a user does not get |
| A03 (windowed, remaining height) | Spec only. The prototype has 126 lines, all in the DOM |
| M10 (search) | Partial. A box says "1 of 14" and the query matches visible lines, but there are zero highlights (no mark elements) |
| M11 (download, open in Argo) | Partial. A Download button; no "Open in Argo" |
| M12, P12 (three explained empty states, Loki named) | Spec only. No empty, loading or error state exists in any prototype |
| M14, M15, P13 (compare with last successful, names not hashes) | Spec only. The Changes tab is a label, not a page |
| M16 (real navigation between runs) | Spec only. The breadcrumb shows the run id; nothing shows a previous run |
| M17 (previous run dated after the run) | Spec only. The ledger says "likely the link uses finish time". That is a guess; it needs the cause found, not assumed |
| M19 (two buttons, tooltips) | Partial. Two buttons; no tooltip, no per-step "Retry from here" |
| M20 (toast, not in the banner) | Spec only |
| P09, P10 (explanation follows the reason, disabled has a reason) | Spec only. See R28 on tooltips for disabled buttons |
| P11 (live bar Logs goes to the run page) | Spec only. No running state is drawn |
| P14 (Re-run opens a parameter popover) | Spec only |
| P17 (waiting for the cluster, latest event) | Spec only. No running or pending state is drawn |
| D11, D13 (empty runs page, labelled "More filters") | **Not fixed in the prototype.** There is no More filters, no namespace, no "Show test runs", no empty state. Where test runs appear is undefined |
| D29 (what the counts mean) | **Not fixed.** "24 runs, 6 failed, 75% succeeded" has no definition, and 75% is 18 of 24, so the 1 running and 2 queued runs are counted as succeeded |
| M06, M25 (custom range, "since" presets) | Spec only. Period is 24h, 7d, 30d |
| M07 (workflow never truncates, params under the name, id in tooltip) | Partial. The name column is not cut, but the two failed ci-example/build-image rows differ only by "When"; there is no parameter summary and no title attribute on any cell |
| M18 (one short id length) | Not shown. The list shows no run id at all; the page shows "run-001" |
| M21, M22 (workflow filter chip, range kept in URL) | Spec only. There is no workflow filter in the list |
| M23, M24 (search matches the shown name; labels) | Partial. The placeholder says "workflow or error". It is the only label, which is what M24 complained about |
| M26 (sortable columns, grouping) | **Not fixed.** No header is a button; the By workflow view (the part Marco liked: success %, p50, p95, trend) is not drawn |
| D16 | Spec only |
| A09 (Git pill findable) | Shown |
| P20, P21 (chip when not linked, Push inside the popover) | Spec only. Only the linked state is drawn |

## Replay of the testers' tasks

**Marco (1440x900).** Task 1 (what ran overnight): better, still stuck on "since 6pm": no custom range, and the list is 7d rolling. He cannot tell two ci-example failures apart except by When. Task 2 (read the failing step's log, search "error"): he lands on the failed step and sees a log, a big win. He then types "error" and sees "1 of 14", but nothing is highlighted, Enter does nothing in a static page, and the next hit is unknown. In the real build the first-error heuristic decides whether he trusts it (R2). Task 3 (compare with last successful): stuck. No page to judge. Task 4 (retry what failed): he finds "Retry from build-image", but unit-tests and checkout are not described, and with a DAG "from" is ambiguous (R25). Task 5 (last week's runs of one workflow): stuck. No workflow filter and no date range in the prototype.

**Priya (1366x768).** Task 2 (why did it fail): improved. A bad repo URL still needs P09's text to be right, and her top blocker (no log, no reason) rests on empty states that are not drawn. Task 3 (fix and re-run): Re-run is "starts at once"; the spec says a parameter popover, but the popover is not drawn, nor how it looks with 20 parameters or a multi-line value. The run that sat at "Running" with no steps (P17) has no screen. Task 4 (Git): she would find the chip only if the unlinked state exists; it is not drawn.

**Dana (1280x720).** Her run-related ask is "how are things this week". Runs list answers it. She still cannot tell what "75% succeeded" counts (D29), and "Show test runs" is gone with no word on where test runs went. At 390 wide the list shows Status, When and Took only, with no workflow name (she checks on her phone). The prototype puts her on a Retry button with no confirmation and no result.

## Problems and required changes

Severity: B blocks the job, P painful, A annoying.

### L1 run page and log reader

**R1 (B). The log does not open at the first error.** Measured above. The spec's "opens at the first error" is the single biggest promise of the redesign (A02, M09). Required: the prototype must load scrolled so the first error line is in view with at least 8 lines of context above it, and the after/ screenshots must be retaken without scripting the scroll. The spec must say what the first error is (R2).

**R2 (B). "First error" is undefined.** The spec highlights WARN and ERROR by token. Real logs are Go test output (`--- FAIL`), Python tracebacks (continuation lines with no level), stderr with no level, and messages such as "0 errors". A level-token heuristic will land on the wrong line or on none. Required: define the order: (1) lines from stderr if the log keeps the stream, (2) level token ERROR/FATAL/PANIC at line start or after the timestamp, (3) the known failure patterns the product already parses for the cause banner, (4) if none, jump to the last 20 lines of the failed step and say "no error line found, showing the end". Never leave "Jump to error" dead.

**R3 (B). Keyboard: the step list cannot be reached.** The steps are `div` elements with tabindex -1, no role, no handler. Keyboard-only users cannot switch steps, which is the main navigation of the page. Required: steps are a listbox or a list of buttons, arrow keys move, Enter selects, `aria-current` kept; each failed step row has a real "Retry from here" button in the tab order.

**R4 (P). Keyboard: 7 stops before the content, no skip link, and the log is `role="log"`.** The tab walk is 7 header stops, then breadcrumb, then actions, before the first step. `role="log"` has an implicit live region, so a screen reader would read 50k lines while following. Required: a "Skip to log" link; `role="region"` with a label on the log, and one `aria-live="polite"` status line that reports "Run failed" or "Step finished", not lines. The reader tabs are `<a href="#">` inside `role="tablist"`: make them real tabs (role tab, arrow keys, `aria-selected`) or plain links with no tablist role. Every `href="#"` in the prototype (8 on the run page) must be a real URL in the build.

**R5 (B). Copy is broken.** Selecting three lines and copying returns the timestamp and the text on separate lines (`"11:16:00.000\nINFO ..."`), because each line is a three-cell grid. Line numbers are correctly excluded. Required: a line copies as one line, in the same text the user sees (with or without timestamps per the toggle). Add "Copy line", "Copy visible", "Copy step log" and a unit test on the selection text. Because the list is windowed, a plain drag-select across more than the rendered rows will copy only the rendered rows; the pane must intercept copy and take the range from the data, and say so when it truncates.

**R6 (B). Long lines and Wrap.** A single 20,000-character line makes the pane scroll 150,712px wide. The line number scrolls off (left edge at -2,693px after scrolling), and the error background stops at the viewport width, so the highlighted line becomes unmarked halfway across. Wrap cannot work as drawn (`white-space: pre` on a grid). Required: wrap on by default for lines over a limit, with the line number sticky; a hard cap per rendered line (for example 4,000 characters, then "... 16,000 more characters, show" which loads the rest); the full-width highlight must follow the scroll (the line is as wide as its content). Windowing must handle variable row height when Wrap is on. Say how the minimap and "n of m" count wrapped rows.

**R7 (B). 50k-line logs: the spec has no load model.** The spec says "windowed" but not where the data comes from. Required (a design decision before L1 starts): the API serves a log by line range and has a total count; search is either server-side or the client has the whole log, and the spec says which and the size limit. Specify: time to first line (progressive: the visible window loads first, then the minimap); what is shown for a 500 MB log (a size notice, the tail, and Download); memory cap; and that "n of m" for a streaming log is "14+" until the load ends. A 50k-line fixture and a 1-million-line fixture are needed in the e2e as well as the 4,000 line one.

**R8 (P). Errors only has no context.** Filtering to WARN and ERROR lines hides the lines before them, which is what a person reads. Required: errors only shows each error with 3 lines of context either side and a separator "... 212 lines hidden", keeps original line numbers, and a click expands the gap. Fix the filter's behaviour for multi-line traces (continuation lines belong to the previous level).

**R9 (P). Search is drawn with no highlighted hits, no empty result, and no state.** Required in the prototype: highlighted hits (the spec's mark colour), the current hit stronger, "No matches" in the box, a regex/case toggle decision (state it, even if "no"), the query's `#L` and `q=` in the URL. In errors-only mode, search applies to the filtered view or to all lines; say which and show it. Ctrl+F interception only when the pane has focus, with Esc to release it, or a keyboard user cannot use the browser's find on the rest of the page.

**R10 (P). Follow mode is specced and not drawn.** On the finished run the toolbar shows "Follow" off, which is a control that does nothing. Required: hide Follow on finished steps; on a running step, draw it on with a pause banner ("Paused, 214 new lines, Jump to latest") that never moves the scroll. Draw the running and the pending run page (see R12). Decide and write down: selected step never changes by itself after the page opened, unless "Follow the run" (a separate toggle) is on. Otherwise a late failure steals the user's place.

**R11 (P). Layout shift when the cause banner appears.** The page has a cause banner row between header and panes. On a running run it does not exist; when the run fails it appears and pushes the log down 48px, mid-read. Required: reserve the row (status strip that reads "Running, 2m19s" and becomes the cause) or overlay it, so the pane never moves.

**R12 (B). There is only one state.** There is no running, queued, waiting for the cluster (P17), succeeded, cancelled, expired-log, no-archive, step-not-started, step-has-no-logs, loading, load-failed, or partial (some steps loaded) state. The spec's three dead-end states (M12) carry Marco's and Priya's blockers (P11, P12). Required: draw every one of these before L1 is estimated; each empty state gets a next action; a load failure is "Could not load this log, Retry" with the HTTP reason in a details line (no raw 404 text, per D21); a running run has a Stop button (see R26) and elapsed time that ticks in the title and in the tab title.

**R13 (P). Steps column does not scale.** Withitems and loops produce hundreds of pods; a retry produces several attempts per step ("5 attempts" in the list). The prototype shows five steps and a filter box. Required: group repeated steps ("process x 214, 3 failed") with expand; show attempts as a sub-list with a log per attempt; steps keep original order; the failed ones can be shown first. The spec's "All steps" merged stream is in the text but not in the steps column; add it as the first row. "All containers" is a toggle button in the prototype but a select in the spec; init, wait and sidecar containers need a labelled select with the default being the main container.

**R14 (A). Smaller reader items.** ANSI colour codes and carriage-return progress bars (docker pulls) are not mentioned: strip or render, state which. Timestamps: source and timezone, and lines without one. `--log-faint` (#6b7483) on #0f1218 is 4.0:1, under 4.5:1, for 12.5px line numbers and timestamps; lighten it. The "?" hotkey popover is specced and absent; hotkeys e, f and / must not fire while typing in the search box. A line number click copying a link must show a toast. Sharing `q=` in the URL puts what the user typed into history and logs; do not put it in the URL by default, only in "Copy link". The run title is "run-001" in the prototype and an 8-character id in M18; use the same one in the list tooltip, breadcrumb, tab title and toasts.

### L2 runs list

**R15 (B). Rows are not keyboard-operable.** No row has a link, a tabindex or a handler (0 links in tbody). The only tab stops are the four Retry buttons, and all four are named just "Retry" with no workflow or run. Required: the workflow name in each row is a real link to /runs/:id (so middle-click and copy-link work); the row click is an addition, not the only way. Retry buttons get an accessible name "Retry ci-example, run 12m ago".

**R16 (P). Retry on a row has no confirmation, no result and no double-click guard.** Clicking starts a run. Nothing shows where it went; the old row keeps its button, so a second click starts a second run. Required: after click the button becomes "Retrying..." and then "Retried: run-002" as a link; the old row says so; a failure is a toast with the reason. If the retry is "from the failed step" or "re-run" is not stated on the row; the tooltip must say "Retry from build-image" so that Marco's M19 is not rebuilt in the list.

**R17 (P). Live lists move under the cursor.** Running and queued rows exist; new runs arrive on top. A row that jumps while a person moves to Retry causes a wrong click. Required: do not reorder or insert while the pointer or keyboard focus is in the table; show "3 new runs" at the top instead; no auto-refresh of counts that makes the chips jump.

**R18 (P). Running and queued rows say nothing.** No current step, no progress, no "Cancel". Required: Running shows the active step name in the Why column ("running: build-image 2/5"), with a link to the log; Queued shows why (cluster busy, waiting for a slot).

**R19 (P). D13 and D11: a filter and an empty state were dropped.** "Show test runs", Namespace and Name prefix are gone with no "More filters". Test runs mixed into the list is a defect Dana called out; deleting the toggle without saying where test runs live is a regression for the people who ran Test. Required: a "More filters" popover with labelled Namespace, Name prefix (renamed "Argo name"), Show test runs; and draw the empty, loading, error and no-results states of the list.

**R20 (P). D29: counts.** "75% succeeded" counts 3 non-terminal runs as succeeded. Required: success rate = succeeded / (succeeded + failed) over finished runs; each chip has a tooltip stating its definition (including whether retries count once); the footer line and the chips use the same period.

**R21 (P). M06, M07, M21 to M26 are specced but not drawn.** Custom range and "since" presets; the workflow filter chip; sortable headers with aria-sort; the By workflow view; labelled filters. Two rows read the same (ci-example, build-image, same error) and differ only by When; Marco's M07 is not fixed until a parameter summary (for example "branch=main") sits under the name and the run id is in a tooltip. Required: draw these, including a workflow filter with 100+ workflows (combobox with search).

**R22 (A). Truncated values with no tooltip.** The spec rule is "never a truncated value without a tooltip". The prototype has no title on any cell; the status badge ("Succeeded") overflows its 112px column at 1280 by a few pixels. Required: set a title (or an accessible disclosure) on every cell that can truncate, and widen the status column or shorten the badge.

**R23 (P). The 390 layout hides the workflow.** Under 700px the list shows Status, When, Took, Retry and nothing that says which workflow failed. The page also scrolls sideways (626px wide in a 390px viewport) because the header nav does not wrap. The spec says under 1280 is "supported, not designed for". People look at "did the nightly fail" on a phone. Required: either declare the web app desktop only and say so on the page, or make the 390 list a card (workflow, status, cause, When) and let the header collapse; do not ship a table that hides its identifying column.

**R24 (A). A running list needs a status strip.** The "Runs 6" nav badge is a failed count in every period and the "Failed 6" chip changes with the period; the two will disagree. Say what the badge counts (failed in the last 24h) and label it ("6 failed in 24h" in the title attribute and accessible name).

### Retry

**R25 (P). "Retry from build-image" is ambiguous in a DAG.** Steps are a DAG; checkout and unit-tests may run in parallel with build-image. "From" implies a line. Two failed branches would need two buttons. Required: the primary reads "Retry failed steps" and names them in the tooltip (and "Retry 2 failed steps" with two); a per-step "Retry from here" stays on each failed step row for the targeted case. State what happens to downstream steps (they re-run) and what happens to outputs of passed steps (reused).

**R26 (P). Missing controls.** No Stop for a running run, no Resume for a suspended one, no hint for a run that cannot be retried (expired workflow, deleted cluster). Required: Stop (with a confirm) for Running; the primary is hidden or replaced for non-failed states; the spec says "Re-run when nothing failed", and the rule is written for Succeeded only, so say it for Running, Cancelled, Errored.

**R27 (P). Re-run with parameters (P14).** Spec says a pre-filled popover. A workflow with 20 parameters or a multi-line value needs a drawer, not a popover (P15, P16 say the fields are cramped). Required: Re-run opens a side drawer with full-width, multi-line fields and a diff marker on every changed value, and a "Re-run with the same inputs" button at the bottom for the one-click case. Keyboard focus returns to Re-run.

**R28 (B). Tooltips cannot carry the reason for a disabled button.** P10 (Retry greyed with no reason) is "fixed" with a tooltip. A native disabled button receives no focus and no tooltip on keyboard or touch. Required: use `aria-disabled` with focus kept, and print the reason as text under the button row or in a one-line status ("Retry is off: the cluster prod-eks is offline, Connect"), not only in a title.

**R29 (P). Retry result.** The toast (M20) must contain a link to the new run and must outlive 5 seconds on failure; it is not an `aria-live` message in the prototype. Required: `role="status"` for success, `role="alert"` for failure, and the cause banner stays free of retry messages.

### Compare (Changes tab)

**R30 (B). Nothing to review.** The Changes tab is one word in a tab bar. The three testers' complaint (M14, M15, P13) is about what the comparison shows, and the spec's only content is "names, not hashes". Required before L1 is estimated: a prototype of the tab with: the compare selector (previous, last successful, pick a run, with the picked run's status and time next to it); a result with groups (Parameters, Image/code, Cluster, Workflow definition) where a definition change is a readable step-level diff, not a hash; an empty result ("Nothing changed between these runs. The failure is not caused by a definition or parameter change.") because that is what a person wants to know; and what is shown when there is no earlier successful run.

**R31 (P). Compare the logs, not only the inputs.** For "why did it start failing" the useful view is the failed step's log against the same step's log in the last good run. Required: decide whether L1 includes "compare logs for this step" (side by side, first differing line); if not, say so in the spec so round 2 does not log it again.

**R32 (A). M16/M17.** Moving to another run must change the URL, title and breadcrumb. M17 (a previous run dated later than the run) is an unexplained data bug. The spec calls it "likely finish time"; read the code and find the cause, add a test, and record the cause in the ledger.

### L3 Git chip

**R33 (P). The chip has no state.** The spec says the dot is blue, amber or red; the prototype chip has no dot and one blue background. Colour alone is not enough either. Required: draw in sync, local changes not pushed ("2 changes"), conflict, push failed, and "Not linked", each with an icon and text, and a non-colour cue.

**R34 (B). The popover contradicts itself.** The prototype says "Git owns this file, so edits here are not saved. They go to Git when you push." The header next to it says "Saved". The spec says "edits here go to Git when you push". An edit is either kept in dagweave until pushed (then the header should say "Unsaved, not pushed") or it is lost (then the editor must be read-only or say so before the first edit). Required: pick one and make the header state text, the chip and the popover use the same words.

**R35 (P). "Push to Git" is the primary in the in-sync state.** With the blue (in sync) dot there is nothing to push; a primary button with nothing to do is a trap. Required: Push to Git is primary only when there are local changes; otherwise it is disabled with the reason. Say where "pull the latest from Git" lives: the popover has Push, See changes, Unlink and no Pull or Refresh, and a repo edited elsewhere is the common case.

**R36 (P). Unlink is destructive and one click.** It is styled as a danger button and has no confirm. Required: a confirm that says what happens to the file and to run history, or a two-step.

**R37 (A). The chip is an anchor.** It is `<a href="#">` with `aria-haspopup="dialog"`. Required: a button with `aria-expanded`, Esc to close, focus returns to the chip; the popover is not a modal and does not block the canvas. The spec says 160px; the drawn chip is about 207px at 1280. With a long repo and branch (`acme-platform/data-pipelines · feature/DAG-1234-add-nightly-compaction`) it will push YAML, Test and Run off the line; give the label a max width with a middle ellipsis and the full text in the popover. The "pulse once" animation must respect prefers-reduced-motion, and the count must stay after the pulse ends.

**R38 (A). Links in the header.** "Last run failed 12m ago" links to the runs list in the prototype, not to that run as the spec says; the breadcrumb workflow name on the run page links to the editor, not to that workflow's runs, so the way back to "what else ran for this workflow" is missing.

## Required changes, in order

1. Before L1 starts: decide the log API (R7), the first-error definition (R2), the retry vocabulary (R25), the edit-vs-save rule for Git workflows (R34), and prototype the Changes tab (R30).
2. Redraw run-page.html with: load at the first error (R1), step list as a real control (R3), highlighted search with a no-match state (R9), the running, pending and finished states (R10 to R12), the three empty states, a loading state and an error state, wrap and a long line, and the 4,000, 50,000 line limits written in the spec. Retake the screenshots without scripted scrolling.
3. Redraw runs-list.html with row links, More filters, sortable headers, By workflow, the workflow filter and a custom range, the empty, loading, error and no-results states, tooltips and the retry confirmation states; fix the 75% (R15 to R24).
4. Redraw the Git chip in all five states plus Not linked, and the popover with Pull (R33 to R37).
5. Keep a unit test for each: copy text (R5), windowing with Wrap on (R6), follow pausing (R10), error navigation (R2), aria-disabled and the reason text (R28).
6. Do not start L2 before L1 is merged only because the rows link to the page; L2's keyboard and retry work (R15 to R17) can be built on the old modal's route if L1 slips.


## Re-check of d2c6094d

Reviewer: the same independent reviewer. Checked against the spec text and the prototypes in prototype/, not against the mapping in spec.md section 12. Method: every state file opened in headless Chromium 159 (Playwright), one browser at a time, at 1280x720 and 1440x900, plus 390x844 for the list and the run page. Probes: page-scroll flags, console errors, the first-error position, the tab and link attributes, the roles and live regions, the cell titles, the strip height in all 23 run-page states, computed colours, a selection and copy test, and screenshots of 15 states. Probe scripts are not committed.

### Finding that touches several items: proto.js does not run

prototype/proto.js ends with an unclosed `if(log){` block, so every page logs `Uncaught SyntaxError: Unexpected token ')'` and none of the file executes (`node --check proto.js` fails at line 15). The spec says proto.js supplies the arrow keys, the copy rule, the "?" hotkey, Esc on the Git chip and the click guard on aria-disabled buttons. None of them works in any prototype. The first error is still in view at both sizes with 3 context lines above it, but only because the markup is a 26-line window that starts at line 4,095, not because anything scrolled. A selection of three log lines still copies timestamp and text on separate lines. This is a one-brace fix, but the mapping in section 12 claims it works, and R3, R5 and R37 are affected.

### Verdict per R item

| R | Verdict | Basis |
|---|---|---|
| R1 | Met | First error in view at 1280x720 and 1440x900, 3 lines above, no scripted scroll in the capture. The after/ shots match what I measured. |
| R2 | Met | Defined in order (ERROR, FATAL, panic, Traceback, non-zero exit; else last 50 lines of that step), decided server side, and "Jump to first error" is always live. |
| R3 | Partly met | Steps are buttons in one list with aria-current, and each failed step has a real button named "Retry from build-image". The arrow-key handler never runs (proto.js), so the keyboard model is not shown. |
| R4 | Met | "Skip to content" is the first link (#main), the log is a labelled region, one polite status line, tabs are links to real files, no href="#" in any page. |
| R5 | Partly met | Spec rule, buttons and the unit test are right. The prototype's copy handler is dead: copying three lines still returns "11:18:46.000\n--- FAIL ...". |
| R6 | Met | Wrap on by default over 240 characters, line number stays left, one row per line number, "show 3,180 more characters" on a 3,300-character line, 4,000 cap and the count rule written down. |
| R7 | Met | Range and tail API, first 200 lines under 1 s, 5,000-line memory cap, server-side search, "4,312 and growing" and "14+", 500 MB notice, 4k, 50k and 1M fixtures listed. |
| R8 | Met | Drawn: 9 error lines, 3 lines of context each side, "... 9 lines hidden (4108 to 4116) click to show", original line numbers, continuation lines kept with their level. |
| R9 | Met | Marked hits, stronger current hit, "No matches in the whole log" state, Aa and regex decided, query kept out of the URL, Ctrl+F only with focus. Nit: the search file says "6 hits" but 9 lines are marked on screen; fix the fixture. |
| R10 | Met | Running state drawn with Follow and the paused banner; Follow is absent on finished steps; "Follow the run" is a separate box, off by default. |
| R11 | Met | The status strip is 40px in all 23 run-page states at both sizes. |
| R12 | Met | Queued, waiting for the cluster, running, succeeded, cancelled, expired, no archive, step not started, step with no logs, loading, load failed and partial are all drawn. Each has a next action except partial and loading, which need none. Nit: the loading state prints design text ("a log of 1,000,000 lines opens the same way"); cut it. |
| R13 | Met | "All steps" first, Order select, group row "scan-images (214 steps, 3 failed)", attempts list with a log per attempt, labelled Container select defaulting to main. The expanded group is not drawn, and the group row is cut at 1280 with no title. |
| R14 | Partly met | Decided: ANSI, carriage returns, timestamp source and zone, faint colour #8a93a4 (6.0:1, was 4.0:1), the 8-character id, q= kept out of the URL. Hotkey popover drawn, but hotkeys cannot work (proto.js). Not met inside the prototypes: the breadcrumb says a3f9c2d1 in all 23 states while the tab titles say 3f2a91bc, 7e21c0aa, c04d77e2, 60c7ae15 and 9bd3e0c4, and the queued page is titled "data-transformations" under a "ci-example" breadcrumb. The "one id everywhere" rule is contradicted by its own fixtures. |
| R15 | Met | 13 of 13 rows have a link to the run, and each Retry is named "Retry ci-example, run 12m ago". |
| R16 | Met | "Retrying..." (aria-busy, aria-disabled), "Retried: 7e21c0aa" link, error toast with role=alert and Details, success toast with role=status. Nit: that id belongs to the feature/db-pool row, not the retried branch=main row. |
| R17 | Met | "3 new runs, show" next to the title; no reordering rule stated. |
| R18 | Met | "running: build-image 2/5 Logs" and "waiting: 3 runs ahead on prod-eks Details". |
| R19 | Met | Filters drawer (Namespace, Argo name, Show test runs, Custom range) with a count on the button; empty, loading, error and no-results states are drawn, and the error carries no raw status text beyond a details line. Nit: the "Show test runs" label sits below its checkbox. |
| R20 | Met | "11 finished, 64% success (7 of 11)" matches the 13 rows (7 succeeded, 4 failed, 1 running, 1 queued); the "?" carries the definition. |
| R21 | Met | Since presets and Custom range, the Workflow combobox ("Showing 3 of 112"), sortable When and Took with aria-sort, By workflow with success, p50, p95, trend and last run, parameters under each name, and the id. Nit: the Since menu opens under "View", not under "Since...", and covers the summary line. |
| R22 | Partly met | Status column fits at 132px, and truncated Why and Started by cells carry titles. Still no title on "Retried: 7e21c0aa", which is cut at 1280 and 1440. The spec says Started by is hidden under 1366, but it is drawn at 1280. |
| R23 | Met | At 390 the list is a card list with workflow, status, cause, When, took and id, no sideways scroll; the run page shows the 1024px notice. Nit: the cause strip's buttons are clipped behind the notice at 390. |
| R24 | Met | The Runs nav link has the accessible name and tooltip "3 runs failed in the last 24 hours". |
| R25 | Met | "Retry failed steps" primary, "Retry from here" per failed step, tooltip rule and re-run semantics written down. |
| R26 | Met | Stop run with a confirm (alertdialog), Re-run primary on Succeeded and Cancelled, Resume and Errored written for the build. Resume and Errored are not drawn. |
| R27 | Met | Side drawer, full-width multi-line fields, "changed from ..." marker, two buttons. Focus return is a rule only (proto.js). |
| R28 | Met | On the run page: aria-disabled and focusable, reason as text in the strip ("Retry is off: nothing failed", "cancelled steps are not retried, use Re-run"). The Git popover breaks the same rule, see R35. |
| R29 | Met | Toasts carry role=status and role=alert, link to the new run, errors persist, no retry text in the cause strip. |
| R30 | Met | Changes tab drawn with the compare selector (status and time of the picked run), four groups, a step-level definition diff, the "nothing changed" state and the "no earlier success" state. |
| R31 | Met | Log diff of the first failed step is in the tab (below the fold at 1280x720, inside the scrolling pane) and the spec says L1 includes it. |
| R32 | Met | Cause found in code: PreviousRun is called with run.CreatedAt (api/run_diff.go:69) while the header uses StartedAt, and store/run.go dates archived runs by StartedAt. Fix and test are specified and recorded as M17 in findings.md. It is read from code and not reproduced, and the spec says so. Moving to another run changing URL, title and breadcrumb is a rule only. |
| R33 | Met | Five states drawn, each with icon and text: check "In sync", dot "2 changes", warning "Conflict", cross "Push failed", dashed "Not linked". |
| R34 | Met | One phrase in header, chip and popover: "saved here, not in Git". The old contradiction is gone. |
| R35 | Partly met | Push is primary only with local changes, aria-disabled otherwise, "Pull latest from Git" is always there. In the Conflict popover the reason text under the disabled Push reads "Push is off: this file matches Git.", which is false in that state (copied from In sync). |
| R36 | Met | Unlink opens an alertdialog that says what happens to the file and the run history. |
| R37 | Partly met | The chip is a button with aria-haspopup and aria-expanded, max width 240px with ellipsis, no overflow of YAML, Test and Run at 1280, and the pulse sits behind prefers-reduced-motion: no-preference. Esc and focus return cannot be shown (proto.js). The chip's tooltip names acme-platform/data-pipelines on every page whose chip says acme/flows. |
| R38 | Met | "Last run failed 12m ago" links to the run; the breadcrumb workflow name links to runs-list.html?workflow=ci-example. |

### Overall verdict per lane

| Lane | Verdict |
|---|---|
| L1 run page and log reader | **Change these things**, all small. (1) Fix proto.js (close the `if(log){` block, then show arrow keys, the copy rule, "?", Esc working) so R3 and R5 are shown, not claimed. (2) Make one run id and one workflow name per page across breadcrumb, tab title and toasts in every state file (R14, R32). (3) Fix the search fixture so the hit count equals the marked lines. (4) Cut the design text from the loading state. The layout, the states and the load model are signed off. |
| L2 runs list | **Signed off.** Fix these in the build and the files, none needs a redraw: a title on "Retried: ..." and on the group row of the run page (R22), hide Started by under 1366 as the spec says, open the Since menu under its button, and use the right id in the Retried link. |
| Retry | **Signed off.** R25 to R29 are met in spec and prototype. |
| Compare (Changes tab) | **Signed off.** R30 to R32 are met. Build the M17 fix with the archived-run test as written. |
| L3 Git chip | **Change these things.** (1) Conflict popover: the reason under Push must say why it is off in that state (for example "Push is off: Git has a newer version. Pull first."). (2) The chip's tooltip must match the chip's repo and branch. (3) Keyboard (Esc, focus return) must be shown once proto.js runs. |

R items not met: none. Partly met: R3, R5, R14, R22, R35, R37.


## Re-check of 1f5d26f8

Reviewer: the same independent reviewer. Method: one headless Chromium 159 (Playwright, `--no-sandbox`), one browser at a time, at 1280x720 and 1440x900. I did not use tools/prove-prototypes.mjs as evidence. I drove the pages with my own probes (not committed): all 23 run-page states and all 8 Git-chip states for console errors, page scroll, title, breadcrumb and ids, strip height and landing position; then real key presses (Tab, Enter, Space, arrows, Home, End, `?`, Esc), a real Ctrl+C read back through the clipboard, mouse clicks inside and outside the popovers, and screenshots of the Git chip open on a normal and on a long repo name.

### What the previous verdict asked for

| Asked for | Result |
|---|---|
| proto.js runs | Met. No console error on any of the 31 run-page and editor files at either size. |
| Arrow keys, R3 | Met. Down and Up move focus between the 7 steps, Enter marks the step current. Nit for the build: the list is not one tab stop (all 7 buttons have tabindex 0, the comment in proto.js says one), and Home and End do nothing. |
| Copy rule, R5 | Met. Selecting three lines and pressing Ctrl+C gives `11:18:46.000 ERROR --- FAIL: ...` per line with no line numbers. A selection starting mid-line gives whole lines. Select-all in the log gives 205 clean lines. |
| `?` hotkey and Esc, R14 | Met. `?` opens the popover, Esc closes it and puts focus on the "Keyboard shortcuts" button, typing `?` in the search box does nothing. Nit: the popover says the keys work "when the log has focus", but `?` also fires with focus on the page body, and focus does not move into the popover, so after Esc a user who was in the log lands on the button, not back in the log. The other keys listed there (`/`, n, e, g, w, [ ]) do nothing in the prototype, which the spec says (section 13). |
| One run id and one workflow name per page, R14 and R32 | Met. In all 23 states the breadcrumb, tab title and header carry the same id and workflow (checked, e.g. queued is now "data-transformations" in both, succeeded is 3f2a91bc in both). |
| Search fixture | Met. "9 hits" and 9 marked lines. The current hit lands 63px below the top of the log pane, in view at both sizes. |
| Loading state design text | Met. Cut. |
| First error in view, R1 | Still met at both sizes: 63px from the top of a 454px (1280x720) and 634px (1440x900) pane, no page scroll, strip 40px in all states. |
| R35, Conflict reason | Met. Reads "Push is off: Git has a newer version. Pull first." In sync still says "this file matches Git". |
| R37, tooltip | Met for the chip: the tooltip equals the chip's repo and branch on all 8 files, including the long name. |
| R37, Esc and focus return | Met on the chip: Tab to the chip, Enter opens, Esc closes and focus stays on the chip; Space reopens it. |
| R22 | Not in these lanes; it belongs to L2 and is not re-checked here. |

### Overall verdict per lane

| Lane | Verdict |
|---|---|
| L1 run page and log reader | **Signed off.** R3, R5, R14 and the ids, search and loading findings are met and shown working. Fix these in the build, none needs a redraw: (1) make the step list one tab stop (roving tabindex) and add Home and End; (2) make the shortcuts popover text match what the keys do (`?` works anywhere outside a text field) and, when `?` was pressed in the log, return focus to the log on Esc. |
| L3 Git chip | **Needs changes.** The Conflict reason, the tooltip and chip Esc are fixed, but the popover itself is not right. (1) Anchor the popover under its chip. In both sizes the chip is at x 422 to 662 and the popover opens at x 12 to 342, at the far left under the breadcrumb, 410px from the button that opened it (see `gitopen-1280` behaviour in workflow-editor-git-*.html; the popover is placed by app.css, not by the chip). Draw it with its left edge on the chip's left edge and in the same place in all 8 files. (2) Put the popover where Tab reaches it. Tab from the open chip goes to "Last run failed 12m ago", then YAML, then Test, so Push, Pull, See changes and Unlink are out of the keyboard path. Place it directly after the chip in the DOM, or move focus to its first button on open and return it on Esc. (3) Close on a click outside. A click on the canvas leaves it open with aria-expanded true; only Esc closes it. (4) Fix the long-name fixture: workflow-editor-git-long.html shows the chip "acme-platform/data-pipelines · feature/DAG-1234-add-nightly-compaction" but its popover says "acme/flows · ci/ci-example.yaml · main at c1f00db". The popover must carry the same repo and branch as the chip and tooltip, with the full branch name in a title or wrapped. (5) Unlink confirm (workflow-editor-git-unlink-confirm.html): the alertdialog has no aria-modal, focus stays on the page (not on Cancel), and Esc does not close it. Put initial focus on Cancel, close on Esc and return focus to the Unlink button, as R36 says. |

R items not met: none. Partly met after this check: R37 (popover placement, keyboard path and outside click) and R36 (focus and Esc in the confirm). Everything else in L1 and L3 is met.

## Re-check of 652e77a8

Reviewer: the same independent reviewer. Method: one headless Chromium 159 (nix build, Playwright, `--no-sandbox`), one browser at a time, at 1280x720 and 1440x900, over all 8 editor pages (workflow-editor.html and the 7 workflow-editor-git-*.html files). I did not use tools/prove-prototypes.mjs. I drove the pages with my own probes (not committed): bounding boxes of chip and popover, real Tab and Shift+Tab presses, real mouse clicks outside, Esc with focus on the chip and inside the popover, and screenshots of the long-name page.

### The five L3 problems

| Problem | Result |
|---|---|
| 1. Popover anchored under its chip | Met. On all 8 files at both sizes the popover's left edge equals the chip's left edge (e.g. chip x 422, popover x 422; conflict 314/314; unlinked 251/251) and it opens 4px below the chip. It never overflows the viewport and the page does not scroll sideways. |
| 2. Popover in the Tab path | Met. Tab from the chip goes Push (or Retry push), Pull, See changes, Unlink..., then on to "Last run failed". Shift+Tab from the first popover button returns to the chip. Unlinked: chip, then "Link to a Git repo...". |
| 3. Click outside closes | Met. A click on the canvas closes it and sets aria-expanded false on all 8 files. A click inside the popover keeps it open; a click on the chip toggles it. |
| 4. Long-name fixture | Met. The chip is clipped with an ellipsis, its tooltip and the popover both carry "acme-platform/data-pipelines" and the full branch "feature/DAG-1234-add-nightly-compaction", wrapped over three lines in the popover. Screenshot checked. |
| 5. Unlink confirm | Mostly met. role alertdialog, aria-modal true, aria-label "Unlink from Git", initial focus on Cancel (also on page load), Tab and Shift+Tab cycle between Unlink and Cancel only once focus is inside, Esc closes the confirm only (the popover stays open) and focus returns to "Unlink...". See nits 1 and 2. |

R36 and R37: met for the chip, the popover and the confirm. Chip Esc from the chip and from inside the popover both put focus back on the chip.

### Nits for the build (none needs a redraw)

1. The confirm says aria-modal true but is not modal. With it open, Tab from the chip still reaches Push, Pull, See changes and Unlink... behind it, and the confirm is last in the order. Either make the rest of the popover inert while the confirm is open, or drop aria-modal and keep the focus loop. Also add aria-describedby pointing at the confirm's sentence so a screen reader reads what Unlink does.
2. Close the popover with the confirm open (click outside) and reopen it: the confirm is still showing, aria-expanded on "Unlink..." is still true, and focus is on the chip, not Cancel. Closing the popover should also dismiss the confirm.
3. Tabbing out of the last popover button leaves the popover open over the canvas while focus is on "Last run failed". Close it when focus leaves the popover and the chip.
4. The Unlink button in the confirm does nothing in the prototype (the confirm stays). Fine for a prototype; the build must unlink and show the Not linked chip.

### Verdict per lane

| Lane | Verdict |
|---|---|
| L3 Git chip | **Signed off.** All five problems from the previous check are fixed and shown working. Fix nits 1 to 3 in the build. |

R items not met: none.


## Build check of PR 35

Reviewer: the same independent reviewer. Build: dagweave PR 35 at 62189287 (73b03c33 chip, 6218928 header fit), checked against the L3 sign-off at 20d1ff24. Method: the repo's e2e stack (Go API with the in-memory store, Next dev server on the checkout's port pair), one headless Chromium 159 from nixpkgs, one browser at a time, at 1280x720 and 1440x900. GitHub was mocked the way the repo's own specs mock it. I drove it with my own probes (not committed), read the DOM and boxes, took screenshots, and used real key presses and mouse clicks. Nothing was posted to GitHub.

**Verdict: needs changes.** Two small fixes and one spec update. Nothing needs a redraw, and the five builder calls are acceptable, two of them on a condition.

### The builder's five calls

| Call | Verdict | Why |
|---|---|---|
| The long state sentence is hidden from the header for a linked workflow | Acceptable if the tooltip carries it (change 2) | The sentence is still in the DOM as a visually hidden live region ("Changes saved here, not in Git", "Conflict with Git"), so a screen reader gets it. Sighted users get the chip word and the popover heading, which carry the same words. But the chip's tooltip is only "acme/flows · main", so with the sentence gone nothing on hover says the changes are not in Git, and "Changes" alone is the ambiguity R34 was about. |
| The name box shrinks to 96px at 1280 | Acceptable if the full name stays readable (change 3) | With the longest chip (240px) and the "Opened ..." flash showing, the name box measured 120px at 1280 and nothing overlapped: Test, Run and YAML stay at x 909 to 1144 (Run ends at 1061), the page does not scroll sideways. I did not reach 96px in my probes; it is the CSS floor. At 120px a 58 character name shows "Nightly compac", and the input has no title, so the rest cannot be read without clicking in. |
| Conflict outranks push failed | Acceptable | Pull is the fix for both, and a retry would fail again. Verified: the conflict popover leads with "Git has a newer version (d41e8aa) and so do you. Pull and compare before you push.", Pull latest from Git is the primary, Push to Git is aria-disabled with "Push is off: Git has a newer version. Pull first." The earlier push failure is not mentioned in the conflict popover, which is fine because the Pull reloads the file and clears it. |
| Push is off while the file is in a PR | Acceptable | Verified: after a push that opens a PR the chip says "In a pull request", the header text is "Changes are in a pull request", the popover says "Your changes are in that pull request. The file gets them when it merges." with the PR link, and Push is aria-disabled with "Push is off: your changes are already in the pull request." An edit after the push goes back to "Changes" with Push primary and the line "You've changed it since. Pushing again opens another pull request." One thing I could not check with a mocked API: if the PR is closed unmerged, the builder must confirm the server drops link.pullRequest, otherwise Push stays off until the next edit. |
| The chip says "Changes" | Acceptable, and the spec changes (change 4) | The drawn "2 changes" needs a count the build does not have (it tracks edited or not, not how many). A bare "Changes" with the dot is distinct from the other labels and the popover heading says where they are. R37's "the count stays after the pulse" no longer applies and the pulse still works. |

### Every Git state, at both sizes

| State | Chip | Result |
|---|---|---|
| In sync | check, "In sync" | Met. Push aria-disabled with the reason. |
| Changes | dot, "Changes" | Met. Push to Git is the primary. |
| Push failed | cross, "Push failed" | Met. Cause shown ("branch main is protected"), Retry push is the primary, changes kept. |
| Conflict | warning, "Conflict" | Met, as above. |
| In a pull request | check, "In a pull request" | New state, not in the design. Works, see above. |
| Git is newer | dot, "Git is newer" | New state. Pull is the primary, Push off with "Push is off: you have no changes here." Reached by the 30 second link refresh. |
| File missing, Unreadable | warning, "File missing", "Unreadable" | New states. Each says what Git has and how to get out (Unlink, or Push to write it back). |
| Not linked | dashed, "Not linked" | Met. Popover has "Link to a Git repo...". After Unlink the chip changes to Not linked and focus lands on it. |

The long name (acme-platform/data-pipelines, feature/DAG-1234-add-nightly-compaction) stays at 240px, the tooltip and popover carry the full text. No state scrolls the page sideways at either size.

### Keyboard, outside click, Esc, focus

| Check | Result |
|---|---|
| Space and Enter open the chip, aria-expanded true | Met. |
| Esc closes it and focus stays on the chip | Met, from the chip and from inside the popover. |
| Tab order | Met: chip, repo link, Push, Pull, See changes, Unlink..., then out. Tabbing out of Unlink... closes the popover. |
| aria-disabled Push | Stays in the Tab order, a click and Enter on it do nothing. Met. |
| Click on the canvas or the name box closes it, a click inside keeps it | Met. |
| See changes | Opens the diff, Esc closes it and focus goes to the chip. Met. |
| **Pull latest from Git** | **Not met.** The popover closes and focus drops to the page body, so a keyboard user starts again from the top of the page. See change 1. |

### Unlink confirm

Met. role alertdialog, focus starts on Cancel, Tab cycles Unlink and Cancel, the text reads "The file stays here as it is now, with its run history. dagweave stops reading and writing acme/flows. You can link it again later." Esc closes only the confirm and focus returns to Unlink.... A click outside with the confirm open closes both, and reopening shows no stale confirm. The rest of the popover is inert while it is open, which closes sign-off nit 1 and 2. Unlink calls the API and the chip becomes Not linked with focus on it (nit 4). Nit 3 (tab out closes) is met.

### Old banner and the run banner

Met. No .git-link-banner, no dismiss, no "Git owns this file" in any state. With a failed run the run banner sits at y 54 to 147 inside the canvas, the chip is at y 12 to 38 in the header, so nothing overlaps it at 1280 or 1440 (the run rail 170 to 770 at 1280, 250 to 850 at 1440, inside a 940 and a 1100px wide column).

### Changes to make

1. **Return focus after Pull.** In GitChip, after "Pull latest from Git" finishes (the workflow reload remounts the header), focus the chip, as Esc and See changes do. Add one case to git-link-chip.spec.ts: Pull, then expect the chip to be focused.
2. **Put the state in the chip's tooltip.** title is now "acme/flows · main". Make it the state sentence, then the repo and branch, for example "Changes saved here, not in Git · acme/flows · main". Keep the long-name case asserting that the full repo and branch are in the title.
3. **Let the name be read.** Add title={name} to .name-input so a name clipped to 96 to 120px can be read by hovering. Keep the 96px floor.
4. **Update spec.md section 6** (design lead's file, for the same PR or the next): add the four states the build has and the design did not (In a pull request, Git is newer, File missing, Unreadable) with their chip words, header text, Push rule and primary button; replace "2 changes" with "Changes"; record that the header sentence is visually hidden for a linked workflow and lives in the tooltip and the popover heading; drop the count from R37.

R items: R33 to R38 met after change 1. Nothing else from the sign-off is open.


## Build check of PR 37

Reviewer: the same independent reviewer. Build: dagweave PR 37 at 69849de0 (L2 runs list, jj workspace l2-runs-list), checked against the L2 sign-off and the Runs list section of spec.md. Method as for PR 35: the checkout's Next dev server, one headless Chromium 159 from nixpkgs, one browser at a time, at 1280x720, 1440x900 and 390x844, light and dark. The API is stubbed the way the repo's own runs-rows.spec.ts stubs it (runs, workflow metrics, retry); nothing else was running against it. I drove it with my own probes (not committed), read the DOM and boxes, took screenshots, and used real key presses and mouse moves. Screenshots are in docs/design/redesign-2026-12/review-shots/pr37/. The "1 Issue" pill in the corner of the shots is the Next dev overlay, and the 404s in my probes come from stub gaps (editor endpoints, per-workflow metrics), not from the list.

**Verdict: needs changes.** Five must-fix items. The list itself is a real improvement and most of the L2 verdict is met; none of the five needs a redraw.

### What is met

| Spec line or R item | Result |
|---|---|
| R15 rows are links, Retry named | Met. The workflow name is a link to /runs/:id, Retry is "Retry ci-example, run 12m ago" with the tooltip "Retries build-image...". Tab order runs through the controls then the rows in reading order, every stop has a 2px focus ring, light and dark. |
| R16 retry states | Met for the clicks. Busy shows "Retrying..." with aria-disabled and aria-busy, a second Enter posts nothing (1 request), then "Retried: #fail" as a link. A failed retry is a role=alert toast with the reason and Details that was still there after 8 seconds (retry-fail-dark-1280.png). Not met: focus, see 3. |
| R17 no reorder | Met. Pointer in the table: "2 new runs, show" and the rows stay (newruns-light-1280.png). Focus on a link in the table: "1 new run, show", rows stay and focus stays. Pointer leaves: the runs merge in and the banner goes. A running row that fails while hovered stays "Running" until the pointer leaves, then reads "deploy: timeout" with Retry. |
| R19 Filters drawer | Met. Namespace, Argo name, Show test runs, labelled, aria-expanded and aria-controls on the button, the button reads "Filters 2" with two active, Esc closes it (drawer-light-1280.png). |
| R20 success rate | Met. "6 finished, 50% success (3 of 6)" with a "?" button, same period as the chips. |
| R21 sort | Met. When and Took are buttons, aria-sort moves none, descending, ascending, and the rows reorder. |
| R22 titles and widths | Met. Every truncating cell has a title (the one overflowing cell, the long workflow name, has it), the Status column holds "Succeeded", Started by is hidden at 1280 and shown at 1440, and no width scrolls sideways (scrollWidth equals the viewport at 1280, 1440 and 390, light and dark). |
| States | Empty ("No runs yet" with Start a run), no results ("No runs match", Clear filters, the filters stay visible) and error ("Runs didn't load", Try again, Details, role=alert) are there and readable in both themes. Loading: see 4. |
| Workflow filter | Works: typing "etl" in the Workflow box gives "Runs of etl. Show every workflow", the URL carries ?workflow=etl, and opening that URL cold filters the list. |

### The builder's left-out items

| Left out | Verdict |
|---|---|
| No params summary under the name | **Not acceptable as it stands.** The spec puts "params summary, id" under the name so two failed ci-example rows differ. The build shows only a 4 character id, so two failed rows read "ci-example / #fail" twice. That is Marco's M07 and R21 again. See must-fix 1. The summary itself can wait for a RunSummary field, the id cannot. |
| No running-step progress | Acceptable. RunSummary has no field for it. The row says "Running" and a Logs link. Spec line for the Why column needs a note that this waits on the API. |
| Workflow filter is client-side | Acceptable for now, with a note. It filters the 25-row pages already loaded, so a workflow whose runs are older than the loaded pages shows an empty list, and the headline numbers above still say "ALL WORKFLOWS" (11 runs) while one row shows. Say "loaded runs" in the chip text or make it server-side in the next lane. |
| No custom date range | Acceptable to defer. Note that the "Since..." presets (1h, 6h) are also missing: the period buttons are 24h, 7d and 30d only. Spec needs the same note. |
| /analysis not redirected | Acceptable. The page still holds content the list does not have. Spec line 357 (L2 absorbs Analysis) moves to a later lane. |

### Must fix

1. **Run ids are 4 characters, so rows are indistinguishable.** Two failed ci-example rows with the same error both read "#fail" (list-light-1280.png). Spec, Runs list: "the run id is in the 8-character form" and "two failed ci-example rows differ" (R21, M07). The shortId helper in ExecutionsModal.tsx cuts to 4; use 8, in the row, the Retried link and the Retry toast, and keep the full id in the title.
2. **The period is not in the URL.** Clicking 7d changes the list, the URL stays /runs, and after a reload 7d is no longer pressed (30d is). Spec, the L2 contract and section 5: "filters have counts and survive reloads (in the URL)", route /runs?status=&range=&workflow=&group=. Status, workflow and group are kept (the status param is named phase, which is fine if the spec is updated); add range.
3. **Focus is lost when Retry becomes "Retried".** Retry with the keyboard: the button is replaced by a link and document.activeElement becomes the body, so a keyboard user starts again from the top of the page (retry-done-light-1280.png). Spec, R16: the busy and done states are for everyone, and the PR 35 check applied the same rule to Pull. Keep focus on the control: render the same element, or focus the new "Retried" link.
4. **The loading state is a blank table.** With the runs request held for 4 seconds the page shows the header row and nothing below it, no skeleton and no aria-busy (0 elements with aria-busy; loading-dark-1280.png). Spec, States: "loading (skeleton, aria-busy)".
5. **By workflow still opens the old modal.** Expanding a row offers "Open workflow" and "Runs for this workflow", and the second opens the old per-workflow dialog with its own 24h/7d/30d and filters (rfw-modal-light-1280.png), the URL unchanged. Spec: "A workflow link goes to the list filtered to it" and the chip "replaces the 'Runs for this workflow' modal" (R21). Make that button navigate to /runs?workflow=<id>.

### Should fix, not blocking

- At 390px the filters, search, Workflow box, status chips and By workflow are all hidden, so a phone user cannot get to only the failed runs (phone-dark-full.png, list-light-390.png). Spec line 160 asks only for the card list, so this is not a break, but R23's reason (people check "did the nightly fail" on a phone) is why it should come back as a single Failed toggle. The workflow link on a card is 15px tall, the Retry button is 44px.
- An Errored run shows no cause: the stub's "pod evicted" does not appear, the Why cell is empty. Failed shows its first error, so Errored should show its message.
- The Queued Why reads "Waiting for a free slot. Details" and does not say how many runs are ahead (spec: "waiting: 3 runs ahead on prod-eks"). Fine if the API cannot say; note it with the running progress.
- Nav badge label reads "3 failed runs in the last 30d" and follows the period; spec R24 says it counts the last 24 hours. The badge is in TopBar.tsx, which this PR does not touch, so it belongs to L4. Listed here so L4 picks it up.
- The error message copy is "Runs didn't load", spec says "Could not load runs". Either is fine; update the spec.

### Not covered

No real Go API: runs came from the stub, so the server-side filters (phase, namespace, Argo name, test runs) were checked as requests sent, not as results. I did not run the repo's e2e suite (another builder holds the VM for it). The retry link goes to the same run because the retry endpoint continues the run, as the PR says.

R items: R15, R16 (clicks), R17, R19, R20, R21 (sort), R22, R24 (not this PR) as listed. Open after the five fixes: none.


## Re-check of a3ad6edb

Reviewer: the same independent reviewer. Build: dagweave PR 37 at a3ad6edb, checked the same way as 69849de0 (stubbed API, Next dev server from the checkout, headless Chromium 159, 1280x720, 1440x900 and 390x844, light and dark). Screenshots are in docs/design/redesign-2026-12/review-shots/pr37-recheck/.

**Verdict: pass.** All five must-fix items are fixed, and nothing that passed before has regressed. The should-fix items from the first check are unchanged and still open (no filters at 390px, no cause on Errored rows, no "N runs ahead" on Queued, the badge label that belongs to L4).

| # | Item | Result | Evidence |
|---|---|---|---|
| 1 | Run ids 8 characters | Pass | The two failed ci-example rows read #fail1111 and #fail2222; the title still holds the full id ("Run fail1111aaaa"); the Retried link and the retry toast use the 8 character form (list-light-1280.png, list-dark-1440.png). |
| 2 | Filters in the URL | Pass | 7d, search, Failed, Namespace, Argo name and Show test runs gave /runs?phase=failed&range=7d&namespace=prod&name=ci-&test=1&q=boom. Opening that URL cold shows 7d pressed, "boom" in the search box, "Filters 3", and the request carried phase, namespace, namePrefix and includeTest. |
| 3 | Focus after Retry | Pass | Busy: focus stays on the "Retrying..." button. Done: document.activeElement is the "Retried: #fail1111" link (href /runs/fail1111aaaa), no longer the body (retry-done-light-1280.png). |
| 4 | Loading state | Pass | While the runs request is held, aria-busy is set (1 element) and 6 skeleton rows show, at 1280 dark and 390 light (loading-dark-1280.png, loading-light-390.png); aria-busy is gone once rows arrive. The bars are pale, which is fine, but they are faint in dark. |
| 5 | By workflow link | Pass | "Runs for this workflow" goes to /runs?workflow=ci-example, no dialog opens, the list is filtered and the chip reads "Runs of ci-example. Show every workflow" (rfw-after-light-1280.png). |

Nothing broke from last time. Same probes as before: tab order and focus rings, retry busy with a double Enter posting once, the failed retry alert that stays, no reorder while the pointer or focus is in the table and merging after it leaves, a running row that fails only changing after the pointer leaves, sort with aria-sort, the Filters drawer (Esc closes it, count on the button), By workflow, empty, error and no-results states, the 390px card list and no sideways scroll at 1280, 1440 and 390 in either theme. All gave the same results as the first check.

Not covered, as before: no real Go API and no run of the e2e suite.


## Build check of PR 38

Reviewer: the same independent reviewer. Build: dagweave PR 38 at b67051d8 (L1 run page, jj workspace l1-run-page), checked against the run page and log reader parts of spec.md and the L1 verdicts above (R1 to R14, R25 to R29, round-2 sign-off). Method as for PR 35 and 37: the checkout's Next dev server, one headless Chromium 159 from nixpkgs, one browser at a time, at 1280x720, 1440x900 and 390x844, light and dark. The API is stubbed the way run-page.spec.ts stubs it, extended to the log-range endpoint (windows, server search with hits, first error, minimap slices) and re-run; fixtures were a 4,312-line, a 60,000-line and a 300-line log, a run with a 30-pod fan-out and one with three attempts, and a running step whose log grows while the run is polled. I drove it with my own probes (not committed), real key presses, wheel and clicks, and read the DOM. Screenshots are in docs/design/redesign-2026-12/review-shots/pr38/. The "1 Issue" pill in the corner is the Next dev overlay from stub 404s on editor endpoints, not from the run page.

**Verdict: needs changes.** Seven must-fix items. The reader itself is solid where it was built (first error opening, search with marks, errors only with gaps, groups, drawer, one tab stop for steps). Item 1 is the serious one: a running step's log never updates.

### What is met

| Spec line or R item | Result |
|---|---|
| R1, R2 first error | Met. A failed run opens on the first failed step at line 4,098 of 4,312 with 3 lines above it (4,095 to 4,097) and the status line "Opened at the first error: line 4,098 of 4,312." Jump to first error returns to it. Same on a 60,000-line log: window 4,095 to 4,594, 500 rows in the DOM (docs/design/redesign-2026-12/review-shots/pr38/run-first-error-light-1280.png, run-first-error-dark-1440.png). |
| R3 steps list | Met. One tab stop (tabindex 0 on one row, -1 on the rest), Arrow, Home, End move, Enter reads, aria-current="step" on the read one, a real "Retry from here" per failed step. |
| R4 skip link, region, tabs | Met except 8. The skip link is the first tab stop and moves focus to the content. The log is region "Log of build-image" with one aria-live=polite status line. The tabs are links (?tab=overview, parameters, outputs, changes); no href="#". Breadcrumb Runs goes to /runs, the workflow name is a link, id is 8 characters. |
| R5 copy | Met. Copy visible writes one line per row, with "timestamp LEVEL text" when Timestamps is on; a line number copies /runs/a3f9c2d1e5b7?step=n2#L200 and the toast reads "Copied link to line 200". (The link does not open there: see 2.) |
| R6 long lines | Met. A 9,000-character line shows 4,000 and "show 5,005 more characters"; the wrapped row keeps one line number. |
| R7 load model | Met for the window: 500 lines, "Lines 1 to 4,094 are not loaded. Load earlier" loads the 500 before (rows 3,595 to 4,312), "Load later" at the end. Not met: nothing loads on scroll, see should-fix 5. |
| R8 errors only | Met on a window around the errors: 3 lines of context, "... 95 lines hidden (4,102 to 4,196) · click to show", original line numbers, key e toggles it with the log focused (docs/design/redesign-2026-12/review-shots/pr38/errors-only-light-1280.png). |
| R9 search | Met. Server-side, "111 matches in the whole log", 11 mark elements in view, "1 of 111", current hit stronger, blue tick on the minimap, Enter and the arrows move, "No matches in the whole log." for a bad query, the query is not in the URL. Ctrl+F is taken only with the pane focused and Esc gives it back (docs/design/redesign-2026-12/review-shots/pr38/search-marks-light-1280.png). |
| R10 follow, selected step | Met for the controls. Follow is absent on a finished step, off by default on a running one; a running step that fails while selected stays selected (build-image Running to Failed, aria-current unchanged), the strip stays 40px high and the tab title goes from "ci-example · Running 12m04s · a3f9c2d1" to "ci-example · Failed in 12m13s · a3f9c2d1". Not met: the log does not grow, see 1. |
| R11 strip | Met. The status strip is 40px in loading, running, failed and succeeded; the primary button follows the state (Retry failed steps; Stop run with "Stop this run?"; Re-run on Succeeded, where Retry failed steps is aria-disabled with "Retry is off: nothing failed." as text). |
| R13 groups, order | Met. "scan-images, 30 steps, 3 failed" expanded with the failed ones first, Retry from here per failed pod named "Retry from scan-images(3:alpine)"; "build, 3 attempts, 2 failed" lists Attempt 1 of 3 to 3 of 3 with one log each; the Order select has Run order and Failed first; Container select main and all containers (docs/design/redesign-2026-12/review-shots/pr38/fanout-group-light-1280.png, attempts-light-1280.png). |
| R14 hotkeys, contrast, minimap | Met. "?" works from the log and from the steps list, and the text matches ("anywhere outside a text box"); Esc after "?" in the log returns focus to the log pane (round-2 sign-off). Line numbers #8a93a4 on #0f1218 and the log text read well in both themes. The minimap labels itself ("Map of the whole log: 2 parts with errors, 2 with warnings"), draws error and warning ticks and the current hit, and a click opens that part of the log. |
| R27, R29 re-run drawer | Met. Re-run opens a side drawer with focus in the first field, full-width multi-line fields, "changed from main" on an edited value, "Re-run with changes" disabled until something changed and posting only the changed parameter; Esc closes and focus is on Re-run; a failure is role=alert inside the drawer and it stays open; success closes it, focus returns to Re-run and a role=status toast offers "Open the new run" (docs/design/redesign-2026-12/review-shots/pr38/rerun-drawer-light-1280.png, rerun-toast-light-1280.png). |
| R12 log states | Met for the log: a failed read is "Could not load this log. Retry" with "Reason: log store down" in a details line, a pending step says "This step has not started. Its log appears here when it does." Not met for the run: see 4. |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | **A running step's log never updates.** The log reload runs on a 3-second timer that is torn down and recreated every time the run is re-fetched (the run is polled every 2 seconds), so it never fires. With Follow ticked and 12 new lines appended over 12 seconds, the run was fetched 6 times and the log 0 times; the last row stayed 214, and scrolling up showed "Paused: you scrolled up. 0 new lines." The same run-poll reset means "4,312 and growing", Follow and the pause count cannot work against a real API. A step that finishes does reload once (301 lines). | docs/design/redesign-2026-12/review-shots/pr38/running-follow-paused-light-1280.png, docs/design/redesign-2026-12/review-shots/pr38/running-light-1280.png | spec.md 223 (Follow, pause banner), R10 |
| 2 | **A copied line link does not open on the line.** "Copied link to line 200" writes ?step=n2#L200, but nothing reads the hash. Opening /runs/a3f9c2d1e5b7?step=n2#L250 opens on the first error (line 200) with "Opened at the first error"; line 250 is not scrolled to. The link the page hands out is dead. | docs/design/redesign-2026-12/review-shots/pr38/deeplink-L250-light-1280.png | spec.md 226 (a line number copies /runs/:id?step=build-image#L4098), 220 |
| 3 | **ANSI colour codes print as raw escape characters.** A line "\u001b[31mred text\u001b[0m and \u001b[1;32mbold green\u001b[0m" shows as boxes and "[31mred text[0m" with no colour. | docs/design/redesign-2026-12/review-shots/pr38/ansi-raw-light-1280.png | spec.md 155 (ANSI colours are rendered), R14 |
| 4 | **A run that fails to load shows a bare red word.** With the run request returning 500 the page is the breadcrumb and the raw message ("boom") in red under it, with no heading, no Retry, no details line. A load in flight is the plain text "Loading run..." twice, with no skeleton and no aria-busy (0 elements). The log has "Could not load this log. Retry"; the run does not. | docs/design/redesign-2026-12/review-shots/pr38/run-load-failed-light-1280.png, docs/design/redesign-2026-12/review-shots/pr38/run-loading-light-1280.png | R12 (load failure is "Could not load ..., Retry" with the reason in a details line, no raw text), spec.md 177 pattern, loading is skeleton with aria-busy |
| 5 | **Every log row is a tab stop.** The line number on each row is a button, so a 500-row window is 500 tab stops between the log and the rest of the page: from the log pane, 30 presses of Tab land on "Copy link to line 225". The log has no way to Tab past it except Shift+Tab. | tab trace in this check; docs/design/redesign-2026-12/review-shots/pr38/errors-only-light-1280.png shows the rows | R3, R14 (the log is one stop; hotkeys work when it has focus); round-2 sign-off (roving tabindex, one tab stop) |
| 6 | **The status line says the wrong thing after the log changes.** It is the one live region of the page and it keeps the text of the last open: after clearing a search that found nothing it still reads "No matches in the whole log." over a pane with 500 lines; after a minimap click to line 30,000 it reads "Opened at the first error: line 4,098 of 60,000."; after choosing a step whose log failed to load, or one not started, it reads "Opened at the end of the log, 300 lines."; after a running step finished it still says 214 lines of 301. | docs/design/redesign-2026-12/review-shots/pr38/minimap-stale-status-light-1280.png, docs/design/redesign-2026-12/review-shots/pr38/log-error-stale-status-light-1280.png, docs/design/redesign-2026-12/review-shots/pr38/errors-only-stale-status-light-1280.png | spec.md 204 (one polite status line that says where the log opened, how many hits, what is hidden), R4 |
| 7 | **390px has no desktop notice and the page breaks.** Below 1024px the run page lays out anyway: the toolbar row overlaps ("Timestamps" and "Wrap" print on top of each other, "Search the" is cut, "build..." in the strip), the log is 20 characters wide. No sentence says it is a desktop screen. | docs/design/redesign-2026-12/review-shots/pr38/run-390-light.png, docs/design/redesign-2026-12/review-shots/pr38/run-390-dark.png | spec.md 160 (below 1024px the run page shows one sentence saying so) |

### Should fix, not blocking

1. **Group holding the selected step cannot collapse (left out by the builder).** The header is a button with aria-expanded="true"; clicking it does nothing and it carries no aria-disabled and no reason. Judgment: acceptable to leave collapse out for now, since the group opens on the failed step, but a control that does nothing is the R10 "Follow does nothing" mistake again. Make it a heading while it holds the selection, or disable it with the reason.
2. **Attempts are named three ways.** The list says "Attempt 3 of 3", the log heading, region and strip say "build(2)" and "build(0) failed". "Retry 2 failed steps" counts the two failed attempts of a step whose last attempt succeeded. Reading attempts from name(N) is the right Argo convention (a fan-out is name(N:item), a retry is name(N)), and it is safe because a group needs two or more members; use "Attempt 3 of 3" everywhere and count steps, not attempts.
3. **"Retry from here" has a different accessible name.** Visible text is "Retry from here"; the aria-label is "Retry from build-image". The spec asks for a button named "Retry from build-image" (spec.md 201); with the visible text not inside the name, voice control "click Retry from here" fails. Show the step name or drop the label.
4. **Open in Argo is not there (left out by the builder).** The run model carries no Argo URL, so a link cannot be built. Judgment: acceptable to leave out until the API sends the URL (a dead or guessed link is worse), as long as the PR says so and the header has no placeholder; it is a spec.md 164 item that stays open.
5. **Nothing loads on scroll.** Spec R7 says earlier pages load on scroll up or on "Load earlier"; only the button exists, and scrolling to the top of a window does nothing. Rows are not virtualised, so five pages of Load earlier is 2,500 rows in the DOM, each with a button.
6. **Errors only works on the loaded window only.** After a search sent the window to line 1, Errors only showed "500 lines hidden (1 to 500)" and "Lines 501 to 4,312 are not loaded" with no error rows, while the minimap showed four. With item 6 fixed the wording would be honest, but the toggle should fetch the error windows or say errors are outside the loaded part.
7. **The skip link lands after the steps column.** The steps column sits outside the element the skip link targets, so from the skip link the first Tab goes to the Logs tab; the steps are only reached by Shift+Tab. From a cold load there are also 47 tab stops (the hidden editor controls: Zoom In, Fit View, the inspector) before the steps.
8. **Copy visible drops timestamps while Timestamps is off.** Spec says copy writes whole lines "timestamp LEVEL text"; it writes "INFO processed batch 197". With Timestamps on it is right.
9. **The minimap is a mouse-only role=img.** It opens a part of the log on click and has no keyboard route.

### Not covered

No real Go API (the log-range endpoint was stubbed to its documented shape, so its own limits, the 5,000 hit cap and truncation are not exercised), no run of the e2e or unit suites, no 1440 screenshots of every state (first error and the layout only), no screen reader, no real Argo run (retry from a step, stop and terminate were clicked against stubs that return ok). The Changes tab (R30 to R32) belongs to the Compare lane and was not part of this check.


## Re-check of 78f6092f

Reviewer: the same independent reviewer. Build: dagweave PR 38 at 78f6092f (jj workspace l1-run-page, @- is 78f6092f), rebased onto main with #35 and #37. Same method and stubs as the first check, at 1280x720, 1440x900 and 390x844, light and dark. Screenshots are in docs/design/redesign-2026-12/review-shots/pr38-recheck/.

**Verdict: needs changes.** Five of the seven must-fix items are fixed. Two are only half fixed, and both are the running-step case, which is the one that matters for a live run.

### The seven items

| # | Item | Result | Evidence |
|---|---|---|---|
| 1 | Running step's log never updates | **Half fixed, see A.** The log is now fetched every 3 seconds (4 log requests in 12 seconds, was 0). With Follow ticked, 26 new lines arrived and the last row went 214 to 240. The log keeps growing while paused (last row 290). The paused banner does not count them: it says "Paused: you scrolled up. 0 new lines." after 50 more lines. | docs/design/redesign-2026-12/review-shots/pr38-recheck/running-paused-banner-light-1280.png |
| 2 | #L deep link ignored | Fixed. /runs/a3f9c2d1e5b7?step=n2#L250 loads lines 1 to 500, marks line 250 as current (rp-current), scrolls it into view (top 335 of 720) and says "Opened at line 250 of 4,312." | docs/design/redesign-2026-12/review-shots/pr38-recheck/deeplink-L250-light-1280.png |
| 3 | ANSI printed raw | Fixed. "red text" and "bold green" are spans with ansi-fg-31, ansi-fg-32 and ansi-bold; no escape characters in the row text. | docs/design/redesign-2026-12/review-shots/pr38-recheck/ansi-light-1280.png |
| 4 | Run load failure and loading | Fixed. "Could not load this run." with a Retry button and "Reason: boom" in a details line. Loading is a skeleton with aria-busy (1 element). | docs/design/redesign-2026-12/review-shots/pr38-recheck/run-load-failed-light-1280.png, run-loading-light-1280.png |
| 5 | Every row a tab stop | Fixed. The line-number buttons have tabindex -1; Tab from the log goes on to "Load earlier" and out of the pane. | probe output |
| 6 | Status line stale | **Half fixed, see B.** Fixed after a search with no hits ("No matches in the whole log."), after clearing it ("Showing lines 4,095 to 4,312 of 4,312."), after a minimap jump ("Moved to line 30,001 of 60,000."), after Errors only ("Errors only: 211 lines hidden in the loaded part of the log."), on a step that failed to load ("Could not load this log.") and on a step not started. After a step finishes it says "The step finished. 301 lines." Still stale on a running step: see B. | docs/design/redesign-2026-12/review-shots/pr38-recheck/search-nomatch-light-1280.png, running-finished-light-1280.png |
| 7 | 390px | Fixed, judged below. | docs/design/redesign-2026-12/review-shots/pr38-recheck/run-390-light.png, run-390-dark.png |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| A | **The pause banner never counts new lines.** Scrolling up on a running step shows "Paused: you scrolled up. 0 new lines. Jump to latest", and it still says 0 after 50 more lines were appended and loaded (last row 240 to 290). The count is what tells the reader what they are missing. | docs/design/redesign-2026-12/review-shots/pr38-recheck/running-paused-banner-light-1280.png | spec.md 223 ("Paused: you scrolled up. 214 new lines. [Jump to latest]"), R10 |
| B | **On a running step the status line stays at the first read.** It says "Opened at the end of the log, 214 lines." while 290 lines are loaded, and after "Jump to latest" it still says 214. It is the one polite region, so a screen reader is told 214 lines for the whole life of the step. It is right once the step finishes. | same screenshot | spec.md 204 (one polite status line saying where the log opened and how many lines), R4 |

### Judgments

- **390px.** Pass. Below 1024px the page shows one sentence ("The run page is a desktop screen. Open it on a screen 1024 pixels wide or more to read the steps and logs comfortably.") and keeps the steps and log visible, in one column, with no sideways scroll (scrollWidth 390) and no overlapping toolbar buttons. Spec 160 says below 1024px the page shows one sentence saying so; the sentence is there, and keeping the content is more than it asks and harmless. Nit: the strip text is cut to "build..." beside the Jump to first error button.
- **Group holding the selected step.** Fixed: the header now collapses (aria-expanded true to false).
- **Not fixed, should fix.** "Retry from here" still carries aria-label "Retry from build-image", so the visible text is not in the name. Attempts are still "Attempt 3 of 3" in the list and "build(0)" in the log heading, region label and strip, and "Retry 2 failed steps" still counts attempts. Open in Argo is still absent, as agreed to defer.

### Regressions

- **Runs list (#37).** Same results with the repo's runs-rows stubs at 1280 light, 1440 dark and 390 light: rows are links to /runs/:id, Retry is present on the failed run only, a click posts one retry and shows "Retried: #fail1111", no sideways scroll (docs/design/redesign-2026-12/review-shots/pr38-recheck/runs-list-light-1280.png).
- **Git chip (#35).** The PR does not touch GitChip.tsx, TopBar.tsx or the runs list files (the diff against main has App.tsx, RunViewer.tsx, StepList.tsx, LogReader.tsx and the CSS only), and the chip is not drawn on the run page for my unlinked stub workflow. Its own e2e needs the Go API, which I did not run.

### Not covered

No real API, no e2e or unit suites, no re-probe of 1440 light, no screen reader. Items 2 to 5 and 7 were checked in light at 1280 (and 390 in both themes); dark at 1440 was checked for the runs list only.


## Re-check of 30bdd1f7

Reviewer: the same independent reviewer. Build: dagweave PR 38 at 30bdd1f7 (jj workspace l1-run-page, @- is 30bdd1f7). Same method and stubs as the earlier checks, 1280x720 in light for the probes, with the 390px and dark runs repeated for the spot-checks. Screenshots are in docs/design/redesign-2026-12/review-shots/pr38-recheck2/.

**Verdict: pass.** Both must-fix items are fixed, the two should-fix items are fixed, and the five spot-checked items still hold. One nit below, not blocking.

### Must-fix from the last check

| # | Item | Result | Evidence |
|---|---|---|---|
| A | Pause banner counts new lines | Fixed. On a running step with Follow on, scrolling up shows "Paused: you scrolled up. 0 new lines.", then "50 new lines" after 50 more were appended and loaded; in the finish probe it read "40 new lines". Jump to latest goes to the last row (290). | docs/design/redesign-2026-12/review-shots/pr38-recheck2/running-paused-banner-light-1280.png |
| B | Status line count stays current | Fixed. While following it reads "Opened at the end of the log, 240 lines.", then 260, then 300 as the log grows, "290 lines" while paused, "Jumped to the latest line, 290 lines." after Jump to latest, and "The step finished. 301 lines." when the step ends. | same screenshot |

### Also checked

- **Retry from <name>.** Fixed. The visible text is the name: "Retry from build-image", with no separate aria-label, so label and name match.
- **Attempt naming.** Fixed. The list says "build, attempt 1 of 3", the log region is "Log of build, attempt 1 of 3", the strip says "build, attempt 1 of 3 failed", and the retry buttons are "Retry from build, attempt 1 of 3" and "... 2 of 3". The group header is "build, 3 attempts, 2 failed", and the top button now reads "Retry failed steps" (no attempt count). (docs/design/redesign-2026-12/review-shots/pr38-recheck2/attempts-light-1280.png)

### Spot-checks that still pass

| Item | Result |
|---|---|
| #L deep link | /runs/a3f9c2d1e5b7?step=n2#L250 opens on line 250, marked current, "Opened at line 250 of 4,312." |
| ANSI | Spans ansi-fg-31, ansi-fg-32, ansi-bold; no escape characters in the text. |
| Run load error and loading | "Could not load this run." with Retry and "Reason: boom"; loading is a skeleton with aria-busy. |
| Row tab stops | Line-number buttons are tabindex -1; Tab leaves the pane after "Load earlier". |
| 390px | Desktop sentence shown, steps and log kept, scrollWidth 390, light and dark. |
| Status after search | "No matches in the whole log.", then "Showing lines 4,095 to 4,312 of 4,312." after clearing, 111 matches and 11 marks for "batch 25", minimap and errors-only texts as before. |

### Nit, not blocking

With the fixture where the last attempt succeeds, the strip for the selected failed attempt reads "build, attempt 1 of 3 failed Retry is off: nothing failed." in one block: the second sentence is about the run-level button and contradicts the first when read together. A fixture of mine has the run Failed with no failed final step, which a real run would not, so it may not occur; if it can, name what the Retry-failed-steps state covers ("no step is failed now").

### Not covered

No real API, no e2e or unit suites, no screen reader, and the dark theme only for 390px.


## Build check of PR 39

Reviewer: the same independent reviewer. Build: dagweave PR 39 at 04247b9a (L4, the global header, jj workspace l4-header), checked against the Global header section of spec.md (lines 64 to 73), the sizing table (289 to 296), and the findings tagged L4: D12, M08, A06, A08, and the nav failed-runs badge. Method as before: the checkout's Next dev server, one headless Chromium 159 from nixpkgs, one browser at a time, at 1280x720, 1440x900 and 390x844, light and dark, on the editor, /runs and /triggers. The browser calls are stubbed (metrics for the badge, connectors); the sign-in state comes from a small stand-in API on the port the server reads it from (the boot reads /api/auth/me on the server, so a browser stub cannot set it), once as an instance admin, once as an ordinary user, once with auth off. Screenshots are in docs/design/redesign-2026-12/review-shots/pr39/. The "1 Issue" pill is the Next dev overlay from stub 404s.

**Verdict: needs changes.** Four must-fix items. The structure is right and the L4 findings are met; the four items are the chip, the skip link, a menu that cannot scroll, and a leftover Back to editor.

### What is met

| Spec line or finding | Result |
|---|---|
| Three tabs, 44px header (spec 64 to 67) | Met. Workflows, Runs, Triggers, then New workflow, the cluster text and the avatar; the header is 44px at 1280 and 1440 on the editor, /runs and /triggers, light and dark, with no overflow and no sideways or vertical page scroll (docs/design/redesign-2026-12/review-shots/pr39/header-editor-light-1280.png, header-runs-dark-1440.png). |
| D12, M08 no editor controls in the header | Met. The header has no name box, no Saved text, no Test and no Run; those sit in the editor's own bar under it (44px, nothing outside the window). /runs and /triggers have no editor bar. |
| A06 hamburger and gear gone | Met. No Workflow menu button and no gear anywhere in the header; the only menu left on the editor bar is "Workflow actions" (Workflow settings, Runs for this workflow, Publish as WorkflowTemplate). |
| A08 Import, Templates, Library | Met. The New workflow menu is Blank workflow, Import, WorkflowTemplates, Library; each opens its dialog and Esc returns focus to the New workflow button (docs/design/redesign-2026-12/review-shots/pr39/new-workflow-menu-light-1280.png). |
| Team and admin still reachable | Met. As an instance admin the avatar menu lists Clusters, Analysis, Resources, Git integration, Team settings, Security, API tokens, Audit log, Admin stats, Setup, Help and tour, Documentation, three theme radios, Sign out; an ordinary user does not get Admin stats or Setup; with auth off there is no account, Team settings, Security, tokens, audit or Sign out. Every entry I opened (Clusters, Resources, Git integration, Team settings, Security, API tokens, Audit log, Admin stats, Setup) opens its existing modal and Esc returns focus to the Account menu button. Analysis opens /analysis. (docs/design/redesign-2026-12/review-shots/pr39/avatar-menu-admin-light-1280.png) |
| Failed-runs badge | Met. "Runs" with a red 6 and the name "6 failed runs in the last 30d"; the 6 is the same sum the Runs screen shows as Failed; clicking it goes to /runs?phase=failed with the Failed filter pressed (docs/design/redesign-2026-12/review-shots/pr39/failed-badge-runs-light-1280.png). The number is capped at 99+. |
| Tabs mark the page | Met on /runs and /triggers: aria-current="page" and a filled tab; the editor has none. Workflows is a button that opens the workflows list (L6 later). |
| Keyboard | Met except 2. Tab walks Workflows, Runs, the badge, Triggers, New workflow, the cluster, Account menu, every stop with a 2px ring; each menu opens with Enter, moves with the arrow keys, Home and End, and Esc closes it and returns focus to its button; the theme radios work and leave the menu open (docs/design/redesign-2026-12/review-shots/pr39/tab-focus-runs-light-1280.png). |
| 390px | Acceptable. The header keeps the logo, Runs, the badge and the avatar (56px, no overflow) and the page says "The editor needs a bigger screen. See your runs." (docs/design/redesign-2026-12/review-shots/pr39/header-390-light.png). |
| Regressions: runs list (#37) | Rows are links to /runs/:id, Retry is present on the failed run only, no sideways scroll (docs/design/redesign-2026-12/review-shots/pr39/runs-list-light-1280.png). |
| Regressions: run page (#38) | The page sits under the new header with its own bar, the 40px strip, steps, log tabs and Retry from build-image unchanged (docs/design/redesign-2026-12/review-shots/pr39/run-page-light-1280.png). |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | **The cluster chip is plain text and opens the wrong thing.** It reads "prod-cluster" as bare text beside the avatar: no chip shape, no health dot, so a down cluster looks like an up one. It carries aria-haspopup="dialog" and opens the "Where this runs" ranking dialog, not a small popover to switch cluster with a "Manage clusters" link. At 1280 it also shows the full name, where the sizing table says it drops to a dot from 1280 to 1439. | docs/design/redesign-2026-12/review-shots/pr39/header-editor-light-1280.png, docs/design/redesign-2026-12/review-shots/pr39/cluster-chip-open-light-1280.png | spec.md 71 (shows the active cluster and its health; opens a popover: switch cluster, Manage clusters), 293 |
| 2 | **No skip link on the editor, Runs and Triggers.** The first Tab on each lands on "Workflows", so seven header stops come before the page. The run page has its own skip link; the global header, the only place common to all pages, has none. | docs/design/redesign-2026-12/review-shots/pr39/tab-focus-runs-light-1280.png (first Tab is Workflows; 0 links named "Skip to" on /, /runs, /triggers) | spec.md 400 (R4: all pages carry the skip link) |
| 3 | **The avatar menu cannot scroll.** It is a flat list of up to 16 items with no max-height and no overflow, 640px tall for an instance admin. At 1280x720 it ends at 683, which fits; in a window 500px high it ends at 683 with Sign out and the theme radios off the screen and unreachable by mouse. Real browser windows on a 1280x720 screen are shorter than 720. | docs/design/redesign-2026-12/review-shots/pr39/avatar-menu-500px-light-1280.png (overflow visible, max-height none) | spec.md 289 (nothing clipped; scrolling happens inside the content region) |
| 4 | **"Back to editor" is still a button on Runs and Analysis.** The spec says nothing is a Back to editor any more because Runs and Triggers are peers of the editor. /runs and /analysis both still carry it, so the page header says Runs while a button offers to leave it. | docs/design/redesign-2026-12/review-shots/pr39/header-runs-dark-1440.png, docs/design/redesign-2026-12/review-shots/pr39/analysis-light-1280.png | spec.md 73 |

### Should fix, not blocking

1. **The Runs tab is not marked on a run page.** On /runs/:id no tab has aria-current, so the reader does not see which section they are in; mark Runs.
2. **Tabs shift between pages.** Runs, the badge, Triggers and New workflow sit at x 233, 290, 322, 404 on the editor and 233, 295, 327, 408 on /runs, and 412 on /triggers, because the current tab is bold. Keep the width fixed.
3. **No Settings entry in the avatar menu yet.** Spec 72 lists Settings first; ten admin and team entries are flat in the menu until L5. Expected for now, but a divider or group label would help.
4. **Modals opened from the New workflow menu (Import, WorkflowTemplates) leave focus on the New workflow button under the dialog.** Library moves focus into its search box; Git integration does the same as Import. I did not check whether this came with the PR.
5. **The browser tab is "Dagweave" on every page**, including /runs and /triggers.
6. **With auth off the avatar is three dots** and a signed-in user's is the initial; an account-less icon would say what it is.

### Not covered

The Git chip (#35): its code (GitChip in the editor bar) is not in the diff, but it needs the Go API to be shown linked, so I did not see it. No e2e or unit suites, no screen reader, no real cluster health data, and no 1366x768. Dark theme was checked for the header on all three pages and not for each modal.


## Re-check of cb40e6ab

Reviewer: the same independent reviewer. Build: dagweave PR 39 at cb40e6ab (fix on top of 04247b9a), same method as the first check (Next dev server, headless Chromium 159, sign-in stand-in API, browser calls stubbed). Screenshots are in docs/design/redesign-2026-12/review-shots/pr39/recheck-*.png.

**Verdict: pass.** All four must-fix items are fixed and the spot-checks hold.

### The four items

| # | Result |
|---|---|
| 1 Cluster chip | Fixed. A green health dot beside the name; a popover (role menu) with the clusters as radios (the active one checked), Run order and Manage clusters; Run order opens the "Where this runs" dialog. At 1440 the chip shows dot and name; at 1280 only the dot, with the name in its label ("Cluster prod-cluster, online"). Esc returns focus to the chip (docs/design/redesign-2026-12/review-shots/pr39/recheck-chip-popover-1440.png, recheck-chip-popover-1280.png). |
| 2 Skip link | Fixed. "Skip to content" is the first Tab stop on the editor, /runs and /triggers at 1280 and 1440, and Enter moves focus to main-content. Next stops are Workflows, Runs, the badge, Triggers, New workflow, the cluster, Account menu, each with a 2px ring. |
| 3 Avatar menu | Fixed. In a 500px-high window the menu has max-height 448px and scrolls (ends at y=490); End reaches Sign out, which is visible, and Esc returns focus to Account menu. At 720 it is the full 638px list with no scroll (docs/design/redesign-2026-12/review-shots/pr39/recheck-menu-500px.png). |
| 4 Back to editor | Fixed. No "Back to editor" on /runs or /analysis (docs/design/redesign-2026-12/review-shots/pr39/recheck-runs.png, recheck-analysis.png). |

### Spot-checks

44px global header and 44px editor bar at 1280 and 1440 on all three pages, no sideways or vertical page scroll. The failed-runs badge still shows 6 beside Runs. The L4 findings still hold (no editor controls in the header, hamburger and gear gone). Runs list (#37): rows are links to /runs/:id, Retry present, no overflow. Run page (#38): the header, 40px strip and step list are unchanged under the new header.

### Not covered

With one stubbed cluster I could not switch between clusters, so the radio change was not exercised. The Git chip (#35) needs the Go API. The should-fix items from the first check (Runs not marked on run pages, tab shift between pages, the tab title, the avatar with auth off) were not re-judged.


## Build check of PR 41

Reviewer: the same independent reviewer. Build: dagweave PR 41 at e4e45ef5 (L6, the Workflows home page, jj workspace l6-workflows-home), checked against the L6 row and finding 2 and 3 of spec.md (home is /workflows, recent workflows, a "Failed in the last 24h" strip with causes, Edited by and Edited columns, History, landing redirect). Method as before: the checkout's Next dev server, one headless Chromium 159, sign-in stand-in API, browser calls stubbed (workflows, audit, failed runs). Pages: /workflows at 1280x720, 1440x900 and 390x844, light and dark, with 0, 1, 5 and 150 workflows; the / redirect for a signed-in user with and without a draft, and with auth off; search; Show more; the row menu and History; keyboard. The not-built items in the PR body (Pin, Settings Templates page, disabled New workflow for Viewers, a backend updatedBy, the 0/1/10/500 drawings) are agreed follow-ups and are not judged. Screenshots are in docs/design/redesign-2026-12/review-shots/pr41/. The "1 Issue" pill is the Next dev overlay from stub 404s.

**Verdict: needs changes.** One must-fix item, the phone width. Everything else met.

### What is met

| Spec line or finding | Result |
|---|---|
| Home is a page at /workflows | Met. A level-1 heading "Workflows", no dialog, no editor bar, the Workflows tab is a link with aria-current="page" and a filled tab, the page reloads in place (docs/design/redesign-2026-12/review-shots/pr41/workflows-1280-light.png). |
| Header, L4 regression | None. 44px at 1280 and 1440, no sideways or vertical page scroll, the badge counts the 24h failures (2 and 1 in my stubs, the same number as the strip), Skip to content is the first Tab stop, the cluster chip is a dot at 1280 and dot with name at 1440. |
| Edited by and Edited columns | Met. Name, Edited by (the audit actor's email), Edited ("7 minutes ago"), row menu; most recently edited first; with audit off every row says "Not recorded" and the time still shows (docs/design/redesign-2026-12/review-shots/pr41/edited-by-audit-off.png). |
| Failed in the last 24h strip | Met. Heading with the count, the workflow, the failing step and message per run, a "See failed runs" link to /runs?phase=failed&range=24h; the strip is absent with no failures; a long message is cut to one line with no overflow. |
| Search | Met. A labelled box; "WORKFLOW-003" finds one (case-insensitive), "prod" finds the two by label, "team/" finds the one by folder; no match says "No workflows match the current filters" with Clear filters (docs/design/redesign-2026-12/review-shots/pr41/workflows-no-match.png). |
| 0, 1, many | Met. 0: "No workflows yet" with New workflow (docs/design/redesign-2026-12/review-shots/pr41/workflows-empty-1280.png); 1: "1 workflow"; 150: 100 rows and "Show more (50 left)", one click shows all 150 and the button goes (docs/design/redesign-2026-12/review-shots/pr41/workflows-150-show-more.png). |
| History | Met. The row menu has Open, Rename, Duplicate, History, Move to folder, Add label, Runs, Share, Delete; History shows one line per edit with the actor and a full timestamp ("Dec 25, 2026, 1:13:42 AM"), and Back to workflows returns to the list (docs/design/redesign-2026-12/review-shots/pr41/history-1280.png). |
| Landing redirect | Met. Signed in with no draft, / goes to /workflows; with a draft in progress, / stays in the editor; with auth off, / stays in the editor; a reload of /runs stays on /runs. |
| New workflow, first-time user | Met. From the empty list, New workflow opens the editor with the welcome tour (docs/design/redesign-2026-12/review-shots/pr41/new-workflow-tour.png). |
| Keyboard | Met. Tab order: Skip, header tabs, New workflow, cluster, Account, page New workflow, See failed runs, the facets, search, sort, then each row's open button, every stop with a 2px ring (docs/design/redesign-2026-12/review-shots/pr41/focus-first-row.png). |
| Regressions L2 and L1 | None. /runs is 44px, Runs marked current, no Back to editor, no overflow (docs/design/redesign-2026-12/review-shots/pr41/regression-runs.png); the run page keeps its header, strip, steps and Retry from build-image. |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | **The page is broken at phone width.** At 390px the page scrolls sideways by 62px. The folder and namespace facets take over the first screen (the list starts below a tall empty block), the header has no Workflows or Triggers tab, and the rows are 56px high with their text overlapping: "3 steps" and "#w1" are set on top of the Edited by email and the columns heading squeezes Name, Edited by and Edited into 30px. Each row's content is 68px wider than the row. At 1280 and 1440 the rows are clean. | docs/design/redesign-2026-12/review-shots/pr41/workflows-390-light.png (document 62px wider than the window; rows scrollWidth minus clientWidth 68) | spec.md 289 to 296 (nothing clipped, no horizontal scroll at each size); the first brief asks for phone width |

### Should fix, not blocking

1. **The failed-strip rows are not links.** Each shows the workflow, step and message, but only "See failed runs" goes anywhere; a failed run's own row should open /runs/:id.
2. **Focus is lost after History.** Back to workflows (and Esc) leave focus on the page body rather than the row's Actions button or the History heading.
3. **Rows open with a button, not a link.** "Open this workflow" is a button, so it cannot open in a new tab, although the PR body makes the Workflows tab a link for that reason.
4. **Strip count grammar.** "1 runs"; the nav label says "1 failed runs in the last 30d" (older text).
5. **The tab title is "Dagweave" on /workflows**, like every page.
6. **The Runs tab is not marked on a run page**, as in the earlier check.

### Not covered

Opening a workflow into /workflows/:id and Back (my stub has no single-workflow endpoint; the PR's own e2e covers it), the e2e suites, a real audit trail (a 500-event cap is the PR's stated limit), and the 1366x768 size. Dark theme was checked for the page at 1280, 1440 and 390 and not for each menu.


## Re-check of 24d64958

Reviewer: the same independent reviewer. Build: dagweave PR 41 at 24d64958 (fix on top of e4e45ef5), same method as the first check. Screenshots are in docs/design/redesign-2026-12/review-shots/pr41/recheck-*.png.

**Verdict: pass.** The must-fix item is fixed and five of the six should-fix items are fixed; one small gap is left (below).

### The must-fix item

| # | Result |
|---|---|
| 1 Phone width | Fixed. At 390 (light and dark) the page has no sideways scroll (document equals window width). The header shows all three tabs, Workflows, Runs with its badge, and Triggers, beside the avatar. The folder, namespace and label facets sit behind a Filters button (aria-expanded false, then true; opening it shows them with no sideways scroll). Rows are cards, 100px high, name, meta line, then Edited by and Edited on one line with the menu; nothing overlaps and no row is wider than its card (docs/design/redesign-2026-12/review-shots/pr41/recheck-390-light.png, recheck-390-dark.png, recheck-390-filters-open.png). |

### The should-fix items

| # | Result |
|---|---|
| Rows are links | Fixed. The open control is an anchor with href /workflows/:id, at 390 and 1280. |
| Failed-strip rows are links | Fixed. Each failed run links to /runs/:id; "See failed runs" still goes to /runs?phase=failed&range=24h. |
| "1 run" | Fixed. "1 run" in the strip and "1 failed run in the last 30d" on the badge. |
| Focus after Back | Fixed for the Back to workflows button: focus returns to the Actions button of the row. Not fixed for Esc: pressing Esc in History still leaves focus on the page body (see Should fix, not blocking). |
| Per-page titles | Fixed. "Workflows · Dagweave", "Runs · Dagweave", "Triggers · Dagweave", "History of workflow-001 · Dagweave" and "ci-example · Failed in 3m20s · a3f9c2d1" on a run page. |
| Runs marked on a run page | Fixed. aria-current="page" on Runs at /runs/:id. |

### Spot-checks

1280 and 1440, light and dark: 44px header, no overflow, columns Name, Edited by and Edited, the strip, search, 0, 1 and 150 workflows (100 rows, Show more to 150) all as before (docs/design/redesign-2026-12/review-shots/pr41/recheck-1280.png). L4 header: Skip to content first, the cluster chip a dot at 1280, the badge. L2 runs list: rows are links, Retry present, no Back to editor, no overflow. L1 run page: header, strip, steps and Retry from build-image unchanged.

### Should fix, not blocking

1. **Esc in History drops focus to the page body** (Back works). Return it to the row's Actions button.

### Not covered

Opening a workflow into /workflows/:id and Back (no single-workflow endpoint in my stub), the PR's e2e suites, and 1366x768.


## Build check of PR 42

Reviewer: the same independent reviewer. Build: dagweave PR 42 at 5b4bfc80 (L5, the Settings page, jj workspace l5-settings-page), checked against the L5 rows of spec.md (lines 57, 71, 72, 85, 86, 97 to 99, finding 5 at 321). Method as before: the checkout's Next dev server, one headless Chromium 159, sign-in stand-in API (admin, plain user, auth off), browser calls stubbed (teams, members, invites, notifications, connectors, audit). Every pane at 1280x720, 1024x768 and 390x844, light and dark where it matters (page geometry for all panes in both), real mouse clicks on every list link, the avatar path, /resources, a plain user and auth off, and a Tab sweep from page load. The not-built items in the PR body (guided Connect page, Notifications preview and rate, run-failure alert default-on, Audit fixed-width When column, filter by object and changes-only default, the Git not-configured text, invite links from the public URL, Share and People cross-links, ClusterRank as a section of Clusters, the leave guard beyond Security and API tokens) are agreed follow-ups; one of them is called out below because it is the spec's named defect. Screenshots are in docs/design/redesign-2026-12/review-shots/pr42/. The "1 Issue" pill is the Next dev overlay from stub 404s; the red "stub" lines are my stubs.

**Verdict: needs changes.** Two must-fix items: the editor stays live behind the Settings page, and the Audit When column is still clipped at 1280.

### The two test changes

- **page-urls:157 / header.ts dispatchEvent.** A real user is sent to the right place. From the avatar, Settings lands on /settings; a real mouse click on Clusters (hit-tested: the link is the top element) goes to /settings/clusters and shows the Clusters pane, at 1280 and at 390 (docs/design/redesign-2026-12/review-shots/pr42/clusters-real-click-1280.png). Clicking the already-current Clusters link does nothing harmful and stays on /settings/clusters. Every other list link was clicked with the mouse and each goes to its own URL (team, people, notifications, groups, clusters, clusters/live, git, security, tokens, audit, admin, setup). So the dispatchEvent branch, which only runs when the wanted pane is already current, hides no real failure. I could not reproduce any overlay over the list links that would need it; the reason in its comment is unproven, and I found no user-visible fault behind it.
- **settings-url.spec.ts expecting /settings/people.** True to what a user gets once they click People: from bare /settings, a real click on People goes to /settings/people. Bare /settings shows People as current but keeps the URL /settings (should-fix 1).

### What is met

| Spec line or finding | Result |
|---|---|
| One page, left list, /settings/:pane (85, 86, 321) | Met. Nav "Settings" with Team, People, Notifications, Groups and the other team panes, then Clusters, Live objects, Git, then Security, API tokens, Audit log, then (admin) Admin stats and Setup; aria-current on the current link (docs/design/redesign-2026-12/review-shots/pr42/people-1280-light.png, docs/design/redesign-2026-12/review-shots/pr42/people-1024-light.png). |
| Notifications is first level (51, 321) | Met once the team API answers: it is the third link, with its own pane (docs/design/redesign-2026-12/review-shots/pr42/notifications-1280-dark.png). It is missing only while /api/teams fails. |
| Gear and hamburger retired (57), avatar menu (72) | Met for the gear and the nine dialogs: one Settings item opens the page. The menu also lists Analysis (should-fix 2). |
| Manage clusters in the chip popover (71) | Met. It opens /settings/clusters with the Clusters pane. |
| Resources is /settings/clusters/live (85) | Met in content: /resources shows Resources with "Live objects" current (docs/design/redesign-2026-12/review-shots/pr42/resources-redirect.png). The URL stays /resources (should-fix 3). |
| Denied panes | Met. A plain user sees no Admin stats or Setup in the list; /settings/admin and /settings/setup say "You need to be an instance administrator for this. Ask an admin." with a Go to Team link (docs/design/redesign-2026-12/review-shots/pr42/denied-admin-user.png). Auth off: Security says sign-in is needed, with Go to Clusters, and the list is the three workspace panes. |
| Sizing, no sideways scroll (289 to 296) | Met for page scroll. At 1280, 1024 and 390 every pane has zero document overflow in light and dark. The header is 44px at 1280 and 1024 and 56px at 390. |
| 390px | Met in structure. The list becomes wrapped chips above the pane, the pane stacks, Clusters rows reflow (docs/design/redesign-2026-12/review-shots/pr42/clusters-390-light.png, docs/design/redesign-2026-12/review-shots/pr42/people-390-light.png). It takes 281px of the 844px screen (should-fix 4). |
| Keyboard focus ring and Enter | Met. Links take a 2px ring and Enter on a focused link changes the pane and URL with focus on the link. |
| Regressions | None found. /runs and /workflows keep their header and Tab order. |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | **The editor stays live behind the Settings page.** The page covers the editor but does not remove it: 27 editor controls (Zoom In, Zoom Out, Fit View, Add a trigger, Add a step, Import YAML, the Workflow, Info and YAML tabs, every Parameters and Pod resources toggle, and more) stay in the Tab order, all covered by the page, with no visible focus. From the header it takes 34 Tab presses to reach the first Settings link ("Team"), and a screen reader still reads the editor. /runs and /workflows do not do this. The editor should not be rendered or should be inert while Settings is shown. | Tab sweep from /settings/git: stops 8 to 34 are editor buttons reported covered; first nav link at tab 34. No inert or aria-hidden on the editor. | spec.md 57, 321 (Settings replaces the dialogs, a page of its own); keyboard use is in the brief |
| 2 | **The Audit When column is still clipped.** At 1280 the time reads "Dec 25, 2026, 0…" in a 1036px pane with room to spare; at 390 the Actor, Action and Object cells read "dana…", "work…", "work…". This is the defect the spec names as the reason for the move off the modal, and it is listed in the PR body as not built (fixed-width When column). It should block: the L5 page is meant to remove this clip. | docs/design/redesign-2026-12/review-shots/pr42/audit-1280-dark.png, docs/design/redesign-2026-12/review-shots/pr42/audit-390-dark.png | spec.md 97 (Audit's time column is clipped at 1280 inside a modal); 289 to 296 (nothing clipped) |

### Should fix, not blocking

1. **Bare /settings keeps the URL /settings** while showing People as current; replace it with /settings/people so the URL names the pane (the new e2e expects /settings/people after a click, but the landing does not show it).
2. **The avatar menu lists Analysis** besides Settings, Help and tour, Documentation, Theme and Sign out; spec line 72 has no Analysis item.
3. **/resources keeps its own URL** and does not move to /settings/clusters/live as spec line 85 says; the pane is right.
4. **At 390 the list takes a third of the screen** (281px of 844) before the pane starts; a Settings menu button or a one-row scroller would give the pane room.
5. The editor still has an Info tab (finding 5 says it is removed, section 5); it is not in this PR's body, so I leave it to its own lane.

### Not covered

The leave guard on Security and API tokens (it needs unsaved recovery codes or an uncopied token, which my stubs do not produce); the error boundary of a pane; Groups, Sign-in, Dispatch scoping, Namespaces, Run identity and Organisation panes beyond page geometry (their API calls 404 in my stubs); invite links; Admin stats and Setup content beyond the heading and geometry.


## Re-check of PR 42 at 5cae8533

Reviewer: the same independent reviewer. Build: dagweave PR 42 at 5cae8533 (the build check was at 5b4bfc80; the branch was rebased onto PR 41 and one fix commit added). Method as before: the checkout's Next dev server, headless Chromium 159, sign-in stand-in API, browser calls stubbed. Screenshots are in docs/design/redesign-2026-12/review-shots/pr42/recheck-*.png.

**Verdict: pass.** Both must-fix items are fixed, the Workflows home still works beside Settings, and both new tests fail on the old head and pass on the new one.

### Must fix 1: the editor behind Settings

| Check | Result |
|---|---|
| Tab from the header | Fixed. From load: Skip to content, Workflows, Runs, Triggers, New workflow, cluster chip, Account, then Team, the first Settings link, on the next press. No editor control appears in 40 presses. Before: 34 presses. |
| Nothing covered is focusable or read | Fixed. The editor .body is the only inert element and its buttons (Zoom In and the rest) are inside it; the browser accessibility tree (CDP Accessibility.getFullAXTree) lists none of Zoom In, Fit View, Add a step or Import YAML as exposed, and does list the Settings navigation. |
| The editor comes back | Fixed. Back to the editor (mouse and keyboard Enter) goes to / with no inert element left; Tab then walks the header and the editor (title input, Workflow actions, Test). Runs from Settings has no inert element either, and the browser Back returns to /settings/git with the list. Note: after Back to the editor, focus is on the page body, not on a control (the old button unmounts); one Tab reaches Skip to content. Not blocking. |

### Must fix 2: the Audit cells

At 1280x720, 1024x768 and 390x844, light and dark, with a long email and object id: no page overflow, and the same selector the builder's test uses (.audit-row > * with scrollWidth over clientWidth) finds nothing clipped. The When cell shows the whole time ("Dec 25, 2026, 04:26:32 AM GMT+0", wrapped to two lines at 1280 and 1024); a long email wraps; below 720px the header row goes and each row stacks (time, actor, action and object, outcome) with no sideways scroll (docs/design/redesign-2026-12/review-shots/pr42/recheck-audit-1280-light.png, docs/design/redesign-2026-12/review-shots/pr42/recheck-audit-1024-dark.png, docs/design/redesign-2026-12/review-shots/pr42/recheck-audit-390-light.png, docs/design/redesign-2026-12/review-shots/pr42/recheck-audit-390-dark.png). The Object cell still shows a shortened id ("workflow a-fairly", "connector prod-clu"); the full id is in the opened row, so that is the design, not a clip. A bad answer from the audit API still lands in the pane's own error boundary ("The audit log panel couldn't be shown") and the rest of the page works.

### Regressions after the rebase

None. /workflows shows its Workflows heading; from it Account, Settings opens /settings; browser Back returns to /workflows and Forward to /settings; the Workflows header link from Settings returns to /workflows; Runs from Settings opens /runs and Back returns to /settings/git; / redirects a signed-in user to /workflows; /resources still shows Live objects as current. Every Settings list link still goes to its own URL.

### Tests

I ran the logic of the two new specs against the old head and the new one in the same browser harness (the full e2e-authed suite needs the Go API and a standalone build, so I did not run it): the Tab-from-the-header check is false on the old head (the second press from Account lands in the editor) and true on 5cae8533; the audit overflow check lists audit-when at 1280 and audit-action, audit-object and audit-when at 390 on the old head, and nothing on 5cae8533. Both tests would fail before the fix and pass after it.

### Still open from the build check (should-fix, not blocking)

Bare /settings keeps its URL, the avatar menu still lists Analysis, /resources keeps its own URL, the list takes a third of a 390px screen, and the editor's Info tab is not part of this PR. The leave guard and the other team panes remain uncovered.

## Build check of PR 46

Reviewer: the same independent reviewer. Build: PR 46 at d693f7bb (worktree on main 49495ba6), Next dev server with the API stubbed in the browser, headless Chromium, admin login. Probed /triggers at 1280x720, 1024x768 and 390x844 in light and dark, the New trigger and Edit panels, the `?workflow=` and `?trigger=<id>` deep links, Back and Forward, keyboard and focus, and every entry to Triggers (header, editor, workflow menu, avatar menu, run page, /workflows). The "1 Issue" dev pill and stub 404s are artifacts of my stub, not findings. I did not run the new e2e specs.

**Verdict: needs changes. 2 must-fix.**

### What is met

| Spec line or finding | Result |
|---|---|
| L9, line 83 and 96: Triggers is a page, table plus side panel for edit, `/triggers?workflow=` | Met. /triggers renders as a page (h1 "Triggers", no dialog, no backdrop, no inert elements). Edit opens a non-modal `aside` (352px at x=912 at 1280) beside the table. |
| Line 57 and 50: Triggers in the main navigation | Met. Workflows, Runs, Triggers; Triggers marked current. No gear. |
| Line 120: Run now per row, primary action New trigger | Met. Run now is primary on each row, Edit beside it, New trigger is the primary button. |
| Section 7 at 1280 and 1024, light and dark | Met. Header 44px, no horizontal or vertical page overflow, nothing clipped or truncated, the panel scrolls inside itself. At 1024 the panel takes the width of the table (992px) instead of squeezing it. |
| Deep links | Met. `?workflow=w1` filters and sets the select, `?trigger=<id>` opens that panel, both together do both. Clicking another row's Edit switches the panel and the URL. |
| No old modal entry left | Met. No `TriggersModal`, no modal state in App.tsx. Header tab, editor "Triggers" and "Add a trigger" (go to `/triggers?workflow=`), run page link and /workflows link all land on the page. The workflow and avatar menus have no trigger entry. Back from /triggers returns to the editor. |
| Tab order | Met. Skip, nav, filter, New trigger, then each row's Run now and Edit. No hidden controls are focusable. Focus moves to the panel heading on open. |
| One-time secret guard inside the page | Met. Dismiss before copying asks "You haven't copied the signing key" with Cancel and Close anyway, as the old modal did. |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | Focus is lost when the panel closes. After Close, Cancel, Esc-less close or Create, focus is on BODY, not back on the row's Edit button (or New trigger). A keyboard user starts again from Skip to content. | Edit, then Close by keyboard: focus BODY. Edit, then Cancel: BODY. Create trigger: BODY. Opening works (focus on h2); only the return is missing. | Section 4 (a panel is not a trap; the opener gets focus back); coordinator brief "focus return" |
| 2 | Leaving the page before copying the one-time secret loses it with no warning. The old modal guarded this on every close (`closeModal = leaveCredential(onClose)`); the page only guards the Dismiss button. A header click, Back or reload drops the secret silently. | Create webhook, signed: signing key shown. Click Runs: no prompt, page changes. Back: /triggers with the secret gone. Recovery is New signing key on the row, which stops the old key working. | Regression from the modal's own behaviour; the secret is shown once |

My judgment on the builder's not-built list: (a) the missing leave warning blocks, see must-fix 2; a route-change confirm plus `beforeunload` while `created` is set, or keeping the secret visible until dismissed, would do. (b) The short id in the panel title ("Edit trigger #tr-3333b") does not block; the workflow and type are right below it. (c) Rows under 1280 not designed does not block: section 7 calls that "supported, not designed for", and 1024 is clean. See should-fix 3 for the one real narrow problem.

### Should fix, not blocking

1. Esc does not close the panel (URL and panel stay as they were). It is not a modal, so this is not a trap, but Esc is expected next to Close and Cancel.
2. `?trigger=<unknown id>` silently opens an empty "New trigger" panel instead of saying the trigger was not found.
3. At 390 the Workflow filter select runs past the right edge: the page scrolls horizontally by 138px and two elements sit off screen. Section 7 does not require it under 1280, but it is a one-line fix. At 390 the rows stack (name, spec, then buttons) and read well.
4. Opening the panel uses replaceState, so Back from a first-opened panel leaves the Triggers page instead of closing the panel; Forward then restores it. Consistent but surprising; pushState for open would make Back close it.
5. The one-time secret block sits above the table and pushes it down; on a long list the table can drop below the fold. Minor.

### Not covered

Cron, GitHub and SNS create forms and validation; the empty state with no triggers or no workflows; 1920 max width; the new e2e specs; a real API (the "Not a valid schedule" text under a valid cron comes from my stubbed preview endpoint). Shots: `docs/design/redesign-2026-12/review-shots/pr46/` (panel-1280-light, panel-1024-dark, panel-390-dark, list-390-light, one-time-secret-1280).

## Build check of PR 47

Reviewer: the same independent reviewer. Build: PR 47 at 7fd9093a, the real Go API (in-memory, no auth) behind a Next dev server, headless Chromium; a failed last run and Share's 500 were stubbed in the browser, Share's 404 is the real server's. Probed the editor at 1280x720, 1024x768 and 390x844 in light and dark, the header and Workflow actions menu, the YAML drawer, both inspector tabs, the Advanced folds, "Last run of this step", Share, and the keyboard order. The "1 Issue" dev pill is not a finding. I did not run the new specs.

**Verdict: needs changes. 2 must-fix.**

### What is met

| Spec line or finding | Result |
|---|---|
| L7, line 58 and 117: breadcrumb, saved text, one Run, YAML and Test beside it | Met. "Workflows / name", then Saved, the Git chip, a last-run link and a Workflow actions menu; Test, YAML, Run on the right. No Close, no theme toggle, no red badge. |
| Last failed run | Met. "Last run failed 10m ago" is a link to the run. |
| Header at 1280 and 1024, light and dark | Met. 44px bar, no overflow, nothing clipped (Run at x=1223 of 1280, x=967 of 1024). |
| Line 276: Push to Git reason | Met. Unsaved workflow: the menu item is disabled and "Push to Git needs a saved workflow. This one saves itself once it has a step." sits under it. It uses `disabled`, not `aria-disabled`, see should-fix 4. |
| Line 255: inspector opens on Step with a selection, Workflow without | Met. Workflow tab opens with Parameters first and Advanced folded; the step tab leads with name, then Last run, then Options (image, command). |
| Line 255: "Last run of this step" (status, time, Open run) | Met. "Failed 10m ago  Open run"; with no run it says "This step hasn't run yet". |
| Line 320 and 4: no raw HTTP text in Share | Met. Real 404: "Sharing needs teams. Ask an admin to turn them on." 500: "The server hit a problem. Try again in a moment." |
| Header YAML drawer | Met. Opens as a labelled dialog ("Workflow YAML") and Esc closes it. |
| Tab order | Met. Skip, nav, New workflow, cluster, account, breadcrumb, name, Git chip, last-run link, actions, Test, YAML, Run. |

### Must fix

| # | Finding | Evidence | Spec line |
|---|---|---|---|
| 1 | The Workflow tab is empty while a step is selected. Click a step, then the Workflow tab: only the heading and the sentence show, no Parameters and no Advanced. The user has to click the empty canvas to get the workflow settings back. | `WorkflowTab.tsx` builds its sections under `if (!selectedNode)` (line 74), and `Inspector.tsx` now shows that body whenever the Workflow tab is active. Seen at 1280: `review-shots/pr47/workflow-tab-blank-with-step-selected-1280.png`. The new specs only click the Workflow tab with nothing selected. | Line 255: tabs Step and Workflow; the Workflow tab leads with Parameters |
| 2 | Old editor chrome is left: "Opened nightly-etl  x" still shows in the header every time a workflow is opened (about 10 seconds). | `review-shots/pr47/header-opened-banner-1280.png`; text present at 3s, gone at 12s. | Line 58: the header loses "Opened workflow x" |

My judgment on the builder's not-built list: none of the five blocks once the two must-fixes are done.
- Workflow facts on the Workflow tab: not blocking. The spec puts "Edited by" in the Workflows list and History in the actions menu, and both exist.
- No inspector drawer under 1280: does not block. At 1024 the editor is usable, the header fits, the inspector keeps 340px and the canvas gets 684px, no overflow. At 390 the editor says "The editor needs a bigger screen" with a link to the runs, which is how it was; section 7 calls under 1280 "supported, not designed for". It is the biggest gap, though, see should-fix 1.
- Whole-workflow YAML in the inspector: not blocking; the header drawer shows it and Esc closes it.
- No per-modal error sweep beyond Share: not blocking. The shared status sentence covers the common path and the Share cases pass. The spec's L7 row does ask for "the error states of every modal", so it needs a ticket, not silence.
- Thin "Last run of this step": not blocking; it does what line 255 lists.

### Should fix, not blocking

1. The inspector is a fixed 340px at 1280 and 1024 and has no collapse button (only maximise). Section 7 asks for 280 to 300 at 1280, collapsible, and a drawer under 1280. At 1024 the canvas is left with 684px.
2. The YAML drawer does not take focus when it opens (focus stays on the YAML button, Tab goes on into the canvas behind it). Esc closes it and focus is still on YAML, so return is fine.
3. On the Step tab, Options (image, command, args, working dir, environment, result file), "Only run this when" and "Run this once per item" are all open. Retries and timeouts, Storage and Environment are inside Advanced, not their own folds as line 255 lists them. It reads long: the tab scrolls 1626px in a 538px panel.
4. The disabled Push to Git item uses `disabled`, so a keyboard user cannot land on it. The reason text is printed beside it, so it is readable; line 276 asks for `aria-disabled`.
5. The step Name field shows "Container" as a placeholder for a step called n1, which reads as a value that is not there.

### Not covered

Cron "Deploy" header state, the Git-linked chip menu, the run page's own header, read-only (viewer) mode, a 2-step workflow (the edges need the object form the API wants, I used one step), the specs. Shots: `docs/design/redesign-2026-12/review-shots/pr47/` (workflow-tab-blank-with-step-selected-1280, header-opened-banner-1280, step-tab-1280, yaml-drawer-1280, editor-1024-dark, editor-390-light).

## Re-check of PR 47

Reviewer: the same independent reviewer. Build: PR 47 at 8e72e920, same rig as "Build check of PR 47" (real in-memory API, Next dev server, headless Chromium). Probed 1280 and 1024, light and dark, with the inspector collapsed and expanded; the specs were not run.

**Verdict: pass.** Both must-fixes are fixed and all five should-fixes are done; one small focus gap is left (should-fix 1 below).

### Must-fixes

| # | Result |
|---|---|
| 1 Workflow tab empty with a step selected | Fixed. With a step selected, the Workflow tab shows Parameters (open) and Advanced (folded); back on Step, the step is still selected. `review-shots/pr47-recheck/workflow-tab-with-step-1280.png` |
| 2 "Opened <name> x" flash | Fixed. Sampled every 250ms for 3 seconds after load: 0 of 12 samples showed it. |

### Should-fixes from the build check

| # | Result |
|---|---|
| Inspector collapse | Done. A "Collapse inspector" button sits beside maximise; collapsed, the inspector is a 32px rail with an "Expand inspector" button and the canvas takes the width (1248px at 1280, 992px at 1024). It stays collapsed after a reload and after selecting a step. |
| YAML drawer focus | Done. Opening moves focus into the drawer; Tab goes close, Copy, Download, Open full editor. Esc and the close button both return focus to the YAML button. |
| Folded step sections | Done. Identity and Options are open; "Only run this when", "Run this once per item", Advanced, raw, About and YAML are folded. |
| Push to Git | Done. `aria-disabled="true"` on an unsaved workflow; the item takes focus, a click does nothing and the menu stays open, and the reason text is under it. |
| Step name placeholder | Done. The empty Name input reads "Step name". |

### Widths

| Width | Light | Dark |
|---|---|---|
| 1280, expanded | No overflow; inspector 340px, canvas 940px; Run at x=1223 | Same |
| 1280, collapsed | No overflow; rail 32px, canvas 1248px | Same |
| 1024, expanded | No overflow; inspector 340px, canvas 684px | Same |
| 1024, collapsed | No overflow; rail 32px, canvas 992px | Same |

### Should fix, not blocking

1. Expanding or collapsing the inspector loses focus: after Enter on "Expand inspector" or "Collapse inspector", focus is on BODY because the button is replaced. Same class as the PR 46 focus finding; move focus to the new button.
2. The expanded inspector is still 340px at 1280 (section 7 says 280 to 300); the collapse rail is a reasonable answer, but the default is wider than the spec.

### Not covered

390 (still "The editor needs a bigger screen", as before), the Git-linked chip, cron header, viewer mode, the specs. Shots: `docs/design/redesign-2026-12/review-shots/pr47-recheck/`.

## Build check of PR 48

Reviewer: the same independent reviewer. Build: jj workspace from head a22267fd, Next dev server against the real Go API (auth off, in memory) with browser stubs for the team, notification, audit, connector and cluster calls. Driven at 1280, 1440 and 390 in light and dark. A second origin (127.0.0.2) was used for the public-origin Connect case. Screenshots are in `docs/design/redesign-2026-12/review-shots/pr48/`.

**Verdict: needs changes.** Two must-fixes. Everything else the PR body claims was met.

### What is met

| Item | Result |
|---|---|
| Guided Connect, loopback origin | Met. No Copy command; the red notice names http://localhost:8080; "Run on this machine" is open with the k3d, kubectl and helm steps and "Copy these commands"; New token deletes then creates and shows the token. `docs/design/redesign-2026-12/review-shots/pr48/connect-1280light.png`, `docs/design/redesign-2026-12/review-shots/pr48/connect-390dark.png` |
| Guided Connect, public origin | Met. The command points at the page origin, Copy command is present, no loopback notice. `docs/design/redesign-2026-12/review-shots/pr48/connect-public-1280light.png` |
| Notifications preview, rate, status, owners' default | Met in the UI. Status line changes with the toggles; preview shows only while run-failure alerts are on; recipients line names the owners. The Go default is covered by Go tests only, not driven. `docs/design/redesign-2026-12/review-shots/pr48/notif-1280light.png`, `docs/design/redesign-2026-12/review-shots/pr48/notif-390dark.png` |
| Audit filter, changes-only default, ACTOR font | Met. Opens with reads=hide, Action is grouped, header cells are all the same 11px mono. No When clipping, no overflow at any width. `docs/design/redesign-2026-12/review-shots/pr48/audit-1280light.png` |
| Git not configured text | Met at 1280 and 390. `docs/design/redesign-2026-12/review-shots/pr48/git-1280light.png` |
| Invite links | Met. A localhost link is shown at the page origin. `docs/design/redesign-2026-12/review-shots/pr48/invite-link-1280light.png` |
| Share and People cross-links | Met. Share links to People and closes; People links to Workflows and Clusters. |
| ClusterRank in Clusters | Met at 1280, 1440 and 390: ranked list, unavailable cluster struck through with its reason, reorder and Remove buttons, no overflow. `docs/design/redesign-2026-12/review-shots/pr48/rank-1280light.png`, `docs/design/redesign-2026-12/review-shots/pr48/rank-390light.png` |
| Full Argo version in Clusters | Met at 1280 ("0.9.0 / Argo v4.1.8-rc2-... / Kubernetes ..."). Broken at 390 for some rows, see must-fix 1. |
| Share dialog from Settings > Clusters | Met. Surface, radius, shadow and backdrop match the other dialogs; full-screen at 390. `docs/design/redesign-2026-12/review-shots/pr48/share-clusters-1280light.png` |
| Plain 4xx and 5xx errors | Met for bare 502 and 500: "The server hit a problem. Try again in a moment." A 403 with a real message shows it. Checked in the Share dialog only. |
| Dirty guard | Met on Team, People, Notifications, Groups, Admin, Connect (uncopied token). Stay keeps the pane, Leave moves on. See must-fix 2 for the panes that do not. `docs/design/redesign-2026-12/review-shots/pr48/notif-guard-1280light.png` |
| PR 42 must-fix 1 (editor live behind Settings) | Fixed. Editor is inert; first Settings link is the 8th Tab stop at 1280, 6th at 390. |
| PR 42 must-fix 2 (Audit When clipped) | Fixed. |
| PR 47 leftover: inspector width | Met. 290px at 1280 and 1440, and after expand. `docs/design/redesign-2026-12/review-shots/pr48/insp-1280light.png` |
| PR 47 leftover: focus on expand and collapse | Met. Focus stays on the toggle after click, Enter and Space, both directions. |

### Must fix

| # | Finding | Evidence / steps to reproduce | Spec line |
|---|---|---|---|
| 1 | Clusters row at 390: the Versions cell collapses to 1 to 7px, one character per line, 331px tall, for any connector with no key fingerprint (shows "—"), such as an offline or just-enrolled cluster. | Settings > Clusters at 390 with a connector that has a connectorVersion and no keyFingerprint. Measured `.conn-versions` width 1px. With a fingerprint it is 257px. Cause: the PR's `overflow-wrap: anywhere` on `.conn-versions` makes its min-content 0 and the existing phone rule `.modal.mid .data-list li.data-row > .conn-versions { flex: 1 1 0 }` shrinks it. Fix: give it a min-width or flex-basis at max-width 720px, or use `overflow-wrap: break-word`. `docs/design/redesign-2026-12/review-shots/pr48/clusters-390light.png` (row "staging"), `docs/design/redesign-2026-12/review-shots/pr48/clusters-390-offline.png` | The full Argo version in Clusters |
| 2 | "The dirty guard on every pane" is not true. Typed, unsaved input does not prompt on Sign-in, Security or API tokens. | At /settings/signin type in "Workspace domain", click Audit log: URL changes, no "Leave this pane?". Same at /settings/security (password fields) and /settings/tokens (Token name). Dispatch scoping, Namespaces, Run identity, Organisation and Setup could not be driven with my stubs; check them in the same pass. | PR body: dirty guard on every pane |

### Should fix, not blocking

1. At 390 the Audit filter selects are about 58px wide: Action shows "wo", Outcome "Any", Reads "Change", so the chosen value is unreadable. `docs/design/redesign-2026-12/review-shots/pr48/audit-390dark.png`
2. New token deletes the connector before it creates the new one. If the create fails, the cluster and its old token are gone. Create first, or make it one call.
3. The loopback notice in Connect is styled as a red error even in plain local development, where nothing is wrong.
4. A 404 from the Share grants call reads "Sharing needs teams. Ask an admin to turn them on." even when the cluster is the thing that is missing.
5. The Notifications rate line still talks about failed runs after run-failure alerts are switched off.
6. PR 42 should-fixes (bare /settings URL, Analysis in the avatar menu, /resources URL, list height at 390) were not re-checked.

### Not covered

The Go default notification for new teams (Go tests only). The step "when" field minimum (no such input found on the step I opened). Guards on panes my stubs could not render (see must-fix 2). Plain-error text in dialogs other than Share. Keyboard order inside the new dialogs.

## Re-check of PR 46

Reviewer: the same independent reviewer. Build: PR 46 at 1f4929e0 (rebased on main 6477b15d), Next dev server against the real Go API (in memory, no auth) for the workflows, with the connector and trigger calls stubbed in the browser so a webhook can be created and its one-time key shown. Headless Chromium at 1280x720 and 390x844, light and dark. Each guard path was tried by hand, in a fresh page, not through e2e. The "1 Issue" dev pill is not a finding. Shots: `docs/design/redesign-2026-12/review-shots/pr46/recheck-*.png`.

**Verdict: pass.** Both must-fixes and all five should-fixes are fixed. Two minor should-fixes are new.

### Previous items

| # | Item | Result |
|---|---|---|
| Must 1 | Focus returns when the panel closes | Fixed. Edit then Close, Cancel or Esc: focus is on that row's Edit button. New trigger then Close or Esc: focus is on New trigger. Create trigger: focus is on New trigger. Opening still puts focus on the panel heading. |
| Must 2 | Uncopied one-time secret guarded on every way out | Fixed. With a signed webhook created and the key uncopied, "You haven't copied the signing key" (Cancel, Close anyway) appears on: another row's Edit, New trigger, a header link (Runs, Workflows), Dismiss and browser Back. Cancel keeps the page and the key. Close anyway goes on to where the user was heading (Back lands on /runs). A reload raises the browser's beforeunload prompt. After Copy signing key, leaving asks nothing. `docs/design/redesign-2026-12/review-shots/pr46/recheck-guard-switch-row-1280.png` |
| Should 1 | Esc closes the panel | Fixed. New and Edit panels, URL goes back to /triggers. |
| Should 2 | Unknown `?trigger=` | Fixed. Panel titled "Trigger not found" with "This trigger doesn't exist, or you can't see it." at 1280 and 390; Esc clears it. `docs/design/redesign-2026-12/review-shots/pr46/recheck-not-found-1280-light.png` |
| Should 3 | Workflow filter at 390 | Fixed. No horizontal overflow, select ends at x=382 of 390, light and dark. `docs/design/redesign-2026-12/review-shots/pr46/recheck-list-390-light.png` |
| Should 4 | Opening the panel pushes history | Fixed. First open adds one entry; Back closes the panel and a second Back leaves for the previous page. Switching rows replaces, so one Back still closes the panel. |
| Should 5 | Secret block above the table | Unchanged and still minor; at 390 the table starts below the fold while the key is shown. `docs/design/redesign-2026-12/review-shots/pr46/recheck-secret-390-dark.png` |

### Regressions

None found. At 1280 and 390, light and dark: no page overflow in either direction, no off-screen elements, header 44px (56px at 390), the panel is 352px at x=912 at 1280 and full width at 390. `docs/design/redesign-2026-12/review-shots/pr46/recheck-list-1280-light.png`, `docs/design/redesign-2026-12/review-shots/pr46/recheck-panel-1280-dark.png`

### New, minor, not blocking

1. "Close anyway" on a row switch or New trigger opens the next panel but leaves the key block on the page, so the next switch asks again. The key is not lost, but "Close anyway" reads as if it dismisses it. Either clear it on Close anyway, or word the button "Leave".
2. Changing the Workflow filter with an uncopied key does not ask. Nothing is lost (the key block stays), so this only matters if item 1 is fixed by clearing it.

### Not covered

Cron, GitHub and SNS create forms; the empty states; 1024 and 1920; the e2e specs; a real trigger API (stubbed in the browser, so the key text is mine).

## Re-check of PR 48

Reviewer: the same independent reviewer. Build: PR 48 at 551d2b7f, Next dev server with the API stubbed in the browser (admin login; connectors, organisation, audit and share calls faked). Driven at 1280, 1440 and 390 in light and dark. The "1 Issue" dev pill and the stub 404 text ("Your machines couldn't be loaded") are not findings. I did not run the e2e specs. Shots: `docs/design/redesign-2026-12/review-shots/pr48/recheck-*.png`.

**Verdict: needs changes. 1 must-fix.** Both earlier must-fixes and five of six should-fixes are fixed; the Analysis move leaves no way to Analysis at phone width.

### Previous items

| Item | Result |
|---|---|
| Must 1: Clusters Versions cell at 390 | Fixed. 309 and 322px wide, wrapping, for an online row and an offline row with no fingerprint (was 1px). At 1280 and 1440 the column is 88px and a long unbroken version string breaks mid-word, but readable. No overflow. `docs/design/redesign-2026-12/review-shots/pr48/recheck-clusters-390-light.png`, `docs/design/redesign-2026-12/review-shots/pr48/recheck-clusters-1280-light.png` |
| Must 2: leave guard on Sign-in, Security, API tokens, Organisation | Fixed. Typing in Workspace domain, a password field, Token name or New organisation name, then clicking Audit log, asks "Leave this pane?". Stay keeps the value and the pane. Leave moves on. No second prompt on the next pane change, and none when going back to the pane without typing. Team: the typed value is dropped after Leave and returning does not re-ask. Same at 1280 and 390. `docs/design/redesign-2026-12/review-shots/pr48/recheck-guard-signin-390.png` |
| Should: /settings and /resources | Fixed. /settings becomes /settings/people (People current) and /resources becomes /settings/clusters/live (Live objects current). Back from /settings returns to the page before it. |
| Should: 390 settings list as one scrolling row | Fixed. One 44px row that scrolls sideways (1608px of content in 390), the current pane is in view, no page overflow, light and dark. `docs/design/redesign-2026-12/review-shots/pr48/recheck-list-390-light.png` |
| Should: Analysis moved to a link on Runs | Fixed at 1280 (link beside the tabs, goes to /analysis, avatar menu no longer lists it). Broken at 390, see must-fix 1. `docs/design/redesign-2026-12/review-shots/pr48/recheck-runs-1280-light.png` |
| Should: 404 Share wording | Fixed. A 404 the server wrote ("connector not found") shows "This cluster no longer exists, so it cannot be shared." The router's own 404 keeps "Sharing needs teams." `docs/design/redesign-2026-12/review-shots/pr48/recheck-share-404-1280.png` |
| Should: New token, create before delete | Fixed. Calls are POST then DELETE; when the create fails there is no DELETE and the row stays, with "The server hit a problem. Try again in a moment." |
| Should: Audit selects at 390 | Fixed. Two columns, each 181px, the values read in full ("All actions", "Any outcome", "Changes only"). `docs/design/redesign-2026-12/review-shots/pr48/recheck-audit-390-dark.png` |
| Should: Notifications rate line | Fixed. The line follows the toggles, down to "Nothing is sent." |

### Must fix

| # | Finding | Steps to reproduce | Spec line |
|---|---|---|---|
| 1 | Analysis cannot be reached at 390. The PR removed it from the avatar menu and put the link in `.exec-tabs` on the Runs page, but `.exec-fullscreen .exec-tabs { display: none }` hides that whole row at phone width (App.css, the max-width block near line 9890). The link measures 0x0 at 390, with runs or without. | Open /runs at 390 wide (light or dark). There is no Analysis link and no tabs row. Open the avatar menu: Settings, Help and tour, Documentation, themes, Sign out. Only /analysis typed by hand works. Fix: show the link outside the hidden row at 390, or keep Analysis in the avatar menu at phone width. `docs/design/redesign-2026-12/review-shots/pr48/recheck-runs-390-dark.png` | Analysis stays reachable at every width |

### Should fix, not blocking

1. At 1280 and 1440 the Versions column is 88px, so a long unbroken Argo version breaks mid-word and the row grows to about 85px. Real versions are short; a wider column would help.

### Regressions

None other found at 1280 or 390, light and dark: no overflow on Clusters, Audit, Settings list, Runs or the guard dialogs.

### Not covered

The e2e specs, Dispatch scoping, Namespaces and Run identity guards (my stubs do not render them), the Go default notification, and the Kubernetes line in Versions (my stub did not carry that field).

## Second re-check of PR 48

Reviewer: the same independent reviewer. Build: PR 48 at 4b7a8cba (rebased past PR 46), Next dev server with the API stubbed in the browser (admin and plain-user login; connectors, triggers and workflows faked). 1280, 1440 and 390, light and dark. Shots: `docs/design/redesign-2026-12/review-shots/pr48/recheck2-*.png`. I did not run the e2e specs.

**Verdict: pass.** My one open must-fix is fixed and nothing regressed.

| Check | Result |
|---|---|
| 1. Analysis at 390 | Fixed. `.exec-links` sits outside the hidden `.exec-tabs`; the Analysis link is visible (49x17 at x=333), opens /analysis, no overflow, light and dark. Without runs it is the same. `docs/design/redesign-2026-12/review-shots/pr48/recheck2-runs-390-dark.png` |
| 1. 1280 layout unchanged | Met. At 1280 and 1440 the tabs row is as before (x=24, full width) and the link is at the right end (x=1207 at 1280). `docs/design/redesign-2026-12/review-shots/pr48/recheck2-runs-1280-light.png` |
| 2. Versions at 1280 | Met, with a note. The column is 144px (was 88). No line breaks inside a word: overflow-wrap is back to normal and no line overflows. My stub's 45-character version with hyphens ("v4.1.8-rc2-linux-amd64-build-longversion") still wraps to three lines, at its hyphens, because a hyphen is a break point. Real versions ("Argo v4.1.8", "Argo before v3.6.0") are one line. I could not feed the Kubernetes line, so the " · " break itself is untested. `docs/design/redesign-2026-12/review-shots/pr48/recheck2-clusters-1280-light.png` |
| 3. Avatar menu opens a pane directly | Met. Settings goes straight to /settings/people (no bare /settings step), People current, for admin and for a plain user, 1280 and 390. Note: People is not the first item of the list (Team is); the pane it opens matches what bare /settings did before. |
| 4. Regression pass, Settings | None. People, Notifications, Clusters, Audit log, Sign-in: no overflow at 1280 or 390, light and dark. |
| 4. Regression pass, Triggers | None. Page, row Edit (panel opens, URL gets `?trigger=`), Esc closes it and focus returns to the row's Edit button, no overflow at 1280 or 390, light and dark. `docs/design/redesign-2026-12/review-shots/pr48/recheck2-triggers-1280-light.png`, `docs/design/redesign-2026-12/review-shots/pr48/recheck2-triggers-390-dark.png` |

No new findings. Not covered: the Triggers one-time-secret guard (checked in the PR 46 re-check, not repeated here), the e2e specs.

## Review of L8 brief

Reviewer: the same independent reviewer. Document review of l8-first-run.md at c0e8233c. No app run. Code facts were read on origin/main (41a0d033) and checked against my earlier PR 46 and PR 48 runs. Brief sections are cited as "brief 4F" and so on.

**Verdict: edits needed, small.** The plan is sound and the two calls below stand. Three edits (M1 to M3) decide what the builder builds or whether a test can fail. Fix those and it is ready to build. The should-fix items can ride along.

### The two calls (labelled the coordinator's)

| Call | Result |
|---|---|
| 1. Delete the tour and the checklist instead of storing dismissal (brief 2, 5) | Agree. The cause in brief 1 is right: `finishOnboarding` is the only writer of the key (App.tsx 2384 to 2396), and the auto-show reads it on every editor mount. An empty state ends when the first workflow exists, so it needs no dismissal. Two conditions: M3 (the Library entry) and S1 (the docs target must exist before Help points at it). |
| 2. Builder checks first whether seeded examples show in a fresh account's list (brief 2, "Step 0") | Agree with the check, but the code already answers it, so settle it in the brief and drop Step 0. `listWorkflows` returns `Store.List(ownerID)`, which keeps only rows whose owner equals the caller (store.go 496 to 501). The bundled examples come from the separate `listExamples`. `Seed` has no caller outside tests. So a fresh auth-on account gets `[]`. Auth off resolves every request to GlobalOwner and still lists only what was saved. The "no workflow the user owns" test and the "field the list already carries" are not needed: `workflows.length === 0` after a successful answer is the test. The real gap is M1. |

### Must fix

| # | Edit to the brief | Evidence | Brief |
|---|---|---|---|
| M1 | Replace Step 0 with the fact above, and say what "empty" is built on. State the predicate as "the first GET /api/workflows answered with an empty array". Say the "loaded" signal is new work in App.tsx, not conditional: WorkflowsPage today shows its empty state on `workflows.length === 0`, and App starts with `[]` (the fetch is at App.tsx ~886). So a slow list flashes "Build your first workflow" at a user who has twelve workflows. Also: today `unread` is only honoured when the list is empty, so a failed refetch after a successful one must not blank the page. Say which wins. | WorkflowsPage.tsx 488 to 496 on origin/main; App.tsx 886 to 892 | 2, 4B, AC 5 and 6 |
| M2 | Make the wait in steps 7 and 8 testable, and say how "changes to online" is detected. The pane loads connectors when it opens. The brief never says it polls, how often, or that it stops on leave. Without that the status line cannot appear by itself and the user presses Run again, which is S7. Add: poll while the intent is held, with an interval; stop on leave and on online. AC 10 then flips the mock and waits for the status. Add one manual check to the PR text: a real cluster connects and the line appears. AC 10 and 11 fake the flip, so they cannot catch a real wait that never ends. Also say that at a loopback origin the pane shows a red notice, no Copy command and the "Run on this machine" recipe (seen on PR 48). So step 6's "helm command after Add cluster" is true only at a public origin. Name that the e2e and any local trial hit the loopback path. | PR 48 re-checks; brief 3 step 6, 4D, 9 | 3, 4F, 8 |
| M3 | Define what "Back to" returns to for a picked example that is not saved. Step 5 says "/workflows/:id after save, or the editor at '/' before" and leaves it open. A first-time user presses Run on an unsaved example. Run sends them to /settings/clusters. "The route they left" is then "/" and the draft must still be there. State: the draft survives the trip and "Back to" shows the same graph with Run enabled. Name the button for an unsaved draft ("Back to Workflows" is wrong there: the brief says that only for no workflow open). Add this as AC 10's variant. It is the path the whole lane measures. | brief 3 steps 5 to 8, 4F | 3, 4F, AC 10 |

### Should fix, not blocking

| # | Edit | Why | Brief |
|---|---|---|---|
| S1 | Say the docs site is live and the sentence on it matches, or hold the link. "Help" and the sign-in link both go to https://docs.dagweave.com/ . A dead target on the first screen is worse than no link. One line: builder confirms the URL answers before merge. | New dependency outside the repo. | 2, 4A, AC 12 |
| S2 | Specify the Library dialog as the first-run entry: loading, empty, and examples-failed states, and what it looks like at 390. Today it is a rare tool. After L8 it is the first thing 100 percent of new users open, and the brief says only "unchanged dialog". Add AC: examples request fails, the dialog shows its error and "Start from scratch" still works. | A missing state on the main path. | 3 step 4, 4B, 7 |
| S3 | State the 390 outcome plainly. At 390 the editor is the "needs a bigger screen" notice (App.tsx ~3392). So "Start from an example" then Library then pick leads into a screen where nothing can be run. The brief lists this under widths but leaves two buttons that dead-end. Pick one: at 390 show only "Import YAML" and a one-line note, or keep the three and accept the dead end on purpose and say so. Add a width row for the Clusters pane and the connected line at 390 (brief 7 says "wrap", no AC covers it). AC 11 is 1280 and 1440 only, so say that the full path is not a 390 path. | Honest scope. | 4B, 7, AC 13 |
| S4 | AC 4 contradicts itself. "No onboarded key before or after" cannot hold when the same check seeds the legacy key. Reword: the app writes no `onboarded` key, and a seeded legacy key changes nothing on screen. Test the guard both ways, as written. | Untestable as worded. | 8 AC 4 |
| S5 | AC 10 stops at "Run is enabled", but brief 6 promises focus lands on the editor's Run button after Enter. Add it to the AC or drop the promise. Also AC 10 should check "Back to" is not stopped by the pane's leave guard right after Add cluster and copy. Check the guard against the new button on the build run. | Spec line without a test. | 6, AC 10 |
| S6 | Step 2 hides a stop. With e-mail verification on, "Check your email" is the end of the session for a first-time user until they open their inbox. The brief marks it unchanged and measures first green run. Say that the path is measured from the first signed-in screen, and that the e-mail wait is out of scope (add to brief 9). Same for the invite path. | Honest measure. | 3 step 2, 9 |
| S7 | AC 3 says the header "New workflow" is the only element with the primary class. State the scope as "inside the Workflows page body and header", not the whole document, or a global header element will fail it. AC 12 should say the item is a link or menuitem with the docs URL and that the popup opens, not that it "opens a new tab" by prose. | Flaky as worded. | AC 3, AC 12 |
| S8 | AC 8 asserts nothing overlays the canvas centre using `elementFromPoint`. Before an example is picked the empty-canvas card sits at the centre by design. Say the check runs after the pick. | Order of steps. | AC 8 |
| S9 | Section 4G ("verify only") and 4H ("L8 adds nothing") depend on L1 and on the Logs button on a step existing. AC 11 needs it. Say L8 does not wait for L1 and AC 11 uses the log reader that is on main. | Dependency. | header, 4H, AC 11 |

### Answers to the four questions

| Question | Answer |
|---|---|
| Does the path work for a real first-time user? | Up to Run: yes. Through the connect wait: only at a public origin, and the wait itself is unproven (M2). A local trial hits the loopback notice, which the brief admits in 9. M3 is the unsaved-example trip. |
| Missing states, copy, focus, 390? | States: loaded signal (M1), Library states (S2), unsaved draft (M3). Copy: fine. Focus: Run after Back (S5). 390: dead end (S3). |
| Are the 15 checks testable? | 12 are as written. AC 4 (S4), AC 10 (M2, M3, S5) and AC 8 (S8) need edits. AC 3 and 12 need scope (S7). AC 11 is real only with the mock flip, so it needs the manual check in M2. |
| Scope? | In scope and right: deleting the tour, checklist and key. Out of scope and needed: polling (M2) belongs in L8, not in L5, because without it the connected line cannot exist. Everything else in brief 9 is correctly out. |

### Not covered

I did not run the app. Whether the Settings "Back to" link from #48 can carry the status line was not checked against a build. The docs site was not fetched.

## Build check of PR 50 (L8 first run)

Reviewer: the same independent reviewer. Build: jj workspace from head c1a6396a, Next dev server against the real Go API with auth, teams and RBAC on (in memory), so every account was a real sign-up. Walked as a first-time user at 1440x900, 1366x768 and 390x844, light and dark. No real cluster exists here and the origin is loopback, so the connect wait was driven by flipping the real `GET /api/connectors` answer to online in the browser (everything else was the real API). The PR's own specs were run under the e2e lock: `e2e/first-run.spec.ts`, `global-header`, `canvas-empty-card`, `target-size` (78 passed) and `e2e-authed/first-run.spec.ts` (11 passed). `e2e-verify/first-run-card.spec.ts` was not run. Screenshots are in `docs/design/redesign-2026-12/review-shots/pr50/`.

**Verdict: PASS.** All 17 checks hold. No must-fix. Seven should-fix items, none blocks the merge. The real-cluster wait and the real log reader were not seen live (see Not covered).

### The 17 checks

| # | Result | Evidence |
|---|---|---|
| 1 | Pass | Sign-in card has the sentence and "Read the docs" (`target=_blank`, `rel=noreferrer`) before the form, in both tabs. `docs/design/redesign-2026-12/review-shots/pr50/ac01-signin-1440-light.png`. The four sign-in shots were taken before I pinned the theme and all show the dark theme whatever their file names say; light sign-in is covered only by the PR's contrast spec. Reset and invite cards: authed spec passes. The "Check your email" card is in the verify spec, not run. |
| 2 | Pass | 390x844, light and dark: no horizontal scroll, link box x 20, y 106, 350x24. `docs/design/redesign-2026-12/review-shots/pr50/ac01-signin-390-dark.png` |
| 3 | Pass | New account: `/` ended on /workflows, h2 "Build your first workflow", three buttons in the order example, scratch, import. The only `.primary` on the page is the header "New workflow". `docs/design/redesign-2026-12/review-shots/pr50/ac03-empty-1440-light.png` |
| 4 | Pass | Five reloads on /workflows, plus `/` and the editor with an example: no `.modal.onboarding`, no `data-tour-target`, no "Get started", no onboarded key. With the legacy key seeded: still no tour, key not rewritten (the seeded value stays, untouched). A draft restored after a reload shows nothing over it. |
| 5 | Pass | List held 4 s: a `role=status` "Loading workflows…" and no empty state, then the empty state. For an account with a workflow, the empty state was never seen across 5 s. `docs/design/redesign-2026-12/review-shots/pr50/ac05-loading-1440-light.png` |
| 6 | Pass | First request answered 500: the unread notice ("Couldn't load your workflows. That's a loading error, not an account without any. Reload to try again."), no empty state, no status code. The failed-refetch-keeps-the-list half is the PR's spec (passes), not driven by me. `docs/design/redesign-2026-12/review-shots/pr50/ac06-failed-1440-light.png` |
| 7 | Pass | Account with one workflow: 0 of the three buttons; the list shows. `docs/design/redesign-2026-12/review-shots/pr50/ac07-oneworkflow-1440-light.png` |
| 8 | Pass | Library opens from the button; Esc closes it and focus is back on "Start from an example". After the pick the canvas shows 4 nodes, `elementFromPoint` at the centre is a node inside the pane, no tour. `docs/design/redesign-2026-12/review-shots/pr50/ac08-library-1440-light.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac08-after-pick-1440-light.png` |
| 9 | Pass (spec) | Loading, empty and failed Library states are in the PR's spec and pass. I saw the loaded Library only. |
| 10 | Pass | Run opens the run-parameters dialog, then goes to /settings/clusters: "Connect your cluster to run", the intent hint, the name field prefilled "my-cluster". Add cluster shows the loopback notice and "Run on this machine" (as at #48). `docs/design/redesign-2026-12/review-shots/pr50/ac10-clusters-1440-light.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac10-added-1440-light.png` |
| 11 | Pass | With the intent held, the cluster list was re-fetched every 5 s (2.5, 7.5 s). After the flip, "Cluster connected." appeared on the next fetch (0.5 s), as `role=status`, and focus was on "Back to Test a repo and deploy it if it passes". Enter returned to `/`, Run enabled and focused. After online: 0 more fetches in 12 s. Without the intent (direct visit with an online cluster): no status. `docs/design/redesign-2026-12/review-shots/pr50/ac11-connected-1440-light.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac11-nointent-1440-light.png` |
| 12 | Pass | Sign up, empty Workflows, example, Run, Add cluster, Copy these commands, flip, Back: `/`, same 4 names (checkout, Build image, Run tests, Deploy to cluster), Run enabled, no browser dialog or guard. Reload: draft still there, nothing over it. `docs/design/redesign-2026-12/review-shots/pr50/ac12-back-unsaved-1440-light.png`. See S3: the example is saved the moment it is picked. |
| 13 | Pass (mocked) | PR spec "a first run that has finished opens its step logs" passes at 1280x720 and 1440x900. No real run was possible here. |
| 14 | Pass | Avatar menu has one "Help" link to https://docs.dagweave.com/ with `target=_blank`; it opened a popup and no overlay in this tab. docs.dagweave.com answers 200 (content not read). `docs/design/redesign-2026-12/review-shots/pr50/ac14-avatar-1440-light.png` |
| 15 | Pass | 1366, 1440, 390, both themes: no horizontal scroll; the empty-state buttons are 32px high (44px at 390). At 390 the empty state is "Building needs a bigger screen. You can import YAML here." and "Import YAML" only. The connected line at 390 (viewport resized after Run, since the chip is absent at 390): wraps, "Back to ..." is 311x44 inside the viewport. Only sub-24px items found are the editor's hidden inspector checkboxes (16px) behind Settings and two inline text links, which pre-date L8. `docs/design/redesign-2026-12/review-shots/pr50/ac15-empty-390-dark.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac15-connected-390-dark.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac15-empty-1366-dark.png` |
| 16 | Pass | Tab order after the header: example, scratch, import. Enter on scratch is covered by the spec (passes). |
| 17 | Pass (spec) | The PR's 4.5:1 contrast checks on sign-in and empty Workflows in light and dark pass. I did not run an axe sweep of my own. |

### First-time path, walked

Sign up, land on /workflows with the empty state, pick an example, the graph is on the canvas, press Run, the parameters dialog, the Clusters pane, Add cluster, connected line, Back, the same graph, Run enabled. No tour, checklist or pill appeared at any step, at any width or theme, and a reload brought nothing back.

### Should fix, not blocking

| # | Finding | Evidence | Brief |
|---|---|---|---|
| S1 | The hint "Add a cluster below, run the helm command it gives you, then press Run." stays beside "Cluster connected." once a cluster is online. It tells the user to do what they have done. Hide it when the line shows. | `docs/design/redesign-2026-12/review-shots/pr50/ac11-connected-1440-light.png` | 4F |
| S2 | At 1440 and below the three buttons wrap: example and scratch on one row, "Import YAML" alone on a second (1440 shot, 1366 shot). Brief section 7 says one row at 1280 and 1440. Widen the block or change the brief. | `docs/design/redesign-2026-12/review-shots/pr50/ac03-empty-1440-light.png` | 7 |
| S3 | An example is saved as a real workflow the moment it is picked (the header says "Saved", the list shows it as "Template"). So the "unsaved example" of AC 12 and the "Back to Workflows" wording are the saved path in practice. Say so in the brief. A user who clicks several examples to look gets several saved workflows. | `docs/design/redesign-2026-12/review-shots/pr50/ac12-back-unsaved-1440-light.png` | 3 step 5, AC 12 |
| S4 | The first Run opens the run-parameters form headed "Runs on Choose a cluster" before the user learns they have no cluster. The sentence is accurate and the next press explains it, but the order is odd for a first run. L7 owns the dialog. | screen after Run | 4C |
| S5 | Below 1440 the header cluster chip is a bare grey dot (32px, no text; its aria-label says "Connect a cluster"). At 1366x768 and 1280x720 a first-time user sees no words for the one entry the brief adds to the header. Probably the existing responsive collapse; it is only now load-bearing. | `docs/design/redesign-2026-12/review-shots/pr50/chip-1366.png`, `docs/design/redesign-2026-12/review-shots/pr50/ac15-empty-1366-dark.png` | 4C |
| S6 | With a cluster that is still "pending" (added, not connected) the chip says "Choose a cluster" and not "Connect a cluster". That is a state the user is in during step 7. | header at 1440 after Add cluster | 4C |
| S7 | At 390 the cluster chip is not in the header, so a phone user has no route to the Clusters pane from the editor notice, and the empty page's "New workflow" still leads to "The editor needs a bigger screen." The brief accepts the dead end; the page shows a primary button that goes there. | `docs/design/redesign-2026-12/review-shots/pr50/ac15-empty-390-dark.png` | 7 |

### Not covered

No real cluster connected, so the real wait (brief manual check) is not seen; the poll, status line, focus and return were driven against the real API with only the online flag flipped in the browser. No real run, so the log reader was seen only in the PR's mocked spec. The helm Copy command path (public origin) was not driven (loopback). Library loading, empty and failed states, the failed-refetch half of AC 6, and the Check-your-email card were taken from the PR's specs, which pass. The Next dev overlay "1 Issue" badge appears in the screenshots; it is the dev server, not the app.
