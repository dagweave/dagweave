"use client";

import { useEffect, useRef } from "react";

// Open dialogs, oldest first. The run view opens on top of the runs modal,
// so without this one Escape would close both at once.
const open: object[] = [];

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

  useEffect(() => {
    const token = {};
    open.push(token);
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && open[open.length - 1] === token) close.current();
    };
    document.addEventListener("keydown", onKey);
    const opener = document.activeElement;
    panel.current?.focus();
    return () => {
      document.removeEventListener("keydown", onKey);
      open.splice(open.indexOf(token), 1);
      if (opener instanceof HTMLElement) opener.focus();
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
