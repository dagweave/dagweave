"use client";

import { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { api, ApiError } from "./api";
import { RELATION_LABEL } from "./ShareModal";
import { DependentTriggers, runPlace, shareTaker, TakerOptions, takersFrom, ViewerNote, type Taker } from "./ShareTaker";
import { routePath } from "./route";
import type { DependentTrigger, MemberRemoval, MemberShare, TeamMember } from "./types";
import { useDialog } from "./useDialog";

type Loaded = { removal: MemberRemoval; takers: Taker[] };
type Row = MemberShare & { triggers?: DependentTrigger[] };

const TYPE_WORD: Record<MemberShare["objectType"], string> = {
  workflow: "Workflow",
  template: "Template",
  connector: "Cluster",
  namespace: "Namespace",
};

// A picker whose chosen taker is no longer on the team. Not "", which on an optional row means delete.
const GONE = "gone";

function keyOf(s: MemberShare): string {
  return `${s.objectType}/${s.objectId}/${s.relation}`;
}

function rowsOf({ blocking, shares }: MemberRemoval): { required: Row[]; others: Row[] } {
  const required = new Set(blocking.map(keyOf));
  return { required: blocking, others: shares.filter((s) => !required.has(keyOf(s))) };
}

// What a group gives access to, which deleting it takes away. Delete stays usable if this can't be read.
export function GroupAccess({
  teamId,
  groupId,
  title = "This group gives access to:",
  empty = "Nothing is shared with this group.",
}: {
  teamId: string;
  groupId: string;
  title?: string;
  empty?: string;
}) {
  const [shares, setShares] = useState<MemberShare[] | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    api.getGroupAccess(teamId, groupId).then(
      (got) => setShares(got.shares),
      () => setFailed(true),
    );
  }, [teamId, groupId]);
  if (!shares?.length) {
    let text = "Checking what this group gives access to…";
    if (shares) text = empty;
    if (failed) text = "Couldn't read what this group gives access to.";
    return (
      <p className="confirm-body" role="status">
        {text}
      </p>
    );
  }
  return (
    <div className="confirm-details">
      <p className="confirm-body">{title}</p>
      <ul>
        {shares.map((s) => (
          <li key={keyOf(s)}>
            {s.relation === "dispatcher"
              ? `${runPlace(s)} · Permission to run`
              : `${s.name} · ${TYPE_WORD[s.objectType]} · ${RELATION_LABEL[s.relation]}`}
          </li>
        ))}
      </ul>
    </div>
  );
}

// Removing somebody deletes what was shared with them by name, so this shows all of it first. A run
// permission that a trigger needs has to get a new holder before Remove does anything.
export function RemoveMemberDialog({
  teamId,
  member,
  onClose,
  onRemoved,
}: {
  teamId: string;
  member: TeamMember;
  onClose: () => void;
  onRemoved: () => void;
}) {
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  const [loadError, setLoadError] = useState("");
  const [choices, setChoices] = useState<Record<string, Taker>>({});
  const [error, setError] = useState("");
  const [running, setRunning] = useState(false);
  const latest = useRef(0);
  const id = useId();
  // Closing while it runs would hide a refusal.
  const dialog = useDialog(() => {
    if (!running) onClose();
  });

  // Null when a later read replaced this one.
  async function read(): Promise<Loaded | null> {
    const mine = ++latest.current;
    const [removal, members, groups] = await Promise.all([
      api.getMemberRemoval(teamId, member.userId),
      api.listMembers(teamId),
      api.listGroups(teamId).catch((e) => {
        // A deployment without groups.
        if (e instanceof ApiError && e.status === 404) return [];
        throw e;
      }),
    ]);
    if (mine !== latest.current) return null;
    const next = { removal, takers: takersFrom(members.filter((m) => m.userId !== member.userId), groups) };
    setLoaded(next);
    setLoadError("");
    return next;
  }

  async function load() {
    setLoadError("");
    try {
      return await read();
    } catch (e) {
      setLoaded(null);
      setLoadError(e instanceof Error ? e.message : String(e));
      return null;
    }
  }

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Back from the tab where a trigger was paused or deleted. The list shown stays if this read fails.
  const canRefresh = loaded !== null && !running;
  useEffect(() => {
    if (!canRefresh) return;
    const refresh = () => void read().catch(() => {});
    window.addEventListener("focus", refresh);
    return () => window.removeEventListener("focus", refresh);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [canRefresh]);

  function valueIn(takers: Taker[], row: Row): string {
    const chosen = choices[keyOf(row)];
    if (!chosen) return "";
    return takers.some((t) => t.value === chosen.value) ? chosen.value : GONE;
  }

  // The rows Remove waits for.
  function gapsIn({ removal, takers }: Loaded): Row[] {
    const { required, others } = rowsOf(removal);
    return [
      ...required.filter((r) => ["", GONE].includes(valueIn(takers, r))),
      ...others.filter((r) => valueIn(takers, r) === GONE),
    ];
  }

  const { required, others } = loaded ? rowsOf(loaded.removal) : { required: [], others: [] };
  const tokens = loaded?.removal.tokens ?? [];
  const gaps = loaded ? gapsIn(loaded) : [];
  const listed = required.length + others.length;
  const selectId = (row: Row) => `${id}-${keyOf(row)}`;

  async function remove() {
    if (!loaded || running) return;
    if (gaps.length > 0) {
      document.getElementById(selectId(gaps[0]))?.focus();
      return;
    }
    setRunning(true);
    setError("");
    try {
      await api.removeMember(
        teamId,
        member.userId,
        [...required, ...others].flatMap((row) => {
          const value = valueIn(loaded.takers, row);
          if (!value) return [];
          return [{ objectType: row.objectType, objectId: row.objectId, relation: row.relation, ...shareTaker(value) }];
        }),
      );
    } catch (e) {
      const next = await load();
      // 400 and 404 are about a share or a taker that went away meanwhile.
      const stale = e instanceof ApiError && (e.status === 400 || e.status === 404);
      setError(
        next && (stale || gapsIn(next).length > 0)
          ? `Something changed while this was open, so ${member.email} was not removed. Check the list and try again.`
          : e instanceof Error ? e.message : String(e),
      );
      setRunning(false);
      return;
    }
    onRemoved();
  }

  function row(r: Row) {
    const run = r.relation === "dispatcher";
    const name = run ? runPlace(r) : r.name;
    const allows = r.relation === "dispatcher" ? "Permission to run" : RELATION_LABEL[r.relation];
    const what = run ? `permission to run in ${name}` : `${TYPE_WORD[r.objectType].toLowerCase()} ${name} (${allows})`;
    const value = valueIn(loaded!.takers, r);
    return (
      <li key={keyOf(r)} className="removal-row">
        <span className="removal-name">{name}</span>
        <span className="team-card-meta">{run ? allows : `${TYPE_WORD[r.objectType]} · ${allows}`}</span>
        {r.triggers && <DependentTriggers triggers={r.triggers} />}
        {loaded!.takers.length > 0 && (
          <select
            id={selectId(r)}
            aria-label={`Hand over ${what} to`}
            value={value}
            disabled={running}
            onChange={(e) => {
              const chosen = loaded!.takers.find((t) => t.value === e.target.value);
              const { [keyOf(r)]: _, ...rest } = choices;
              setChoices(chosen ? { ...rest, [keyOf(r)]: chosen } : rest);
            }}
          >
            {value === GONE && (
              <option value={GONE} disabled>
                {choices[keyOf(r)].label} can no longer take this over. Choose again…
              </option>
            )}
            {r.triggers ? (
              <option value="" disabled>
                Choose who takes over…
              </option>
            ) : (
              <option value="">Nobody (delete it)</option>
            )}
            <TakerOptions takers={loaded!.takers} />
          </select>
        )}
        {run && <ViewerNote taker={loaded!.takers.find((t) => t.value === value)} triggers={!!r.triggers} />}
      </li>
    );
  }

  let status = "";
  if (running) status = "Removing…";
  else if (!loaded) status = loadError ? "Nobody can be removed until this list can be read." : "Checking what needs handing over…";
  else if (gaps.length > 0) {
    status = `To remove them, choose who takes over ${gaps.length} more ${gaps.length === 1 ? "permission" : "permissions"}.`;
  }

  // On the body: the settings page lies under the top bar, which would cover the title.
  return createPortal(
    <div className="confirm-overlay" {...dialog.backdrop}>
      <div
        className={`confirm-dialog${listed + tokens.length > 0 ? " removal-dialog" : ""}`}
        role="alertdialog"
        aria-modal="true"
        aria-label={`Remove ${member.email}?`}
        aria-describedby={`${id}-body`}
        ref={dialog.panel}
        tabIndex={-1}
      >
        <h3 className="confirm-title">Remove {member.email}?</h3>
        <p className="confirm-body" id={`${id}-body`}>
          They lose access to this team&apos;s workflows right away. They also leave this team&apos;s groups.
        </p>
        <p className="confirm-body">
          Triggers belong to the team, so any they created stay on. You can pause or delete them on the{" "}
          <a href={routePath({ page: "triggers" })} target="_blank" rel="noreferrer">
            Triggers page
          </a>
          .
        </p>
        {listed + tokens.length > 0 && (
          <div className="confirm-details">
            {required.length > 0 && (
              <section className="removal-required">
                <h4>Hand these over first</h4>
                <p className="modal-hint">
                  These triggers run with this person&apos;s permission. Choose who takes it over so they
                  keep running, or pause or delete them.
                </p>
                {loaded!.takers.length === 0 && (
                  <p className="modal-hint">
                    <strong>Nobody else is on this team to take them over. Invite someone first.</strong>
                  </p>
                )}
                <ul>{required.map(row)}</ul>
              </section>
            )}
            {others.length > 0 && (
              <section className="removal-others">
                <h4>Also shared with them</h4>
                {loaded!.takers.length > 0 && <p className="modal-hint">Optional. Choose who gets the same access.</p>}
                <ul>{others.map(row)}</ul>
              </section>
            )}
            {tokens.length > 0 && (
              <section className="removal-tokens">
                <h4>Their API tokens for this team</h4>
                <p className="modal-hint">These stop working, and so does anything that uses them.</p>
                <ul>
                  {tokens.map((t) => (
                    <li key={t.id}>{t.name}</li>
                  ))}
                </ul>
              </section>
            )}
          </div>
        )}
        {listed > 0 && (
          <p className="confirm-body">
            <strong>
              Everything you don&apos;t hand over is deleted for good. Adding this person back does not restore it.
            </strong>{" "}
            Only their access is deleted, not the workflows or clusters.
          </p>
        )}
        {loadError && (
          <p className="modal-error" role="alert">
            Couldn&apos;t read what this person has. {loadError}{" "}
            <button onClick={() => void load()}>Try again</button>
          </p>
        )}
        {error && <p className="modal-error" role="alert">{error}</p>}
        <p className="modal-hint removal-status" id={`${id}-status`} role="status">
          {status}
        </p>
        <div className="confirm-actions">
          <button onClick={onClose} disabled={running}>
            Cancel
          </button>
          {/* Not disabled: Tab would skip it, and nobody would hear why it is off. */}
          <button
            className="confirm-go"
            aria-disabled={!loaded || running || gaps.length > 0}
            aria-describedby={`${id}-status`}
            onClick={() => void remove()}
          >
            Remove
          </button>
        </div>
      </div>
    </div>,
    document.body,
  );
}
