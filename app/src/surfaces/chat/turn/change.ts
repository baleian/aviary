import { structuredPatch } from "diff";
import type {
  Api,
  Item,
  ItemPage,
  ToolCall,
  ToolContent,
  Turn,
} from "../../../client/api.ts";

// A line of a change: taken out, put in, or beside what changed. It has
// its number in the file that has it where the place of the change in the
// file is known.
interface Line {
  sign: "+" | "-" | " ";
  number?: number;
  text: string;
}

// The change of a file: the parts of the file that changed, each with its
// lines and the line at which it begins, where that is known, and how many
// lines the change puts in and takes out.
export interface Change {
  parts: { at?: number; lines: Line[] }[];
  added: number;
  removed: number;
}

// A piece of a file that changed: its lines before and after, and the line
// of the file at which it begins, as the file is after, where that is
// known.
interface Piece {
  old: string[];
  new: string[];
  at?: number;
}

type Placed = Piece & { at: number };

// The piece that a tool call shows of a file. Harnesses tell one of three:
// lines of the file with the line at which they begin, a text that was
// replaced wherever in the file it was, or the whole file, which has no
// old text.
function pieceOf({ old_text, new_text }: ToolContent, line?: number): Piece {
  if (!old_text) return { old: [], new: linesOf(new_text ?? ""), at: 1 };
  if (line !== undefined) {
    return { old: old_text.split("\n"), new: split(new_text ?? ""), at: line };
  }
  return { old: linesOf(old_text), new: linesOf(new_text ?? "") };
}

// The lines of a text that ends its last line or does not.
function linesOf(text: string): string[] {
  return split(text.endsWith("\n") ? text.slice(0, -1) : text);
}

// The lines that were joined to the text.
function split(text: string): string[] {
  return text === "" ? [] : text.split("\n");
}

// The changes of files that a call shows, each with the line at which it
// begins if the call tells one: a harness that tells lines gives a
// location for each change of a file, in order.
export function shownBy({
  content,
  locations,
}: Pick<ToolCall, "content" | "locations">): {
  content: ToolContent;
  line?: number;
}[] {
  const told = new Map<string, number>();
  return (content ?? [])
    .filter((piece) => piece.type === "diff" && piece.path)
    .map((piece) => {
      const nth = told.get(piece.path!) ?? 0;
      told.set(piece.path!, nth + 1);
      const line = (locations ?? []).filter(
        (location) => location.path === piece.path,
      )[nth]?.line;
      return { content: piece, line };
    });
}

// The change that a tool call shows of a file, from its old text to its
// new one. line is the line of the file at which the texts begin, if the
// call tells it.
export function changeOf(content: ToolContent, line?: number): Change {
  return drawn([pieceOf(content, line)]);
}

// A file that a turn changed, with its change from before the turn to
// after it.
export type Changed = Change & { path: string };

// What the calls of a turn changed, by the last of them: a call that has
// ended does not change, and a turn that goes on is told again and again.
const known = new WeakMap<object, { calls: number; files: Changed[] }>();

// The files that the tool calls of a turn changed, in the order in which
// each was first changed. What a call changed of what an earlier call left
// is one change with it, so that a file has its change of the turn and not
// a change for each call.
export function changedIn(turn: Turn): Changed[] {
  // A call that did not end changed nothing yet.
  const calls = (turn.items ?? []).filter(changesFile);
  const last = calls.at(-1);
  if (!last) return [];
  const kept = known.get(last);
  if (kept?.calls === calls.length) return kept.files;

  const pieces = new Map<string, Piece[]>();
  for (const call of calls) {
    for (const { content, line } of shownBy(call)) {
      const before = pieces.get(content.path!) ?? [];
      const next = pieceOf(content, line);
      pieces.set(
        content.path!,
        // The whole file, written anew.
        !content.old_text
          ? [next]
          : next.at === undefined
            ? within(before, next, content.old_text.endsWith("\n"))
            : among(before, next as Placed),
      );
    }
  }
  const files = [...pieces].map(([path, of]) => ({ path, ...drawn(of) }));
  known.set(last, { calls: calls.length, files });
  return files;
}

function changesFile(item: Item): item is ToolCall {
  return (
    item.type === "tool_call" &&
    item.status === "completed" &&
    !!item.content?.some((piece) => piece.type === "diff" && piece.path)
  );
}

// A preview may hide a change or the line numbers of a visible diff.
export function needsReview(turn: Turn) {
  return (
    turn.next_item !== undefined ||
    !!turn.excerpts?.some((ref) => {
      const tool = turn.items?.[ref.item - 1];
      return (
        tool?.type === "tool_call" &&
        tool.status === "completed" &&
        ((ref.field === "content" && !ref.no_diff) ||
          (ref.field === "locations" && changesFile(tool)))
      );
    })
  );
}

export function changedTurns(turns: readonly Turn[]): Turn[] {
  return turns
    .filter((turn) => turn.items?.some(changesFile) || needsReview(turn))
    .reverse();
}

// Read one page at a time. Keep only edits, in order, so a later call
// can change a line written by a call on a previous page.
export async function reviewChanges(
  api: Api,
  session: string,
  turn: Turn,
  signal: AbortSignal,
) {
  const edits: ToolCall[] = [];
  let page: ItemPage = turn;
  let after = 0;
  for (;;) {
    for (const [index, item] of (page.items ?? []).entries()) {
      if (item.type !== "tool_call" || item.status !== "completed") continue;
      const field = (name: string) =>
        page.excerpts?.find(
          (ref) => ref.item === after + index + 1 && ref.field === name,
        );
      const ref = field("content");
      let content = item.content;
      if (ref?.no_diff) continue;
      if (ref) {
        const source = await api.source(session, ref, 0, ref.end, signal);
        const lines = await source.text();
        content = lines
          .trimEnd()
          .split("\n")
          .map((line) => JSON.parse(line) as ToolContent)
          .filter((block) => block.type === "diff");
      }
      const call = { ...item, content };
      if (!changesFile(call)) continue;
      const locations = field("locations");
      if (locations) {
        const source = await api.source(
          session,
          locations,
          0,
          locations.end,
          signal,
        );
        call.locations = JSON.parse(await source.text());
      }
      edits.push(call);
    }
    if (page.next_item === undefined) break;
    after = page.next_item;
    page = await api.items(session, turn, after, signal);
  }
  return changedIn({ ...turn, items: edits });
}

// The pieces of a file after a change of lines whose place is known. The
// pieces that the lines touch are one piece with the change, and those
// after it move by as many lines as it puts in or takes out.
function among(pieces: Piece[], next: Placed): Piece[] {
  const end = next.at + next.old.length;
  const touched = pieces
    .filter(
      (piece): piece is Placed =>
        piece.at !== undefined &&
        piece.at <= end &&
        next.at <= piece.at + piece.new.length,
    )
    .sort((a, b) => a.at - b.at);
  const first = Math.min(next.at, touched[0]?.at ?? next.at);
  // The lines that the pieces and the change cover, as they were before
  // all of them, and as they are before the change. Only the change tells
  // the lines between the pieces, which nothing changed until now.
  const before: string[] = [];
  const now: string[] = [];
  let line = first;
  const told = (to: number) => {
    const lines = next.old.slice(line - next.at, to - next.at);
    before.push(...lines);
    now.push(...lines);
  };
  for (const piece of touched) {
    if (line < piece.at) told(piece.at);
    before.push(...piece.old);
    now.push(...piece.new);
    line = piece.at + piece.new.length;
  }
  if (line < end) told(end);

  const from = next.at - first;
  const rest = pieces.filter((piece) => !touched.includes(piece as Placed));
  if (!next.old.every((text, at) => now[from + at] === text)) {
    // Something else changed the file since: where the pieces are in it
    // is not known any more.
    return [
      ...rest,
      ...touched.map((piece) => ({ old: piece.old, new: piece.new })),
      next,
    ];
  }
  now.splice(from, next.old.length, ...next.new);
  const moved = next.new.length - next.old.length;
  return [
    ...rest.map((piece) =>
      piece.at !== undefined && piece.at > end
        ? { ...piece, at: piece.at + moved }
        : piece,
    ),
    { old: before, new: now, at: first },
  ];
}

// The pieces of a file after a change of a text whose place is not known.
// A text that is in what an earlier change left is changed there, and one
// that has what earlier changes left in it is one piece with them. lines
// tells that the text is of whole lines.
function within(pieces: Piece[], next: Piece, lines: boolean): Piece[] {
  const old = next.old.join("\n");
  const placeOf = (text: string, inside: string) =>
    text === ""
      ? -1
      : lines
        ? `\n${inside}\n`.indexOf(`\n${text}\n`)
        : inside.indexOf(text);
  for (const piece of pieces) {
    const text = piece.new.join("\n");
    const at = placeOf(old, text);
    if (at < 0) continue;
    const left = split(
      text.slice(0, at) + next.new.join("\n") + text.slice(at + old.length),
    );
    const moved = left.length - piece.new.length;
    return pieces.map((other) =>
      other === piece
        ? { ...piece, new: left }
        : piece.at !== undefined &&
            other.at !== undefined &&
            other.at > piece.at
          ? { ...other, at: other.at + moved }
          : other,
    );
  }
  let before = old;
  const apart = pieces.filter((piece) => {
    if (piece.at !== undefined) return true;
    const text = piece.new.join("\n");
    const at = placeOf(text, before);
    if (at < 0) return true;
    before =
      before.slice(0, at) +
      piece.old.join("\n") +
      before.slice(at + text.length);
    return false;
  });
  return [...apart, { old: split(before), new: next.new }];
}

// The change that the pieces of a file are: those whose place is known in
// the order of the file, with the numbers of their lines, and then the
// others in the order in which they were made.
function drawn(pieces: Piece[]): Change {
  const placed = pieces
    .filter((piece): piece is Placed => piece.at !== undefined)
    .sort((a, b) => a.at - b.at);
  const change: Change = { parts: [], added: 0, removed: 0 };
  // How many more lines the file has above a piece than it had.
  let grown = 0;
  for (const piece of [
    ...placed,
    ...pieces.filter((other) => other.at === undefined),
  ]) {
    const text = (lines: string[]) =>
      lines.length > 0 ? `${lines.join("\n")}\n` : "";
    const { hunks } = structuredPatch(
      "",
      "",
      text(piece.old),
      text(piece.new),
      undefined,
      undefined,
      { context: 3 },
    );
    // The lines of the file above the piece.
    const above = piece.at === undefined ? undefined : piece.at - 1;
    for (const hunk of hunks) {
      let was = hunk.oldStart;
      let is = hunk.newStart;
      const lines: Line[] = [];
      for (const line of hunk.lines) {
        const sign = line[0];
        if (sign !== "+" && sign !== "-" && sign !== " ") continue;
        const number =
          above === undefined
            ? undefined
            : sign === "-"
              ? above - grown + was
              : above + is;
        lines.push({ sign, number, text: line.slice(1) });
        if (sign !== "+") was++;
        if (sign !== "-") is++;
        if (sign === "+") change.added++;
        if (sign === "-") change.removed++;
      }
      change.parts.push({
        at: above === undefined ? undefined : above + hunk.newStart,
        lines,
      });
    }
    if (piece.at !== undefined) grown += piece.new.length - piece.old.length;
  }
  return change;
}
