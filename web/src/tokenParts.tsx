"use client";

import { useEffect, useId, useState } from "react";
import { api, type ApiToken } from "./api";
import { useCan } from "./useCan";
import { useDialog } from "./useDialog";

// Shared by the personal and team token panels.

// Labels name what the holder can do, not which endpoint carries it.
export const SCOPES: { value: string; label: string }[] = [
  { value: "runs:read", label: "Read runs" },
  // Its own box because a run's phase and duration say far less than what a step printed.
  { value: "runs:logs", label: "Read step logs" },
  { value: "runs:write", label: "Start and stop runs" },
  { value: "runs:artifacts", label: "Open run artifacts" },
  { value: "workflows:read", label: "Read workflows" },
  { value: "workflows:write", label: "Save workflows" },
  { value: "workflows:delete", label: "Delete workflows" },
  { value: "audit:read", label: "Read the audit log" },
  { value: "triggers:read", label: "Read triggers" },
  { value: "triggers:write", label: "Create, edit and delete triggers" },
  { value: "clusters:read", label: "Read clusters" },
  { value: "clusters:write", label: "Remove connectors, machines and data sources" },
  { value: "git:read", label: "Read Git links" },
  { value: "git:write", label: "Link, sync and push to Git" },
  { value: "templates:read", label: "Read WorkflowTemplates and the marketplace" },
  { value: "templates:write", label: "Publish and install WorkflowTemplates" },
  { value: "team:read", label: "Read team settings" },
  { value: "team:write", label: "Manage members, groups, sharing and team settings" },
];

// A value the web app does not know yet still shows, as itself.
export function scopeLabel(value: string): string {
  return SCOPES.find((s) => s.value === value)?.label ?? value;
}

// A list cell: the labels to read, and each raw name on hover for matching the API docs.
export function ScopeCell({
  scopes,
  className,
  label,
}: {
  scopes: string[];
  className?: string;
  // Names the cell on the phone, where the column heads are gone.
  label?: string;
}) {
  const title = scopes
    .map((v) => (scopeLabel(v) === v ? v : `${scopeLabel(v)} (${v})`))
    .join("\n");
  return (
    <span className={className} title={title} data-label={label}>
      {scopes.map(scopeLabel).join(", ") || "—"}
    </span>
  );
}

export const EXPIRY_CHOICES = [
  { days: 30, label: "30 days" },
  { days: 90, label: "90 days" },
  { days: 365, label: "1 year" },
  { days: 0, label: "No expiry" },
];

// Same marks as connectors and triggers: filled is live, the clock means the
// expiry date passed, hollow means someone revoked it. Neither ending is a fault,
// so neither goes red. The only red left in the list is Revoke, which you press.
export const STATE = {
  active: { mark: "◉", word: "ACTIVE", cls: " row-state-on" },
  expired: { mark: "◷", word: "EXPIRED", cls: " row-state-wait" },
  revoked: { mark: "◌", word: "REVOKED", cls: "" },
};

export function tokenState(t: { expiresAt?: string; revokedAt?: string }) {
  const expired =
    !!t.expiresAt && new Date(t.expiresAt).getTime() <= Date.now();
  return {
    dead: !!t.revokedAt || expired,
    state: STATE[t.revokedAt ? "revoked" : expired ? "expired" : "active"],
  };
}

// The scopes the caller can put to use: what their role does, plus what a grant on one of the
// workflows gives them. The server decides every call either way.
function useUsableScopes(): (scope: string) => boolean {
  const { ready, can } = useCan();
  const [granted, setGranted] = useState({ write: false, run: false, delete: false });
  const limited = ready && !(can.write && can.run && can.delete);
  useEffect(() => {
    if (!limited) return;
    let live = true;
    api
      .listWorkflows()
      .then((rows) => {
        if (!live) return;
        setGranted({
          write: rows.some((w) => w.can?.write),
          run: rows.some((w) => w.can?.run),
          delete: rows.some((w) => w.can?.delete),
        });
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [limited]);
  return (scope) => {
    switch (scope) {
      case "runs:write":
        return can.run || granted.run;
      case "workflows:write":
        return can.write || granted.write;
      case "workflows:delete":
        return can.delete || granted.delete;
      case "triggers:write":
      case "git:write":
      case "templates:write":
      case "clusters:write":
        return can.write;
      case "audit:read":
      case "team:write":
        return can.manage;
      default:
        return true;
    }
  };
}

export function ScopePicker({
  scopes,
  onChange,
  label,
}: {
  scopes: string[];
  onChange: (next: string[]) => void;
  label?: string;
}) {
  const usable = useUsableScopes();
  const auditHint = useId();
  // A scope already ticked stays listed, so it can be unticked.
  const shown = SCOPES.filter((s) => usable(s.value) || scopes.includes(s.value));
  return (
    <div className="token-scopes" role="group" aria-label={label ?? "Scopes"}>
      {shown.length < SCOPES.length && (
        <p className="modal-hint token-scopes-note">Your role limits what this token can do.</p>
      )}
      {shown.map((s) => {
        const box = (
        <label key={s.value} title={s.value}>
          <input
            type="checkbox"
            aria-describedby={s.value === "audit:read" ? auditHint : undefined}
            checked={scopes.includes(s.value)}
            onChange={() =>
              onChange(
                scopes.includes(s.value)
                  ? scopes.filter((v) => v !== s.value)
                  : [...scopes, s.value],
              )
            }
          />
          {s.label}
        </label>
        );
        if (s.value !== "audit:read") return box;
        return (
          <div key={s.value}>
            {box}
            <p className="modal-hint token-scope-hint" id={auditHint}>
              Shows who did what across the team, including email addresses.
            </p>
          </div>
        );
      })}
    </div>
  );
}

// A token's scopes, changed in place. save does the write and the refresh after it.
export type ScopeEdit = {
  // A trust rule is edited through here too, so only what the dialog reads.
  token: Pick<ApiToken, "name" | "scopes">;
  save: (scopes: string[]) => Promise<void>;
  // Replaces the reconnect note, which is about a token an MCP client holds.
  note?: string;
};

export function EditScopesDialog({
  edit,
  onClose,
}: {
  edit: ScopeEdit;
  onClose: () => void;
}) {
  const [scopes, setScopes] = useState(edit.token.scopes);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const dialog = useDialog(onClose);
  const title = `Edit scopes for ${edit.token.name || "this token"}`;

  // A refused save keeps the dialog open with the ticks as they were left.
  async function save() {
    setSaving(true);
    setError(null);
    try {
      await edit.save(scopes);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setSaving(false);
    }
  }

  return (
    <div
      className="confirm-overlay"
      onPointerDown={dialog.backdrop.onPointerDown}
      onClick={(e) => {
        e.stopPropagation();
        dialog.backdrop.onClick(e);
      }}
    >
      <div
        className="confirm-dialog token-scope-edit"
        role="dialog"
        aria-modal="true"
        aria-label={title}
        ref={dialog.panel}
        tabIndex={-1}
      >
        <h3 className="confirm-title">{title}</h3>
        <p className="confirm-body">
          {edit.note ??
            "An MCP client reads its tool list when it connects, so reconnect it to see the tools the new scopes allow."}
        </p>
        {error && <p className="modal-error">{error}</p>}
        <form
          className="confirm-form"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <ScopePicker scopes={scopes} onChange={setScopes} />
          <div className="confirm-actions">
            <button type="button" onClick={onClose} disabled={saving}>
              Cancel
            </button>
            <button
              className="primary"
              type="submit"
              disabled={saving || scopes.length === 0}
            >
              {saving ? "Saving…" : "Save scopes"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

// Absolute local date, compact: "14 Jul".
export function fmtDate(iso: string): string {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleDateString(undefined, {
    day: "numeric",
    month: "short",
    year: "numeric",
  });
}
