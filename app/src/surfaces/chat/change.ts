import { structuredPatch } from "diff";
import type { ToolContent, Turn } from "../../client/api.ts";

// A line of a change: taken out, put in, or beside what changed, with its
// number in the file that has it.
interface Line {
  sign: "+" | "-" | " ";
  number: number;
  text: string;
}

// The change of a file: the parts of the file that changed, each with the
// line at which it begins and its lines, and how many lines the change
// puts in and takes out.
export interface Change {
  parts: { at: number; lines: Line[] }[];
  added: number;
  removed: number;
}

// The change that a tool call shows of a file, from its old text to its
// new one.
export function changeOf({ old_text, new_text }: ToolContent): Change {
  const { hunks } = structuredPatch(
    "",
    "",
    old_text ?? "",
    new_text ?? "",
    undefined,
    undefined,
    { context: 3 },
  );
  let added = 0;
  let removed = 0;
  const parts = hunks.map((hunk) => {
    let was = hunk.oldStart;
    let is = hunk.newStart;
    const lines: Line[] = [];
    for (const line of hunk.lines) {
      const text = line.slice(1);
      if (line.startsWith("+")) {
        lines.push({ sign: "+", number: is++, text });
        added++;
      } else if (line.startsWith("-")) {
        lines.push({ sign: "-", number: was++, text });
        removed++;
      } else if (line.startsWith(" ")) {
        lines.push({ sign: " ", number: is++, text });
        was++;
      }
    }
    return { at: hunk.newStart, lines };
  });
  return { parts, added, removed };
}

// A file that turns changed: its changes in order, and how many lines
// they put in and take out in all.
export interface Changed {
  path: string;
  changes: Change[];
  added: number;
  removed: number;
}

// The files that the tool calls of the turns changed, in the order in
// which each was first changed. A change that begins with the text that
// the one before it left is one change with it: a harness that tells the
// whole file each time tells one change of the file in the end.
export function changedIn(turns: Turn[]): Changed[] {
  const files = new Map<string, { old: string; new: string }[]>();
  for (const turn of turns) {
    for (const item of turn.items ?? []) {
      // A call that did not end changed nothing yet.
      if (item.type !== "tool_call" || item.status !== "completed") continue;
      for (const piece of item.content ?? []) {
        if (piece.type !== "diff" || !piece.path) continue;
        const texts = files.get(piece.path) ?? [];
        files.set(piece.path, texts);
        const before = piece.old_text ?? "";
        const last = texts.at(-1);
        if (last?.new === before) last.new = piece.new_text ?? "";
        else texts.push({ old: before, new: piece.new_text ?? "" });
      }
    }
  }
  return [...files].map(([path, texts]) => {
    const changes = texts.map((text) =>
      changeOf({ type: "diff", path, old_text: text.old, new_text: text.new }),
    );
    return {
      path,
      changes,
      added: changes.reduce((sum, change) => sum + change.added, 0),
      removed: changes.reduce((sum, change) => sum + change.removed, 0),
    };
  });
}
