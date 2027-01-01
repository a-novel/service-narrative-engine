import { z } from "zod";

/** Reads an RFC 3339 timestamp the server sends as a Date. */
export const DateSchema = z.iso.datetime().transform((value) => new Date(value));

/**
 * Keeps an RFC 3339 timestamp as the text the server sent, with its microseconds. A write of a document names the
 * `updatedAt` it read, and a Date drops the last three digits of it, so the server would refuse every such write.
 * Parse a copy with `new Date` to show or compare it.
 */
export const InstantSchema = z.iso.datetime();

/**
 * Validates a string of at most `max` characters, counted as code points the way the server counts them: its
 * validator and JSON Schema's `maxLength` both do. `z.string().max` counts UTF-16 code units instead, so it would
 * refuse text the server accepts, such as a title holding emoji.
 */
export function maxChars(max: number) {
  return z.string().refine((value) => value.length <= max || codePoints(value) <= max, {
    error: `Too big: expected string to have <=${max} characters`,
  });
}

/**
 * Validates an object whose names follow `name`, any text by default, and whose values follow `value`, and keeps every
 * name. `z.record` drops the name `__proto__` without an error, so a caller would read fewer members than the server
 * sent, and would publish one the schema never checked.
 *
 * It checks the object and returns it as it came. So `value` may only check: what it trims, strips or adds is lost.
 */
export function recordOf<Value>(value: z.ZodType<Value, Value>, name: z.ZodType<string, string> = z.string()) {
  const record = z.record(z.string(), z.unknown());
  // Unlike an object, a Map holds __proto__ as it holds any other name.
  const entries = z.map(name, value);
  const { type, propertyNames, additionalProperties } = z.record(name, value).toJSONSchema();

  return z
    .unknown()
    .check((payload) => {
      const object = record.safeParse(payload.value, { reportInput: true });
      const { error } = object.success
        ? entries.safeParse(new Map(Object.entries(payload.value as object)), { reportInput: true })
        : object;

      if (error) payload.issues.push(...(error.issues as z.core.$ZodRawIssue[]));
    })
    .meta({ type, propertyNames, additionalProperties }) as z.ZodType<Record<string, Value>, Record<string, Value>>;
}

/** Counts the code points of a string. A surrogate pair, two UTF-16 code units, counts once. */
function codePoints(value: string): number {
  let count = 0;
  for (const _ of value) count++;

  return count;
}
