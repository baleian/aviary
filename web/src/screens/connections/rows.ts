// The header rows of an endpoint's dialog, and the headers they send to the
// API.

import type { Header, Secret as Kept } from "../../api/types.ts";
import { text, Wrong } from "../../lib/form.ts";

// Where a header's value comes from: text that project members can see, a
// secret that Aviary stores, or a secret in one of the project's secret
// stores.
export type Source = "value" | "stored" | "store";

// HeaderRow is a header's row in a form. A row with a stored secret keeps it
// unless it is replaced or the URL changes.
export interface HeaderRow {
  id: number;
  name: string;
  source: Source;
  value: string;
  at?: { store: string; path: string; key: string };
  stored?: boolean;
  replacing?: boolean;
  // A newly added row takes the focus.
  added?: boolean;
}

// rowsOf returns the rows of an endpoint's headers.
export function rowsOf(headers: Header[] = []): HeaderRow[] {
  return headers.map((header, id) => {
    const secret = header.secret;
    if (secret && "store" in secret) {
      return { id, name: header.name, source: "store", value: "", at: secret };
    }
    if (secret) {
      return {
        id,
        name: header.name,
        source: "stored",
        value: "",
        stored: true,
      };
    }
    return {
      id,
      name: header.name,
      source: "value",
      value: header.value ?? "",
    };
  });
}

// readHeaders returns a form's headers as the API takes them, skipping empty
// rows. keeps says whether stored secrets are kept, which they are only while
// the URL is the one they were stored for.
export function readHeaders(
  data: FormData,
  rows: HeaderRow[],
  keeps: boolean,
): { name: string; value?: string; secret?: Kept | { value: string } }[] {
  const headers = [];
  for (const row of rows) {
    const field = (part: string) => text(data, `h${row.id}-${part}`);
    const name = field("name");
    const kept =
      row.source === "stored" && row.stored && keeps && !row.replacing;
    const given =
      row.source === "store"
        ? field("path") || field("key")
        : kept || field("value");
    if (!name && !given) continue;
    if (!name) throw new Wrong("Enter the name of each header.");
    if (row.source === "value") {
      if (!field("value")) throw new Wrong(`Enter the value of ${name}.`);
      headers.push({ name, value: field("value") });
    } else if (row.source === "stored") {
      if (kept) {
        headers.push({ name, secret: { stored: true as const } });
        continue;
      }
      if (!field("value")) {
        throw new Wrong(
          row.stored
            ? `Enter the value of ${name} again.`
            : `Enter the value of ${name}.`,
        );
      }
      headers.push({ name, secret: { value: field("value") } });
    } else {
      if (!field("store")) throw new Wrong("Register a secret store first.");
      if (!field("path") || !field("key")) {
        throw new Wrong(`Enter the path and the key of the secret of ${name}.`);
      }
      headers.push({
        name,
        secret: {
          store: field("store"),
          path: field("path"),
          key: field("key"),
        },
      });
    }
  }
  return headers;
}
