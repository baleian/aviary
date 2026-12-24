import { diffArrays, parsePatch, type StructuredPatchHunk } from "diff";
import type {
  Api,
  Excerpt,
  Item,
  ItemPage,
  ToolCall,
  ToolContent,
  Turn,
} from "../../../client/api.ts";

// A line of a change: taken out, put in, or beside what changed. It has
// its number in the file that has it where the place of the change in the
// file is known.
export interface Line {
  sign: "+" | "-" | " " | "\\";
  number?: number;
  text: string;
}

// The change of a file: the parts of the file that changed, each with its
// lines and the line at which it begins, where that is known, and how many
// lines the change puts in and takes out.
export interface Change {
  summary?: string;
  incomplete?: boolean;
  parts: { at?: number; lines: Line[] }[];
  added: number;
  removed: number;
}

// The lines of the parts of a file in two columns: what was, and what is. The
// lines that a change takes out are beside those that it puts in for them,
// and a line that stays is in both, with its number in each.
export function sides(parts: Line[][]): [Line?, Line?][][] {
  // How many more lines the file has after the changes so far.
  let more = 0;
  return parts.map((lines) => {
    const rows: [Line?, Line?][] = [];
    // The first of the rows whose line that is taken out has none beside it.
    let next = 0;
    let side = " ";
    for (const line of lines) {
      // The mark of a last line that does not end is of the line before it.
      if (line.sign !== "\\") side = line.sign;
      if (side === "-") {
        rows.push([line]);
      } else if (side === "+") {
        if (next < rows.length) rows[next]![1] = line;
        else rows.push([undefined, line]);
        next++;
      } else {
        rows.push([
          { ...line, number: line.number && line.number - more },
          line,
        ]);
        next = rows.length;
      }
      if (line.sign === "-") more--;
      if (line.sign === "+") more++;
    }
    return rows;
  });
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

type Edit = ToolContent & {
  operation?: string;
  oldPath?: string;
  hunks?: StructuredPatchHunk[];
};

// Paths and operations come from the change list. A patch is optional and
// may describe only some of those files.
function edits(piece: ToolContent): Edit[] {
  if (piece.type !== "diff") return [];
  if (piece.path) return [piece];
  if (!piece.changes?.length) return [];
  let patches: ReturnType<typeof parsePatch> = [];
  if (piece.patch?.format === "git_patch") {
    try {
      patches = parsePatch(piece.patch.text);
    } catch {
      // Still show the reported operations if the patch cannot be parsed.
    }
  }
  return piece.changes
    .filter((file) => file.path)
    .map((file) => {
      const patch = patches.find(
        (p) =>
          (file.operation === "delete" ? p.oldFileName : p.newFileName) ===
          file.path,
      );
      return { type: "diff", ...file, hunks: patch?.hunks };
    });
}

// V1 gives a location for each change of a file, in order. V2 patches
// carry their own line numbers.
export function shownBy({
  content,
  locations,
}: Pick<ToolCall, "content" | "locations">) {
  const told = new Map<string, number>();
  return (content ?? []).flatMap(edits).map((piece) => {
    const nth = told.get(piece.path!) ?? 0;
    told.set(piece.path!, nth + 1);
    const line = (locations ?? []).filter(
      (location) => location.path === piece.path,
    )[nth]?.line;
    return { content: piece, line };
  });
}

interface FileEdit {
  content: Edit;
  line?: number;
}

const operations: Record<string, string> = { move: "Moved", copy: "Copied" };

// Only merging successive patches needs the lines on both sides. A last
// line that does not end keeps the mark of it, so that it survives another
// edit and differs from one that ends.
function placed(hunk: StructuredPatchHunk): Placed {
  const piece: Placed = { at: hunk.newStart, old: [], new: [] };
  for (const [i, line] of hunk.lines.entries()) {
    const sign = line[0];
    if (sign === "\\") continue;
    const text =
      line.slice(1) +
      (hunk.lines[i + 1]?.startsWith("\\")
        ? "\n\\ No newline at end of file"
        : "");
    if (sign !== "+") piece.old.push(text);
    if (sign !== "-") piece.new.push(text);
  }
  return piece;
}

function display(edits: FileEdit[]): Change {
  const change: Change = { parts: [], added: 0, removed: 0 };
  const patch = edits[0]!.content.hunks;
  // A gap invalidates the net change for this path, including earlier edits.
  if (edits.some(({ content }) => content.operation && !content.hunks?.length))
    change.incomplete = true;
  else if (edits.length === 1 && patch) appendHunks(change, patch, 0, 0);
  else draw(change, merge(edits));
  change.summary = summarize(
    edits.map(({ content }) => content),
    change.incomplete || change.parts.length > 0,
  );
  return change;
}

// What the edits of a file did to it, from whether it was there before the
// first and is there after the last. Edits that undo one another did
// nothing. V1 tells no operations.
function summarize(edits: Edit[], changed: boolean): string | undefined {
  if (!edits[0]!.operation) return;
  const created = edits[0]!.operation === "add";
  const deleted = edits.at(-1)!.operation === "delete";
  if (deleted && (changed || !created)) return "Deleted";
  if (created && !deleted) return "Added";
  const told = edits.findLast(
    ({ operation }) => !["add", "modify", "delete"].includes(operation!),
  );
  if (!told) return changed ? "Modified" : undefined;
  const name = operations[told.operation!] ?? told.operation!;
  return told.oldPath ? name + " from " + told.oldPath : name;
}

function merge(edits: FileEdit[]): Piece[] {
  let pieces: Piece[] = [];
  for (const { content, line } of edits) {
    if (content.hunks) {
      // Nothing is left of a file that is added again, even if no edit
      // tells that it was deleted, as when a command did.
      if (content.operation === "add")
        pieces = pieces.map((piece) => ({ ...piece, new: [] }));
      for (const hunk of content.hunks) pieces = among(pieces, placed(hunk));
      continue;
    }
    const next = pieceOf(content, line);
    pieces = !content.old_text
      ? [next]
      : next.at === undefined
        ? within(pieces, next, content.old_text.endsWith("\n"))
        : among(pieces, next as Placed);
  }
  return pieces;
}

export function changeOf(content: Edit, line?: number): Change {
  return display([{ content, line }]);
}

// A file that a turn changed, with its change from before the turn to
// after it.
export type Changed = Change & { path: string };

// Live patches may replace an earlier call even after the last edit.
const known = new WeakMap<object, { calls: ToolCall[]; files: Changed[] }>();

// The files that the tool calls of a turn changed, in the order in which
// each was first changed. What a call changed of what an earlier call left
// is one change with it, so that a file has its change of the turn and not
// a change for each call.
export function changedIn(turn: Turn): Changed[] {
  // A call that did not end changed nothing yet.
  const calls = (turn.items ?? []).filter(changesFile);
  const first = calls[0];
  if (!first) return [];
  const kept = known.get(first);
  if (
    kept?.calls.length === calls.length &&
    calls.every((call, i) => call === kept.calls[i])
  )
    return kept.files;

  const edits = new Map<string, FileEdit[]>();
  for (const call of calls) {
    for (const edit of shownBy(call)) {
      const path = edit.content.path!;
      const file = edits.get(path) ?? [];
      file.push(edit);
      edits.set(path, file);
    }
  }
  const files = [...edits].map(([path, file]) => ({ path, ...display(file) }));
  known.set(first, { calls, files });
  return files;
}

function changesFile(item: Item): item is ToolCall {
  return (
    item.type === "tool_call" &&
    item.status === "completed" &&
    !!item.content?.some(
      (piece) =>
        piece.type === "diff" &&
        (piece.path || piece.changes?.some((file) => file.path)),
    )
  );
}

// Live tool patches can arrive without advancing the saved revision.
// Track only the inputs of the review, never the text of an entire patch.
const versions = new WeakMap<object, number>();
let lastVersion = 0;

function version(value?: object) {
  if (!value) return;
  if (!versions.has(value)) versions.set(value, ++lastVersion);
  return versions.get(value);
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

export function reviewKey(turn: Turn) {
  const sources = turn.excerpts?.flatMap((ref) => {
    const tool = turn.items?.[ref.item - 1];
    if (tool?.type !== "tool_call" || tool.status !== "completed") return [];
    if (ref.field === "locations" || (ref.field === "content" && !ref.no_diff))
      return [
        [ref.item, ref.field, ref.generation, ref.end, version(tool.locations)],
      ];
    return [];
  });
  return [
    turn.id,
    turn.revision,
    turn.next_item,
    sources,
    turn.items
      ?.filter(changesFile)
      .map((call) => [version(call.content), version(call.locations)]),
  ];
}

export function changedTurns(turns: readonly Turn[]): Turn[] {
  return turns
    .filter((turn) => turn.items?.some(changesFile) || needsReview(turn))
    .reverse();
}

type Field = Pick<ToolCall, "locations" | "content">;

async function readField(
  api: Api,
  session: string,
  ref: Excerpt,
  signal: AbortSignal,
): Promise<Field> {
  const source = await api.source(session, ref, 0, ref.end, signal);
  const text = await source.text();
  signal.throwIfAborted();
  if (ref.field === "locations") return { locations: JSON.parse(text) };
  const content = text
    .trimEnd()
    .split("\n")
    .map((line) => JSON.parse(line) as ToolContent)
    .filter((block) => block.type === "diff");
  return { content };
}

// An edit arriving during a read can reuse the pending request. Keep only
// parsed edits for the turn the panel is following, until it closes.
export class ReviewSources {
  private readonly fields = new Map<
    string,
    { ref: Excerpt; abort: AbortController; value: Promise<Field> }
  >();

  read(api: Api, session: string, ref: Excerpt) {
    const key = [ref.turn_id, ref.item, ref.field].join(":");
    const saved = this.fields.get(key);
    if (saved?.ref.generation === ref.generation && saved.ref.end === ref.end)
      return saved.value;
    saved?.abort.abort();
    const abort = new AbortController();
    const value = readField(api, session, ref, abort.signal).catch((error) => {
      if (this.fields.get(key)?.abort === abort) this.fields.delete(key);
      throw error;
    });
    this.fields.set(key, { ref, abort, value });
    return value;
  }

  clear() {
    for (const field of this.fields.values()) field.abort.abort();
    this.fields.clear();
  }
}

// Read one page at a time. Keep only edits, in order, so a later call
// can change a line written by a call on a previous page.
export async function reviewChanges(
  api: Api,
  session: string,
  turn: Turn,
  signal: AbortSignal,
  sources?: ReviewSources,
) {
  const read = async (ref: Excerpt) => {
    signal.throwIfAborted();
    const value = await (sources
      ? sources.read(api, session, ref)
      : readField(api, session, ref, signal));
    signal.throwIfAborted();
    return value;
  };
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
        content = (await read(ref)).content;
      }
      const call = { ...item, content };
      if (!changesFile(call)) continue;
      const locations = field("locations");
      if (locations) {
        call.locations = (await read(locations)).locations;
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
    for (; line < to; line++) {
      const text = next.old[line - next.at]!;
      before.push(text);
      now.push(text);
    }
  };
  for (const piece of touched) {
    if (line < piece.at) told(piece.at);
    for (const text of piece.old) before.push(text);
    for (const text of piece.new) now.push(text);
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
  const after = now
    .slice(0, from)
    .concat(next.new, now.slice(from + next.old.length));
  const moved = next.new.length - next.old.length;
  return [
    ...rest.map((piece) =>
      piece.at !== undefined && piece.at > end
        ? { ...piece, at: piece.at + moved }
        : piece,
    ),
    { old: before, new: after, at: first },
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
function draw(change: Change, pieces: Piece[]) {
  const placed = pieces
    .filter((piece): piece is Placed => piece.at !== undefined)
    .sort((a, b) => a.at - b.at);
  // How many more lines the file has above a piece than it had.
  let grown = 0;
  for (const piece of [
    ...placed,
    ...pieces.filter((other) => other.at === undefined),
  ]) {
    // The lines of the file above the piece.
    const above = piece.at === undefined ? undefined : piece.at - 1;
    appendHunks(change, compare(piece), above, grown);
    if (piece.at !== undefined) grown += piece.new.length - piece.old.length;
  }
}

type Hunk = Pick<StructuredPatchHunk, "oldStart" | "newStart" | "lines">;

// The parts of a piece that changed, each with up to three lines before
// and after it. A line that only one side has is changed for certain, so
// only the others are compared. That takes the square of how many of them
// differ: past two thousand, which would hold up the page, all between the
// same start and end is taken out and put in again.
function compare({ old, new: now }: Piece): Hunk[] {
  const shared = (lines: string[], other: string[]) => {
    const has = new Set(other);
    return [...lines.keys()].filter((at) => has.has(lines[at]!));
  };
  const was = shared(old, now);
  const is = shared(now, old);
  const same = diffArrays(was, is, {
    comparator: (a, b) => old[a] === now[b],
    maxEditLength: 2000,
  });

  // Every line with its sign.
  const lines: string[] = [];
  let [from, to] = [0, 0];
  const change = (before: number, after: number) => {
    while (from < before) lines.push("-" + old[from++]);
    while (to < after) lines.push("+" + now[to++]);
  };
  const keep = () => {
    lines.push(" " + now[to++]);
    from++;
  };
  if (!same) {
    while (from < old.length && old[from] === now[to]) keep();
    let end = 0;
    while (
      end < Math.min(old.length - from, now.length - to) &&
      old.at(-1 - end) === now.at(-1 - end)
    )
      end++;
    change(old.length - end, now.length - end);
    while (from < old.length) keep();
  }
  let passed = 0;
  for (const { value, count, added, removed } of same ?? []) {
    if (added) continue;
    if (!removed)
      for (const [i, at] of value.entries()) {
        change(was[passed + i]!, at);
        keep();
      }
    passed += count;
  }
  change(old.length, now.length);

  const shown: boolean[] = [];
  for (const [at, line] of lines.entries())
    if (line[0] !== " ")
      for (let near = Math.max(at - 3, 0); near <= at + 3; near++)
        shown[near] = true;
  const hunks: Hunk[] = [];
  let [oldStart, newStart] = [1, 1];
  for (const [at, line] of lines.entries()) {
    if (shown[at]) {
      if (!shown[at - 1]) hunks.push({ oldStart, newStart, lines: [] });
      // The mark of a last line that does not end is a line of its own.
      hunks.at(-1)!.lines.push(...line.split("\n"));
    }
    if (line[0] !== "+") oldStart++;
    if (line[0] !== "-") newStart++;
  }
  return hunks;
}

function appendHunks(
  change: Change,
  hunks: Hunk[],
  above: number | undefined,
  grown: number,
) {
  for (const hunk of hunks) {
    let was = hunk.oldStart;
    let is = hunk.newStart;
    const lines: Line[] = [];
    for (const line of hunk.lines) {
      const sign = line[0];
      if (sign === "\\") {
        lines.push({ sign, text: line.slice(1) });
        continue;
      }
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
}
