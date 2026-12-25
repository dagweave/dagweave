"use client";

import { useContext, useState, type ReactNode } from "react";
import type { ObjectFieldTemplateProps } from "@rjsf/utils";
import { ReadOnlyContext } from "./readOnly";

// A named group of top-level schema properties. `fields` lists the property
// names (as they appear in schema.properties) that belong to this section, in
// order. A property not claimed by any section falls into a synthesized
// "Other" section so nothing is silently dropped.
export type SectionSpec = {
  id: string;
  title: string;
  fields: string[];
  // Advanced sections start collapsed in accordion mode; common ones expanded.
  advanced?: boolean;
};

// Everything the section framework's rjsf ObjectFieldTemplate needs, threaded
// through rjsf's formContext so one custom template can render for any form.
export type SectionContext = {
  sections: SectionSpec[];
  // Lowercased field-search query; empty means no filter.
  filter: string;
  dark?: boolean;
  // Extra copy to render under a named field, keyed by schema property name.
  // Lets the owning panel say something the schema cannot know, such as whether
  // the connected cluster honours the field.
  notes?: Record<string, ReactNode>;
};

// One accordion section: a titled, collapsible block with an active dot when it
// holds any set value. Generalises the old .foreach.on highlight. `anchorId`
// lets the maximized two-pane nav scroll to it.
export function Section({
  title,
  active,
  badge,
  defaultOpen,
  forceOpen,
  anchorId,
  children,
}: {
  title: string;
  active?: boolean;
  badge?: ReactNode;
  defaultOpen?: boolean;
  // A live field search opens a folded section so its matches are not hidden.
  forceOpen?: boolean;
  anchorId?: string;
  children: ReactNode;
}) {
  const [userOpen, setOpen] = useState(defaultOpen ?? true);
  // A section folded while empty opens once a value lands in it, from an import say, and never folds itself.
  const [seenDefault, setSeenDefault] = useState(defaultOpen);
  if (defaultOpen !== seenDefault) {
    setSeenDefault(defaultOpen);
    if (defaultOpen) setOpen(true);
  }
  const open = userOpen || !!forceOpen;
  const readOnly = useContext(ReadOnlyContext);
  const toggle = () => setOpen((o) => !o);
  const head = (
    <>
      <span className="insp-section-chevron">{open ? "▾" : "▸"}</span>
      <span className="insp-section-title">{title}</span>
      {active && <span className="insp-section-dot" aria-label="has value" />}
      {badge != null && <span className="insp-section-badge">{badge}</span>}
    </>
  );
  return (
    <div
      id={anchorId}
      className={`insp-section${open ? " open" : ""}${active ? " active" : ""}`}
    >
      {readOnly ? (
        // A disabled fieldset would switch the fold button off too, so a read-only head is a plain element.
        <div
          role="button"
          tabIndex={0}
          className="insp-section-head"
          onClick={toggle}
          onKeyDown={(e) => {
            if (e.key !== "Enter" && e.key !== " ") return;
            e.preventDefault();
            toggle();
          }}
          aria-expanded={open}
        >
          {head}
        </div>
      ) : (
        <button
          type="button"
          className="insp-section-head"
          onClick={toggle}
          aria-expanded={open}
        >
          {head}
        </button>
      )}
      {open && <div className="insp-section-body">{children}</div>}
    </div>
  );
}

// Does a rendered property match the current filter? We match on the field name
// and its schema title, the cheap, reliable signals available here.
function matchesFilter(name: string, title: string, filter: string): boolean {
  if (!filter) return true;
  return `${name} ${title}`.toLowerCase().includes(filter);
}

// Is any of a section's fields set? The Options section stays folded until one is.
function hasValue(data: unknown, fields: string[]): boolean {
  const d = (data ?? {}) as Record<string, unknown>;
  return fields.some((f) => {
    const v = d[f];
    if (v === undefined || v === null || v === "" || v === false) return false;
    if (Array.isArray(v)) return v.length > 0;
    if (typeof v === "object") return Object.keys(v).length > 0;
    return true;
  });
}

// Build a custom rjsf ObjectFieldTemplate that groups the ROOT object's
// properties into the sections carried on formContext. Nested objects (the
// Resources sub-object, array items, …) render as ordinary labelled groups.
export function makeSectionTemplate() {
  return function SectionObjectTemplate(props: ObjectFieldTemplateProps) {
    const { properties, fieldPathId, registry, schema, title, description, formData } =
      props;
    const ctx = registry.formContext as SectionContext | undefined;
    const isRoot = (fieldPathId?.path?.length ?? 0) === 0;

    if (!ctx || !isRoot) {
      return (
        <fieldset className="insp-nested">
          {title && <legend>{title}</legend>}
          {description}
          {properties.map((p) => (
            <div key={p.name}>{p.content}</div>
          ))}
        </fieldset>
      );
    }

    const titleFor = (name: string): string => {
      const sub = (schema.properties?.[name] ?? {}) as { title?: string };
      return sub.title ?? name;
    };

    const byName = new Map(properties.map((p) => [p.name, p]));
    const claimed = new Set<string>();

    const rendered = ctx.sections.map((spec) => {
      const fields = spec.fields
        .map((name) => {
          claimed.add(name);
          const prop = byName.get(name);
          if (!prop || prop.hidden) return null;
          if (!matchesFilter(name, titleFor(name), ctx.filter)) return null;
          return prop;
        })
        .filter((p): p is NonNullable<typeof p> => p != null);
      return { spec, fields };
    });

    const leftovers = properties.filter(
      (p) =>
        !claimed.has(p.name) &&
        !p.hidden &&
        matchesFilter(p.name, titleFor(p.name), ctx.filter),
    );
    if (leftovers.length) {
      rendered.push({
        spec: { id: "__other", title: "Other", fields: [], advanced: true },
        fields: leftovers,
      });
    }

    const visible = rendered.filter((r) => r.fields.length > 0);

    return (
      <div className="insp-sections">
        {visible.map((r) => (
          <Section
            key={r.spec.id}
            title={r.spec.title}
            defaultOpen={r.spec.id === "config" ? hasValue(formData, r.spec.fields) : !r.spec.advanced}
          >
            {/* Names each field, so a selector can tell one section's notes apart. */}
            {r.fields.map((p) => (
              <div key={p.name} data-field={p.name}>
                {p.content}
                {ctx.notes?.[p.name]}
              </div>
            ))}
          </Section>
        ))}
      </div>
    );
  };
}
