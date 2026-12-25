// @vitest-environment node
import { expect, test } from "vitest";
import type { WorkEvent } from "./api.ts";
import { continued, joined, printed, recent, toldBy } from "./work.ts";

let last = 0;
function event(type: string, data: object, more?: Partial<WorkEvent>) {
  const at = "2026-12-01T09:00:00Z";
  return { seq: ++last, type, at, data, ...more } as WorkEvent;
}

const said = (text: string, message_id: string) =>
  event("message.delta", { text, message_id });
const message = (type: string, messageId: string, text: string, from = "p") =>
  event(type, {
    messageId,
    senderSessionId: from,
    content: [{ type: "text", text }],
  });

test("reads what a subagent said and did, between the messages it got and sent", () => {
  const events = [
    message("session.message", "task", "Check the "),
    message("session.message_chunk", "task", "docs."),
    said("I will ", "a"),
    said("look.", "a"),
    said("Two pages are old.", "b"),
    event("tool.call", { id: "read", kind: "read", title: "Read a.md" }),
    message("session.message", "reply", "Half done.", "self"),
    // The call began before the message.
    event("tool.update", { id: "read", status: "completed" }),
  ];
  // The events come a few at a time, wherever a page of them ends.
  for (const size of [1, 3, events.length]) {
    let stretches = continued([], []);
    for (let at = 0; at < events.length; at += size) {
      stretches = continued(stretches, events.slice(at, at + size), "self");
    }
    expect(stretches.map((one) => one.message)).toEqual([
      undefined,
      { id: "task", text: "Check the docs.", sent: false },
      { id: "reply", text: "Half done.", sent: true },
    ]);
    expect(stretches[1]!.turn.items).toMatchObject([
      { type: "message", text: "I will look." },
      { type: "message", text: "Two pages are old." },
      { type: "tool_call", id: "read", status: "completed" },
    ]);
    expect(stretches[2]!.turn.items ?? []).toEqual([]);
  }
});

test("tells when the calls of a subagent began and ended, by their events", () => {
  const at = (second: number) => `2026-12-01T09:00:0${second}Z`;
  const [stretch] = continued(
    [],
    [
      event("tool.call", { id: "a", status: "pending" }, { at: at(1) }),
      event("tool.update", { id: "a", title: "ls" }, { at: at(6) }),
      event("tool.update", { id: "a", status: "failed" }, { at: at(7) }),
      // A harness may tell of a call only once it is over.
      event("tool.update", { id: "b", status: "completed" }, { at: at(8) }),
    ],
  );
  expect(stretch!.turn.items).toEqual([
    {
      type: "tool_call",
      id: "a",
      title: "ls",
      status: "failed",
      started_at: at(1),
      ended_at: at(7),
    },
    {
      type: "tool_call",
      id: "b",
      status: "completed",
      started_at: at(8),
      ended_at: at(8),
    },
  ]);
});

test("leaves the place of what a list left out of a call", () => {
  const call = event(
    "tool.update",
    { id: "read", title: "Read a.md", content: [{ type: "text" }] },
    { omitted: { content: 900_000 } },
  );
  const [stretch] = continued([], [call]);
  expect(stretch!.turn.excerpts).toMatchObject([
    { item: 1, field: "content", generation: call.seq, end: 900_000 },
  ]);
});

test("goes on from the page that was read, and keeps the end of a long output", () => {
  const output = (text: string) =>
    event("terminal.output", { data: btoa(text) });
  const anew = (text: string) =>
    event("terminal.update", { output: { data: btoa(text) } });
  const shown = (events: readonly WorkEvent[]) =>
    events
      .map((one) => new TextDecoder().decode(printed(one)?.bytes))
      .join("|");
  const page = [output("one"), output("two")];
  const read = toldBy(
    {
      events: page,
      first: page[0]!.seq,
      last: page[1]!.seq,
      more: true,
    },
    "/work",
  );
  const next = joined(read, toldBy({ events: [], more: false }, "/work"));
  expect(next).toBe(read);

  // The command cleared what it had printed: nothing before that shows.
  const cleared = joined(
    read,
    toldBy({ events: [anew("three"), output("four")], last: 99 }, "/work"),
  );
  expect(shown(recent(cleared).events)).toBe("three|four");
  expect(recent(cleared).earlier).toBe(false);
  expect(printed(anew(""))).toEqual({ bytes: new Uint8Array(), anew: true });
  expect(printed(event("terminal.update", { exitStatus: {} }))).toBeUndefined();

  const long = joined(
    { ...read, earlier: false },
    toldBy({ events: [output("three")], last: 99 }, "/work"),
  );
  const kept = recent(long, 12);
  expect(shown(kept.events)).toBe("two|three");
  expect(kept).toMatchObject({ first: page[1]!.seq, earlier: true });
});

test("gives each file of an event the address that it is read from", () => {
  const image = { type: "image", mimeType: "image/png" };
  const events = [
    event("tool.update", {
      id: "draw",
      content: [
        { type: "text", text: "Saved" },
        // There is nothing to read of what was not kept.
        { ...image, size: 200_000, dropped: true },
        { ...image, size: 300_000 },
        // This one is only where another file is.
        { type: "resource_link", uri: "file:///a", size: 9 },
        { type: "resource", resource: { uri: "file:///b.pdf" }, size: 7 },
      ],
    }),
    event("message.delta", { content: { ...image, data: "AAAA" } }),
    said("Done.", "a"),
  ];
  const [draw, piece, rest] = toldBy({ events }, "/work").events;
  const urls = (draw!.data.content as { url?: string }[]).map(({ url }) => url);
  const media = (seq: number, nth: number) =>
    `/work/events/${seq}/media/${nth}`;
  expect(urls).toEqual([
    undefined,
    undefined,
    media(events[0]!.seq, 1),
    undefined,
    media(events[0]!.seq, 2),
  ]);
  expect(piece!.data.content).toMatchObject({ url: media(piece!.seq, 1) });
  expect(rest).toBe(events[2]);
});
