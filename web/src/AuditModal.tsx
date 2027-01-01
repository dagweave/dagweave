"use client";

import { Fragment, useCallback, useEffect, useMemo, useState } from "react";
import { api, type AuditQuery } from "./api";
import { usePane } from "./useDialog";
import { fmtAt } from "./runWords";
import { auditSentence, detailsOf } from "./auditSentence";
import type { AuditEvent } from "./types";

type Props = {
  // Opens a row's object where the app has a page for it: a workflow, a run, triggers.
  onOpenObject?: (objectType: string, objectId: string) => void;
};

// The one object the list is narrowed to, and what to call it on the chip.
type ObjectFilter = { type: string; id: string; label: string };

const PAGE = 50;

// Group the server's action names by their namespace ("workflow.publish" ->
// "workflow"), so the dropdown stays navigable without a hand-kept map that
// would drift out of date.
//
// Two of the actions are auth.*: those rows are written against the user, and a
// trail read reaches the reader's own owner as well as the team's, so a reader's
// own sign-ins are on the page and filterable.
function groupActions(actions: string[]): { label: string; actions: string[] }[] {
  const groups = new Map<string, string[]>();
  for (const a of actions) {
    const label = a.split(".")[0] || a;
    const bucket = groups.get(label);
    if (bucket) bucket.push(a);
    else groups.set(label, [a]);
  }
  return [...groups.entries()]
    .map(([label, list]) => ({ label, actions: list }))
    .sort((a, b) => a.label.localeCompare(b.label));
}

// The two actions that also record a decision on a waiting step.
const ACTION_LABEL: Record<string, string> = {
  "run.resume": "run.resume (approve or resume)",
  "run.terminate": "run.terminate (reject or terminate)",
};

// datetime-local yields a local wall-clock string (no zone); toISOString renders
// it back as the RFC3339 the API expects. Empty stays empty.
function toRfc3339(local: string): string | undefined {
  if (!local) return undefined;
  const d = new Date(local);
  return isNaN(d.getTime()) ? undefined : d.toISOString();
}

// Audit log viewer: the team's append-only activity trail,
// newest first. Filterable by action, actor, outcome, reads and a from/to date
// range; paginated by a "before" cursor; exportable to CSV with those filters applied.
export function AuditModal({ onOpenObject }: Props) {
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [action, setAction] = useState("");
  const [actor, setActor] = useState("");
  const [outcome, setOutcome] = useState("");
  const [reads, setReads] = useState<"" | "hide" | "only">("hide");
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [object, setObject] = useState<ObjectFilter | null>(null);
  // Kept in the address, so a reload or a shared link asks the same question.
  const [named, setNamed] = useState(() => new URLSearchParams(window.location.search).get("object") ?? "");
  useEffect(() => {
    const url = new URL(window.location.href);
    if (named) url.searchParams.set("object", named);
    else url.searchParams.delete("object");
    window.history.replaceState(window.history.state, "", url);
  }, [named]);
  const [open, setOpen] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Distinct from a generic error: the audit log is not available here.
  // The action filter's options, read off the trail and not a copy of them.
  const [actions, setActions] = useState<string[]>([]);

  const dialog = usePane();

  const clearFilters = () => {
    setAction("");
    setActor("");
    setNamed("");
    setOutcome("");
    setObject(null);
    setReads("hide");
    setFrom("");
    setTo("");
  };

  // The current filter set as an API query (before/limit added per call).
  const filters = useMemo<AuditQuery>(
    () => ({
      action: action || undefined,
      actor: actor.trim() || undefined,
      outcome: outcome || undefined,
      objectType: object?.type,
      objectId: object?.id,
      object: named.trim() || undefined,
      reads: reads || undefined,
      from: toRfc3339(from),
      to: toRfc3339(to),
    }),
    [action, actor, outcome, object, named, reads, from, to],
  );

  // Load a page. before === undefined replaces the list (initial / filter
  // change); a cursor appends (load more).
  const loadPage = useCallback(
    async (q: AuditQuery, before?: string) => {
      setLoading(true);
      setError(null);
      try {
        const page = await api.getAudit({ ...q, before, limit: PAGE });
        setEvents((prev) => (before ? [...prev, ...page] : page));
        setHasMore(page.length === PAGE);
      } catch (e) {
        setError(e instanceof Error ? e.message : String(e));
      } finally {
        setLoading(false);
      }
    },
    [],
  );

  // Refetch from the top whenever a filter changes. Debounced so typing in the
  // actor field doesn't fire a request per keystroke.
  useEffect(() => {
    const id = setTimeout(() => void loadPage(filters), 250);
    return () => clearTimeout(id);
  }, [filters, loadPage]);

  // Best-effort: the dropdown falls back to "All actions" if this fails.
  useEffect(() => {
    api
      .getAuditActions()
      .then(setActions)
      .catch(() => setActions([]));
  }, []);

  return (
    <div className="settings-pane">
      <div
        className="modal code"
        role="region"
        aria-label="Audit log"
        tabIndex={-1}
        ref={dialog.panel}
      >
        <div className="code-header">
          <h2>Audit log</h2>
          <div className="code-actions">
            <button
              onClick={() =>
                api.exportAuditCsv(filters).catch((e) =>
                  setError(e instanceof Error ? e.message : String(e)),
                )
              }
              disabled={events.length === 0}
              title="Every row these filters match, not just the ones loaded here"
            >
              Export CSV
            </button>
          </div>
        </div>

        <div className="audit-filters">
          <select
            aria-label="Action"
            value={action}
            onChange={(e) => setAction(e.target.value)}
          >
            <option value="">All actions</option>
            {groupActions(actions).map((g) => (
              <optgroup key={g.label} label={g.label}>
                {g.actions.map((a) => (
                  <option key={a} value={a}>
                    {ACTION_LABEL[a] ?? a}
                  </option>
                ))}
              </optgroup>
            ))}
          </select>
          <select
            aria-label="Outcome"
            value={outcome}
            onChange={(e) => setOutcome(e.target.value)}
          >
            <option value="">Any outcome</option>
            <option value="success">success</option>
            <option value="denied">denied</option>
            <option value="failure">failure</option>
          </select>
          <select
            aria-label="Reads"
            value={reads}
            onChange={(e) => setReads(e.target.value as "" | "hide" | "only")}
          >
            <option value="hide">Changes only</option>
            <option value="">Changes and reads</option>
            <option value="only">Only reads</option>
          </select>
          <input
            type="text"
            aria-label="Actor"
            placeholder="Actor: email or token name"
            value={actor}
            onChange={(e) => setActor(e.target.value)}
          />
          <input
            type="text"
            aria-label="Workflow or object"
            placeholder="Workflow or object: name or id"
            value={named}
            onChange={(e) => setNamed(e.target.value)}
          />
          <label>
            From
            <input
              type="datetime-local"
              value={from}
              onChange={(e) => setFrom(e.target.value)}
            />
          </label>
          <label>
            To
            <input
              type="datetime-local"
              value={to}
              onChange={(e) => setTo(e.target.value)}
            />
          </label>
        </div>

        <p className="modal-hint audit-tz">
          Times are in your time zone, {localZone()}. From and To use it too.
        </p>

        {object && (
          <p className="modal-hint audit-object-filter">
            Only events about {object.label}.{" "}
            <button type="button" className="link-button" onClick={() => setObject(null)}>
              Show everything
            </button>
          </p>
        )}

        {error && (
          <p className="modal-error" role="alert">
            {error}{" "}
            {events.length === 0 && (
              <button type="button" className="link-button" onClick={() => void loadPage(filters)}>
                Try again
              </button>
            )}
          </p>
        )}

        {events.length === 0 && !loading && !error ? (
          action || actor.trim() || named.trim() || outcome || object || reads !== "hide" || from || to ? (
            <p className="modal-hint">
              No events match these filters.{" "}
              <button type="button" className="link-button" onClick={clearFilters}>
                Clear filters
              </button>
            </p>
          ) : (
            <p className="modal-hint">No audit events yet.</p>
          )
        ) : (
          <ul className="workflow-list audit-list">
            <li className="audit-row audit-head">
              <span className="audit-when">When</span>
              <span className="audit-actor">Actor</span>
              <span className="audit-action">Action</span>
              <span className="audit-object">Object</span>
              <span className="audit-outcome">Outcome</span>
            </li>
            {events.map((e) => (
              <Fragment key={e.id}>
                <AuditRow
                  event={e}
                  open={open === e.id}
                  onToggle={() => setOpen(open === e.id ? null : e.id)}
                />
                {open === e.id && (
                  <AuditDetail
                    event={e}
                    onOpenObject={onOpenObject}
                    onHistory={
                      object?.id === e.objectId
                        ? undefined
                        : () => setObject({ type: e.objectType!, id: e.objectId!, label: objectLabel(e) })
                    }
                  />
                )}
              </Fragment>
            ))}
          </ul>
        )}

        {hasMore && (
          <button
            className="exec-more"
            disabled={loading}
            onClick={() =>
              void loadPage(filters, events[events.length - 1]?.occurredAt)
            }
          >
            {loading ? "Loading…" : "Load more"}
          </button>
        )}
      </div>
    </div>
  );
}

function AuditRow({
  event,
  open,
  onToggle,
}: {
  event: AuditEvent;
  open: boolean;
  onToggle: () => void;
}) {
  const sentence = auditSentence(event);
  return (
    <li className={`audit-row${open ? " open" : ""}`} onClick={onToggle}>
      <button
        type="button"
        className="audit-when"
        aria-expanded={open}
        aria-label={sentence ? `${sentence}, ${fmtAt(event.occurredAt, true)}` : `Details of ${event.action} at ${fmtAt(event.occurredAt, true)}`}
      >
        {fmtAt(event.occurredAt, true)}
      </button>
      <span className="audit-actor">
        <span>{actorLabel(event)}</span>
        <span className="audit-credential">{credentialLabel(event)}</span>
      </span>
      <span className="audit-action">
        {event.action}
        {event.read && <span className="audit-read-mark"> (read)</span>}
      </span>
      <span className="audit-object">
        {sentence || (event.objectType ? objectLabel(event) : "—")}
      </span>
      <span className={`phase-tag phase-tag-${event.outcome.toUpperCase()}`}>
        {event.outcome}
      </span>
    </li>
  );
}

// Everything the row had no room for: the full object id, where the call came
// from, why a refusal was refused, and the event's own details.
function AuditDetail({
  event,
  onOpenObject,
  onHistory,
}: {
  event: AuditEvent;
  onOpenObject?: (objectType: string, objectId: string) => void;
  onHistory?: () => void;
}) {
  const [copied, setCopied] = useState<"" | "yes" | "no">("");
  const details = detailsOf(event);
  const reason = typeof details.reason === "string" ? details.reason : "";
  const canOpen = !!onOpenObject && !!event.objectId && opensTo(event) !== "";
  return (
    <li className="audit-detail">
      <dl>
        {event.objectType && (
          <>
            <dt>Object</dt>
            <dd>
              <span>{objectLabel(event)}</span>
              {event.objectId && (
                <>
                  <code className="audit-object-id">{event.objectId}</code>
                  <button
                    type="button"
                    className="link-button"
                    onClick={() =>
                      navigator.clipboard
                        .writeText(event.objectId ?? "")
                        .then(() => setCopied("yes"), () => setCopied("no"))
                    }
                  >
                    {copied === "yes" ? "Copied" : copied === "no" ? "Couldn't copy" : "Copy id"}
                  </button>
                  {canOpen && (
                    <button
                      type="button"
                      className="link-button"
                      onClick={() => onOpenObject!(event.objectType!, event.objectId!)}
                    >
                      {opensTo(event)}
                    </button>
                  )}
                  {onHistory && (
                    <button type="button" className="link-button" onClick={onHistory}>
                      Every event about it
                    </button>
                  )}
                </>
              )}
            </dd>
          </>
        )}
        {event.outcome === "denied" && (
          <>
            <dt>Refused because</dt>
            <dd>{reason ? reasonWords(reason) : "The row doesn't say."}</dd>
          </>
        )}
        <dt>From IP</dt>
        <dd>{event.actorIp || "Not recorded"}</dd>
        {event.actorTokenId && (
          <>
            <dt>Token</dt>
            <dd>
              {event.actorTokenName ? `${event.actorTokenName} ` : ""}
              <code>{event.actorTokenId}</code>
            </dd>
          </>
        )}
        {Object.keys(details).length > 0 && (
          <>
            <dt>Details</dt>
            <dd>
              <pre className="audit-details-json">{JSON.stringify(details, null, 2)}</pre>
            </dd>
          </>
        )}
      </dl>
    </li>
  );
}

// The object as a person would name it: its name, else what it was and a short id.
function objectLabel(event: AuditEvent): string {
  const type = TYPE_WORDS[event.objectType ?? ""] ?? event.objectType;
  if (event.objectName) return `${type} ${event.objectName}`;
  if (!event.objectDeleted) return `${type} ${short(event.objectId)}`;
  // A token is revoked, never deleted.
  const what = event.objectType === "api_token" ? "an API token" : `a deleted ${type}`;
  return `${what} whose name is not known (${short(event.objectId)})`;
}

const TYPE_WORDS: Record<string, string> = { connector: "cluster" };

// The link a row's object gets, or "" where the app has no page for it or it is gone.
function opensTo(event: AuditEvent): string {
  switch (event.objectType) {
    case "workflow":
      return event.action === "workflow.delete" ? "" : "Open workflow";
    case "run":
      return event.objectDeleted ? "" : "Open run";
    case "trigger":
      return "Open triggers";
    default:
      return "";
  }
}

// The refusal codes a person is most likely to be reading, in words. Anything else shows its code.
const REASONS: Record<string, string> = {
  rbac_denied: "Their role on the team doesn't allow it.",
  impersonation_read_only: "A support session can only read.",
  not_owned: "It belongs to someone else.",
  not_found: "Nothing they can open has this ID.",
  invalid_scope: "It asked for a scope that doesn't exist.",
  bad_password: "Wrong password.",
  sso_enforced: "The team requires single sign-on.",
  attempts_exhausted: "Too many wrong codes in a row.",
};

function reasonWords(code: string): string {
  return REASONS[code] ?? code.replaceAll("_", " ");
}

// Who acted. An event with no actor email was not raised by a person (a
// connector enrolling itself, api/connector_service.go auditEnroll, a group
// sync removing a member with their machines and shares, or the server cleaning
// up shares as it starts), so it is named by the component. The source IP the event also carries says
// where from, not who, and on a local cluster it renders as "::1".
function actorLabel(event: AuditEvent): string {
  if (event.actorEmail) return event.actorEmail;
  return event.action.startsWith("connector.") ? "Cluster" : "System";
}

// How the actor got in, which the email above cannot say: an assistant holding a
// token and the person who minted it resolve to the same address, so without this
// line the two are the same row. The token is named and not only marked,
// because "the token called CI deploy, held by tim@" is a different claim from
// either half on its own. The word "token" stays in front of the name so a token
// somebody called "browser" cannot borrow the other label. A row that recorded no
// credential says nothing at all: older rows are in that state, and
// a blank is better than a guess.
function credentialLabel(event: AuditEvent): string {
  if (event.actorCredential === "token") {
    return event.actorTokenName ? `via token "${event.actorTokenName}"` : "via a token";
  }
  return event.actorCredential === "session" ? "via browser" : "";
}

function localZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

function short(id?: string): string {
  if (!id) return "";
  return id.length > 8 ? id.slice(0, 8) : id;
}

