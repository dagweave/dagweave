"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import type { Can } from "./types";

// Until the answer arrives, or if it never does, nothing is gated: the server is
// the authority and a failed read must not lock a signed-in person out of a button.
const everything: Can = { create: true, write: true, run: true, delete: true, manage: true };

let cached: Promise<Can | null> | null = null;

// The active team's capabilities, read once per page load from GET /api/teams. A team
// switch reloads the page, so the cache never outlives the team it was read for.
function read(): Promise<Can | null> {
  if (!cached) {
    cached = api
      .listTeams()
      .then(({ teams, activeTeamId }) => teams.find((t) => t.id === activeTeamId)?.can ?? null)
      .catch(() => null);
  }
  return cached;
}

// status is "ready" only when the server answered with capabilities. A failed read, and a
// server with teams off, are "failed": the page gates nothing and says nothing about roles.
export function useCan(): { status: "loading" | "ready" | "failed"; ready: boolean; can: Can } {
  const [state, setState] = useState<Can | null | undefined>(undefined);
  useEffect(() => {
    let live = true;
    void read().then((c) => live && setState(c));
    return () => {
      live = false;
    };
  }, []);
  const status = state === undefined ? "loading" : state === null ? "failed" : "ready";
  return { status, ready: status === "ready", can: state ?? everything };
}

export const VIEW_ONLY_RUN_NOTE =
  "You can run this workflow but not change it. Ask an admin of this team for the Editor role to change it.";

export const VIEW_ONLY_SOME_NOTE =
  "You can run some workflows but not change them. Ask an admin of this team for the Editor role to change them.";

// Said beside a Delete the reader is not offered. An admin, an owner or a Can edit share on the one object holds it.
export const ASK_TO_DELETE = "Ask an admin or owner to delete this.";

// The one wording for what a viewer cannot do: to is the thing the role would let them do.
export const askForEditor = (to: string) => `Ask an admin of this team for the Editor role to ${to}.`;
export const viewOnlyNote = (to: string) => `View only. ${askForEditor(to)}`;

export const VIEW_ONLY_NOTE = viewOnlyNote("run or change things");

// A run waiting for approval names who can decide, since the useful step is to tell one of them.
export const VIEW_ONLY_WAITING = "View only: an editor, admin or owner of this team can approve or reject it.";
