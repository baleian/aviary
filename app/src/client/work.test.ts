// @vitest-environment node
import { expect, test } from "vitest";
import type { Body, WorkEvent } from "./api.ts";
import {
  continued,
  joined,
  printed,
  recent,
  toldBy,
  withOutput,
  wordsIn,
} from "./work.ts";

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
      const told = events.slice(at, at + size);
      stretches = continued(stretches, told, "/work", "self");
    }
    expect(
      stretches.map(({ message }) => {
        if (!message) return undefined;
        const { pieces, ...of } = message;
        const text = pieces.map(({ content }) => wordsIn(content)).join("");
        return { ...of, text };
      }),
    ).toEqual([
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

test("has the long values of a call where the turn's are", () => {
  const read = event(
    "tool.update",
    { id: "read", title: "Read a.md", content: null, output: "The beginning" },
    {
      bodies: [
        { at: "/content", body: "3", end: 900_000, json: true },
        { at: "/output", body: "5", end: 70_000 },
      ],
    },
  );
  const [stretch] = continued([], [read]);
  expect(stretch!.turn.excerpts).toMatchObject([
    { item: 1, at: "/content", body: "3", end: 900_000 },
    { item: 1, at: "/output", body: "5", end: 70_000 },
  ]);
  // A later value has another body, or none. What the call was not told of is
  // as it was.
  const later = event("tool.update", { id: "read", content: [] });
  const [next] = continued([stretch!], [later]);
  expect(next!.turn.excerpts).toMatchObject([{ item: 1, at: "/output" }]);
});

test("reads the end of what a command printed by the last event that tells it anew", async () => {
  const printing = (body: string) =>
    event(
      "terminal.update",
      { output: { data: "" } },
      { bodies: [{ at: "/output/data", body, end: 40 }] },
    );
  const next = event("terminal.output", { data: btoa("one") });
  const asked: [string, number][] = [];
  const read = async (ref: Body, last: number) => {
    asked.push([ref.body, last]);
    return new Blob(["the end"]);
  };
  const events = await withOutput([printing("6"), printing("7"), next], read);
  const [, last, after] = events.map((one) =>
    new TextDecoder().decode(printed(one)?.bytes),
  );
  expect([last, after]).toEqual(["the end", "one"]);
  expect(asked).toEqual([["7", 4.5 * 2 ** 20]]);
  expect(await withOutput([next], read)).toEqual([next]);
});

test("goes on with a message between agents in the pieces that were told", () => {
  const sent = { messageId: "m", senderSessionId: "main" };
  const text = (text: string) => [{ type: "text", text }];
  const long = { at: "/content/0/text", body: "9", end: 5000 };
  const events = [
    event(
      "session.message",
      { ...sent, content: text("Look at") },
      { bodies: [long, { at: "/meta", body: "10", end: 5000, json: true }] },
    ),
    event("session.message_chunk", { ...sent, content: text(" this.") }),
  ];
  const message = continued([], events, "/work", "main")[1]!.message;
  expect(message).toMatchObject({ id: "m", sent: true });
  expect(message!.pieces).toEqual([
    { content: text("Look at"), bodies: [long] },
    { content: text(" this."), bodies: undefined },
  ]);
  expect(message!.pieces.map(({ content }) => wordsIn(content)).join("")).toBe(
    "Look at this.",
  );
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
  const read = toldBy({
    events: page,
    first: page[0]!.seq,
    last: page[1]!.seq,
    more: true,
  });
  const next = joined(read, toldBy({ events: [], more: false }));
  expect(next).toBe(read);

  // The command cleared what it had printed: nothing before that shows.
  const cleared = joined(
    read,
    toldBy({ events: [anew("three"), output("four")], last: 99 }),
  );
  expect(shown(recent(cleared).events)).toBe("three|four");
  expect(recent(cleared).earlier).toBe(false);
  expect(printed(anew(""))).toEqual({ bytes: new Uint8Array(), anew: true });
  expect(printed(event("terminal.update", { exitStatus: {} }))).toBeUndefined();

  const long = joined(
    { ...read, earlier: false },
    toldBy({ events: [output("three")], last: 99 }),
  );
  const kept = recent(long, 12);
  expect(shown(kept.events)).toBe("two|three");
  expect(kept).toMatchObject({ first: page[1]!.seq, earlier: true });
});

test("gives each file of an event the address that it is read from", () => {
  const image = { type: "image", mimeType: "image/png" };
  const [stretch] = continued(
    [],
    [
      event(
        "tool.update",
        {
          id: "draw",
          content: [
            { type: "text", text: "Saved" },
            { ...image, data: "" },
            { ...image, data: "" },
            { ...image, uri: "data:image/webp;base64," },
            { type: "resource", resource: { uri: "file:///b.pdf", blob: "" } },
            { type: "resource", resource: { uri: "file:///c.txt", text: "" } },
          ],
        },
        {
          bodies: [
            // There is nothing to read of what was not kept.
            { at: "/content/1/data", body: "1", end: 8, dropped: true },
            { at: "/content/2/data", body: "2", end: 8, sha256: "abc" },
            { at: "/content/3/uri", body: "3", end: 8, appends: true },
            { at: "/content/4/resource/blob", body: "4", end: 8 },
            { at: "/content/5/resource/text", body: "5", end: 8 },
          ],
        },
      ),
      said("Here:", "a"),
      event("message.delta", {
        message_id: "a",
        content: { ...image, data: "AAAA" },
      }),
      event(
        "message.delta",
        { message_id: "a", content: { ...image, data: "" } },
        { bodies: [{ at: "/content/data", body: "6", end: 8 }] },
      ),
    ],
    "/work",
  );
  const { items, excerpts } = stretch!.turn;
  const file = (body: number) => `/work/bodies/${body}?end=8&decode=base64`;
  expect(items).toMatchObject([
    {
      content: [
        { text: "Saved" },
        { ...image, size: 6, dropped: true },
        { ...image, size: 6, digest: "abc", url: file(2) },
        { type: "image", mimeType: "image/webp", url: file(3) },
        { resource: { uri: "file:///b.pdf" }, size: 6, url: file(4) },
        { size: 8, url: "/work/bodies/5?end=8" },
      ],
    },
    { type: "message", text: "Here:" },
    {
      type: "message",
      content: [
        { ...image, data: "AAAA" },
        { ...image, url: file(6) },
      ],
    },
  ]);
  expect(excerpts).toEqual([]);
});
