"use client";

import { createContext, useContext, useEffect } from "react";

// A pane that holds something it cannot get back (a token shown once, recovery codes) says so here,
// and the Settings list asks before it moves to another pane.
export const LeaveGuardContext = createContext<(message: string | null) => void>(() => {});

export function useLeaveGuard(message: string | null) {
  const set = useContext(LeaveGuardContext);
  useEffect(() => {
    set(message);
    return () => set(null);
  }, [set, message]);
}
