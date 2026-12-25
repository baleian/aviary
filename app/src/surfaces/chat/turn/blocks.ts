import type {
  AnswerItem,
  Approval,
  Item,
  Plan as PlanItem,
  SubagentItem,
  SurfaceItem,
  Unsupported,
  Work,
} from "../../../client/api.ts";
import { unanswered } from "../../../client/turn.ts";

// The items of a turn as what the agent said, each a text or what it gave
// that is not text, its plan, the surfaces that it drew, the subagents that it
// gave work one after another, what it asks a person and no one has answered,
// the MCP servers that its harness cannot use, and between them what it
// thought and did, each run of it a list. With fold, what follows the answers
// on a surface is the surface's trail, as trailsOf says; without, an answer is
// a block of its own.
export type Said =
  | Item[]
  | { type: "detail"; item: Item }
  | { type: "message"; item: Extract<Item, { type: "message" | "thought" }> }
  | { type: "surface"; item: SurfaceItem; trail?: Item[] }
  | { type: "subagents"; items: SubagentItem[] }
  | AnswerItem
  | PlanItem
  | Approval
  | Unsupported;

export function blocks(
  items: Item[],
  accepts: boolean,
  incomplete: Set<Item>,
  fold = true,
): Said[] {
  const { shown, trails } = fold
    ? trailsOf(items, incomplete)
    : { shown: items, trails: new Map<string, Item[]>() };
  const all: Said[] = [];
  for (const item of shown) {
    const last = all.at(-1);
    if (incomplete.has(item)) all.push({ type: "detail", item });
    else if (item.type === "subagent") {
      if (last && !Array.isArray(last) && last.type === "subagents")
        last.items.push(item);
      else all.push({ type: "subagents", items: [item] });
    } else if (item.type === "surface") {
      all.push({ type: "surface", item, trail: trails.get(item.id) });
    } else if (item.type === "answer") {
      all.push(item);
    } else if (
      item.type === "message" ||
      (item.type === "thought" && (!item.text || item.content))
    ) {
      all.push({ type: "message", item });
    } else if (item.type === "plan" && Array.isArray(last)) {
      // The plan is of what is done around it, which it does not part.
      all.splice(-1, 0, item);
    } else if (item.type === "plan" || item.type === "mcp_unsupported") {
      all.push(item);
    } else if (accepts && unanswered(item)) {
      all.push(item);
    } else if (Array.isArray(last)) {
      last.push(item);
    } else {
      all.push([item]);
    }
  }
  return all;
}

// Where the agent is at work, among the blocks of a turn that goes on: the
// last run of what it did, unless it has begun to say something or given
// others work since.
export function atWork(said: Said[]): number {
  const last = said.findLastIndex(Array.isArray);
  const over = said
    .slice(last + 1)
    .some(
      (block) =>
        !Array.isArray(block) &&
        (block.type === "message" || block.type === "subagents"),
    );
  return over ? -1 : last;
}

// The work of the subagents that began at the items, by the item, and the
// rest of it. One that was given work again has an item each time, in the
// order of its works.
export function placed(items: readonly Item[], works: readonly Work[]) {
  const rest = [...works];
  const at = new Map<Item, Work>();
  for (const item of items) {
    if (item.type !== "subagent") continue;
    const nth = rest.findIndex((work) => work.subagent_id === item.id);
    if (nth >= 0) at.set(item, rest.splice(nth, 1)[0]!);
  }
  return { at, rest };
}

// trailsOf splits the items of a turn into those shown on their own and the
// trails of the surfaces that the agent waited on and a person answered: what
// came after such a surface, until the agent drew another one, and what came
// after an answer on it. A trail begins at the surface, not at the answer, as
// a harness may tell what it did before the answer, such as what it thought,
// only after the surface.
function trailsOf(items: Item[], incomplete: Set<Item>) {
  const answered = new Set(
    items.flatMap((item) => (item.type === "answer" ? [item.surface] : [])),
  );
  const visible = new Set<string>();
  const shown: Item[] = [];
  const trails = new Map<string, Item[]>();
  let into: string | undefined;
  for (const item of items) {
    if (item.type === "answer") {
      // A preview or an earlier page may own this answer. Only fold
      // into a surface that can actually display the trail here.
      into = visible.has(item.surface) ? item.surface : undefined;
    } else if (item.type === "surface") {
      if (!incomplete.has(item)) visible.add(item.id);
      shown.push(item);
      into =
        visible.has(item.id) && item.asked && answered.has(item.id)
          ? item.id
          : undefined;
      continue;
    }
    if (into === undefined) {
      shown.push(item);
    } else {
      trails.set(into, [...(trails.get(into) ?? []), item]);
    }
  }
  return { shown, trails };
}

// What the agent said last in a turn, as it wrote it: its last text, with
// the texts right before it that nothing comes between.
export function lastSaid(
  said: Said[],
  previews?: Set<Item>,
): string | undefined {
  const texts = said.map((block) =>
    !Array.isArray(block) && block.type === "message"
      ? block.item.text
      : undefined,
  );
  const end = texts.findLastIndex(Boolean);
  if (end < 0) return undefined;
  let start = end;
  while (start > 0 && texts[start - 1]) start--;
  for (const block of said.slice(start, end + 1)) {
    if (
      !Array.isArray(block) &&
      block.type === "message" &&
      previews?.has(block.item)
    )
      return undefined;
  }
  return texts.slice(start, end + 1).join("\n\n");
}
