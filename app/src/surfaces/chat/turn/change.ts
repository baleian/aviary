import { structuredPatch } from "diff";
import type { ToolCall, ToolContent } from "../../../client/api.ts";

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
