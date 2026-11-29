# Design system

Dense, modern, developer-tool look in the style of Linear, Vercel and Raycast.
Dark-first, with a light theme just as sharp. Tight, and not an Argo
lookalike. Colour is sparing: neutral surfaces and buttons, accent only for
focus/links/one primary, and rich colour reserved for the canvas port types.

Principles: real hierarchy and rhythm over decoration; tight but breathable
density; one accent, used rarely; AA contrast and visible focus in both themes.

## Tokens

Defined as CSS custom properties. `:root` = light; `[data-theme="dark"]` = dark.
`color-scheme` is set to match so native controls/scrollbars follow the theme.

### Dark (hero)
```
--bg:            #0b0d11   /* app / canvas backdrop */
--surface:       #14171d   /* topbar, sidebars */
--surface-2:     #1b1f27   /* cards, nodes, modals, inputs */
--surface-3:     #232833   /* hover / active */
--border:        #222732   /* subtle dividers */
--border-strong: #313846
--text:          #e6e9ee
--text-muted:    #9aa1ad
--text-faint:    #667085
--accent:        #4d8dff
--accent-hover:  #6ea3ff
--accent-subtle: rgba(77,141,255,0.15)   /* selected/ghost-primary bg, focus ring */
--success:       #3fb950
--warn:          #d29922
--danger:        #f85149
--artifact:      #a78bfa   /* canvas port only */
--parameter:     #34d399   /* canvas port only */
--control:       #f59e0b   /* canvas port only */
--shadow:        0 2px 8px rgba(0,0,0,0.45)
```

### Light theme
```
--bg:            #f7f8fa
--surface:       #ffffff
--surface-2:     #ffffff
--surface-3:     #f0f2f5
--border:        #e4e7ec
--border-strong: #d0d5dd
--text:          #1a1d23
--text-muted:    #5c636e
--text-faint:    #8a909a
--accent:        #2f6bff
--accent-hover:  #1e5aff
--accent-subtle: rgba(47,107,255,0.10)
--success:       #1a7f37
--warn:          #9a6700
--danger:        #cf222e
--artifact:      #7c3aed
--parameter:     #059669
--control:       #d97706
--shadow:        0 1px 3px rgba(16,24,40,0.10)
```

### Type
```
--font-sans: system-ui, -apple-system, "Segoe UI", Roboto, Inter, sans-serif
--font-mono: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, monospace
--fs-xs: 11px   --fs-sm: 12px   --fs-md: 13px (base UI)   --fs-lg: 14px
--fs-xl: 16px   --fs-2xl: 20px
line-height ~1.45; headings tight
```

### Space / radius
```
--sp-1: 2px  --sp-2: 4px  --sp-3: 6px  --sp-4: 8px  --sp-5: 12px  --sp-6: 16px  --sp-7: 24px
--r-sm: 4px  --r-md: 6px  --r-lg: 8px
default gaps 6 to 8px; topbar height ~44px; compact rows
```

## Components

- **Buttons**: default = neutral: `--surface-2` bg (or transparent), `--border`,
  `--text`; hover `--surface-3` / `--border-strong`. Exactly one primary style
  (`--accent` fill, white text) used sparingly. ~28px tall, `4px 10px`, `--fs-md`,
  `--r-sm`. Disabled = 45% opacity.
- **Inputs / selects**: `--surface-2`, `--border`, `--r-sm`, dense `4px 8px`.
  Focus = accent border + `0 0 0 3px --accent-subtle` ring. Applies to RJSF too.
- **Topbar**: compact, `--surface`, bottom border; brand, name input, actions,
  theme toggle at the right.
- **Palette**: dense draggable rows, `--surface-2` cards, hover accent border.
- **Canvas**: pass `colorMode` to React Flow so its controls/minimap/background
  follow the theme. Nodes = `--surface-2` cards, `--r-md`, subtle shadow; selected
  = accent border + `--accent-subtle` ring. Handles small, coloured by port type,
  ringed in the node surface. Background dots subtle.
- **Modals** (code + publish): `--surface-2`, `--shadow`, `--border`. The code
  block: `--font-mono`, `--fs-sm`, line-height 1.5, `--bg`/`--surface` panel,
  horizontal scroll, no wrap.

## Theming mechanics

- Three modes: **system / light / dark**, persisted in `localStorage` key
  `wf-theme`. A small `useTheme` hook + a `ThemeToggle` in the topbar.
- Apply by setting `document.documentElement.dataset.theme` to `light`/`dark`
  (resolving `system` via `prefers-color-scheme`) and `style.colorScheme` to match.
- No flash of the wrong theme: an inline script in `app/layout.tsx` reads `localStorage` +
  `prefers-color-scheme` and sets the theme on `<html>` before first paint.

## Rules for implementation

- Change styling and, where needed, small markup or className edits. Do not
  change component logic, data flow, the IR, or the API contract.
- Use tokens everywhere; no hard-coded colours in components.
- Both themes must pass AA contrast; focus must be visible in both.
