import type { Block, Excerpt, Turn, WorkEvent, WorkEvents } from "./api.ts";
import { after } from "./turn.ts";

// What was read of the events of a work: those from the position first to
// last, in order, and whether there are some before them.
export interface Told {
  events: readonly WorkEvent[];
  first?: number;
  last?: number;
  earlier: boolean;
}

// The last events of the work at the path, or those before a position, as they
// were read.
export function toldBy(
  { events, first, last, more }: WorkEvents,
  work: string,
): Told {
  return {
    events: events.map((event) => addressed(event, work)),
    first,
    last,
    earlier: more === true,
  };
}

// The event of the work at the path, with the address of each file in its
// content.
export function addressed(event: WorkEvent, work: string): WorkEvent {
  const { content } = event.data;
  const blocks = [content].flat() as (Block | null | undefined)[];
  if (!blocks.some(isFile)) return event;
  let nth = 0;
  const all = blocks.map((block) =>
    isFile(block)
      ? { ...block, url: `${work}/events/${event.seq}/media/${++nth}` }
      : block,
  );
  return {
    ...event,
    data: { ...event.data, content: Array.isArray(content) ? all : all[0] },
  };
}

// Whether the block has a file that can be read, or in a list the size of one.
function isFile(block?: Block | null): block is Block {
  if (block?.dropped) return false;
  if (block?.type === "image" || block?.type === "audio") {
    return !!block.data || block.size !== undefined;
  }
  return (
    block?.type === "resource" &&
    (block.resource?.text ?? block.resource?.blob ?? block.size) !== undefined
  );
}

// Both, of which the second goes on where the first ends.
export function joined(before: Told, next: Told): Told {
  if (next.last === undefined) return before;
  if (before.last === undefined) return { ...next, earlier: before.earlier };
  return {
    events: [...before.events, ...next.events],
    first: before.first,
    last: next.last,
    earlier: before.earlier,
  };
}

// A stretch of what an agent said and did, after a message between it and
// another agent if one came first: it has the items of a turn.
export interface Stretch {
  message?: { id: string; text: string; sent: boolean };
  turn: Turn;
  // The event that each of the turn's items began with.
  began: readonly number[];
  // The message that the last piece of text is of.
  piece?: string;
}

const blank: Turn = {
  id: "",
  seq: 0,
  state: "running",
  created_at: "",
  message: { messageId: "", role: "ROLE_USER", parts: [] },
};

// The stretches after the events. self is the agent's ID, by which the
// messages that it sent are told from those that it got.
export function continued(
  stretches: readonly Stretch[],
  events: readonly WorkEvent[],
  self?: string,
): readonly Stretch[] {
  const all =
    stretches.length > 0 ? [...stretches] : [{ turn: blank, began: [] }];
  for (const event of events) {
    const { type, data } = event;
    if (type === "session.message" || type === "session.message_chunk") {
      converse(all, event, self);
      continue;
    }
    // A call that began before a message goes on where it began.
    const tool = type === "tool.call" || type === "tool.update";
    const place = tool
      ? all.findLastIndex((one) => callAt(one.turn, data.id) >= 0)
      : -1;
    const at = place < 0 ? all.length - 1 : place;
    const { turn, began, piece, ...stretch } = all[at]!;
    const text = type === "message.delta" || type === "thought.delta";
    const id = text ? (data.message_id as string | undefined) : piece;
    const next = after(
      turn,
      {
        type,
        data: {
          ...data,
          // A piece of another message begins an item.
          ...(text && id !== piece && { begins: true }),
          ...(tool && timed(event, place < 0)),
        },
        excerpts: tool ? left(turn, event) : undefined,
      },
      event.at,
    );
    all[at] = {
      ...stretch,
      piece: id,
      turn: next,
      began:
        (next.items?.length ?? 0) > began.length
          ? [...began, event.seq]
          : began,
    };
  }
  return all;
}

// The times that a turn has with its calls. Those of a work are when its
// events were told.
function timed({ at, data: { status } }: WorkEvent, begins: boolean) {
  return {
    ...(begins && { started_at: at }),
    ...((status === "completed" || status === "failed") && { ended_at: at }),
  };
}

function callAt(turn: Turn, id: unknown): number {
  return (turn.items ?? []).findLastIndex(
    (item) => item.type === "tool_call" && item.id === id,
  );
}

// What a call is told without, as a turn has it: the event with the whole
// field, if that was kept, is the generation.
function left(
  turn: Turn,
  { seq, data, omitted, dropped }: WorkEvent,
): Excerpt[] {
  const at = callAt(turn, data.id);
  const item = (at < 0 ? (turn.items?.length ?? 0) : at) + 1;
  return Object.entries({ ...omitted, ...dropped }).map(([field, size]) => ({
    turn_id: turn.id,
    item,
    field,
    generation: seq,
    end: size,
    format: "json",
    dropped: dropped !== undefined && field in dropped,
  }));
}

// A message between two agents begins a stretch. The same message told
// again has another text, or more of it.
function converse(all: Stretch[], { type, data }: WorkEvent, self?: string) {
  const id = String(data.messageId);
  const blocks = [data.content].flat() as (
    { type?: string; text?: string } | null | undefined
  )[];
  const text = blocks.map((block) => block?.text ?? "").join("");
  const at = all.findLastIndex((one) => one.message?.id === id);
  if (at < 0) {
    const sent = self !== undefined && data.senderSessionId === self;
    all.push({ message: { id, text, sent }, turn: blank, began: [] });
    return;
  }
  const { message, ...stretch } = all[at]!;
  all[at] = {
    ...stretch,
    message: {
      ...message!,
      text:
        type === "session.message_chunk"
          ? message!.text + text
          : data.content === undefined
            ? message!.text
            : text,
    },
  };
}

// What an event has a command's screen print, and whether that takes the
// place of what the screen shows.
export function printed({
  type,
  data,
}: WorkEvent): { bytes: Uint8Array; anew: boolean } | undefined {
  if (type === "terminal.output") {
    return { bytes: bytesOf(data.data), anew: false };
  }
  if (type !== "terminal.update" || data.output === undefined) return undefined;
  const output = data.output as { data?: string } | null;
  return { bytes: bytesOf(output?.data), anew: true };
}

function bytesOf(base64: unknown): Uint8Array {
  if (typeof base64 !== "string") return new Uint8Array();
  return Uint8Array.from(atob(base64), (letter) => letter.charCodeAt(0));
}

// How much a window keeps of what a command printed, in characters of
// base64.
const kept = 6 * 1024 * 1024;

// What was read of a command's events without those that show no more: what
// came before its output began anew, and the oldest of a very long output.
export function recent(told: Told, limit = kept): Told {
  let from = told.events.length;
  let size = 0;
  while (from > 0) {
    const { type, data } = told.events[from - 1]!;
    const output =
      type === "terminal.output"
        ? data.data
        : (data.output as { data?: string } | null | undefined)?.data;
    size += typeof output === "string" ? output.length : 0;
    if (size > limit && from < told.events.length) break;
    from--;
    if (type === "terminal.update" && data.output !== undefined) {
      return from === 0 && !told.earlier
        ? told
        : { ...told, events: told.events.slice(from), earlier: false };
    }
  }
  if (from === 0) return told;
  const events = told.events.slice(from);
  return { ...told, events, first: events[0]!.seq, earlier: true };
}
