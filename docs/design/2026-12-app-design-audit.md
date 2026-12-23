# App design audit, December 2026

Scope: the Dagweave web app at 1440x900 and 1072x670, light theme. Read-only: no product code was changed. A user found the "From Git" banner drawn on top of the run banner; this audit looks for that class of bug everywhere.

## Method

- Playwright with a scripted state matrix against a production build and a real Go API (in-memory store), plus a second build with auth, teams, RBAC and MFA on. Run frames come from the repo's `web/shots` fixtures.
- Every screenshot is taken at both viewports (88 captures from 44 states). Each capture also runs in-page checks: bounding-box overlap of fixed/absolute pairs, elements off-screen, interactive elements whose centre is covered by another element (`elementFromPoint`), targets under 24px, WCAG AA text contrast (4.5:1, 3:1 for large text; disabled controls excluded), clipped text and focus indicators across 12 Tab stops.
- Tokens quoted in fixes are from `web/DESIGN.md` and `web/src/App.css`: spacing `--sp-1..7` = 2, 4, 6, 8, 12, 16, 24px.

Epic: `workflows-gui-pw4m`. Each finding is a child bead, `workflows-gui-pw4m.N` where N is the finding number.

## Counts

- critical: 1
- high: 6
- medium: 8
- low: 3
- total: 18

## Themes

A. **Stacking and layout: one owner for the canvas overlays** (F01, F02, F03, F08, F12)
B. **Primary action and empty states: say why and what next** (F04, F11, F16, F17)
C. **Target size, contrast and focus: the accessibility floor** (F05, F06, F09, F14, F18)
D. **Errors and wording: say it in the user's terms** (F07, F10, F13, F15)

The first theme is the root cause of the reported bug: five or six elements claim the same top-center slot, each with its own z-index, and nothing owns the stack. Fixing F01 and F02 first removes most overlap findings at once.

## Findings, ranked by user harm

### F01 (critical): Run-error, Git, validity and run-rail notices are drawn on top of each other

Status: fixed by #26, which stacks the banners in one column over the canvas. The screenshots below show the state before that fix.

Theme A. Screenshot: `2026-12-app-design-audit-shots/g10-git-plus-run-rail-plus-error-banner-plus-validity-1440x900.png`; also `2026-12-app-design-audit-shots/g03-git-linked-edited-compile-error-1440x900.png`, `2026-12-app-design-audit-shots/g09-git-linked-plus-run-failed-1440x900.png`

**What is wrong.** `.run-error-banner` (z55), `.git-link-banner` (z54), `.draft-error-banner` (z55) and `.canvas-validity` (z54) all use `position:absolute; top:var(--sp-3); left:50%; translateX(-50%)`. `.canvas-run-rail` (z6) and `.drill-crumbs` (z5) sit under the same slot. Measured overlap: Git banner x run rail 23,100 px2 (g08-g10), Git banner x run-error 12,098 px2 (g04, g10), validity pill x Git banner 4,665 px2 (g03), run-error x run rail 10,496 px2 (g10). "Can't run this workflow yet" hides the Git banner's PR link, and the Git note covers the run rail's "Logs" button (obscured test, g08-g10).

**Fix spec.** Replace the five absolute slots with one `.canvas-notices` container inside the canvas pane: `position:absolute; top:var(--sp-5); left:50%; transform:translateX(-50%); width:min(560px, calc(100% - var(--sp-7) * 2)); display:flex; flex-direction:column; gap:var(--sp-2); z-index:54; pointer-events:none`. Children get `position:static; transform:none; pointer-events:auto`. Order by what blocks the user first: run-error, draft-error, validity pill, Git banner, run rail. Show at most 2 expanded; the rest collapse to one `+N more` row (`min-height:var(--sp-7)`). Shrink the Git banner to one line (repo link, state chip, Push to Git) with the PR text, "See changes" and "Unlink" in its overflow menu. The `.undo-toast` stays bottom-center and moves to z70 so a confirm modal never hides it.

### F02 (high): Fit View ignores the topbar, the run rail and the minimum zoom, so large graphs are cut off and small ones are huge

Theme A. Screenshot: `2026-12-app-design-audit-shots/b03-large-dag-1440x900.png`; also `2026-12-app-design-audit-shots/b06-run-failed-1440x900.png`, `2026-12-app-design-audit-shots/g10-git-plus-run-rail-plus-error-banner-plus-validity-1440x900.png`

**What is wrong.** A 48-node graph is clipped at the left and top, its first row sits under `header.topbar` (obscured check on `.react-flow__node`), and zoom-out is already disabled so nothing can be recovered. On the failed run (b06) the run rail covers the top row of cards. A one-node graph (g10) fits at about 2x, so a card is 370px wide with 20px type.

**Fix spec.** Set `fitViewOptions={{ padding:{ top:"72px", right:"24px", bottom:"24px", left:"24px" }, minZoom:0.1, maxZoom:1 }}` and `minZoom={0.1}` on the canvas. Re-run fit when the notice stack height changes (publish it as `--notice-stack-h` and add it to the top padding). Clamp `maxZoom` for fit to 1 so one node never exceeds its natural size.

### F03 (high): The onboarding checklist and tour sit over the inspector and the empty-state call to action

Theme A. Screenshot: `2026-12-app-design-audit-shots/a02-empty-canvas-after-skip-1072x670.png`; also `2026-12-app-design-audit-shots/a01-first-run-tour-1440x900.png`

**What is wrong.** `.onboarding-checklist` is `position:fixed` bottom-right at z50. It covers inspector section heads (obscured test on `button.insp-section-head`, 1440 and 1072) and "Add parameter" at 1072x670. Its dismiss "x" is 15x17. The first-run tour card (460px, bottom-center) covers the "Add a trigger / Add a step" card it is describing.

**Fix spec.** Render the checklist inside the canvas pane, anchored `left:var(--sp-6); bottom:var(--sp-7)` above the zoom controls, width 280px, collapsed to a 32px pill by default below 1200px viewport width. It must never overlap `.inspector`. Dismiss button `min-width:var(--sp-7); min-height:var(--sp-7)`. Dock the tour card at the top-center of the canvas pane (under the notice stack) and point its arrow at the element, not over it.

### F04 (high): Run and Test are disabled with no visible reason; the disabled primary button is unreadable

Theme B. Screenshot: `2026-12-app-design-audit-shots/b01-empty-canvas-1440x900.png`; also `2026-12-app-design-audit-shots/g10-git-plus-run-rail-plus-error-banner-plus-validity-1072x670.png`, `2026-12-app-design-audit-shots/c14-api-unreachable-editor-1440x900.png`

**What is wrong.** With an empty canvas the primary action is disabled and the only explanation is a `title` tooltip ("Add a step to run this"). Keyboard and touch users never see it. In g04 and g10 at 1072x670 the disabled Run label measures 1.14:1 (`rgb(92,99,110)` on `rgb(30,90,255)`): grey text on the accent fill.

**Fix spec.** Keep Run focusable and enabled; clicking it with nothing runnable opens the validity pill with the reason ("Add a step to run this workflow"). Where it must stay disabled, set `aria-disabled="true"`, show the reason as 12px `--text-muted` helper text under the topbar button on focus/hover, and style disabled primary as `background:var(--surface-3); color:var(--text-muted); border:1px solid var(--border)` (never grey text on `--accent`).

### F05 (high): Many controls are under the 24px minimum target size

Theme C. Screenshot: `2026-12-app-design-audit-shots/b02-small-dag-1440x900.png`; also `2026-12-app-design-audit-shots/b05-run-running-1440x900.png`, `2026-12-app-design-audit-shots/b06-run-failed-1440x900.png`, `2026-12-app-design-audit-shots/b04b-node-selected-inspector-1440x900.png`

**What is wrong.** Measured at both viewports across 44 states: topbar "More actions" caret 26x14 (46 states); theme toggle buttons 25-26x17 (46); `.status-dismiss` 14x17 (21); Git banner link-buttons Push to Git 66x17, Unlink 38x17, See changes 77x17 (20); Required checkboxes 13x13 and `.params-remove` 24x22 (16); run view close `.crr-close` 29x19 (16); `.crr-cause-node` 79x18 (8); empty-state link-buttons "Import it" 52x17 and "start from an example" 134x17 (6); `.run-error-dismiss` 19x13; `.wf-node-delete` 14x14 and 20x20; `.wf-node-add` 16x16; `.rtl-filter` 224x22; `.exec-tab` 72x23.

**Fix spec.** Add one shared rule: `button, [role="button"], input[type=checkbox], .link-button, .linklike { min-height:var(--sp-7); min-width:var(--sp-7) }` (24px), keeping the glyph size and growing the hit area with padding (`padding-block:var(--sp-3)` on link-buttons, `::after{inset:-4px}` on node delete/add). Checkboxes: 16px box inside a 24px label hit area. Theme toggle: three 28x24 segments with `aria-label` Light / Dark / System.

### F06 (high): Keyboard focus is shown only as a 10% accent tint, and Escape does not close the Workflows modal

Theme C. Screenshot: `2026-12-app-design-audit-shots/b01-empty-canvas-1440x900.png`; also `2026-12-app-design-audit-shots/m-wfmenu-workflows-1072x670.png`

**What is wrong.** In every state the focused control reports `outline: none` plus a box-shadow. DESIGN.md defines the ring as `0 0 0 3px var(--accent-subtle)`, which is `rgba(47,107,255,0.10)` in light theme: about 1.1:1 against the page, far under the 3:1 needed for a focus indicator. Separately, the scripted sweep could not dismiss the Workflows modal (`.ws-overlay`) with Escape; the overlay stayed and blocked the next click until a page reload.

**Fix spec.** Add a global `:focus-visible { outline:2px solid var(--accent); outline-offset:2px }` and keep the accent-subtle ring only as a secondary halo. In dark theme use `--accent-hover` (#6ea3ff, above 3:1 on `--surface` #14171d). Give `.ws-overlay`, `.team-overlay` and `.modal-backdrop` one shared `useDialog` hook that handles Escape, traps focus and restores focus to the opener.

### F07 (high): Failures show raw browser or server text and no way to recover

Theme D. Screenshot: `2026-12-app-design-audit-shots/c15-api-unreachable-runs-1440x900.png`; also `2026-12-app-design-audit-shots/c14-api-unreachable-editor-1440x900.png`, `2026-12-app-design-audit-shots/c16-api-500-editor-1440x900.png`, `2026-12-app-design-audit-shots/b08-run-failed-plus-undo-toast-1440x900.png`

**What is wrong.** API down on /runs: the list area says only "Failed to fetch" in red and the next line says "Every run in the last 30d, newest first." as if all is well. On the editor the same outage shows no error at all; the empty card says "Can't reach Dagweave, so only built-in steps are available." Failed run modal: "404 Not Found" as a step detail and "Could not compare this run with the previous one".

**Fix spec.** One `ErrorState` component: title (what failed, in the user's terms, e.g. "Runs didn't load"), one line of cause, a `Try again` button (secondary, 28px), and a `Details` disclosure for the raw message in `--font-mono --fs-sm`. Hide the helper sentence while in error. In the editor an unreachable API raises a persistent top notice in the F01 stack ("Offline: changes are not being saved", `Retry`).

### F08 (medium): The inspector's sticky search row covers the field that was just focused or scrolled to

Theme A. Screenshot: `2026-12-app-design-audit-shots/b09-undo-toast-1440x900.png`; also `2026-12-app-design-audit-shots/b04b-node-selected-inspector-1440x900.png`

**What is wrong.** Obscured test: `select`, `input.params-name`, `input.params-value` and `input#root_image` are under `div.insp-search` or an overlapping input after scroll/focus. A field with a validation error can be hidden behind the search row.

**Fix spec.** On the inspector scroll container add `scroll-padding-top: calc(var(--insp-sticky-h) + var(--sp-4))`, where `--insp-sticky-h` is the tab row plus search row height (96px today). Same for `scroll-margin-top` on `.insp-section-head`.

### F09 (medium): Text contrast under 4.5:1 on run states and on faded nodes

Theme C. Screenshot: `2026-12-app-design-audit-shots/b06-run-failed-1440x900.png`; also `2026-12-app-design-audit-shots/b05-run-running-1440x900.png`, `2026-12-app-design-audit-shots/b08-run-failed-plus-undo-toast-1440x900.png`, `2026-12-app-design-audit-shots/g10-git-plus-run-rail-plus-error-banner-plus-validity-1440x900.png`

**What is wrong.** Failing pairs (disabled controls excluded): node type "container" 3.94:1 on the failed tint (`#666c76` on `#f6d7d9`), 4.23-4.32:1 on running/succeeded tints; "PENDING" 4.34:1 (`#9a6700` on `#f0f2f5`); "Run failed" and the failure mark 4.4:1 (`#cf222e` on `#f9e4e6`); the green check 4.41:1. In g08-g10 the node card renders faded: node name 3.81:1, type 2.22:1, port labels 2.35:1, node delete and add 2.3:1.

**Fix spec.** Light theme: `--danger-text:#b91c26`, `--warn-text:#8a5d00`, `--success-text:#17692f` for text on tinted fills (re-run the audit script; each must read 4.5:1 or more). `.wf-node-type { color:var(--text-muted) }` and cap the state tints at 12% alpha so muted text keeps 4.5:1. Stop fading the whole node when a run is attached; fade only its border or icon, and keep text at full opacity.

### F10 (medium): Operator jargon and inconsistent labels in the run view and topbar

Theme D. Screenshot: `2026-12-app-design-audit-shots/b08-run-failed-plus-undo-toast-1440x900.png`; also `2026-12-app-design-audit-shots/b02-small-dag-1440x900.png`

**What is wrong.** Run modal: "Trace links aren't set up for this cluster. Set traceBackend and traceBackendURL under argoConnection.extraSpec in the connector's Helm values..." in an end-user dialog. The rail says "Started by you", the modal says "Started by hand". "Parameters None" on a workflow that has parameters. "Workflow: Deleted since this run" and "Cluster: Removed since this run" (seen on the `/runs/<id>` page with fixture data, screenshot not kept) read as errors for a normal old run. The topbar "Close" next to the name does not say what it closes; "Imported. x" appears with no subject.

**Fix spec.** Trace note: "Traces are not enabled for this cluster." plus a `Learn how` link; move the Helm keys to docs. Use "Started by you" everywhere. Show parameters from the run record. Replace the deleted/removed lines with a muted "(deleted)" suffix after the name. Rename the topbar button to an icon button with `aria-label="Close workflow"` and tooltip; status text becomes "Imported release-pipeline" and auto-clears after 6s.

### F11 (medium): Empty-canvas card mixes three messages and has tiny links

Theme B. Screenshot: `2026-12-app-design-audit-shots/c14-api-unreachable-editor-1440x900.png`; also `2026-12-app-design-audit-shots/b01-empty-canvas-1440x900.png`

**What is wrong.** The card holds two buttons, a sentence with two 17px link-buttons ("Import it", "start from an example") and a system status ("Can't reach Dagweave, so only built-in steps are available.") in the same 12px grey paragraph. The status has no action.

**Fix spec.** Card: title `--fs-lg`, one line of help, primary `Add a trigger`, secondary `Add a step`, then a tertiary row of two 24px ghost buttons `Import YAML` and `Start from an example`, `gap:var(--sp-4)`. Move the connectivity status to the F01 notice stack as a dismissible info notice.

### F12 (medium): The 200x150 minimap sits over the canvas and is empty or misleading

Theme A. Screenshot: `2026-12-app-design-audit-shots/g10-git-plus-run-rail-plus-error-banner-plus-validity-1440x900.png`; also `2026-12-app-design-audit-shots/b03-large-dag-1440x900.png`, `2026-12-app-design-audit-shots/a02-empty-canvas-after-skip-1440x900.png`

**What is wrong.** Bottom-right 200x150 box over the canvas. With one node it shows a grey slab; with 48 it shows only the visible rows. It collides with the checklist at 1072x670 and adds no information for graphs under about 12 nodes.

**Fix spec.** Render the minimap only when the graph has 12 or more nodes and the canvas is at least 1100px wide: `width:160px; height:110px; right:var(--sp-6); bottom:var(--sp-6)`, `mask-color` from `--surface-3`, node colour by run state.

### F13 (medium): The Workflows list shows identical names with no way to tell them apart

Theme D. Screenshot: `2026-12-app-design-audit-shots/m-wfmenu-workflows-1072x670.png`

**What is wrong.** Three rows named "release-pipeline" (one tagged "Open now") and no date, kind or owner. The two-line row has 54px height but only the name is shown.

**Fix spec.** Second line per row at `--fs-sm` `--text-muted`: kind, last edited relative time and node count, separated by `·`. Keep the "Open now" chip on the right next to the menu button.

### F14 (medium): Params rows: Required checkbox and label are misaligned and tiny

Theme C. Screenshot: `2026-12-app-design-audit-shots/b04b-node-selected-inspector-1440x900.png`; also `2026-12-app-design-audit-shots/m-settings-git-integration-1440x900.png`

**What is wrong.** The Required checkbox is 13x13 with its label baseline 3px below the box and the row has a 24x22 remove button; the description input is 20px shorter than the name input beside it.

**Fix spec.** `.params-row { display:grid; grid-template-columns:1fr 1fr auto; gap:var(--sp-4); align-items:center }`, Required as a `label` with `gap:var(--sp-3)`, 16px box, 24px hit height; remove button 24x24.

### F15 (medium): 404 and missing-resource pages are the unstyled framework default

Theme D. Screenshot: `2026-12-app-design-audit-shots/c08-404-1440x900.png`; also `2026-12-app-design-audit-shots/c06-route-workflow-missing-1440x900.png`, `2026-12-app-design-audit-shots/c07-route-run-missing-1440x900.png`

**What is wrong.** A white page with "404 | This page could not be found." in a system font and no navigation, no theme and no link back. Missing workflow and missing run routes have the same problem or load an empty editor with no message.

**Fix spec.** Add `app/not-found.tsx` rendering the topbar shell plus a centered 400px card: title `--fs-xl`, "We couldn't find that page." and a primary `Back to editor`. For a missing workflow or run, reuse the card with "This workflow doesn't exist or you can't access it."

### F16 (low): Runs page empty state is left-aligned in a narrow column and repeats the topbar

Theme B. Screenshot: `2026-12-app-design-audit-shots/c01-route-runs-1440x900.png`

**What is wrong.** Two paragraphs at about 440px and a primary button sit at the far left of a 1440px page with 500px of empty space below. The topbar still shows disabled Run and Test, and the page has its own "Back to editor".

**Fix spec.** Center the empty state in a 480px column (`margin:var(--sp-7) auto`), icon plus title plus one sentence plus the primary button. Hide Run and Test while the Runs page is open.

### F17 (low): Sign-in screen: disabled Next gives no reason and its label is under 3:1

Theme B. Screenshot: `2026-12-app-design-audit-shots/d01-auth-login-1440x900.png`

**What is wrong.** "Next" is a dim blue slab with grey text before any input. Nothing says an email is needed. (The empty-submit and sign-up states were not captured, see "Not covered".)

**Fix spec.** Enable the button, validate on click and show an inline error under the field in `--danger` at `--fs-sm` with `aria-describedby`. Disabled style as in F04.

### F18 (low): Theme toggle uses bare glyphs

Theme C. Screenshot: `2026-12-app-design-audit-shots/b01-empty-canvas-1440x900.png`

**What is wrong.** Three 25-26px x 17px buttons with characters (half-circle, sun, moon) and no visible labels; the active one is distinguished only by a faint fill.

**Fix spec.** Single 24x24 icon button that opens a three-item menu (Light, Dark, System) with text labels, or three 28x24 segments with tooltips and `aria-pressed`.

## Not covered, and why

- Dark theme: contrast was measured in the light theme only. Spot check it after the F09 token change.
- Sign-up, empty-submit and verify-banner states on the authed build (d02, d04): the scripted clicks timed out on the button names. Team, admin, billing and security settings were not reached for the same reason; the authed build is running only to the login screen in these captures.
- Subflow, cluster-rank, audit and share modals and the WorkflowTemplate view with a real template: not driven.
- Two modals open at once: not reached; the one confirm-over-modal case needs a fixture with a dirty workflow.
- Long logs and a many-node run view: the run fixtures have 6 steps.
