import type { Body, Turn, WorkEvent, WorkEvents } from "./api.ts";
import { after } from "./turn.ts";

// What was read of the events of a work: those from the position first to
// last, in order, and whether there are some before them.
export interface Told {
  events: readonly WorkEvent[];
  first?: number;
  last?: number;
  earlier: boolean;
}

// The last events of a work, or those before a position, as they were read.
export function toldBy({ events, first, last, more }: WorkEvents): Told {
  return { events, first, last, earlier: more === true };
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

// A message between two agents, in the pieces in which it was told: a block or
// some, and the long texts that those have not.
export interface Between {
  id: string;
  sent: boolean;
  pieces: readonly { content: unknown; bodies?: readonly Body[] }[];
}

// The text of some blocks, or of one.
export function wordsIn(content: unknown): string {
  const blocks = [content].flat() as (
    { text?: string } | string | null | undefined
  )[];
  return blocks
    .map((block) => (typeof block === "object" ? (block?.text ?? "") : ""))
    .join("");
}

// A stretch of what an agent said and did, after a message between it and
// another agent if one came first: it has the items of a turn.
export interface Stretch {
  message?: Between;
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

// The stretches after the events of the work at the base. self is the agent's
// ID, by which the messages that it sent are told from those that it got.
export function continued(
  stretches: readonly Stretch[],
  events: readonly WorkEvent[],
  base = "",
  self?: string,
): readonly Stretch[] {
  const all =
    stretches.length > 0 ? [...stretches] : [{ turn: blank, began: [] }];
  for (const event of events) {
    const { type, data, bodies } = event;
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
          bodies,
          // A piece of another message begins an item.
          ...(text && id !== piece && { begins: true }),
          ...(tool && timed(event, place < 0)),
        },
      },
      event.at,
      base,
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

// A message between two agents begins a stretch. The same message told
// again has another text, or more of it.
function converse(
  all: Stretch[],
  { type, data, bodies }: WorkEvent,
  self?: string,
) {
  const id = String(data.messageId);
  // The bodies are of the content alone.
  const piece = {
    content: data.content,
    bodies: bodies?.filter(({ at }) => at.startsWith("/content")),
  };
  const at = all.findLastIndex((one) => one.message?.id === id);
  if (at < 0) {
    const sent = self !== undefined && data.senderSessionId === self;
    all.push({
      message: { id, sent, pieces: [piece] },
      turn: blank,
      began: [],
    });
    return;
  }
  if (data.content === undefined) return;
  const { message, ...stretch } = all[at]!;
  const more = type === "session.message_chunk";
  all[at] = {
    ...stretch,
    message: {
      ...message!,
      pieces: more ? [...message!.pieces, piece] : [piece],
    },
  };
}

// What a command printed, in base64, or its bytes where they were read apart.
interface Printed {
  data?: string;
  bytes?: Uint8Array;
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
  const output = data.output as Printed | null;
  return { bytes: output?.bytes ?? bytesOf(output?.data), anew: true };
}

// The events with what the command had printed by the last of them that tells
// it anew, if that is long: nothing before that shows. read has as many bytes
// from the end of a long value.
export async function withOutput(
  events: WorkEvent[],
  read: (ref: Body, last: number) => Promise<Blob>,
): Promise<WorkEvent[]> {
  const at = events.findLastIndex((event) => printed(event)?.anew);
  const ref = events[at]?.bodies?.find(({ at }) => at === "/output/data");
  if (!ref || ref.dropped) return events;
  const bytes = await (await read(ref, (kept / 4) * 3)).arrayBuffer();
  const { data, ...event } = events[at]!;
  const output: Printed = { bytes: new Uint8Array(bytes) };
  return events.with(at, { ...event, data: { ...data, output } });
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
        ? { data: data.data as string | undefined }
        : (data.output as Printed | null | undefined);
    size += output?.data?.length ?? ((output?.bytes?.length ?? 0) * 4) / 3;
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
