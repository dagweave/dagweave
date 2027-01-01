// The in-panel answer to window.confirm and window.prompt: the same questions,
// styled like the rest of the app and with room to name what is about to happen.
// Both take the action as a callback, so nothing runs until the user answers;
// the browser dialogs block the thread, these do not.
"use client";

import { useEffect, useId, useRef, useState } from "react";
import type { ReactNode } from "react";
import { useDialog } from "./useDialog";

// A destructive action waiting on an answer; reason, when set, adds a text field.
export type Confirmation = {
  title: string;
  body?: string;
  // Drawn above body, for what does not fit one sentence.
  details?: ReactNode;
  action: string;
  // The label for backing out, when "Cancel" would read as the action itself.
  dismiss?: string;
  // Focus the dismiss button on open, for an action nobody should hit by a stray Enter.
  focusDismiss?: boolean;
  reason?: string;
  // An optional multi-line field. What it holds goes to run, as reason's does.
  field?: { label: string; hint?: string; maxLength: number; initial?: string };
  // An opt-in checkbox. With it, the answer goes to option.run(checked) in place of run, and
  // checkedBody replaces body while it is ticked.
  option?: { label: string; checkedBody?: string; run: (checked: boolean) => Promise<void> };
  run?: (reason: string) => Promise<void>;
};

export function ConfirmDialog({
  confirmation,
  onClose,
}: {
  confirmation: Confirmation;
  onClose: () => void;
}) {
  const [reason, setReason] = useState(confirmation.field?.initial ?? "");
  const id = useId();
  const [running, setRunning] = useState(false);
  const [checked, setChecked] = useState(false);
  const dialog = useDialog(onClose);
  const field = useRef<HTMLInputElement>(null);
  const dismissButton = useRef<HTMLButtonElement>(null);

  // Runs after useDialog's own focus call, so the field wins when there is one.
  useEffect(() => {
    field.current?.focus();
    if (confirmation.focusDismiss) dismissButton.current?.focus();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function go() {
    setRunning(true);
    if (confirmation.option) await confirmation.option.run(checked);
    else await confirmation.run?.(reason);
    onClose();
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
      {/* No autofocus on the go button: this is the last stop before something dies. */}
      <div
        className="confirm-dialog"
        role="alertdialog"
        aria-modal="true"
        aria-label={confirmation.title}
        aria-describedby={confirmation.body ? id + "body" : undefined}
        ref={dialog.panel}
        tabIndex={-1}
      >
        <h3 className="confirm-title">{confirmation.title}</h3>
        {confirmation.details}
        {(checked && confirmation.option?.checkedBody ? confirmation.option.checkedBody : confirmation.body) && (
          <p className="confirm-body" id={id + "body"}>{checked && confirmation.option?.checkedBody ? confirmation.option.checkedBody : confirmation.body}</p>
        )}
        {confirmation.option && (
          <label className="confirm-option">
            <input type="checkbox" checked={checked} onChange={(e) => setChecked(e.target.checked)} disabled={running} />{" "}
            {confirmation.option.label}
          </label>
        )}
        {confirmation.reason && (
          <input
            className="confirm-field"
            ref={field}
            value={reason}
            placeholder={confirmation.reason}
            onChange={(e) => setReason(e.target.value)}
          />
        )}
        {confirmation.field && (
          <div className="confirm-label">
            <label htmlFor={id + "field"}>{confirmation.field.label}</label>
            <textarea
              id={id + "field"}
              className="confirm-field"
              rows={3}
              maxLength={confirmation.field.maxLength}
              value={reason}
              aria-describedby={confirmation.field.hint ? id + "hint" : undefined}
              onChange={(e) => setReason(e.target.value)}
              disabled={running}
            />
            {confirmation.field.hint && <span id={id + "hint"}>{confirmation.field.hint}</span>}
          </div>
        )}
        <div className="confirm-actions">
          <button ref={dismissButton} onClick={onClose} disabled={running}>
            {confirmation.dismiss ?? "Cancel"}
          </button>
          <button
            className="confirm-go"
            onClick={() => void go()}
            disabled={running}
          >
            {confirmation.action}
          </button>
        </div>
      </div>
    </div>
  );
}

// A value the action needs before it can run. option adds one opt-in checkbox
// beside the field; allowEmpty is for fields where blank means something.
export type PromptRequest = {
  title: string;
  body?: string;
  label: string;
  action: string;
  initial?: string;
  placeholder?: string;
  option?: string;
  // Radio choices under the field. run gets the value picked.
  choices?: {
    legend: string;
    options: { value: string; label: string; hint?: string }[];
  };
  allowEmpty?: boolean;
  run: (value: string, option: boolean, choice?: string) => Promise<void>;
};

export function PromptDialog({
  request,
  onClose,
}: {
  request: PromptRequest;
  onClose: () => void;
}) {
  const [value, setValue] = useState(request.initial ?? "");
  const [option, setOption] = useState(false);
  const [choice, setChoice] = useState(request.choices?.options[0]?.value);
  const [running, setRunning] = useState(false);
  const dialog = useDialog(onClose);
  const field = useRef<HTMLInputElement>(null);

  // Selected, not just focused: the initial value is the one being replaced.
  useEffect(() => {
    field.current?.select();
  }, []);

  async function go() {
    setRunning(true);
    await request.run(value.trim(), option, choice);
    onClose();
  }

  const blocked = running || (!request.allowEmpty && !value.trim());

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
        className="confirm-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={request.title}
        ref={dialog.panel}
        tabIndex={-1}
      >
        <h3 className="confirm-title">{request.title}</h3>
        {request.body && <p className="confirm-body">{request.body}</p>}
        <form
          className="confirm-form"
          onSubmit={(e) => {
            e.preventDefault();
            if (!blocked) void go();
          }}
        >
          <label className="confirm-label">
            <span>{request.label}</span>
            <input
              className="confirm-field"
              ref={field}
              value={value}
              placeholder={request.placeholder}
              onChange={(e) => setValue(e.target.value)}
            />
          </label>
          {request.choices && (
            <fieldset className="confirm-choices">
              <legend>{request.choices.legend}</legend>
              {request.choices.options.map((c) => (
                <label key={c.value} className="confirm-option">
                  <input
                    type="radio"
                    name="confirm-choice"
                    value={c.value}
                    checked={choice === c.value}
                    onChange={() => setChoice(c.value)}
                  />
                  <span>
                    {c.label}
                    {c.hint && <span className="confirm-choice-hint">{c.hint}</span>}
                  </span>
                </label>
              ))}
            </fieldset>
          )}
          {request.option && (
            <label className="confirm-option">
              <input
                type="checkbox"
                checked={option}
                onChange={(e) => setOption(e.target.checked)}
              />
              <span>{request.option}</span>
            </label>
          )}
          <div className="confirm-actions">
            <button type="button" onClick={onClose} disabled={running}>
              Cancel
            </button>
            <button className="primary" type="submit" disabled={blocked}>
              {request.action}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
