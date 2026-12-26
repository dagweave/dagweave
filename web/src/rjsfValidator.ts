// The rjsf validator, on a library that reads a schema and does not compile it.
// @rjsf/validator-ajv8 builds every schema into JavaScript with `new Function`,
// which would need 'unsafe-eval' in the CSP.
//
// It costs some noise. One failure deep in a schema comes back as a chain, a
// unit for every applicator on the way down, and a property that fails its own
// subschema is handed to additionalProperties and reported twice. prune()
// throws away both kinds of repeat.

import { Validator } from "@cfworker/json-schema";
import type { OutputUnit, Schema, SchemaDraft } from "@cfworker/json-schema";
import type {
  CustomValidator,
  ErrorSchema,
  ErrorTransformer,
  FormContextType,
  RJSFSchema,
  RJSFValidationError,
  StrictRJSFSchema,
  UiSchema,
  ValidationData,
  ValidatorType,
} from "@rjsf/utils";
import {
  ROOT_SCHEMA_PREFIX,
  createErrorHandler,
  getDefaultFormState,
  hashForSchema,
  toErrorSchema,
  unwrapErrorHandler,
  validationDataMerge,
  withIdRefPrefix,
} from "@rjsf/utils";

// Our own config schemas declare 2020-12; the vendored catalog ships draft-07.
function draftOf(schema: RJSFSchema): SchemaDraft {
  return String(schema.$schema ?? "").includes("draft-07") ? "7" : "2020-12";
}

// The offending key only appears in the message text, from a fixed template.
const MISSING_PROPERTY = /required property "(.*)"\.$/;
const EXTRA_PROPERTY = /^Property "(.*)" does not match additional properties schema\.$/;

/** Reduces a chain of nested failures to the units that say something new. */
function prune(units: OutputUnit[]): OutputUnit[] {
  // A false subschema points at the instance, not the schema, so it never nests.
  const kept = units.filter(
    (unit) =>
      unit.keyword !== "false" &&
      !units.some((other) => other.keywordLocation.startsWith(`${unit.keywordLocation}/`)),
  );

  const alreadyFailed = kept
    .filter((u) => u.keyword !== "additionalProperties")
    .map((u) => u.instanceLocation);
  return kept.filter((unit) => {
    if (unit.keyword !== "additionalProperties") {
      return true;
    }
    const key = EXTRA_PROPERTY.exec(unit.error)?.[1];
    if (key === undefined) {
      return true;
    }
    // The real failure can be nested well below the property itself.
    const at = `${unit.instanceLocation}/${key}`;
    return !alreadyFailed.some((loc) => loc === at || loc.startsWith(`${at}/`));
  });
}

type Node = Record<string, unknown>;

// Walks a keywordLocation such as '#/properties/pol/$ref/enum', following local refs.
function schemaAt(root: RJSFSchema, pointer: string): Node | undefined {
  let at: unknown = root;
  for (const raw of pointer.replace(/^#\/?/, "").split("/").filter(Boolean)) {
    const seg = raw.replace(/~1/g, "/").replace(/~0/g, "~");
    if (seg === "$ref" && at && typeof at === "object") {
      const ref = (at as Node).$ref;
      at = typeof ref === "string" && ref.startsWith("#") ? schemaAt(root, ref) : undefined;
      continue;
    }
    if (!at || typeof at !== "object") return undefined;
    at = (at as Node)[seg];
  }
  return at && typeof at === "object" ? (at as Node) : undefined;
}

// 'timeoutSeconds' reads as 'Timeout seconds' when the schema gives no title.
function humanize(key: string): string {
  const words = key
    .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
    .replace(/[_-]+/g, " ")
    .trim()
    .toLowerCase();
  return words ? words[0].toUpperCase() + words.slice(1) : "This field";
}

function titleOf(field: Node | undefined, key: string): string {
  return typeof field?.title === "string" && field.title ? field.title : humanize(key);
}

const TYPE_WORDS: Record<string, string> = {
  integer: "a whole number",
  number: "a number",
  string: "text",
  boolean: "true or false",
  array: "a list",
  object: "a group of fields",
};

const FORMAT_WORDS: Record<string, string> = {
  uri: "a full URL, such as https://dagweave.com",
  "uri-reference": "a URL or path",
  email: "an email address",
  "date-time": "a date and time",
  date: "a date",
};

// Puts the validator's schema-speak ('Instance does not have required property')
// into the sentence a person filling in the form needs.
function plainMessage(unit: OutputUnit, root: RJSFSchema): string {
  const where = unit.keywordLocation;
  const parent = where.slice(0, where.lastIndexOf("/"));
  if (unit.keyword === "required") {
    const missing = MISSING_PROPERTY.exec(unit.error)?.[1] ?? "";
    return `${titleOf(schemaAt(root, `${parent}/properties/${missing}`), missing)} is required.`;
  }
  const field = schemaAt(root, parent);
  const key =
    unit.instanceLocation
      .slice(1)
      .split("/")
      .filter((s) => s && !/^\d+$/.test(s))
      .pop() ?? "";
  const title = titleOf(field, key);
  const limit = field?.[unit.keyword];
  switch (unit.keyword) {
    case "type": {
      const want = /Expected "(.*)"/.exec(unit.error)?.[1] ?? "";
      const words = want.split('", "').map((t) => TYPE_WORDS[t] ?? t);
      return `${title} must be ${words.join(" or ")}.`;
    }
    case "enum":
      return Array.isArray(limit) && limit.length <= 8
        ? `Pick one of: ${limit.map(String).join(", ")}.`
        : "Pick one of the listed values.";
    case "const":
      return `${title} must be ${JSON.stringify(limit)}.`;
    case "pattern":
      return `${title} isn't in the expected format.`;
    case "format":
      return `${title} must be ${FORMAT_WORDS[String(limit)] ?? `a valid ${String(limit)}`}.`;
    case "minLength":
      return limit === 1
        ? `${title} can't be empty.`
        : `${title} must be at least ${String(limit)} characters.`;
    case "maxLength":
      return `${title} can be at most ${String(limit)} characters.`;
    case "minimum":
      return `${title} must be ${String(limit)} or more.`;
    case "exclusiveMinimum":
      return `${title} must be more than ${String(limit)}.`;
    case "maximum":
      return `${title} must be ${String(limit)} or less.`;
    case "exclusiveMaximum":
      return `${title} must be less than ${String(limit)}.`;
    case "minItems":
      return `${title} needs at least ${String(limit)} ${limit === 1 ? "item" : "items"}.`;
    case "maxItems":
      return `${title} can have at most ${String(limit)} items.`;
    case "uniqueItems":
      return `${title} can't list the same item twice.`;
    case "additionalProperties": {
      const extra = EXTRA_PROPERTY.exec(unit.error)?.[1];
      return extra ? `"${extra}" isn't a setting this step has.` : unit.error;
    }
    default:
      return unit.error;
  }
}

function toRJSFErrors(units: OutputUnit[], root: RJSFSchema): RJSFValidationError[] {
  return prune(units).map((unit) => {
    // '#' is the whole form and '#/env/0/name' a field; rjsf wants '' and '.env.0.name'.
    let property = unit.instanceLocation.slice(1).replace(/\//g, ".");
    const missing = unit.keyword === "required" ? MISSING_PROPERTY.exec(unit.error)?.[1] : undefined;
    if (missing) {
      property = property ? `${property}.${missing}` : missing;
    }
    const message = plainMessage(unit, root);
    return {
      name: unit.keyword,
      property,
      message,
      schemaPath: unit.keywordLocation,
      stack: message,
    };
  });
}

class InterpretingValidator<
  T = unknown,
  S extends StrictRJSFSchema = RJSFSchema,
  F extends FormContextType = unknown,
> implements ValidatorType<T, S, F>
{
  private readonly prepared = new Map<string, Validator>();
  private lastRootSchema?: S;

  private validatorFor(schema: S, rootSchema?: S): Validator {
    if (rootSchema && rootSchema !== this.lastRootSchema) {
      this.prepared.clear();
      this.lastRootSchema = rootSchema;
    }
    const key = `${rootSchema ? "r" : "s"}:${hashForSchema(schema)}`;
    const hit = this.prepared.get(key);
    if (hit) {
      return hit;
    }
    // Resolving refs writes bookkeeping keys into the schema, which is a prop here.
    const built = new Validator(
      structuredClone(schema) as Schema,
      draftOf(rootSchema ?? schema),
      false,
    );
    if (rootSchema) {
      built.addSchema(structuredClone(rootSchema) as Schema, ROOT_SCHEMA_PREFIX);
    }
    this.prepared.set(key, built);
    return built;
  }

  reset() {
    this.prepared.clear();
    this.lastRootSchema = undefined;
  }

  rawValidation<Result = OutputUnit>(schema: S, formData?: T) {
    try {
      const { errors } = this.validatorFor(schema).validate(withoutBlankItems(formData));
      return { errors: errors as Result[] };
    } catch (err) {
      return { validationError: err as Error };
    }
  }

  validateFormData(
    formData: T | undefined,
    schema: S,
    customValidate?: CustomValidator<T, S, F>,
    transformErrors?: ErrorTransformer<T, S, F>,
    uiSchema?: UiSchema<T, S, F>,
  ): ValidationData<T> {
    const raw = this.rawValidation<OutputUnit>(schema, formData);
    let errors = toRJSFErrors(raw.errors ?? [], schema);
    if (raw.validationError) {
      errors = [...errors, { stack: raw.validationError.message }];
    }
    if (typeof transformErrors === "function") {
      errors = transformErrors(errors, uiSchema);
    }

    let errorSchema = toErrorSchema<T>(errors);
    if (raw.validationError) {
      errorSchema = {
        ...errorSchema,
        $schema: { __errors: [raw.validationError.message] },
      } as ErrorSchema<T>;
    }
    if (typeof customValidate !== "function") {
      return { errors, errorSchema };
    }

    // Custom validation reads keys the user has not filled in yet.
    const withDefaults = getDefaultFormState<T, S, F>(this, schema, formData, schema, true) as T;
    const handler = customValidate(
      withDefaults,
      createErrorHandler<T>(withDefaults),
      uiSchema,
      errorSchema,
    );
    return validationDataMerge<T>({ errors, errorSchema }, unwrapErrorHandler<T>(handler));
  }

  isValid(schema: S, formData: T | undefined, rootSchema: S): boolean {
    try {
      // Point the subschema's refs at rootSchema, which holds the definitions.
      const prefixed = withIdRefPrefix<S>(schema) as S;
      return this.validatorFor(prefixed, rootSchema).validate(formData).valid;
    } catch (err) {
      // oxlint-disable-next-line no-console
      console.warn("Could not validate against schema:", err);
      return false;
    }
  }
}

// A list row the person added and left empty reaches the validator as undefined (or an empty
// string), which no item schema accepts, so "Args must be text." showed for a field that is
// optional. A blank row is no value, so it is checked, and saved, as absent.
export function withoutBlankItems<V>(value: V): V {
  if (Array.isArray(value)) {
    return value
      .filter((item) => item !== undefined && item !== null && item !== "")
      .map(withoutBlankItems) as V;
  }
  if (value && typeof value === "object") {
    return Object.fromEntries(
      Object.entries(value as Record<string, unknown>).map(([k, v]) => [k, withoutBlankItems(v)]),
    ) as V;
  }
  return value;
}

export const validator = new InterpretingValidator();
