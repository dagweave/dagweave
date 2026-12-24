# Independent UX review: shell lanes

Reviewer: independent, did not write the spec. Scope: L4 (global header), L5 (Settings page), L6 (Workflows home, edited-by, History), L7 (editor header and inspector, dialog error rule), L8 (first run and empty states), L9 (Triggers page). The run lanes are in review-run-lanes.md and are not repeated here.

Method: the three prototypes (workflow-editor.html, runs-list.html, run-page.html) opened in headless Chromium 159 with Playwright at 1280x720, 1366x768, 1440x900, 1920x1080 and 390x844; a keyboard-only tab walk of each; DOM probes (focusability, accessible names, element geometry, horizontal overflow); a long-name test (an 80-character workflow name, a 97-character Git chip, a 36-character cluster name, a three-digit failed count) at three sizes; and a replay of Dana's, Marco's and Priya's tasks against the spec and the v0.1.6 before/ screenshots and the testers' own shots. The three reports were read in full. Probe scripts and screenshots are not committed.

Only L4 (the global header) and part of L7 (the editor header, the Step tab of the inspector) have a prototype. L5, L6, L8 and L9 have none, and the Workflow tab of the inspector, the unlinked Git chip, every popover and menu in the header, every empty, loading, error and permission state are not drawn. Those lanes are judged from the spec text against before/ and the testers' shots.

## Verdicts

| Lane | Verdict |
|---|---|
| L4 global header | Change these things (H1 to H14). The three tabs are right. The prototype contradicts the spec in four places, the menus that replace the hamburger and the gear are not drawn, and L4 cannot ship alone as sectioned (H1). |
| L5 Settings page | Rethink, then prototype before building (S1 to S14). The spec names fewer panes than v0.1.6 has, silently drops four features, has no role model, and two of its premises (the Share 404, the default-on alert) are unproven. |
| L6 Workflows home, edited-by, History | Change these things, and prototype (W1 to W11). The page is right. The data behind "Edited by" and "History" may not exist, the workflow menu that was to hold History is retired and not replaced, and folders, labels and sort vanish. |
| L7 editor header, inspector, dialog error rule | Change these things (E1 to E14). The header is good at 1280. The editor loses every workflow-level action it had, the Run button's meaning for a cron workflow is undefined, and the dialog rule has no root cause for its own motivating case. |
| L8 first run and empty states | Rethink the scope, prototype before building (F1 to F8). It is one sentence and one empty state; first run has at least seven distinct states, and the persistent "Get started" pill is dropped without a word. |
| L9 Triggers page | Change these things, and prototype (T1 to T9). Moving the table to a page is right. Four of the six row actions have no new home, and the three scheduling surfaces are still three. |

Lanes that need a prototype before they are built: L5, L6, L8, L9, and the missing states of L4 and L7 (list at the end).

## What holds

- At all four desktop sizes the three prototypes have no page scroll and no horizontal overflow. The global header is 44px and the three tabs are 90, 81 and 76px wide, so nothing is clipped at 1280.
- With an 80-character workflow name, a 97-character Git chip, a 36-character cluster name and a "128" badge the 1280 editor header does not overflow: the name and chip wrap, the actions stay on the right (see H9 for what it costs).
- The page header carries a breadcrumb and one primary; Runs no longer shows "Untitled workflow" and a workflow name box (D12, M08, A06 are fixed as far as the prototype goes). The inspector opens on the selected step with "Last run of this step" in it (A04 for the Step tab).
- Native focus rings on every control; aria-current on the active tab; a main landmark.

## Ledger rows claimed by L4 to L9: fixed, or not

"Shown" means a reviewer can see it in the prototype. "Spec only" means the text says it and nothing can be seen. "Not fixed" means the prototype or the text contradicts the claim.

| Rows | Status |
|---|---|
| D10 (Runs stays first-level), D12, M08 (no editor controls on Runs), A06 (header split) | Shown |
| D07 (crowded top bar) | Shown for the bar. The right-panel half ("opens on jargon") is Spec only: the Workflow tab is not drawn |
| A04 (inspector opens on Step) | Shown for a selected step. What opens when nothing is selected is Spec only |
| D16 (two entries to run history) | Spec only. No row menu exists in any prototype |
| D09 (Help and tour in the avatar menu) | **Not fixed.** The avatar is a non-focusable span with no menu, there is no "?" and no Help item. Theme and Settings are still two icon buttons in the prototype header, which is the gear the spec says is retired |
| A07, A08 (gear retired, hamburger retired) | **Not fixed as sectioned.** See H1: the lane that retires them ships before the lanes that replace them |
| D06, D14, D17, D18, P02 (L6) | Spec only. No Workflows page is drawn. D14 (pin) appears only in the ledger; the spec text never mentions pinning. P02 (Library search) has no owner: LibraryModal.tsx is not in L6's file list |
| D20 (audit When column, filter by object) | Spec only. Depends on whether the data exists (W3) |
| D21 (no raw status text) | **Not fixed by its own fix.** The proposed copy for the Share 404 is probably false for Dana (E8) |
| D19 (Info tab gone), D28 (header on one line), A05 (name loads), A15 (fit on open) | D19 and D28 Shown at 1280; A05 Not fixed: the prototype name is a non-editable `<b>` and nothing says how a workflow is renamed (E2); A15 Spec only |
| P03 (workflow id in URL), P04 (cluster placeholder), P08 (Test disabled with reason) | Spec only. No Run popover, no no-cluster state |
| P05, P06, P07 (connect page) | Spec only. No page; the spec states the outcome, not the states (S6 to S8) |
| D22 to D27 (Settings details) | Spec only. D26 has an unaddressed dependency (S10); D27 (sample alert and rate) has no data source named |
| P15, P16 (full-width multi-line fields) | Spec only. The prototype inspector inputs are single-line `<input>`s |
| P18, P22, P23 (dead-end dialogs, footer buttons) | Spec only |
| P19 (tab contrast) | Spec only (the Import dialog stays a modal, so the fix applies) |
| D05, D08, A12, P01 (L8) | Spec only. D05 promises "a link to a read-only demo": no hosted demo exists or is planned (F2). D08, P01 name the fix ("stored per user") without the cause (F3) |
| A11, P24, P26 (L9) | Spec only. P24's fix, "Output kind gets a one-line explanation", already shipped in v0.1.6 and did not work (T4) |
| D11 (empty Runs offers Connect) | Not an L4 to L9 row, but the empty state is L8's: see F5 |

L4 to L9 claim 54 row-lane pairs (a row can sit in more than one lane). Only the rows marked Shown above can be seen in a prototype; the rest are text, and the rows marked Not fixed are contradicted by the prototype or by the spec's own text.

## Replay of the testers' tasks

**Dana (1280x720).**
1. First screen: no sign-in prototype. The sentence is promised; its place on a 390px card and for an invited user is not.
2. How are things: she signs in and lands on Workflows (spec), not on Runs. The "Failed in the last 24h" strip is L2 data on an L6 page; not drawn. Her actual question, "did the important workflows succeed this week", is answered by Runs, not by this strip, and "important" has no model (W5).
3. Who changed it: the list gets an "Edited by" column. She then wants the time of the change: the History view is "the audit log filtered to one workflow", and she reached the audit log only as an owner. A team editor or viewer gets what? (W3, W4.)
4. Share: Share is not on any screen of the prototype. In the spec it lives in a row menu on the Workflows page. Opening a workflow and sharing it: no way (E1).
5. Alerts: avatar, Settings, Notifications is 3 clicks, not the 2 in the spec's table, if the avatar menu opens (H3 not drawn), and the first pane shown is undefined (S3).
She would still be unable to find: which workflows are "important" (no pin model), whether Failed counts retries (D29, L2), a demo.

**Marco (1440x900).** His tasks are in the run lanes. On this lane's side: from a run page he wants all runs of the same workflow; the run-page breadcrumb "ci-example" goes to the editor, not to Runs filtered by workflow (already R38). From the Workflows page he cannot open "runs of this workflow" because the row menu is not drawn and D16 says both entries link to /runs?workflow=. The failed badge on Runs: he sees "6" and clicks; the Failed filter opens only if the badge is a link, and in the prototype it is plain text inside the Runs link (H4).

**Priya (1366x768).**
1. First workflow, no cluster: Run, "Connect a cluster", copy a command, Run again. Four clicks, but the fourth click cannot work until a real cluster has connected; the spec counts a copy as an action and ignores the wait. The Connect page has no waiting, success or failed-to-connect state (S7).
2. Git: the chip for an unlinked workflow is not drawn (run-lane review already says so).
3. Cron trigger: Triggers is now a tab (good). She would still meet three ways to schedule: Output kind CronWorkflow and its "Deploy schedule" button, a Trigger node on the canvas, and the Triggers page (T4).
4. At 1366x768 her header and page header are 44 + 48 = 92px of chrome, not 44 + 44; with a 76px page header for a long name it is 120px (H9).

## Findings by lane

Severity: B blocks a tester's job or loses a user capability with no stated home, P is painful or wrong, A is smaller. IDs are new and separate from the ledger.

### L4 global header

**H1 (B). L4 cannot ship alone, and section 9 contradicts itself.** L4 depends on L1 and L2 only. It retires the hamburger menu (Workflows, New, Import, WorkflowTemplates, Library, Publish as WorkflowTemplate, Runs for this workflow) and the gear (Workflow settings, Clusters, Triggers, Analysis, Resources, Git integration, Team settings, Security, API tokens, Audit log, How Dagweave works, Documentation). Their replacements are Workflows (L6, depends on L4), Triggers (L9, depends on L4), Settings (L5, depends on L4) and the avatar menu. Section 9 also says "old modal entry points stay until the lane that replaces them lands". Both cannot be true. Required: L4 ships the header with three tabs and the avatar menu, and each tab opens the existing modal until its lane lands (Workflows opens WorkflowsModal, Triggers opens TriggersModal, Settings items open the existing modals). Only then is the hamburger and gear removed, in the lane that replaces the last of their items. Write the interim mapping as a table in section 9: v0.1.6 entry, interim home, final home.

**H2 (B). Nothing a user can do from the retired menus is mapped, and several have no home.** Checked every item of both menus and the Run dropdown against the spec:
- New, Import, WorkflowTemplates, Library, Publish as WorkflowTemplate: New workflow menu (named), but "WorkflowTemplates" is listed as "Settings, Templates" in section 4 and as "New workflow's menu" in section 5. Pick one; templates are content, not settings.
- Close workflow: replaced by the breadcrumb. Fine.
- Runs for this workflow: replaced by the editor's "Last run" link and the workflow filter. Fine once the link target is the filter (R38).
- Workflow settings (gear): the Workflow tab of the inspector. Fine.
- Analysis: section 4 says "merged into Runs, By workflow". v0.1.6 Analysis has Templates p95 vs the previous window, Slowest steps, Flaky steps, Failures by error and Runs by steps. The By workflow table has success %, p50, p95 and a trend. Slowest steps, Flaky steps and Failures by error go nowhere. Required: name them as a Runs view ("Insights") or say they are dropped, and why.
- Resources: moved under Settings, Clusters, "Live objects". Resources is browsed by an editor looking at a deployed object; it now needs admin to find. See S2.
- Get YAML and Push to Git (Run dropdown): YAML button and the Git chip. Copy and Download of the YAML (the v0.1.6 YAML tab has both) are not mentioned on the YAML button or drawer.
- Search fields (inspector), the inspector expand arrow, "Saved" as a button, the "Workflow loaded" toast with a close (Dana 12-loaded): no mention. Add or drop each, by name.
- Sign out and the signed-in email: in the avatar menu per the spec. Not in the prototype.
- The theme switch (light, dark, system) moves to the avatar menu. The prototype still has a Theme icon button, so a reader cannot see the cost.

**H3 (B). The avatar menu is the only way to Settings, Help, Documentation, Theme and Sign out, and it does not exist in the prototype.** The avatar is a `<span>` with tabindex -1: a keyboard user cannot reach it. The prototype keeps Theme and Settings as icon buttons, which contradicts the spec ("The hamburger Workflow menu and the mixed settings gear are retired"; theme moves out of the header). There is no "?" even though the spec's header drawing has one. Required: draw the menu closed and open at 1280 and 390, as a button with aria-haspopup="menu", aria-expanded, arrow-key navigation, Esc to close and focus back to the button; remove Theme and Settings from the prototype header. The avatar is 26px wide and carries two letters where the gear at least looked like a menu, so Settings, Help and Sign out become harder to find, not easier. Give it an accessible name that includes the user ("Account, dana@example.test").

**H4 (P). The failed count on Runs.** Spec: the count "stays, and is a link to the failed filter". The prototype renders it as text inside the Runs link, and a link nested in a link is invalid HTML. Required: either two siblings ("Runs", "6 failed") or the tab goes to /runs?status=failed when the count is above zero, and say so. Define the count, which the ledger asked for in D29 and the spec never answers: failed in what window (the Runs default is 7d, the prototype's 6 equals the 7d count, so a failure from six days ago stays red until it ages out), does a retried and later-successful run clear it, is it per user or per team, is it capped ("99+"), and does the accessible name say "6 failed runs" (it reads "Runs 6"). A permanently red badge is read as decoration within a week. Recommend: failed in the last 24h, not yet resolved by a later success of the same workflow, with a seen state.

**H5 (P). The cluster chip has no states and its job is unclear.** The spec gives one: active cluster plus health, a popover to switch, a "Manage clusters" link. Undrawn and unspecified: no cluster (P04 asks "No cluster selected" with Connect; here the chip would be absent or say what?), exactly one cluster (a switcher with one choice), many, offline (red dot: what does the popover say, and can the user still start a run), the user's own machine (v0.1.6 has "Your machines", Dagweave Local, visible only to its owner), loading and error. With a 36-character name the chip is 256px wide; the spec's "drops its name to a dot at 1280 to 1439" is not implemented (the prototype shows the name at 1280). Required: what does "active cluster" mean? In v0.1.6 the Run dialog says "Runs on <cluster>": is the header chip the same setting, a per-user default, or a team default? If it is global, Run from the Workflows list and a trigger's target must say which cluster they use.

**H6 (P). No team in the header.** v0.1.6 Team settings has a team list with the active team marked, "Create a team" and a rename. Everything the header shows (Runs count, clusters, triggers, workflows) is scoped by that team, and a user in two teams has no way to see or change which. Required: the active team name in the avatar menu (or next to the logo) with a switcher; Settings, Team holds create and rename.

**H7 (P). The breakpoint rules are not what the prototype does.** The spec says 44px global plus 44px page header; measured: 44 + 48 = 92px at all four sizes. Spec: the cluster chip drops its name under 1440; measured: it does not. Spec: page header is one line; with a long workflow name or a long Git chip it is 76px (above) and takes 28px from the canvas. Decide: ellipsis with a tooltip on the name and chip (the spec's own rule for tables), and cap the chip.

**H8 (A). Under 1280.** "Supported, not designed for" is not a state. At 390 every prototype page scrolls horizontally: Triggers is clipped at 394px and the cluster chip, avatar (and so Settings, Help, Sign out) are 40 to 380px off the right edge. The default-on failure alert (D26) sends people to /runs/:id from a phone; the spec leaves phones on StartRun only. Required: either state that /runs/:id is excluded and say what the link does on a phone, or give the header a one-row narrow form (logo, a "Menu" button holding tabs, cluster and account).

**H9 (A). Keyboard.** The tab walk of the editor has 32 stops. Order is logo, three tabs, chip, theme, settings, then the page. The open Git popover sits in the tab order ahead of the canvas, the canvas nodes are not focusable at all (so a step cannot be selected without a mouse, and the whole "inspector opens on the selected step" rests on that), and inspector tabs are `<a href="#">` rather than a tablist. There is no skip link, so every page costs 7 tab stops before content. Required: skip-to-content link, a role="tablist" inspector, a keyboard model for the canvas (arrows between nodes, Enter to select, Delete with confirm), the popover closed by default.

**H10 (A). Headings and titles.** The editor page has no h1 (the runs list has one); document.title is "ci-example" with no product or page suffix. Every page: h1 is the page header's title, title is "Page, dagweave".

**H11 (A). Permission denied.** For a Viewer (v0.1.6 role: "Can't change or run anything"): Settings is in the menu (some panes); Triggers is a tab (a read-only table); Run is in the editor header. The spec has no rule for a disabled primary. Required: each primary is disabled with a tooltip naming the role needed, never hidden, except where a page has nothing at all for the role (see S4).

**H12 (A). Auth off.** On a local instance (the before/17 capture, "Team settings, 404 Not Found") there is no user. The avatar, Sign out, People, Notifications and a Teams list have no meaning. Required: draw the header with no account (a "Settings" and "Help" menu with no name) and say which panes exist.

**H13 (A). Loading.** On first paint the badge, the cluster chip and the avatar have no data. Required: they render empty (not "0", not a spinner) until loaded, and the failed count is never shown as 0 while loading.

**H14 (A).** With a three-digit count (128, tested) the badge widens and shifts the tabs to its right; cap it at "99+".

### L5 Settings page

**S1 (B). The pane list in the spec is not the v0.1.6 list, and the two lists in the spec disagree.** Section 4 names ten modals (Team, Security, API tokens, Audit, Admin, Setup, Git integration, Connectors, ClusterRank, Resources). Section 8 names eight panes (Team, People, Notifications, Clusters, Git, Security, API tokens, Audit log). v0.1.6 Team settings has People, Groups, Sign-in, Notifications and Organisation, plus a team list, Create a team and Rename. Groups (used by Share), Sign-in (the team's sign-in settings; its content was not captured by any tester), Organisation, the team list, Admin, Setup, Connectors ("Data sources" in the Connect dialog) and the "Your machines" section of the Connect dialog are not given a place. Required: a table, pane by pane, v0.1.6 modal and sub-pane to new pane, with every one named. Anything dropped is stated with a reason.

**S2 (B). There is no role model for panes.** Roles in v0.1.6: Owner, Admin, Editor, Viewer. The spec says nothing about who sees which pane, and in auth-off mode the page answered "404 Not Found". A team member who is not an admin and opens /settings/security: the spec does not say what they see. Required: a matrix of pane by role (Owner, Admin, Editor, Viewer, no-auth), with three outcomes per cell: full, read-only, hidden. Hidden panes do not appear in the left list; a deep link to one shows a "You need the Admin role for this. Ask an admin." page with a link to People, never a 404. "Live objects" (the Resources page) is for editors checking a deployed object, so it should not need Admin.

**S3 (P). The landing pane.** "/settings" opens on which pane? Dana asked for Notifications and found it one level inside Team settings. The spec's table says avatar, Settings, "Notifications is in the left list". Specify the default pane and that the left list shows the user's own role.

**S4 (P). Pages with Save buttons.** The modals have one Save per pane (Notifications has one). A page with a left list adds a new failure: switching panes with unsaved changes. Required: dirty state shown on the pane, a "Leave without saving?" prompt, or autosave with a saved state; and Save is disabled with the reason when nothing changed.

**S5 (P). Dialog-to-page loses the "back to what I was doing".** Modals returned to the editor on Close. A page takes the user off the workflow they were editing. Required: Settings keeps a "Back to <workflow>" link (the previous route), and the browser Back works across panes.

**S6 (B). The guided Connect page has no states.** P05 to P07 are blockers. The spec states the outcome. Needed in the prototype: (1) public URL not configured (typical first run; the command would carry nothing, or a loopback address): what does the page say, and who can fix it, since "refuses a loopback address" with no alternative is a dead end for a developer on localhost; (2) command copied, waiting; (3) connected; (4) not connected after N minutes, with the three likely reasons; (5) a non-admin viewer: sees "Ask an admin to connect a cluster" instead of a command (otherwise a viewer copies a command and fails); (6) the token: "can be re-created" needs a confirm that says the old one stops working; (7) "run on this machine": Dagweave Local's exact sequence, including the login that failed for Priya. Replay of Priya: her fix was "connect TOKEN then listen"; the spec says it will be shown; it must be verified against the real CLI before the page is built.

**S7 (P). "Four clicks" is optimistic.** Run, Connect a cluster, copy, Run again. The second Run does nothing until the cluster is online, and the page must not make the user press Run again to find out. Required: the Connect page watches for the connection and returns the user to the workflow with Run enabled.

**S8 (P). Invite link (D22).** "Build invite links from the configured public URL" has the same missing-config state as S6; reuse the same "public URL not set" state and say where it is set.

**S9 (P). Share and People (D23).** Dana's complaint was two unlinked places. Section 4 does not say what Share looks like after Groups moves. Required: Share's dialog links to Settings, People and Groups (opens in the same tab and returns), and People shows per-workflow shares.

**S10 (P). Default-on run-failure alert (D26) delivers to nowhere.** Dana's instance said "Email isn't set up on this server". A default-on alert with no delivery channel is silent, and it moves a quiet default to a visible promise. Required: the Notifications pane shows delivery status ("Email: not set up on this server. Slack: none."), a default-on applies to new teams only (say that; existing teams are unchanged, or migrate with a notice), and the preview line of D27 is a rendered sample with the team's channel. Say how often: one per failed run, grouped, or once per workflow per hour. A flaky workflow with a five-minute schedule gives 288 alerts a day.

**S11 (P). Audit pane (D20).** "Fixed width When column" is the fix for one clipped column at 1280. The page layout must also be checked for Actor, Object and the "With reads" default, which fills the list with read events on a busy server. Required: default filter "changes only", full timestamp in the cell, relative in the tooltip, a time-zone line (already there in v0.1.6: keep).

**S12 (A). Git integration "Not configured" (P23).** State what is missing (GitHub App ID, key, webhook secret), who sets it (the instance operator, not a team admin) and a link to the doc. Draw the page for a team admin who cannot change server config.

**S13 (A). Very long names.** Team names, cluster names, token names, group names and emails in a 200px left list and in table cells. The Settings left list needs a clamp and a title attribute; the pane header must wrap. Test with a 60-character team name and a 120-character email.

**S14 (A). Settings is a page with three kinds of content**: a form (Notifications), a table with row actions (People, Tokens, Audit) and a wizard (Connect). One layout does not fit all three. The prototype should show one of each at 1280.

### L6 Workflows home, edited-by, History

**W1 (B). No page is drawn, and the spec asks for the most-used screen.** After L6 this is where everyone lands. Draw: the list with 1, 10 and 500 workflows; search with no result; the failed-lately strip with 0, 1, 5 and 40 failures; loading; a load error; a viewer.

**W2 (B). Capabilities that exist in v0.1.6 vanish without a mention.** The v0.1.6 list has folders (a left list, "Move to folder"), labels ("Add label"), a sort control (Name A to Z), an "Open now" tag, the kind (Workflow, Cron workflow), step count, the short id and a Git tag. The spec's page lists recent first, search, a failed strip and New workflow. Folders, labels, sort and "Move to folder" are not mentioned in the spec. Required: keep them, or drop them with a stated reason. If kept, say how they sit next to "recent first".

**W3 (B). "Edited by" and "History" may be built on data that does not exist.** Dana found the answer only in the audit log, and saw only "workflow.create"; she did not see an edit. The spec says History is "the audit log filtered to one workflow, one line per edit". Questions the lane must answer before it is estimated: does an edit write an audit event at all, or does an autosave overwrite silently; if it does, one line per save would be a line every few seconds, so what is one edit (a session, a Save, a push); is the audit log on in every install (it is a feature flag in Dana's build), and what does "Edited by" show when it is off (a column of dashes reads as "nobody"); what does it show for a workflow edited by a Git push (the committer, "Git" with the commit)? Required: a data note in the spec with the answers, and a backend task in the L6 file list (the list shows only web files).

**W4 (B). History is retired with its menu, and it has a permission problem.** The spec says "History in the workflow menu". The workflow menu (hamburger) is retired by L4 and the only menu left is the row menu on the Workflows page, so from an open editor there is nowhere to click History. Separately, audit events in v0.1.6 sit in an admin pane. A team Editor or Viewer who can read a workflow must be able to read who edited it without being able to read auth.login events. Required: History is a per-workflow view with its own permission (anyone who can read the workflow), the editor header has a "..." menu (see E1) with History, and it shows a full timestamp and the actor, not the object's raw id.

**W5 (P). Pin (D14) is a ledger row with no design.** Per user or per team? A team lead pinning for the team ("important workflows") needs a team pin; a personal pin is a favourite. Who may pin; is there a limit; is the pinned set shown first in the Runs workflow filter (spec of the ledger: yes). It needs an API and a stored field. Not in the L6 files. Required: choose, name the API, or drop the row.

**W6 (P). Landing redirect.** "/ redirects to /workflows after sign-in". A user with a deep link (a run link from an alert) must land on it after sign-in, and a user returning to the last workflow they edited lost that shortcut. Required: return-to after sign-in is stated; "/" for a signed-in user with no history goes to Workflows.

**W7 (P). Row actions.** Row menu: rename, duplicate, share, delete, plus (from v0.1.6) move to folder, add label, runs, open. Delete needs a confirm that names the workflow and says what happens to its triggers and run history (v0.1.6 has no mention). The menu must be reachable by keyboard (the "..." button is a tab stop, with a name like "Actions for ci-example").

**W8 (P). Recent first versus A to Z.** 500 workflows: recent first is useful for 10, and a search box that matches only names is not enough. Required: sort control kept, pagination or windowing stated with a limit, search that matches name, label and folder, and (P02) tags and descriptions. The ledger row P02 is about the Library modal, which this lane does not touch.

**W9 (P). The failed-lately strip duplicates the Runs page** and takes the top of the first screen for everyone, including a viewer who just wants the list. Required: show only when there are failures, collapse to one line with a count, link to Runs failed, and never push the list below the fold at 1280x720 (give the strip at most 120px).

**W10 (A). Very long names.** v0.1.6 wraps nothing in the list; the spec says the identifying column never truncates first. A workflow named "Nightly database backup to object storage for the analytics warehouse (eu-west-1 primary)" needs a wrap or two-line rule, and the Edited by column a clamp (an email is 40 characters).

**W11 (A). Empty and permission states.** No workflows; none match; the user cannot create workflows (Viewer: "New workflow" disabled with the reason); the list failed to load (retry, no status text).

### L7 editor header, inspector, dialog error rule

**E1 (B). The editor loses every workflow-level action.** From the hamburger and the row menu: Rename, Duplicate, Share, Delete, Move to folder, Add label, Publish as WorkflowTemplate, Import, History. The prototype editor header has a breadcrumb, a state, a chip, a link, YAML, Test and Run, and no menu. After L4 and L6 these actions exist only in a row on the Workflows page, so to share the workflow you are editing you leave it. Required: a "..." (workflow actions) menu in the editor page header, listing each of those, with the same permission rules as the list.

**E2 (B). The name.** Spec: "a plain editable title". The prototype is bold text, not an input. Rename: how, where, with which validation (duplicate name, 200 characters, empty), and does the URL slug change. Required: draw the editing state, including an error.

**E3 (B). The Run button has more than one meaning.** In v0.1.6 the primary button changes with Output kind: "Run" for Workflow and WorkflowTemplate, "Deploy schedule" for CronWorkflow (Dana, 17-gear). The spec says one Run. For a cron workflow the primary action is deploy; "run once" is a different action. Required: say what the primary is for each output kind, what the dropdown arrow holds (v0.1.6: Get YAML, Push to Git), and what happens to a cron workflow's "Deploy schedule" state ("Schedule state: Active, fires on schedule" lives in the Workflow tab today).

**E4 (P). Run popover is not drawn.** Where does "Runs on" go? (P04 says: a state with a Connect action.) Parameters inline, with 20 parameters and a 4,000-character value (P15), a required parameter missing, an invalid value, no cluster, an offline cluster, a Viewer. This is the most used popover in the product.

**E5 (P). Saved state.** Text "Saved, Saving, Unsaved changes". Missing: save failed (offline, conflict, permission), what "Unsaved" means if there is autosave, and the interaction with Git-owned files (run-lane review R34, still open here: the chip says edits "are not saved" while the state says "Saved").

**E6 (P). The inspector's Workflow tab is not drawn** and carries D07, A04 and the "Advanced" claim. Outputs in D07 ("Output kind, Parameters jargon") are moved by renaming a section. Draw it, with Parameters first, 0 parameters, and 20; and with CronWorkflow selected (Schedule, Timezone, Concurrency policy, Starting deadline, Keep successful runs, Keep failed runs, Schedule state: eight fields that the spec puts under Advanced and that a cron user needs first).

**E7 (P). Inputs.** P15 and P16 ask for full-width multi-line fields. The prototype keeps single-line inputs of 268px. Draw the command and args editor (an array of args, a shell script, a long value) at 1280 with the inspector at 294px: 294px cannot show a 120-character command. Say whether the inspector can be widened (v0.1.6 has an expand arrow) and keep it.

**E8 (B). The dialog error rule is built on an unproven cause.** Motivating case: Dana (owner of her team) saw "404 Not Found" in Share. The proposed text is "Sharing needs teams. Ask an admin to turn them on." Dana had a team, and was its owner. Either the route is missing (a bug to fix, not to word), or the groups list failed, or the feature really is off for her tier. Required: find the cause first (call the endpoint with auth on and a team), then write the text for that cause. Generally the rule needs three outcomes per failing call, each with its own copy: feature unavailable on this server (hide, or one line with who can change it), you lack permission (403: the role needed), and something failed (retry, with a details line holding the status and request id for support, collapsed). "Never a status line" must not remove the id support needs.

**E9 (P). "Sweep every modal's error state" is not a lane task.** Section 9 lists no file other than ShareModal.tsx. Section 4 names 24 modals. Required: list them in the lane; add an e2e that mocks 403, 404, 500 and a network failure for each dialog's first request and asserts that the visible text contains no three-digit status, "Not Found", "Forbidden" or "Internal Server Error" (a pattern, not exact prose), and that the dialog has a way out. Put it in make e2e.

**E10 (P). Keyboard and canvas** (see H9): canvas nodes unreachable; the inspector tabs are links.

**E11 (P). Dialogs that exceed the viewport (P05, P22).** "Dialogs never exceed the viewport" needs a rule and a test: pinned header and footer, body scrolls, checked at 1280x720 and at 768 high for the Connect, Push to Git and Share dialogs. The spec's own section 7 rule "Anything with a scroll bar is a page or a drawer" conflicts with a scrolling dialog body; pick one.

**E12 (P). "Last run" link.** The prototype links to the runs list (R38); the spec to the run. For a running workflow, never run, or last run succeeded, the text is not defined. Spec table: Running, "Last run succeeded 3h ago", "No runs yet".

**E13 (A). Workflow id in the URL (P03).** Say when: on create, on Save. A new unsaved workflow has no id; the breadcrumb for it ("New workflow") and Close behaviour on unsaved work need a stated rule (v0.1.6 had Close workflow; a breadcrumb link is one click from losing work).

**E14 (A). The YAML button.** The v0.1.6 YAML tab is read-only with Copy and Download; the spec makes it a drawer. Say that it stays read-only, and keep Copy and Download.

### L8 first run and empty states

**F1 (B). The lane has one empty state and the journey has seven.** First open with auth off; first account on a new server (needs a team name); an invited member joining; signed in with no cluster; a cluster with no workflows; workflows with no runs; filters with no matches. The spec gives a sentence for sign-in and "an empty state with three starting points" for Workflows. Required: a table of those seven states with the screen, the one action, and who sees it (a Viewer cannot "Connect a cluster": the button reads "Ask an admin").

**F2 (P). D05 promises "a link to a read-only demo".** None exists; L0's make demo is local. Promise the docs link only, or add a hosted demo as a separate task with an owner.

**F3 (P). The cause of the returning tour is unknown.** Dana: it came back on reload and over a saved workflow. The fix, "stored per user", assumes the cause is missing persistence. A per-user flag needs a server field (per browser would be localStorage, which is what failed to hold in two testers' browsers, or was never written). Required: find the cause, then state where the flag lives. Also "no spotlight on absent elements" (P01) is a defect of the old tour; with the tour removed, state that no coachmark remains.

**F4 (B). "Get started 2/4" is dropped silently.** The pill is on every Dana and Priya screenshot from the editor. It is a four-step progress pill; the spec never mentions it. Remove it deliberately or keep it as the checklist (connect a cluster, create a workflow, run it, read a log), which is exactly the Dana and Priya journey.

**F5 (P). Help and tour.** The OnboardingModal is removed and the avatar has "Help and tour". For a user who has workflows, the empty state never shows, so "tour" opens what? Required: define the destination (a Help page, or the empty-state content reachable by link).

**F6 (P). Empty Runs (D11) and empty Triggers.** Both need a "Connect a cluster" or "Ask an admin" variant and, for Runs, "make demo" is a developer path and must not appear in the product UI. Draw the first-run Runs page.

**F7 (A). The 4-click claim (Priya).** See S7. The first-run target should be measured to "first green run", not to "clicks".

**F8 (A). Sign-in at 390 and in the invited flow.** An invited person arrives from an email link, knows the product, and wants the team's name on the sign-up card. Show the invite's team name and inviter on the card; the sentence is for people without an invite.

### L9 Triggers page

**T1 (B). Four of the six row actions have no new home.** v0.1.6 row: Disable or Enable, Delete, Parameters, Run now, Edit, Copy URL, New signing key (webhook). The spec: primary "New trigger", row "Run now", hidden "Copy URL, signing key, edit (side panel)". Disable and Enable, Delete and Parameters are unaccounted for. Required: a row-action table, and state which are in the row, in the side panel and in a "..." menu.

**T2 (B). New signing key and Delete are destructive and are given no confirm** in the spec; a new key invalidates a webhook that is live. Required: a confirm naming the consequence; the new key shown once with a copy button.

**T3 (P). The side panel at 1280.** The table has State, Target, Source, Spec, Last run, Next run and actions; the panel takes 340px, leaving 940px. Draw the table plus panel at 1280 and at 1366, with a long cron spec and a long target name, and say what the table drops first. A form with next-run preview, overlap policy and help (the best part of v0.1.6, P26) in 340px needs a prototype to prove it keeps working.

**T4 (P). Three scheduling surfaces remain.** Output kind CronWorkflow with "Deploy schedule" (Argo runs it), the Trigger node on the canvas (and "+ Trigger" in the tray), and the Triggers page (dagweave runs it). P24's fix, a one-line explanation under Output kind, shipped in v0.1.6 already ("Argo runs this schedule after you click Deploy schedule. Schedules you add in Triggers are separate, and Dagweave runs those itself.") and Priya, reading it, still could not relate them. Repeating the fix will not change the outcome. Required: decide whether the product keeps both; if so, name them differently in the UI ("Argo schedule" and "Dagweave trigger"); if not, retire one in this lane. The canvas Trigger node must open the same side panel as the Triggers page.

**T5 (P). Permission denied.** A Viewer reads the table; "New trigger", Disable, Delete and Edit are disabled with the reason. "Run now" starts a run: is it Editor and up? The table must say.

**T6 (P). Error and empty states.** "last error: connector prod-eks was offline at 03:00 Clusters" (a red monospace line in v0.1.6): in a table, a Status cell with an icon and a tooltip, the text in the panel, the link to Settings, Clusters. No triggers; no triggers for the filtered workflow ("No triggers for ci-example. New trigger"); the list failed to load.

**T7 (A). Group by workflow versus a flat table.** v0.1.6 groups under workflow headings; the spec's table and `?workflow=` filter. Say which; with 60 triggers the grouping is what lets Dana find one.

**T8 (A). Next run and timezone.** The next-run preview shows in the server's or the user's zone? Say, and show the zone abbreviation (Settings has the same issue for audit times).

**T9 (A). The Last run link** goes to the run page; Next run for webhook triggers is a dash; show "on request".

## Cross-lane

**X1.** Four lanes (L5, L6, L8, L9) want a role matrix (Owner, Admin, Editor, Viewer, no-auth). Write one in section 4 and refer to it.
**X2.** Four lanes want "public URL not configured". One state, one copy.
**X3.** The spec has no definition of "disabled with a reason" (a disabled button has no hover in some browsers and no focus). Use aria-disabled and a visible reason, as the run-lane review asked (R28).
**X4.** The prototype file workflow-editor.html opens with the Git popover showing; capture-after.mjs hides it with injected CSS for the "editor" shots. A screenshot cited for a claim must show what a user gets on opening the page.

## Required changes

Before any of these lanes is built:

1. Fix section 9: L4 ships tabs that open the existing modals; a mapping table for every v0.1.6 menu item (H1, H2).
2. Write the role matrix, the no-auth state, and the pane table for Settings (S1, S2, X1).
3. Find the cause of the Share 404 and of the returning tour before writing their fixes (E8, F3).
4. Answer W3: what data exists for "Edited by" and History, with audit on and off, and add the backend task.
5. Decide the scheduling model (T4), the primary button per output kind (E3), pin (W5), folders and labels (W2), and the dropped Analysis views and Get started pill (H2, F4).
6. Redraw the header prototype: avatar menu open and closed, no Theme or Settings icons, cluster chip in all states, the badge as specified, a tab walk that reaches every control, 390 behaviour (H3, H4, H5, H8, H9).
7. Draw, as static prototypes: Workflows (with and without data, with long names, as Viewer); Settings (a form, a table, Connect with its seven states); the editor header with its "..." menu, the Run popover and the Workflow tab; the Triggers page with its panel; the seven first-run states (W1, S6, E1, E4, E6, T3, F1).
8. Add the tests: a pattern-based e2e for dialog error text across all modals (E9); a keyboard e2e for the header, avatar menu and canvas selection (H9); a role-by-pane e2e over the matrix (S2). Wire each into make e2e.

## Prototypes needed before building

| Lane | Needs a prototype first | Why |
|---|---|---|
| L4 | Redraw (avatar menu, cluster chip states, badge, 390) | The prototype contradicts the spec in the header |
| L5 | Yes: pane list, one form, one table, Connect with its states | Largest scope change, no drawing at all |
| L6 | Yes: Workflows page, History, the "..." menu | The landing page of the product, no drawing |
| L7 | Partly: Workflow tab, Run popover, workflow menu, name editing | Only the Step tab is drawn |
| L8 | Yes: the seven first-run states | One state specified, seven exist |
| L9 | Yes: table plus side panel at 1280 | A form in 340px is unproven |

## Re-check

Pending. Correction: the commit message of the first push said 87 findings; the count is 74 (H14, S14, W11, E14, F8, T9, X4). The designer's revisions will be checked against H1 to H14, S1 to S14, W1 to W11, E1 to E14, F1 to F8, T1 to T9 and X1 to X4, and signed off here once every item is met or answered with a reason.
