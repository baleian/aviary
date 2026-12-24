import type { ToolCall } from "../../../client/api.ts";
import { inWorkspace } from "../sandbox/paths.ts";

// A call of a tool, as an item of a turn has it or as a request for leave
// to make it has it.
export type Call = Omit<ToolCall, "type">;

// What a call of a tool is called, by the kind of the tool.
const verbs: Record<string, string> = {
  execute: "Run",
  read: "Read",
  edit: "Edit",
  delete: "Delete",
  move: "Move",
  search: "Search",
  fetch: "Fetch",
  think: "Think",
};

// The kinds of the tools that are for a file.
const files = new Set<string | undefined>(["read", "edit", "delete", "move"]);

// What the line of a call begins with: what the tool does. A tool of no
// known kind has none, and goes by its title alone.
export function verbOf(call: Call): string {
  return verbs[call.kind ?? ""] ?? (call.mcp ? "Call" : "");
}

// The text under one of the names in what a tool was given, if it has one.
function given(input: unknown, ...names: string[]): string | undefined {
  if (typeof input !== "object" || input === null) return undefined;
  for (const name of names) {
    const value = (input as Record<string, unknown>)[name];
    if (typeof value === "string" && value) return value;
    if (Array.isArray(value) && value.every((one) => typeof one === "string")) {
      return value.join(" ");
    }
  }
  return undefined;
}

// What the call is about, in a line: the command that it runs, the file
// that it reads or changes, the address that it fetches, what it searches
// for. Else its title, without the verb that the line has already.
export function about(call: Call): string {
  const verb = verbOf(call);
  const diff = call.content?.find((piece) => piece.type === "diff");
  const path =
    call.locations?.[0]?.path ?? diff?.path ?? diff?.changes?.[0]?.path;
  const found =
    call.kind === "execute"
      ? given(call.input, "command", "cmd")
      : call.kind === "fetch"
        ? given(call.input, "url")
        : call.kind === "search"
          ? given(call.input, "query", "pattern")
          : files.has(call.kind)
            ? path
            : call.mcp?.tool;
  const title = call.title ?? "";
  return (
    found ??
    (verb && title.toLowerCase().startsWith(`${verb.toLowerCase()} `)
      ? title.slice(verb.length + 1)
      : title)
  );
}

// What the call is about, where it is told in passing: a file by its path
// from the workspace. A request to allow it tells all of the path.
export function shortly(call: Call): string {
  return files.has(call.kind) ? inWorkspace(about(call)) : about(call);
}

// The call in a few words, where there is no room for all of it: what the
// agent said that its command is for, or how the command begins.
export function inShort(call: Call): string {
  const purpose =
    call.kind === "execute" ? given(call.input, "description") : undefined;
  return purpose ?? `${verbOf(call)} ${firstLine(shortly(call))}`.trim();
}

// The first line of a text, marked if there are more.
export function firstLine(text: string): string {
  const [first = "", ...rest] = text.trim().split("\n");
  return rest.length > 0 ? `${first} …` : first;
}

// The texts that the call shows, such as what a command printed.
export function textOf(call: Call): string {
  return (call.content ?? [])
    .flatMap((piece) => (piece.type === "text" && piece.text ? piece.text : []))
    .join("\n")
    .trimEnd();
}
