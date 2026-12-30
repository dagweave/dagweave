"use client";

import { useCan, VIEW_ONLY_NOTE, VIEW_ONLY_RUN_NOTE, VIEW_ONLY_SOME_NOTE } from "./useCan";

type Props = {
  id?: string;
  viewOnly?: boolean;
  // They may run the workflow on screen.
  canRun?: boolean;
  // They may run some of the workflows listed.
  someRun?: boolean;
};

// One line under a page header for someone who cannot run or change things. It renders
// only once the capability read has answered, so an editor never sees it flash.
export function ViewOnlyNote({ id, viewOnly, canRun, someRun }: Props) {
  const { ready, can } = useCan();
  if (!(viewOnly ?? (ready && !can.write))) return null;
  return (
    <p className="view-only-note" role="status" id={id}>
      {canRun ? VIEW_ONLY_RUN_NOTE : someRun ? VIEW_ONLY_SOME_NOTE : VIEW_ONLY_NOTE}
    </p>
  );
}
