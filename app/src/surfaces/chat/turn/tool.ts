import type { Item, ToolCall } from "../../../client/api.ts";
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

// What the tool of a call does, if it is of a known kind. A tool of an MCP
// server goes by its name.
const kindOfCall = ({ kind, mcp }: Call) =>
  !mcp && kind && kind in verbs ? kind : undefined;

// What the line of a call begins with: what the tool does. A tool of no
// known kind has none, and goes by its title alone.
export function verbOf(call: Call, tense: Tense = "asked"): string {
  const kind = kindOfCall(call);
  return kind ? verbs[kind]![tense] : call.mcp ? calls[tense] : "";
}

// Whether a call is told by the name of its tool, which its title is.
export const goesByName = (call: Call) => kindOfCall(call) === undefined;

// What a tool was given, in a few words that tell a call from the others: its
// texts, and its numbers by their names.
export function givenIn({ input }: Call): string {
  if (typeof input !== "object" || input === null) return "";
  return Object.entries(input)
    .flatMap(([name, value]) =>
      typeof value === "string"
        ? firstLine(value)
        : typeof value === "number" || typeof value === "boolean"
          ? `${name} ${value}`
          : [],
    )
    .filter(Boolean)
    .join(" · ")
    .slice(0, 200);
}

// When a call is, by how it goes. One that has not ended goes on, also if its
// harness never said that it began, but not in a turn that is over.
export function tenseOf({ status }: Call, over = false): Tense {
  if (status === "completed" || status === "failed") return "done";
  return over ? "asked" : "going";
}

// What tells since when a call among the items is at work, if that is known.
// It is not for one that asked a person, who took a part of its time.
export function startsIn(items: readonly Item[]) {
  const asked = new Set(
    items.map((item) => item.type === "approval" && item.tool_call?.id),
  );
  return ({ id, started_at }: Call) => (asked.has(id) ? undefined : started_at);
}

// How long the calls that have ended were at work, in milliseconds: a time in
// which several were counts once.
export function worked(
  calls: readonly Call[],
  start: ReturnType<typeof startsIn>,
): number {
  const spans = calls.flatMap((call) => {
    const from = start(call);
    return from && call.ended_at
      ? { from: Date.parse(from), to: Date.parse(call.ended_at) }
      : [];
  });
  let all = 0;
  let until = 0;
  for (const { from, to } of spans.sort((a, b) => a.from - b.from)) {
    all += Math.max(0, to - Math.max(from, until));
    until = Math.max(until, to);
  }
  return all;
}

// How many tools a sentence tells by their names.
const most = 4;

// What the calls did, in a sentence: Ran 4 commands, edited 2 files,
// get_image ×4. A file that was read or changed many times is one file.
export function summed(calls: readonly ToolCall[]): string {
  const did = new Map<string, { name?: string; of: Set<string> }>();
  let names = 0;
  let more = 0;
  for (const call of calls) {
    const kind = kindOfCall(call);
    const name = kind ? undefined : firstLine(about(call));
    // A tool may have the name of a kind.
    const key = kind ?? ` ${name}`;
    let one = did.get(key);
    if (!one) {
      if (!kind && (!name || names === most)) {
        more++;
        continue;
      }
      if (name) names++;
      did.set(key, (one = { name, of: new Set() }));
    }
    one.of.add(files.has(kind) ? about(call) || call.id : call.id);
  }
  const told = Array.from(did, ([kind, { name, of }], nth) => {
    if (name) return of.size === 1 ? name : `${name} ×${of.size}`;
    const what = verbs[kind]!.many(of.size);
    return nth === 0 ? what.charAt(0).toUpperCase() + what.slice(1) : what;
  });
  if (more > 0) {
    const others = did.size > 0 ? " more" : "";
    told.push(`${more}${others} ${more === 1 ? "call" : "calls"}`);
  }
  return told.join(", ");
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

// Whether a call goes on whose tool has been given nothing yet, as while the
// model still writes that.
const untold = ({ status, input, locations }: Call) =>
  status !== "completed" &&
  status !== "failed" &&
  !locations?.length &&
  typeof input === "object" &&
  input !== null &&
  Object.keys(input).length === 0;

// What the call is about, in a line: the command that it runs, the file
// that it reads or changes, the address that it fetches, what it searches
// for. Else its title, without the verb that the line has already. The title
// of one that is untold only names its tool, as the verb does.
export function about(call: Call): string {
  const verb = verbOf(call);
  const diff = call.content?.find((piece) => piece.type === "diff");
  const path =
    call.locations?.[0]?.path ?? diff?.path ?? diff?.changes?.[0]?.path;
  const found = call.mcp
    ? call.mcp.tool
    : call.kind === "execute"
      ? given(call.input, "command", "cmd")
      : call.kind === "fetch"
        ? given(call.input, "url")
        : call.kind === "search"
          ? given(call.input, "query", "pattern")
          : files.has(call.kind)
            ? path
            : undefined;
  if (found !== undefined) return found;
  const title = call.title ?? "";
  if (verb && untold(call)) return "";
  return verb && title.toLowerCase().startsWith(`${verb.toLowerCase()} `)
    ? title.slice(verb.length + 1)
    : title;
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

// What the agent said that a command is for, as it ran it.
export const purposeOf = (input: unknown) => given(input, "description");

// The call in a few words, where there is no room for all of it: what its
// command is for, or how the command begins.
export function inShort(call: Call, tense: Tense = "asked"): string {
  return (
    (kindOfCall(call) === "execute" ? purposeOf(call.input) : undefined) ??
    `${verbOf(call, tense)} ${firstLine(shortly(call))}`.trim()
  );
}

// What an agent asks leave to do with the call, in a sentence that has the
// command itself.
export const askedTo = (call: Call) =>
  `Asks to ${(verbOf(call) || "use").toLowerCase()} ${firstLine(shortly(call))}`;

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
