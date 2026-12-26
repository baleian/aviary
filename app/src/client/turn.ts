import type {
  Approval,
  AnswerItem,
  Block,
  Body,
  Item,
  SurfaceItem,
  Turn,
} from "./api.ts";
import { cutsInput, excerptsOf, fieldOf, addressed } from "./bodies.ts";

// An event of a turn, as the activity extension has it over A2A. The long
// values that the data has not are in its bodies.
export interface TurnEvent {
  type: string;
  waiting?: boolean;
  data: Record<string, unknown>;
}

// The turn with the long values that an event names for the item at the index,
// in place of those that its fields had, of which the event has some.
function named(
  turn: Turn,
  index: number,
  fields: object,
  bodies: unknown,
  base: string,
): Turn {
  const item = index + 1;
  const had = turn.excerpts ?? [];
  const kept = had.filter(
    (ref) => ref.item !== item || !(fieldOf(ref) in fields),
  );
  if (!bodies && kept.length === had.length) return turn;
  const excerpts = excerptsOf(bodies, turn.id, item);
  const next = addressed({ items: turn.items, excerpts }, base);
  return {
    ...turn,
    items: next.items,
    excerpts: [...kept, ...next.excerpts],
  };
}

export function unanswered(item: Item): item is Approval {
  return (
    item.type === "approval" &&
    item.waiting !== false &&
    !item.outcome &&
    !item.answer &&
    !item.answered_by
  );
}

export function blocked(turn: Turn): boolean {
  return turn.execution === "stopping" || turn.execution === "quarantined";
}

// The turn after the event: a turn that runs is what its events have told
// so far. at is when the event came, and base where the long values of the
// turn are. The events that tell nothing of what a turn has here leave it as
// it is.
export function after(
  turn: Turn,
  { type, data, waiting }: TurnEvent,
  at: string,
  base = "",
): Turn {
  if (type === "turn.snapshot") {
    const { approvals, ...record } = data as unknown as Turn & {
      approvals?: unknown[];
    };
    if (record.id !== turn.id) return turn;
    const saved = addressed(record, base);
    return {
      ...saved,
      message: turn.message,
      ...(cutsInput(turn) && {
        excerpts: [
          ...turn.excerpts!.filter(
            (ref) => ref.item === 0 && fieldOf(ref) === "message",
          ),
          ...(saved.excerpts ?? []),
        ],
      }),
      waiting:
        !blocked(record) &&
        !!(approvals?.length || record.surface_requests?.length),
    };
  }
  const items = turn.items ?? [];
  if (
    [
      "turn.status",
      "turn.completed",
      "turn.cancelled",
      "turn.failed",
      "turn.expired",
    ].includes(type)
  ) {
    turn = {
      ...turn,
      execution: data.execution as Turn["execution"],
      incomplete: data.incomplete === true,
      failure: data.failure as Turn["failure"],
    };
  }
  switch (type) {
    case "turn.status":
      return {
        ...turn,
        state: data.state as Turn["state"],
        waiting: false,
        surface_requests: [],
      };
    case "turn.started":
      return { ...turn, state: "running", started_at: turn.started_at ?? at };
    case "turn.rewound":
      return { ...turn, items: [] };
    case "message.delta":
    case "thought.delta": {
      const kind = type === "message.delta" ? "message" : "thought";
      const text = typeof data.text === "string" ? data.text : "";
      // A piece that is not text, such as a picture.
      const block =
        typeof data.content === "object" && data.content !== null
          ? (data.content as Block)
          : undefined;
      const last = items.at(-1);
      // A piece continues the item before it, unless it begins one, or is
      // text after what is not, or the other way.
      const continues =
        !data.begins &&
        last?.type === kind &&
        (last.content !== undefined) === (block !== undefined);
      const item = block
        ? {
            type: kind,
            content: [...((continues && last.content) || []), block],
          }
        : { type: kind, text: (continues ? (last.text ?? "") : "") + text };
      const next = [...(continues ? items.slice(0, -1) : items), item as Item];
      const nth = (item.content?.length ?? 0) - 1;
      const bodies = (data.bodies as Body[] | undefined)?.map((ref) => ({
        ...ref,
        at: ref.at.replace("/content", `/content/${nth}`),
      }));
      return named({ ...turn, items: next }, next.length - 1, {}, bodies, base);
    }
    case "tool.call":
    case "tool.update": {
      const { bodies, ...fields } = data;
      const index = items.findLastIndex(
        (item) => item.type === "tool_call" && item.id === data.id,
      );
      const position = index < 0 ? items.length : index;
      const next = items.slice();
      next[position] = {
        ...items[position],
        ...fields,
        type: "tool_call",
      } as unknown as Item;
      return named({ ...turn, items: next }, position, fields, bodies, base);
    }
    case "subagent.started":
      return {
        ...turn,
        items: [...items, { ...data, type: "subagent" } as Item],
      };
    case "mcp.unsupported":
      return {
        ...turn,
        items: [...items, { ...data, type: "mcp_unsupported" } as Item],
      };
    case "plan.update": {
      // A turn has one plan, where it was first told: the last one told.
      const plan = { type: "plan", entries: data.entries } as Item;
      const at = items.findIndex((item) => item.type === "plan");
      const next = at === -1 ? [...items, plan] : items.with(at, plan);
      return named(
        { ...turn, items: next },
        next.indexOf(plan),
        plan,
        data.bodies,
        base,
      );
    }
    case "approval.requested": {
      const { bodies, ...asked } = data;
      const request = {
        ...asked,
        ...(waiting === false && { waiting: false }),
        type: "approval",
      } as Item;
      const next = {
        ...turn,
        waiting: !blocked(turn) && (waiting !== false || !!turn.waiting),
        items: [...items, request],
      };
      return named(next, items.length, asked, bodies, base);
    }
    case "approval.resolved": {
      // The request has its outcome. The turn waits on if another does.
      const resolved = items.map((item) =>
        item.type === "approval" && item.id === data.id
          ? ({ ...item, ...data, type: "approval" } as Item)
          : item,
      );
      return {
        ...turn,
        items: resolved,
        waiting:
          !blocked(turn) &&
          ((turn.surface_requests?.length ?? 0) > 0 ||
            resolved.some(unanswered)),
      };
    }
    case "surface.update": {
      // A surface's messages are its item's, which began with the first.
      const id = String(data.id ?? "");
      const message = data.message as Record<string, unknown>;
      const at = items.findIndex(
        (item) => item.type === "surface" && item.id === id,
      );
      if (at === -1) {
        const drawn: SurfaceItem = { type: "surface", id, messages: [message] };
        return { ...turn, items: [...items, drawn] };
      }
      const had = items[at] as SurfaceItem;
      return {
        ...turn,
        items: items.with(at, { ...had, messages: [...had.messages, message] }),
      };
    }
    case "surface.waiting": {
      const id = String(data.id ?? "");
      const request = String(data.request ?? "");
      const open = waiting !== false && !blocked(turn) && !!request;
      return {
        ...turn,
        waiting: open || (!blocked(turn) && !!turn.waiting),
        surface_requests: open
          ? [...(turn.surface_requests ?? []), { id, request }]
          : turn.surface_requests,
        items: items.map((item) =>
          item.type === "surface" && item.id === id
            ? { ...item, asked: true }
            : item,
        ),
      };
    }
    case "surface.answered":
    case "surface.cancelled": {
      // The surface no longer waits. An answer is an item, and the data
      // that it leaves on the surface is the surface's last message.
      const id = String(data.id ?? "");
      const remaining = (turn.surface_requests ?? []).filter(
        (one) => one.request !== data.request,
      );
      let shown = items;
      if (type === "surface.answered") {
        const left = data.data;
        if (typeof left === "object" && left !== null) {
          shown = shown.map((item) =>
            item.type === "surface" && item.id === id
              ? {
                  ...item,
                  messages: [
                    ...item.messages,
                    {
                      version: "1.0",
                      updateDataModel: {
                        surfaceId: id,
                        path: "/",
                        value: left,
                      },
                    },
                  ],
                }
              : item,
          );
        }
        const answer: AnswerItem = {
          type: "answer",
          surface: id,
          ...(typeof data.request === "string" && { request: data.request }),
          ...(typeof data.text === "string" && { text: data.text }),
          ...(typeof data.action === "object" &&
            data.action !== null && {
              action: data.action as AnswerItem["action"],
            }),
        };
        shown = [...shown, answer];
      }
      return {
        ...turn,
        items: shown,
        surface_requests: remaining,
        waiting:
          !blocked(turn) && (remaining.length > 0 || shown.some(unanswered)),
      };
    }
    case "turn.completed":
      return {
        ...turn,
        state: "completed",
        waiting: false,
        surface_requests: [],
        ended_at: at,
        ...(typeof data.stop_reason === "string" && {
          stop_reason: data.stop_reason,
        }),
        ...(typeof data.usage === "object" && {
          usage: data.usage as Turn["usage"],
        }),
      };
    case "turn.failed":
      return {
        ...turn,
        state: "failed",
        waiting: false,
        surface_requests: [],
        ended_at: at,
        failure: {
          reason: String(data.reason ?? ""),
          ...(typeof data.message === "string" && { message: data.message }),
        },
      };
    case "turn.cancelled":
      return {
        ...turn,
        state: "cancelled",
        waiting: false,
        surface_requests: [],
        ended_at: at,
        // Who stopped it, if someone did.
        ...(typeof data.by === "object" &&
          data.by !== null && { cancelled_by: data.by as Turn["sender"] }),
      };
    case "turn.expired":
      return { ...turn, state: "expired", ended_at: at };
    default:
      return turn;
  }
}

// Whether the turn has ended, in any way.
export function ended(turn: Turn): boolean {
  return turn.state !== "queued" && turn.state !== "running";
}
