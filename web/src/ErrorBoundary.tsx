"use client";

import { Component, type ReactNode } from "react";

// React unwinds to whichever boundary catches a throw, so without one of our
// own the nearest is Next's root and the whole editor goes with
// any component that reads a field that is not there. This keeps a throw inside
// the subtree that threw. Where these sit is the decision, not the class.
type Props = { fallback: ReactNode; children: ReactNode };

export class ErrorBoundary extends Component<Props, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(err: unknown) {
    // Contained is not swallowed; nothing else records this.
    console.error(err);
  }

  render() {
    return this.state.failed ? this.props.fallback : this.props.children;
  }
}

// What a contained panel leaves on screen. `what` names the panel that went,
// because the reader's next move depends on which one it was, and `onClose`
// belongs to whatever state opened it: a fallback that cannot be dismissed
// turns one panel's crash into an overlay parked over the canvas for good.
export function PanelFallback({
  title,
  what,
  onClose,
}: {
  title: string;
  what: string;
  onClose: () => void;
}) {
  return (
    <div className="modal-backdrop">
      <div className="modal code" role="dialog" aria-modal="true" aria-label={title}>
        <div className="code-header">
          <h2>{title}</h2>
          <div className="code-actions">
            <button onClick={onClose}>Close</button>
          </div>
        </div>
        <p className="modal-error">
          {what} couldn't be shown. The rest of the editor still works.
        </p>
      </div>
    </div>
  );
}
