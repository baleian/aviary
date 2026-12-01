import type { Item, Turn } from "./types.ts";

// Said is what a turn has said and done so far: the items of its record,
// and what its events have added to them since, the same way the API
// assembles the items of an ended turn.
export interface Said {
  items: Item[];
}

export const NOTHING: Said = { items: [] };

// recorded returns what a turn that has not ended has said and done so far,
// as its record has it. The record lists the surfaces that wait for a
// person apart from its items, and the items say so here, as after the
// events that told it.
export function recorded(turn: Turn): Said {
  const waiting = turn.surfaces ?? [];
  const items = (turn.items ?? []).map((item) =>
    item.type === "surface" && waiting.includes(item.id)
      ? { ...item, waiting: true }
      : item,
  );
  return { items };
}

// add returns said after the turn's next event. An event that is not about
// an item returns said unchanged, and turn.rewound returns NOTHING: the
// turn's events follow it again from the first.
export function add(
  said: Said,
  type: string,
  data: Record<string, unknown>,
): Said {
  switch (type) {
    case "turn.rewound":
      return NOTHING;
    case "message.delta":
    case "thought.delta": {
      if (typeof data.text !== "string" || !data.text) return said;
      const kind = type === "message.delta" ? "message" : "thought";
      const last = said.items.at(-1);
      // A piece that does not begin an item continues the last one.
      if (!data.begins && last?.type === kind) {
        const joined = { ...last, text: last.text + data.text };
        return { items: said.items.with(-1, joined) };
      }
      const begun: Item = { type: kind, text: data.text };
      return { items: [...said.items, begun] };
    }
    case "tool.call":
    case "tool.update":
      return { ...said, items: merge(said.items, "tool_call", data) };
    case "plan.update": {
      // The plan keeps its first position, with its latest entries.
      const plan = { ...data, type: "plan" } as Item;
      const at = said.items.findIndex((item) => item.type === "plan");
      const items = at < 0 ? [...said.items, plan] : said.items.with(at, plan);
      return { ...said, items };
    }
    case "mcp.unsupported": {
      const unsupported = { ...data, type: "mcp_unsupported" } as Item;
      return { ...said, items: [...said.items, unsupported] };
    }
    case "approval.requested":
    case "approval.resolved":
      return { ...said, items: merge(said.items, "approval", data) };
    case "surface.update": {
      // A surface's messages arrive one at a time.
      const at = said.items.findIndex(
        (item) => item.type === "surface" && item.id === data.id,
      );
      if (at < 0) {
        const begun = {
          type: "surface",
          id: data.id,
          messages: [data.message],
        };
        return { ...said, items: [...said.items, begun as Item] };
      }
      const surface = said.items[at] as Extract<Item, { type: "surface" }>;
      const messages = [
        ...surface.messages,
        data.message as Record<string, unknown>,
      ];
      return { ...said, items: said.items.with(at, { ...surface, messages }) };
    }
    case "surface.waiting":
      return {
        ...said,
        items: merge(said.items, "surface", {
          id: data.id,
          waiting: true,
          asked: true,
        }),
      };
    case "surface.cancelled":
      // The call that waited on the surface ended without an answer.
      return {
        ...said,
        items: merge(said.items, "surface", { id: data.id, waiting: false }),
      };
    case "surface.answered": {
      // The data that the person sent becomes the surface's data, and the
      // answer follows in the turn.
      const at = said.items.findIndex(
        (item) => item.type === "surface" && item.id === data.id,
      );
      let items = said.items;
      if (at >= 0) {
        const surface = items[at] as Extract<Item, { type: "surface" }>;
        const messages = data.data
          ? [
              ...surface.messages,
              {
                version: "1.0",
                updateDataModel: {
                  surfaceId: data.id,
                  path: "/",
                  value: data.data,
                },
              },
            ]
          : surface.messages;
        items = items.with(at, { ...surface, messages, waiting: false });
      }
      const answer = {
        type: "answer",
        surface: data.id,
        text: data.text,
        ...(data.action ? { action: data.action } : {}),
        ...(data.by ? { by: data.by } : {}),
      } as Item;
      return { ...said, items: [...items, answer] };
    }
    default:
      return said;
  }
}

// merge copies an event's fields into the item with the event's ID, which
// the first event that names it creates.
function merge(
  items: Item[],
  type: "tool_call" | "approval" | "surface",
  data: Record<string, unknown>,
): Item[] {
  const at = items.findIndex(
    (item) => item.type === type && item.id === data.id,
  );
  if (at < 0) return [...items, { ...data, type } as Item];
  return items.with(at, { ...items[at], ...data } as Item);
}
