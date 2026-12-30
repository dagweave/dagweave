"use client";

import { useRef, useState } from "react";
import { ApiError } from "./api";
import { WORKFLOW_GONE } from "./statusSentence";

// What went wrong in a sentence a person can act on, and the raw text for Details.
export function describeError(e: unknown): { cause: string; raw: string } {
  const raw = e instanceof Error ? e.message : String(e);
  if (e instanceof ApiError) {
    if (e.status >= 500) return { cause: "Dagweave hit a problem on its side. Trying again often works.", raw };
    if (e.status === 403) return { cause: "You don't have access to this.", raw };
    if (e.status === 404) return { cause: raw === WORKFLOW_GONE ? raw : "That no longer exists.", raw };
    if (e.status === 429) return { cause: "Too many requests. Wait a moment and try again.", raw };
  }
  if (e instanceof TypeError) {
    return { cause: "Can't reach Dagweave. Check your connection and try again.", raw };
  }
  const sentence = /^[A-Z][^]*[.!]$/.test(raw.trim()) && raw.length < 140;
  return { cause: sentence ? raw.trim() : "Something went wrong.", raw };
}

// A 4xx is the request itself being refused: asking again changes nothing.
function retryable(e: unknown): boolean {
  return !(e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 429);
}

// A failed load or action, in place of the surface that would have shown its result.
// onRetry resolves true when the retry worked; the block then unmounts with its parent.
export function ErrorState({
  title,
  error,
  onRetry,
  compact,
  note,
  recoverFocus,
}: {
  title: string;
  error: unknown;
  onRetry?: () => Promise<boolean>;
  compact?: boolean;
  note?: string;
  // Selector of the heading the retry's result lands under; it takes focus once the block is gone.
  recoverFocus?: string;
}) {
  const { cause, raw } = describeError(error);
  const [trying, setTrying] = useState(false);
  const [again, setAgain] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  const offline = error instanceof TypeError;
  const canRetry = !!onRetry && retryable(error);

  const retry = async () => {
    if (trying || !onRetry) return;
    setTrying(true);
    setAgain(false);
    try {
      const ok = await onRetry();
      if (!ok) setAgain(true);
      else if (recoverFocus) {
        requestAnimationFrame(() => {
          const el = document.querySelector<HTMLElement>(recoverFocus);
          if (el) {
            if (!el.hasAttribute("tabindex")) el.tabIndex = -1;
            el.focus();
          }
        });
      }
    } finally {
      setTrying(false);
    }
  };

  return (
    <div
      ref={ref}
      className={"error-state" + (compact ? " compact" : "")}
      role="alert"
      tabIndex={-1}
    >
      <p className="error-state-title">{title}</p>
      <p className="error-state-cause">{cause}{note ? " " + note : ""}</p>
      {canRetry && (
        <button
          type="button"
          className="error-state-retry"
          aria-disabled={trying || undefined}
          onClick={retry}
        >
          {trying ? "Trying again…" : "Try again"}
        </button>
      )}
      {again && (
        <p className="error-state-again" role="status">
          {offline ? "Still can't reach Dagweave." : "Still not working."}
        </p>
      )}
      {raw && (
        <details className="error-details">
          <summary>Details</summary>
          <pre>{raw}</pre>
        </details>
      )}
    </div>
  );
}
