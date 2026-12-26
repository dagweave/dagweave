"use client";

import { useCan, VIEW_ONLY_NOTE } from "./useCan";

// One line under a page header for someone who cannot run or change things. It renders
// only once the capability read has answered, so an editor never sees it flash.
export function ViewOnlyNote({ id, viewOnly }: { id?: string; viewOnly?: boolean }) {
  const { ready, can } = useCan();
  if (!(viewOnly ?? (ready && !can.write))) return null;
  return (
    <p className="view-only-note" role="status" id={id}>
      {VIEW_ONLY_NOTE}
    </p>
  );
}
