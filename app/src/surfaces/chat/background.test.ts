// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { expect, test } from "vitest";
import type { Turn, Work, WorkApproval } from "../../client/api.ts";
import {
  type Beside,
  endBackground,
  keepApproval,
  keepBackground,
  keepEarlier,
  keepFollowUps,
  keepWork,
  once,
} from "./background.ts";

// A command that began at the minute, and ended at the other if any.
function work(began: number, ended?: number): Work {
  const at = (minute: number) => `2026-12-01T09:${10 + minute}:00Z`;
  return {
    id: `work-${began}`,
    kind: "terminal",
    state: ended ? "ended" : "running",
    started_at: at(began),
    ...(ended && { ended_at: at(ended) }),
  };
}

const ids = (works: readonly Work[]) => works.map(({ id }) => id);
const kept = (client: QueryClient) =>
  client.getQueryData<Beside>(["background", "s"])!;

test("puts what goes on first as it began, and then what ended last", () => {
  const all = [work(5, 6), work(1), work(2, 9), work(3), work(4, 7)];
  expect(ids(once([...all, work(5)]))).toEqual([
    "work-1",
    "work-3",
    "work-2",
    "work-4",
    "work-5",
  ]);
});

test("keeps what ended while a session is open, and drops what is no longer told", () => {
  const client = new QueryClient();
  keepBackground(client, "s", {
    work: [work(1), work(2), work(3)],
    approvals: [],
    tracked: true,
  });
  keepWork(client, "s", work(1, 5));
  expect(ids(kept(client).work)).toEqual(["work-2", "work-3", "work-1"]);
  // The stream was cut while the second ended: the list of what ended has
  // it, and says how.
  client.setQueryData(["ended-work", "s"], { pages: [], pageParams: [] });
  keepBackground(client, "s", {
    work: [work(3)],
    approvals: [],
    tracked: true,
  });
  expect(ids(kept(client).work)).toEqual(["work-3", "work-1"]);
  expect(client.getQueryState(["ended-work", "s"])!.isInvalidated).toBe(true);

  endBackground(client, "s");
  expect(kept(client)).toEqual({
    tracked: true,
    work: [work(1, 5)],
    approvals: [],
    followUps: {},
  });
});

const response = (
  began: number,
  ended?: number,
  more?: Partial<Work>,
): Work => ({
  ...work(began, ended),
  kind: "response",
  turn_id: "turn",
  ...more,
});
// The turns as they are read, with the last of what followed one of them.
const read = (client: QueryClient, follow_ups: Work[], earlier = false) =>
  keepFollowUps(client, "s", [
    { id: "turn", follow_ups, earlier_follow_ups: earlier } as Turn,
  ]);
const after = (client: QueryClient) => {
  const { works, earlier } = kept(client).followUps.turn!;
  return { ids: ids(works), earlier };
};

test("reads the turns again only if a response was missed", () => {
  const client = new QueryClient();
  read(client, [response(1, 2)]);
  const begins = (last?: Work) => {
    client.setQueryData(["turns", "s"], {
      pages: [[{ id: "turn" }]],
      pageParams: [undefined],
    });
    keepBackground(client, "s", { work: [], approvals: [], response: last });
    return client.getQueryState(["turns", "s"])!.isInvalidated;
  };
  // The turns have it, or the window was told of it as it began.
  expect(begins(response(1, 2))).toBe(false);
  keepWork(client, "s", response(3));
  expect(begins(response(3))).toBe(false);
  keepWork(client, "s", response(3, 4));
  expect(begins(response(3, 4))).toBe(false);
  expect(after(client).ids).toEqual(["work-1", "work-3"]);

  // Others may have come before one that is new. The turns have those.
  expect(begins(response(5))).toBe(true);
  read(client, [response(1, 2), response(3, 4), response(4, 4), response(5)]);
  expect(after(client).ids).toEqual(["work-1", "work-3", "work-4", "work-5"]);
  // It ended, and a newer turn has started.
  expect(begins()).toBe(true);
  read(client, [response(4, 4), response(5, 6)], true);
  expect(begins()).toBe(false);
});

test("does not take a response to go on whose turn is no longer read", () => {
  const client = new QueryClient();
  const turns = (...ids: string[]) =>
    client.setQueryData(["turns", "s"], {
      pages: [ids.map((id) => ({ id }))],
      pageParams: [undefined],
    });
  const begins = () => {
    keepBackground(client, "s", { work: [], approvals: [] });
    return client.getQueryState(["turns", "s"])!.isInvalidated;
  };
  read(client, [response(1)]);
  turns("turn");
  // It ended while no stream told of it, and so many turns came since that
  // its own is not among those that are read again.
  expect(begins()).toBe(true);
  turns("newer");
  expect(begins()).toBe(false);
});

test("keeps what the stream told of the responses when an older answer comes", () => {
  const client = new QueryClient();
  const stopping = {
    cancel: { at: "2026-12-01T09:20:00Z", confirm_by: "2026-12-01T09:20:30Z" },
  };
  read(client, [response(1), response(2)]);
  keepWork(client, "s", response(1, 3));
  keepWork(client, "s", response(2, undefined, stopping));
  keepWork(client, "s", response(4));
  // The server answered this before any of that.
  read(client, [response(1), response(2)]);
  expect(kept(client).followUps.turn!.works).toEqual([
    response(1, 3),
    response(2, undefined, stopping),
    response(4),
  ]);
  // What ended while no stream told of it has ended.
  read(client, [response(1, 3), response(2, 5), response(4, 5)]);
  expect(kept(client).followUps.turn!.works.map((one) => one.ended_at)).toEqual(
    [response(1, 3), response(2, 5), response(4, 5)].map((one) => one.ended_at),
  );
});

test("keeps the earlier responses that were read, unless some after them are missing", () => {
  const client = new QueryClient();
  const turns = read(client, [response(3, 3), response(4, 4)], true);
  // The turns are kept without them.
  expect(turns).toEqual([{ id: "turn" }]);
  const earlier = { works: [response(1, 1), response(2, 2)], earlier: false };
  keepEarlier(client, "s", "turn", "work-3", earlier);
  // The answer to a second request is for what the window no longer lacks.
  keepEarlier(client, "s", "turn", "work-3", earlier);
  read(client, [response(4, 4), response(5, 5)], true);
  expect(after(client)).toEqual({
    ids: ["work-1", "work-2", "work-3", "work-4", "work-5"],
    earlier: false,
  });

  // The stream told of the ninth, and the turns do not tell what came
  // between the fifth and the seventh.
  keepWork(client, "s", response(9));
  read(client, [response(7, 7), response(8, 8), response(9)], true);
  expect(after(client)).toEqual({
    ids: ["work-7", "work-8", "work-9"],
    earlier: true,
  });
});

test("keeps the open requests in the order in which they came", () => {
  const client = new QueryClient();
  const asks = (id: string, more?: Partial<WorkApproval>): WorkApproval => ({
    id,
    asked_at: "2026-12-01T09:00:00Z",
    ...more,
  });
  for (const id of ["b", "a"]) keepApproval(client, "s", asks(id));
  keepApproval(client, "s", asks("a", { option_id: "once" }));
  expect(kept(client).approvals).toEqual([
    asks("a", { option_id: "once" }),
    asks("b"),
  ]);
  keepApproval(client, "s", asks("a", { outcome: "selected" }));
  expect(kept(client).approvals).toEqual([asks("b")]);
});
