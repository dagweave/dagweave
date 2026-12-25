# L8 build brief: first run

Status: brief for the builder. No app code is changed by this file.
Lane: L8 in spec.md section 9. Depends on L6, which has landed (workflows home and the landing redirect are on main, #41). L8 does not wait for L1: step 10 and AC 11 use the run page and log reader already on main. Written against main at #46 (Triggers page); Settings (#42) is on main and the Settings follow-up (#48) is merging, so it is treated as landed.
Inputs: spec.md sections 4, 5, 7, 8, 9 (rows D05, D06, D08, D11, A12, P01, P04, P05 to P07); findings.md; review-shell-lanes.md F1 to F8, S6, S7; review-run-lanes.md R12 (states of the run page).

## 1. The job

A person who has never seen dagweave signs in and gets to a finished run with its logs on screen, without hunting. Measured to "first green run with logs visible", not to a click count (F7).

Four things make that hard today, all found in the code on main:

1. The sign-in card says nothing about the product (AuthScreen.tsx has the logo, the form and one "No account yet?" line).
2. The welcome tour comes back on every reload. **Cause, found in the code and not assumed (F3):** App.tsx writes the "onboarded" flag (`dagweave:onboarded:v1:<userId>`) only in `finishOnboarding`, which only the getting-started checklist calls. Closing the tour (Skip, Start from scratch, Esc) calls `dismissOnboarding`, which sets state and writes nothing. The effect that auto-shows the tour reads the flag on every editor mount and shows it whenever there is no draft. So the dismissal was never stored, in any browser. Since #41 the tour is hidden while Workflows is open (it yields to `showWorkflows`), so a new user now meets it the moment they click New workflow.
3. The tour spotlights controls that are not there (P01: steps 2 and 3) and sits over the canvas the user is about to use (A12).
4. Run with no cluster lands on a Clusters pane that explains itself (good) but does not tell the user when the cluster is up, so they press Run again to find out (S7).

## 2. Decisions (the builder does not reopen these)

- **Delete the tour and the checklist. No coachmark remains.** OnboardingModal.tsx, OnboardingChecklist.tsx, `showOnboarding`, `tourStep`, `tourRing` (TopBar), `data-tour-target`, the tour argument of `useCanvasInsets`, the auto-show effect, `wasOnboarded`, `finishOnboarding` and the `onboarded` key logic all go. Reason: the spec turns the tour into an empty state (section 4), and an empty state needs no stored dismissal because it ends when the first workflow exists and cannot return over saved work. Deleting the surface removes the defect at its cause. This meets "tour dismissal stored" by leaving nothing to dismiss. Ask the lead only if that reading is wrong.
- **The "Get started 2/4" pill is dropped on purpose (F4).** Its last step is "Copy your Argo YAML", which is not the user's goal, and it sits over the canvas. The first-run path in section 3 replaces it, with no new checklist.
- **No server field.** L8's files (AuthScreen, OnboardingModal, useAuth) have no server side, and nothing is stored any more. The `dagweave:onboarded:v1` keys that 113 e2e specs seed stay harmless and are not read. Do not edit those specs for this.
- **Help.** The avatar item "Help and tour" becomes "Help" and opens https://docs.dagweave.com/ in a new tab (F5: there is no tour to open). It calls no overlay.
- **The docs site must answer.** The sign-in link and Help both point at https://docs.dagweave.com/. The builder confirms before merge that it answers and describes dagweave; otherwise the link and Help item are held (AC section 8, manual check).
- **No hosted demo (F2).** The sign-in card links to the docs only.
- **First-run content shows on emptiness, not on a flag.** The predicate is: the first GET /api/workflows answered, with an empty array. This is settled, not to be checked again: `listWorkflows` returns `Store.List(ownerID)`, which keeps only rows the caller owns; the bundled examples come from the separate `listExamples`; `Seed` has no caller outside tests; with auth off every request resolves to GlobalOwner and still lists only what was saved. A fresh account gets `[]`.
- **The "loaded" signal is new work, not optional.** App starts with `workflows = []` and fetches around App.tsx 886, and WorkflowsPage shows its empty state on `workflows.length === 0`, so today a slow list flashes the empty state at a user who has twelve workflows. App adds a state that is false until the first list request settles and is passed to WorkflowsPage. Once a list has loaded it stays loaded: a failed refetch after a successful one keeps the list on screen and shows the existing unread notice above it, and never blanks the page or shows the empty state. `unread` replaces the body only when no list has ever loaded.

## 3. The path, step by step

| # | The user | Screen and URL | What is on screen | Existing or new |
|---|---|---|---|---|
| 1 | Opens the app, not signed in | / (AuthScreen) | Brand, one sentence, "Read the docs", the form | New: sentence and link |
| 2 | Signs in or signs up | / | Sign-in as today; signup shows "Check your email" or "Account created" as today. With e-mail verification on, the session stops there until the user opens their inbox; the path is measured from the first signed-in screen | Unchanged |
| 3 | Lands | /workflows (the landing redirect, only at "/" with no draft and no query) | Workflows page, empty state "Build your first workflow" | New: empty state |
| 4 | Presses "Start from an example" | Library dialog over /workflows | Picker of examples with loading, empty and error states (section 4, B2) | Dialog gains states; new entry point |
| 5 | Picks an example | The editor at "/" (a picked example is an unsaved draft until the user saves) | A graph on the canvas. Nothing overlays it. Header has one Run | Tour removed |
| 6 | Presses Run, no cluster | /settings/clusters | Heading "Connect your cluster to run", the intent hint, the cluster name field filled with "my-cluster", the helm command after Add cluster, "Your machines" with the local-cluster recipe | Unchanged copy; new connected line (state F) |
| 7 | Runs the command in their cluster | same page | The new row shows "Waiting for the cluster to connect…", then goes online | Unchanged |
| 8 | Sees "Cluster connected." and presses "Back to your workflow" (or "Back to {name}" when saved) | back to the route they left, same graph | Editor, Run enabled | New |
| 9 | Presses Run | editor, live run bar ("Live run") over the canvas | Steps update | Unchanged |
| 10 | Run finishes, presses Logs on a step | /runs/:id?step=<step> | Run page, log reader on that step, first log lines visible | Unchanged (L1) |

At a public origin Add cluster shows the helm command. At a loopback origin (every local trial and the e2e server) the pane shows its red notice, no "Copy command", and the "Run on this machine" recipe instead, so there is no helm command to copy. Specs and manual trials must expect that path; the connected line (F) works the same on both once a cluster comes online.

Step 6 to 8 is the only path with a wait. The page must not make the user press Run to find out (S7). A user with Dagweave Local on their own machine skips 6 to 8: Run goes to that machine as today (`machineId` branch in App.tsx) and step 9 follows.

## 4. Screens and states, exact copy

Copy in quotes is the string to ship. Strings marked (existing) are on main and must not change. Tests must not assert prose (AGENTS.md rule); the acceptance checks in section 8 find things by role and name.

### A. Sign-in (AuthScreen.tsx)

Placed in the card under `.auth-brand`, above any invite line, tabs or form.

- Sentence: "Draw Argo workflows as a graph, run them on your cluster, and read the logs."
- Link under it: "Read the docs" to https://docs.dagweave.com/ , `target="_blank" rel="noreferrer"`, same style as the card's `auth-link`.
- Shown on the login and sign-up tabs.
- Hidden on: reset mode, the "Check your email" / "Account created" card, the MFA card, and the invite card (an invited person knows the product; the card already says "Sign in as {email} to join {team}." (existing), F8). The inviter's name is not on the invite today and is not added.
- States: loading is server-rendered, so there is none. Config failed keeps its notice (existing) and the sentence still shows. Signup closed keeps "No account yet? Ask an admin of this dagweave for an invite." (existing).
- Auth off: no sign-in screen. The user goes straight to B.

### B. Workflows, nothing built yet (WorkflowsPage.tsx)

Header: "Workflows" and one primary "New workflow" (existing). The failed-lately strip renders nothing when empty (existing).

- **Loading** (list not yet answered): "Loading workflows…", as a status line in the body. The empty state must not flash before the first answer. If App has no "loaded" signal for the list, add one; do not infer it from an empty array.
- **Empty** (list answered, no workflow of the user's own):
  - Title "Build your first workflow"
  - Hint "Draw it as a graph and dagweave writes the Argo YAML. Building needs no cluster. Running does."
  - Three secondary buttons, in this order: "Start from an example" (opens the Library), "Start from scratch" (the same action as New workflow), "Import YAML" (opens the Import dialog).
  - Only the header's "New workflow" is `primary`. The old empty state's second primary button goes.
- **Error** (no list has ever loaded): the existing unread notice (`UNREAD_NOTICE`), no empty state, no status code. After a successful load see section 2: the list stays.
- **At 390** the editor is the existing "The editor needs a bigger screen." notice, so "Start from an example" and "Start from scratch" would end where nothing can be run. At 390 the empty state therefore shows only "Import YAML" and one line: "Building needs a bigger screen. You can import YAML here." (Import is a modal and works on a phone; the rest of the path is not a 390 path, on purpose.)
- **Has workflows:** unchanged. No first-run content shows. This is what stops anything returning over saved work.

### B2. The Library dialog as the first entry (LibraryModal.tsx)

After L8 it is the first thing every new user opens, so it has states:
- Loading: "Loading examples…" as a status line.
- Empty (the examples request answered with none): "No examples here yet." and the same "Start from scratch" action the empty state has, inside the dialog.
- Error (examples request failed): "Examples couldn't be loaded. Start from scratch instead, or close this and try again." with a "Start from scratch" button, no status code. "Start from scratch" must work in this state.
- Picking an example closes the dialog and puts its graph on the canvas as an unsaved draft. Esc closes it.
- Fits the viewport at 1280x720 and 1440x900 (list scrolls inside; footer buttons pinned). Not reachable at 390 from the empty state (see B).

### C. Editor, first session (App.tsx, canvas)

- The empty-canvas card "Start your workflow" with "Add a trigger", "Add a step", "Import YAML" (existing) is the whole welcome. No tour, no spotlight ring, no checklist pill or card.
- Fit View no longer reserves room for a tour or checklist. The `tourEl` and `showChecklist` insets are removed with their components.
- Run with no cluster and no machine goes to Settings, Clusters with the connect intent (existing `openConnectIntent`). The cluster chip in the global header, when there is no cluster at all, reads "Connect a cluster" and opens the same place. With any cluster it is unchanged. Read TopBar.tsx around line 580 first: today the label is "Choose a cluster" (P04), and if L7 has already changed it, keep L7's wording and only make sure the chip opens the connect intent when there is no cluster.

### D. No cluster: Settings, Clusters, opened by Run (ConnectorsModal.tsx rendered in SettingsPage)

All existing, none changed by L8:
- Heading "Connect your cluster to run" while the intent is held and the list loaded.
- "Building a workflow never needs a cluster. Running one does. Add a cluster below, run the helm command it gives you, then press Run."
- "No clusters yet. Name one below and Dagweave gives you a helm command to run in a Kubernetes cluster that has Argo Workflows. Your runs go there once it connects."
- The collapsed "No cluster yet? Start one on your machine" recipe, and "Your machines" with its empty line.
Not in L8: the loopback address in the helm command, the one-time token, the "run on this machine" sequence and the public-URL-missing state. Those are L5's Connect page (P05 to P07, S6) and are blockers for a user without a reachable public URL. See section 9.

### E. Offline cluster

A cluster exists, none online. Run does the same as D (existing: `online.length === 0` opens the connect intent). The offline row keeps its own reason line (existing). L8 adds nothing here except state F once it comes online.

### F. Connected (new, small)

**Detection.** The pane loads the cluster list when it opens and does not refresh it. While the connect intent is held and no cluster is online, it re-fetches the list every 5 seconds, and stops when a cluster is online, when the pane is left, or when the intent is dropped. The first list to show a cluster online (one that was not online when the pane opened, or any online cluster if none was) triggers the line below. Specs advance the mock and wait for the status; they do not wait on real time beyond one poll.

While the connect intent is held (the user arrived by pressing Run) and a cluster is detected online:
- A status line at the top of the pane, `role="status"`: "Cluster connected."
- A button next to it that returns to what the user left: "Back to {workflow name}" for a saved workflow, "Back to your workflow" for an unsaved draft (a picked example), and "Back to Workflows" when the user had nothing open. If the Settings follow-up (#48) already has a "Back to" link in the pane, reuse it and only add the status line and the unsaved-draft wording.
- **Unsaved draft:** the draft must survive the trip to Settings and back (it already autosaves to `dagweave:draft:v1` and the editor stays mounted under every page). "Back" shows the same graph, and Run is enabled. Nothing is saved or created on the way.
- The pane's leave guard (unsaved changes in a Settings form) must not stop "Back" right after Add cluster and Copy command; build and check this.
- Focus moves to that button when it appears. Without the intent (the user browsed to Clusters), no line shows.
- Offline for good: nothing new. The row's own reason stays.

### G. Runs, nothing run yet (existing, verify only)

"No runs yet" with "Connect a cluster" when there is no cluster ("Runs show up here once this team connects an Argo cluster and a workflow runs."), or "Start a run" when there is one ("Runs land here when you press Run or Test in the editor, or when a trigger fires.") (existing, from #37). L8 only keeps them working under the new landing.

### H. First finished run

Live run bar, then the run page with its log reader (L1, existing). L8 adds nothing. The check is that the path reaches it (AC 11).

### Role and mode matrix

| Who | A sign-in | B empty Workflows | D, F Clusters |
|---|---|---|---|
| Anonymous | sentence and link | n/a | n/a |
| Signed in, can build and run | n/a | as written | as written |
| Auth off | n/a | as written, no avatar | as written |
| Viewer (cannot build or add a cluster) | n/a | same page; "New workflow" and the three buttons stay as today's permission rules make them. No new copy | no new copy |

The client has no flag for "cannot add a cluster", so a "Ask an admin" variant of D and G (F1, F6) is not built here. It needs a server field. See section 9.

## 5. Removed or hidden in first-run mode

Removed: OnboardingModal and OnboardingChecklist (components, styles, props), the tour auto-show effect, the `onboarded` read and write, the "Get started" pill and card, the tour spotlight (`data-tour-target`, `tourRing`), the tour inset in `useCanvasInsets`, the "Help and tour" label, and the old empty state's "No workflows yet / Create one to start building, then save it to see it here." with its primary button.
Hidden by data and not by a flag: the filter rail, search and failed-lately strip on an empty Workflows page (already so).
Not hidden: the global header, with its three tabs, the cluster chip and the avatar. First-run mode is not a different shell.

## 6. Keyboard and focus

- Sign-in: Tab order is the docs link, then the form (tabs, fields, submit). The link has the same focus ring as `auth-link`. Enter on the form submits as today.
- Landing on /workflows: focus stays at the page start (the skip link target, App.tsx ~3423). Nothing steals focus.
- Empty Workflows: after the header's "New workflow", Tab reaches "Start from an example", "Start from scratch", "Import YAML" in that order. Esc in the Library or Import dialog closes it and returns focus to the button that opened it.
- Run with no cluster: arriving on the Clusters pane focuses the pane's heading (existing behaviour of the pane; keep it). On the new connected line, focus goes to "Back to ..." and Enter returns; focus then lands on the editor's Run button.
- No overlay on first load, so nothing traps focus on the canvas.
- Every new button is a real `<button>` or `<a>`, 24px or more in both directions (target-size.spec.ts covers this).

## 7. Widths

| Width | Behaviour |
|---|---|
| 390 | Sign-in card fills the width with side padding; the sentence wraps to at most 3 lines and "Read the docs" stays visible without scrolling at 390x844. Empty Workflows shows only "Import YAML" and its one-line note (section 4B), full width, 44px high, because the editor is the existing notice ("The editor needs a bigger screen.") and the example and scratch paths would dead-end there. The full first-run path is a 1280 and 1440 path. No horizontal scroll on any first-run screen. The Clusters pane and the connected line wrap, and the "Back to" button stays inside the viewport. |
| 1280 | Sign-in card is the same width as today. Empty state is centred in the page body under the header, buttons in one row. Nothing in the header changes. |
| 1440 | As 1280. The empty state keeps a max-width of about 480px and does not stretch. |

## 8. Acceptance checks (each becomes an e2e spec)

Mocks at the network layer as in web/e2e. Find elements by role and name; do not assert the sentences. On the e2e server the origin is loopback, so the Clusters pane shows the loopback path (section 4D).

1. Anonymous, /: the card has a link to https://docs.dagweave.com/ with `target="_blank"`, and a paragraph before the form. Invite card, reset mode and the "Check your email" card have neither.
2. Anonymous at 390x844: no horizontal scroll, the docs link is inside the viewport without scrolling.
3. Signed in, list answered empty: / , with no draft, ends on /workflows and shows a level 2 heading and three buttons in the order example, scratch, import. Inside the Workflows page (its header and body, not the global header), "New workflow" in the header is the only element with the primary class.
4. Same user, reload five times: no `.modal.onboarding`, no "Get started" button or region, no `data-tour-target`, on /workflows, on the editor and on a saved workflow. The app writes no `onboarded` key (localStorage has none after the run). Guard both ways: repeat with the legacy `dagweave:onboarded:v1` key seeded; it is still not written again and changes nothing on screen.
5. Slow list: while GET /api/workflows is pending the page shows its loading status and neither the empty state nor the list. After it answers empty, the empty state shows. After it answers with workflows, the empty state never appeared.
6. Failure: if the first list request fails, the unread notice shows with no empty state and no text matching /\b[45]\d\d\b/. If a list loaded and a later refetch fails, the list stays and the notice shows above it.
7. User with one workflow: none of the three starting-point buttons exist.
8. "Start from an example" opens the Library; Esc closes it and focus is back on the button. Open it again and pick an example: after the pick, nothing overlays the canvas (the element at the canvas centre belongs to the pane, not an overlay). The empty-canvas card is not a check target before the pick.
9. Library states: the examples request pending shows its loading line; answering none shows the empty line; failing shows the error line and a "Start from scratch" button that works (opens the empty editor). No status code in any.
10. Run with no cluster and no machine: URL becomes /settings/clusters and the pane shows its connect-intent hint. Run with a cluster that is offline: same URL, and that cluster's row shows its reason.
11. Connected state, saved workflow: on that pane with the intent held, flip the mocked cluster to online and wait for the next poll. A `role="status"` appears and "Back to {name}" takes focus. Enter returns to the workflow's URL, Run is enabled and focus is on Run. Without the intent, no status appears when a cluster is online. The poll stops after online and after leaving the pane (no further list requests).
12. Connected state, unsaved example (the lane's main path): sign in, empty Workflows, example, pick, Run, pane, flip online. "Back to your workflow" returns to / with the same graph (same node count and names) and Run enabled. Pressing it right after Add cluster and Copy command is not stopped by the leave guard.
13. First finished run, mocked API: from AC 12's return, Run (cluster online), run finishes, press Logs on a step, URL is /runs/:id with `step`, and at least one log line is visible in the log reader, on the run page and reader that are on main. At 1280x720 and 1440x900. It is not a 390 path.
14. Avatar menu: has a "Help" item (menuitem or link) whose target is the docs URL, and not "Help and tour"; activating it opens a popup (window.open or a link with `target="_blank"`) and no overlay in this tab. Update global-header.spec.ts and support/header.ts.
15. Widths 390, 1280, 1440 for sign-in, empty Workflows and the Clusters pane with the connected line: no horizontal scroll; buttons at least 24px in both directions. At 390 the empty Workflows state shows only "Import YAML" and its note; the connected line wraps and its button stays inside the viewport.
16. Keyboard only: from the empty Workflows page, Tab reaches the three buttons in order; Enter on "Start from scratch" opens the editor with the empty-canvas card.
17. The existing a11y sweep (a11y-run.ts) passes on sign-in and empty Workflows in light and dark.

Manual check, written in the PR text (AC 11 to 13 fake the flip and cannot catch a wait that never ends): against a real cluster at a public origin, press Run on a fresh account, run the helm command, and see "Cluster connected." appear without pressing anything. Also open https://docs.dagweave.com/ and confirm it answers and describes dagweave before merge (section 2); if it does not, drop the sign-in link and keep Help off until it does.

Specs to delete or rewrite with the surface: onboarding-claims.spec.ts and onboarding-overlays.spec.ts (delete), canvas-empty-card.spec.ts, target-size.spec.ts and minimap-empty.spec.ts (their tour and checklist parts), global-header.spec.ts and support/header.ts (the Help label). New specs go in web/e2e and are picked up by the existing `make e2e` CI job; no new job.

## 9. Out of scope

- The guided Connect page: public URL, loopback refusal, token re-create, "run on this machine" sequence, "not connected after N minutes" (L5, P05 to P07, S6). A user whose server has no reachable public URL still cannot finish step 7. L8 does not hide that; it is the first thing to fix after L8 for that kind of user.
- "Ask an admin" variants for Viewers on Clusters, Runs and Triggers (F1, F6): needs a server field for what the user may do.
- Empty Triggers, and the invited member's first screen beyond the existing invite line (F8).
- A hosted demo (F2), a checklist, a replacement tour, tips, progress bars, e-mail onboarding, analytics on first run.
- First account on a new server with a team name (no such field exists on the sign-up form today).
- Changing the Run popover or the Run button (L7), the run page and log reader (L1), the Runs list (L2).
- E-mail verification and the invite e-mail: the wait for an inbox is outside the measured path (step 2).
- Any server or database change.
