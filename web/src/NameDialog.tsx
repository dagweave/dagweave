// Asked when a workflow still called "Untitled workflow" is about to be left behind,
// so its row in Workflows can be found later. Not a ConfirmDialog: it has two ways
// forward and a labelled field with an error line.
"use client";

import { useEffect, useRef, useState } from "react";
import { useDialog } from "./useDialog";

export function NameDialog({
  onSave,
  onLeave,
  onClose,
}: {
  // Rejects with the server's message when the rename fails.
  onSave: (name: string) => Promise<void>;
  onLeave: () => void;
  onClose: () => void;
}) {
  const [value, setValue] = useState("Untitled workflow");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const dialog = useDialog(onClose);
  const field = useRef<HTMLInputElement>(null);
  const title = "Name this workflow";

  // Runs after useDialog's own focus call, so the field wins.
  useEffect(() => {
    field.current?.focus();
    field.current?.select();
  }, []);

  async function save() {
    const trimmed = value.trim();
    if (!trimmed || saving) return;
    setSaving(true);
    setError("");
    try {
      await onSave(trimmed);
      onClose();
    } catch (e) {
      setSaving(false);
      setError(`Couldn't rename. ${e instanceof Error ? e.message : String(e)}`);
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
      <div className="confirm-dialog" role="dialog" aria-modal="true" aria-label={title} ref={dialog.panel} tabIndex={-1}>
        <h3 className="confirm-title">{title}</h3>
        <p className="confirm-body">It is saved as "Untitled workflow". Give it a name so you can find it in Workflows.</p>
        <form
          className="confirm-form"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <label className="confirm-label">
            Workflow name
            <input
              className="confirm-field"
              ref={field}
              value={value}
              aria-describedby={error ? "name-dialog-error" : undefined}
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
          {error && (
            <p className="expr-error" id="name-dialog-error" role="alert">
              {error}
            </p>
          )}
          <div className="confirm-actions">
            <button
              type="button"
              disabled={saving}
              onClick={() => {
                onClose();
                onLeave();
              }}
            >
              Leave untitled
            </button>
            <button className="primary" type="submit" disabled={saving || !value.trim()}>
              {saving ? "Saving..." : "Save name"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
