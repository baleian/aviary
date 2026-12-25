import type { Header, Value } from "../../client/api.ts";

// How a value is filled in: not at all, in plain text, as a secret, as the
// secret that is stored already, as a key of the space's secret store, or,
// for a key alone, as the token of each turn's sender.
export type Kind = "none" | "plain" | "secret" | "stored" | "key" | "sender";

// A value as a form has it: its kind, and the text of that kind, which is
// the value itself or the name of the key.
export interface Filled {
  kind: Kind;
  text: string;
}

// A header as a form has it.
export type FilledHeader = Filled & { name: string };

// The value as a form has it. auth is how the endpoint knows its callers,
// if not by a key.
export function filledOf(value?: Value, auth?: string): Filled {
  if (auth === "user_token") return { kind: "sender", text: "" };
  if (!value) return { kind: "none", text: "" };
  if ("value" in value) return { kind: "plain", text: value.value };
  if ("key" in value.secret) return { kind: "key", text: value.secret.key };
  return { kind: "stored", text: "" };
}

// The value that a request gives for what the form has, if it gives one.
export function valueOf({ kind, text }: Filled): Value | undefined {
  if (kind === "plain") return { value: text };
  if (kind === "secret") return { secret: { value: text } };
  if (kind === "stored") return { secret: { stored: true } };
  if (kind === "key") return { secret: { key: text.trim() } };
  return undefined;
}

export function headersOf(headers: Header[] = []): FilledHeader[] {
  return headers.map((header) => ({ name: header.name, ...filledOf(header) }));
}

// How the values of headers are kept, by the names of the headers.
export function kindsOf(headers: Header[] = []): Record<string, Kind> {
  return Object.fromEntries(
    headers.map((header) => [header.name, filledOf(header).kind]),
  );
}

// The headers that a request gives for those of the form.
export function headersFrom(filled: FilledHeader[]): Header[] {
  return filled.map(({ name, ...value }) => ({
    name: name.trim().toLowerCase(),
    ...valueOf(value)!,
  }));
}

// What is wrong with a value that the form has, if anything: one of a
// kind that has a text needs the text.
export function wrongWith({ kind, text }: Filled): string | undefined {
  if (kind === "key" && !text.trim()) return "Give a key";
  if ((kind === "plain" || kind === "secret") && !text) return "Give a value";
  return undefined;
}

// What is wrong with the name of a header, if anything.
export function wrongName(name: string): string | undefined {
  if (!name.trim()) return "Give a name";
  return /^[a-z0-9._~-]+$/i.test(name.trim())
    ? undefined
    : "A header's name has letters, digits, -, ., _ and ~";
}

// How a value is kept, in a few words, for a list.
export function brief(value?: Value, auth?: string): string {
  const { kind, text } = filledOf(value, auth);
  if (kind === "sender") return "Sender's token";
  if (kind === "none") return "No key";
  if (kind === "key") return `Secret store · ${text}`;
  if (kind === "stored") return "Stored secret";
  return "Plain text";
}
