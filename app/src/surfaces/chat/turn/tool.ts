import type { ToolCall } from "../../../client/api.ts";
import { kindOf } from "../files/kind.ts";
import { inWorkspace } from "../sandbox/paths.ts";

// A call of a tool, as an item of a turn has it or as a request for leave
// to make it has it.
export type Call = Omit<ToolCall, "type">;

// When a call is: asked for, going on, or done.
export type Tense = "asked" | "going" | "done";

// What a tool of each kind does, in each tense, and what many calls of it
// did.
const verbs: Record<
  string,
  { [Key in Tense]: string } & { many: (count: number) => string }
> = {
  execute: {
    asked: "Run",
    going: "Running",
    done: "Ran",
    many: counted("ran", "command"),
  },
  read: {
    asked: "Read",
    going: "Reading",
    done: "Read",
    many: counted("read", "file"),
  },
  edit: {
    asked: "Edit",
    going: "Editing",
    done: "Edited",
    many: counted("edited", "file"),
  },
  delete: {
    asked: "Delete",
    going: "Deleting",
    done: "Deleted",
    many: counted("deleted", "file"),
  },
  move: {
    asked: "Move",
    going: "Moving",
    done: "Moved",
    many: counted("moved", "file"),
  },
  search: {
    asked: "Search",
    going: "Searching",
    done: "Searched",
    many: (count) => (count === 1 ? "searched" : `searched ${count} times`),
  },
  fetch: {
    asked: "Fetch",
    going: "Fetching",
    done: "Fetched",
    many: counted("fetched", "page"),
  },
  think: {
    asked: "Think",
    going: "Thinking",
    done: "Thought",
    many: () => "thought",
  },
};

const calls = { asked: "Call", going: "Calling", done: "Called" };

function counted(did: string, what: string) {
  return (count: number) =>
    count === 1 ? `${did} a ${what}` : `${did} ${count} ${what}s`;
}

// The kinds of the tools that are for a file.
const files = new Set<string | undefined>(["read", "edit", "delete", "move"]);

// What the line of a call begins with: what the tool does. A tool of no
// known kind has none, and goes by its title alone.
export function verbOf(call: Call, tense: Tense = "asked"): string {
  return verbs[call.kind ?? ""]?.[tense] ?? (call.mcp ? calls[tense] : "");
}

// When a call is, by how it goes. In a turn that is over, none goes on.
export function tenseOf({ status }: Call, over = false): Tense {
  if (status === "completed" || status === "failed") return "done";
  return status === "in_progress" && !over ? "going" : "asked";
}

// What the calls did, in a sentence: Ran 4 commands, edited 2 files. A file
// that was read or changed many times is one file.
export function summed(calls: readonly ToolCall[]): string {
  const kinds = new Map<string, Set<string>>();
  for (const call of calls) {
    const kind = call.kind && call.kind in verbs ? call.kind : "";
    const of = kinds.get(kind) ?? new Set<string>();
    of.add(files.has(kind) ? about(call) || call.id : call.id);
    kinds.set(kind, of);
  }
  const told = Array.from(kinds, ([kind, { size }]) =>
    kind
      ? verbs[kind]!.many(size)
      : size === 1
        ? "used a tool"
        : `used tools ${size} times`,
  ).join(", ");
  return told.charAt(0).toUpperCase() + told.slice(1);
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

// The name of the picture that the call is about, if it was told of one: the
// file that it read, or one that it was asked for.
export function pictureOf({ locations, input }: Call): string | undefined {
  const asked =
    typeof input === "object" && input !== null ? Object.values(input) : [];
  return [locations?.[0]?.path, ...asked]
    .flatMap((value) =>
      typeof value === "string" ? value.split(/[\\/]/).at(-1)! : [],
    )
    .find((name) => kindOf(name).view === "image");
}

// The call in a few words, where there is no room for all of it: what the
// agent said that its command is for, or how the command begins.
export function inShort(call: Call, tense: Tense = "asked"): string {
  const purpose =
    call.kind === "execute" ? given(call.input, "description") : undefined;
  return purpose ?? `${verbOf(call, tense)} ${firstLine(shortly(call))}`.trim();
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
