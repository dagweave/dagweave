"use client";

// Replacements for the @rjsf template slots that ship Bootstrap 3 markup.
// Upstream's array buttons are `<i class="glyphicon glyphicon-arrow-up">` inside
// `btn btn-default`, laid out with `col-xs-*`; dagweave loads no Bootstrap, so
// they would render as blank grey lozenges. Everything here emits inline SVG icons
// plus `rjsf-*` classes styled from the design tokens, so an rjsf-rendered
// control looks like a hand-written one. Slots left alone are the ones whose
// default markup carries no Bootstrap: BaseInputTemplate, DescriptionField,
// FieldTemplate, FieldErrorTemplate and the widgets. See web/DESIGN.md.

import { focusNewRow } from "./focusNewRow";
import {
  ADDITIONAL_PROPERTY_FLAG,
  TranslatableString,
  buttonId,
  getTemplate,
  getUiOptions,
} from "@rjsf/utils";
import type {
  ArrayFieldItemButtonsTemplateProps,
  ArrayFieldItemTemplateProps,
  ArrayFieldTemplateProps,
  ErrorListProps,
  IconButtonProps,
  OptionalDataControlsTemplateProps,
  TitleFieldProps,
  WrapIfAdditionalTemplateProps,
} from "@rjsf/utils";

// 16x16 stroke paths, drawn in currentColor so the button's own colour wins.
const ICON = {
  up: "M8 12.5V4M4.5 7.5 8 4l3.5 3.5",
  down: "M8 3.5V12M4.5 8.5 8 12l3.5-3.5",
  copy: "M6 6h6.5v6.5H6zM10 3.5H3.5V10",
  trash: "M3.5 4.5h9M6.5 4.5V3h3v1.5M5 4.5l.5 8h5l.5-8",
  plus: "M8 3.5v9M3.5 8h9",
};

function Icon({ d }: { d: string }) {
  return (
    <svg
      className="rjsf-icon"
      viewBox="0 0 16 16"
      width="14"
      height="14"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      focusable="false"
    >
      <path d={d} />
    </svg>
  );
}

type ToolProps = IconButtonProps & { d: string; label: string; danger?: boolean };

// Reads only DOM-safe props; rjsf also passes registry/uiSchema/icon.
function ToolButton({ id, className, onClick, disabled, d, label, danger }: ToolProps) {
  return (
    <button
      type="button"
      id={id}
      className={["rjsf-tool", danger && "rjsf-tool-danger", className]
        .filter(Boolean)
        .join(" ")}
      onClick={onClick}
      disabled={disabled}
      title={label}
      aria-label={label}
    >
      <Icon d={d} />
    </button>
  );
}

export function MoveUpButton(props: IconButtonProps) {
  return <ToolButton {...props} d={ICON.up} label="Move up" />;
}

export function MoveDownButton(props: IconButtonProps) {
  return <ToolButton {...props} d={ICON.down} label="Move down" />;
}

export function CopyButton(props: IconButtonProps) {
  return <ToolButton {...props} d={ICON.copy} label="Duplicate" />;
}

export function RemoveButton(props: IconButtonProps) {
  return <ToolButton {...props} d={ICON.trash} label="Remove" danger />;
}

export function AddButton({ id, className, onClick, disabled }: IconButtonProps) {
  return (
    <button
      type="button"
      id={id}
      className={["rjsf-add", className].filter(Boolean).join(" ")}
      onClickCapture={(e) => focusNewRow(e.currentTarget.parentElement)}
      onClick={onClick}
      disabled={disabled}
    >
      <Icon d={ICON.plus} />
      <span>Add</span>
    </button>
  );
}

export function ArrayFieldItemButtonsTemplate(props: ArrayFieldItemButtonsTemplateProps) {
  const {
    disabled,
    hasCopy,
    hasMoveDown,
    hasMoveUp,
    hasRemove,
    fieldPathId,
    onCopyItem,
    onRemoveItem,
    onMoveDownItem,
    onMoveUpItem,
    readonly,
    registry,
    uiSchema,
  } = props;
  const off = disabled || readonly;
  const canReorder = hasMoveUp || hasMoveDown;
  return (
    <div className="rjsf-item-tools">
      {canReorder && (
        <MoveUpButton
          id={buttonId(fieldPathId, "moveUp")}
          className="rjsf-array-item-move-up"
          disabled={off || !hasMoveUp}
          onClick={onMoveUpItem}
          registry={registry}
          uiSchema={uiSchema}
        />
      )}
      {canReorder && (
        <MoveDownButton
          id={buttonId(fieldPathId, "moveDown")}
          className="rjsf-array-item-move-down"
          disabled={off || !hasMoveDown}
          onClick={onMoveDownItem}
          registry={registry}
          uiSchema={uiSchema}
        />
      )}
      {hasCopy && (
        <CopyButton
          id={buttonId(fieldPathId, "copy")}
          className="rjsf-array-item-copy"
          disabled={off}
          onClick={onCopyItem}
          registry={registry}
          uiSchema={uiSchema}
        />
      )}
      {hasRemove && (
        <RemoveButton
          id={buttonId(fieldPathId, "remove")}
          className="rjsf-array-item-remove"
          disabled={off}
          onClick={onRemoveItem}
          registry={registry}
          uiSchema={uiSchema}
        />
      )}
    </div>
  );
}

export function ArrayFieldItemTemplate(props: ArrayFieldItemTemplateProps) {
  const { children, className, buttonsProps, hasToolbar, registry, uiSchema } = props;
  const ItemButtons = getTemplate(
    "ArrayFieldItemButtonsTemplate",
    registry,
    getUiOptions(uiSchema),
  );
  return (
    <div className={["rjsf-item", className].filter(Boolean).join(" ")}>
      <div className="rjsf-item-body">{children}</div>
      {hasToolbar && <ItemButtons {...buttonsProps} />}
    </div>
  );
}

export function ArrayFieldTemplate(props: ArrayFieldTemplateProps) {
  const {
    canAdd,
    className,
    disabled,
    fieldPathId,
    items,
    onAddClick,
    optionalDataControl,
    readonly,
    registry,
    required,
    schema,
    title,
    uiSchema,
  } = props;
  const uiOptions = getUiOptions(uiSchema);
  const TitleTemplate = getTemplate("ArrayFieldTitleTemplate", registry, uiOptions);
  const DescriptionTemplate = getTemplate(
    "ArrayFieldDescriptionTemplate",
    registry,
    uiOptions,
  );
  const { AddButton: Add } = registry.templates.ButtonTemplates;
  const titleHoldsControl = !readonly && !disabled;
  return (
    <fieldset
      className={["rjsf-array", className].filter(Boolean).join(" ")}
      id={fieldPathId.$id}
    >
      <TitleTemplate
        fieldPathId={fieldPathId}
        title={uiOptions.title || title}
        required={required}
        schema={schema}
        uiSchema={uiSchema}
        registry={registry}
        optionalDataControl={titleHoldsControl ? optionalDataControl : undefined}
      />
      <DescriptionTemplate
        fieldPathId={fieldPathId}
        description={uiOptions.description || schema.description}
        schema={schema}
        uiSchema={uiSchema}
        registry={registry}
      />
      {!titleHoldsControl ? optionalDataControl : undefined}
      {items.length > 0 && <div className="rjsf-array-items">{items}</div>}
      {canAdd && (
        <Add
          id={buttonId(fieldPathId, "add")}
          className="rjsf-array-item-add"
          onClick={onAddClick}
          disabled={disabled || readonly}
          uiSchema={uiSchema}
          registry={registry}
        />
      )}
    </fieldset>
  );
}

export function TitleFieldTemplate({
  id,
  title,
  required,
  optionalDataControl,
}: TitleFieldProps) {
  return (
    <legend id={id} className="rjsf-legend">
      <span className="rjsf-legend-text">{title}</span>
      {required && <span className="required">*</span>}
      {optionalDataControl && (
        <span className="rjsf-legend-control">{optionalDataControl}</span>
      )}
    </legend>
  );
}

export function OptionalDataControlsTemplate(props: OptionalDataControlsTemplateProps) {
  const { id, label, onAddClick, onRemoveClick } = props;
  if (onAddClick) {
    return (
      <button
        type="button"
        id={id}
        className="rjsf-tool rjsf-optional-add"
        onClick={onAddClick}
        title={label}
        aria-label={label}
      >
        <Icon d={ICON.plus} />
      </button>
    );
  }
  if (onRemoveClick) {
    return (
      <button
        type="button"
        id={id}
        className="rjsf-tool rjsf-tool-danger rjsf-optional-remove"
        onClick={onRemoveClick}
        title={label}
        aria-label={label}
      >
        <Icon d={ICON.trash} />
      </button>
    );
  }
  return (
    <em id={id} className="rjsf-empty">
      {label}
    </em>
  );
}

export function ErrorListTemplate({ errors, registry }: ErrorListProps) {
  return (
    <div className="rjsf-errors">
      <p className="rjsf-errors-title">
        {registry.translateString(TranslatableString.ErrorsLabel)}
      </p>
      <ul>
        {/* An input row's message names the row itself, so its field path says nothing more. */}
        {errors.map((error, i) => (
          <li key={i}>{error.message?.startsWith("Input ") ? error.message : error.stack}</li>
        ))}
      </ul>
    </div>
  );
}

// A key/value row for an `additionalProperties` map: rename, value, remove.
export function WrapIfAdditionalTemplate(props: WrapIfAdditionalTemplateProps) {
  const {
    id,
    classNames,
    style,
    disabled,
    label,
    onKeyRenameBlur,
    onRemoveProperty,
    readonly,
    schema,
    hideError,
    rawErrors,
    children,
    uiSchema,
    registry,
  } = props;
  const hasError = !hideError && !!rawErrors?.length;
  const classes = ["form-group", classNames, hasError && "has-error"]
    .filter(Boolean)
    .join(" ");
  if (!(ADDITIONAL_PROPERTY_FLAG in schema)) {
    return (
      <div className={classes} style={style}>
        {children}
      </div>
    );
  }
  return (
    <div className={`${classes} rjsf-additional`} style={style}>
      <input
        key={label}
        className="rjsf-additional-key"
        type="text"
        id={`${id}-key`}
        defaultValue={label}
        onBlur={onKeyRenameBlur}
      />
      <div className="rjsf-additional-value">{children}</div>
      <RemoveButton
        id={buttonId(id, "remove")}
        className="rjsf-additional-remove"
        disabled={disabled || readonly}
        onClick={onRemoveProperty}
        registry={registry}
        uiSchema={uiSchema}
      />
    </div>
  );
}
