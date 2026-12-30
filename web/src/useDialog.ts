"use client";

import { useEffect, useRef } from "react";

// Open dialogs, oldest first. The run view opens on top of the runs modal,
// so without this one Escape would close both at once.
const open: object[] = [];

// The menu button last pressed, for a dialog opened from one of its items.
let menuTrigger: HTMLElement | null = null;
let menuClickAt = 0;
if (typeof document !== "undefined") {
  document.addEventListener(
    "click",
    (e) => {
      const t = (e.target as Element | null)?.closest?.<HTMLElement>('[aria-haspopup="menu"]');
      if (t) {
        menuTrigger = t;
        menuClickAt = Date.now();
      }
    },
    true,
  );
}

const FOCUSABLE =
  'a[href], button:not(:disabled), input:not(:disabled):not([type="hidden"]), select:not(:disabled), textarea:not(:disabled), [contenteditable="true"], [tabindex]:not([tabindex="-1"])';

// Tab and Shift+Tab wrap inside the panel instead of reaching the page behind it.
function trapTab(e: KeyboardEvent, panel: HTMLElement) {
  const stops = [...panel.querySelectorAll<HTMLElement>(FOCUSABLE)].filter((el) => el.offsetParent !== null);
  if (stops.length === 0) {
    e.preventDefault();
    return;
  }
  const first = stops[0];
  const last = stops[stops.length - 1];
  const at = document.activeElement;
  if (!panel.contains(at) || (e.shiftKey && (at === first || at === panel))) {
    e.preventDefault();
    last.focus();
  } else if (!e.shiftKey && at === last) {
    e.preventDefault();
    first.focus();
  }
}

// Overlay plumbing for the full-page modals: Escape, and the backdrop. A click
// on the backdrop dismisses only when the press started there, because a drag that
// begins on text inside the modal and releases outside it lands a click on the
// backdrop. On the run view that would close the modal on selecting a stack trace
// and throw away the expansion, the scroll position and the selection.
export function useDialog(onClose: () => void) {
  const panel = useRef<HTMLDivElement>(null);
  const pressedBackdrop = useRef(false);
  // Bound once on mount; rebinding would reorder the stack on every fresh onClose.
  const close = useRef(onClose);
  close.current = onClose;
  // Read while rendering: a field the dialog autofocuses has taken focus by the time effects run.
  const opened = useRef<Element | null>(typeof document === "undefined" ? null : document.activeElement);

  useEffect(() => {
    const token = {};
    open.push(token);
    const onKey = (e: KeyboardEvent) => {
      if (open[open.length - 1] !== token) return;
      if (e.key === "Escape") close.current();
      if (e.key === "Tab" && panel.current) trapTab(e, panel.current);
    };
    document.addEventListener("keydown", onKey);
    // A menu item is gone once its menu closes, so fall back to the trigger that opened it.
    const opener = opened.current;
    const trigger = Date.now() - menuClickAt < 1000 ? menuTrigger : null;
    // A field the dialog autofocuses keeps the focus it took.
    if (!panel.current?.contains(document.activeElement)) panel.current?.focus();
    return () => {
      document.removeEventListener("keydown", onKey);
      open.splice(open.indexOf(token), 1);
      if (opener instanceof HTMLElement && opener.isConnected && opener !== document.body) opener.focus();
      else if (trigger?.isConnected) trigger.focus();
    };
  }, []);

  return {
    panel,
    backdrop: {
      onPointerDown: (e: React.PointerEvent) => {
        pressedBackdrop.current = e.target === e.currentTarget;
      },
      onClick: (e: React.MouseEvent) => {
        if (pressedBackdrop.current && e.target === e.currentTarget) onClose();
      },
    },
  };
}

// A settings pane is a page, not an overlay: no backdrop, no Escape, no focus trap. The panel ref
// stays so a pane keeps the same markup as the dialog it replaced.
export function usePane() {
  return { panel: useRef<HTMLDivElement>(null) };
}
