// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import { expect, test } from "vitest";
import type { Work, WorkApproval } from "../../client/api.ts";
import {
  type Beside,
  endBackground,
  keepApproval,
  keepBackground,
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
    responses: [],
  });
});

test("reads the turns again only if a response was missed", () => {
  const client = new QueryClient();
  const response = (began: number, ended?: number): Work => ({
    ...work(began, ended),
    kind: "response",
    turn_id: "turn",
  });
  const begins = (last?: Work) => {
    client.setQueryData(["turns", "s"], {
      pages: [[{ id: "turn", follow_ups: [response(1, 2)] }]],
      pageParams: [],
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
  expect(ids(kept(client).responses)).toEqual(["work-1", "work-3"]);

  // Others may have come before one that is new. The turns have those.
  expect(begins(response(5))).toBe(true);
  expect(ids(kept(client).responses)).toEqual(["work-5"]);
  // It ended, and a newer turn has started.
  expect(begins()).toBe(true);
  expect(kept(client).responses).toEqual([]);
  expect(begins()).toBe(false);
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
