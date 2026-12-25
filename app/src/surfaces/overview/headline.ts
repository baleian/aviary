import type { Counted } from "./counts.ts";

const words =
  "No One Two Three Four Five Six Seven Eight Nine Ten Eleven Twelve".split(
    " ",
  );

// What goes on in a space, in a sentence: that agents need the person
// before that they work, and that before what goes on in the background.
export function headline(rows: readonly Counted[]): string {
  const said = (count: number, one: string, more: string) =>
    `${words[count] ?? count} ${count === 1 ? one : more}`;
  const count = (is: (row: Counted) => boolean) => rows.filter(is).length;
  const needing = count(({ stats }) => !!stats?.needs_response);
  if (needing) return said(needing, "agent needs you.", "agents need you.");
  const working = count(({ stats }) => !!stats && stats.running > 0);
  if (working) return said(working, "agent is at work.", "agents are at work.");
  const beside = count(({ stats }) => !!stats?.background);
  if (beside)
    return said(
      beside,
      "agent works in the background.",
      "agents work in the background.",
    );
  return rows.length ? "All quiet on the wire." : "No agents yet";
}
