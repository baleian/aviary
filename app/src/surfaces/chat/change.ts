import { structuredPatch } from "diff";
import type { ToolContent } from "../../client/api.ts";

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
