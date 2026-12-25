// @vitest-environment node
import {
  type InfiniteData,
  InfiniteQueryObserver,
  QueryClient,
} from "@tanstack/react-query";
import { expect, test } from "vitest";
import type { Api, Me, Session } from "../../client/api.ts";
import {
  dropSession,
  keepSession,
  refreshFilters,
  sessionQuery,
  sessionsQuery,
  turnsQuery,
} from "./queries.ts";

const me: Me = { kind: "person", issuer: "idp", subject: "ada", admin: false };

// A session that got its newest message at the minute, by its ID.
function session(id: string, minute: number, more?: Partial<Session>): Session {
  const at = `2026-12-01T09:${String(minute).padStart(2, "0")}:00Z`;
  return {
    id,
    agent_id: "reviewer",
    title: id,
    created_at: at,
    active_at: at,
    owner: { issuer: "idp", subject: "ada" },
    ...more,
  };
}

// The IDs of the sessions on each page of a list that was read.
function pages(queryClient: QueryClient, of: object): string[][] {
  return queryClient
    .getQueryData<InfiniteData<{ sessions: Session[] }>>(["sessions", of])!
    .pages.map((page) => page.sessions.map((other) => other.id));
}

// A list of the space that was read: two pages, and more after them
// unless it was read to its end.
function read(of: object, more: boolean) {
  const queryClient = new QueryClient();
  queryClient.setQueryData(["sessions", of], {
    pages: [
      { sessions: [session("e", 50), session("d", 40)], more: true },
      { sessions: [session("c", 30), session("b", 20)], more },
    ],
    pageParams: [undefined, session("d", 40)],
  });
  return queryClient;
}

test("puts a session where it belongs in a list: the newest message first", () => {
  const all = { space: "platform", mine: false };
  const queryClient = read(all, true);
  // One of the list that got a message: each page after the first keeps
  // as many as it had.
  keepSession(queryClient, "platform", me, session("b", 55, { title: "B" }));
  expect(pages(queryClient, all)).toEqual([
    ["b", "e"],
    ["d", "c"],
  ]);
  // A new one, and one whose title alone changed.
  keepSession(queryClient, "platform", me, session("f", 45));
  keepSession(queryClient, "platform", me, session("d", 40, { title: "D" }));
  expect(pages(queryClient, all)).toEqual([
    ["b", "e", "f"],
    ["d", "c"],
  ]);
  expect(
    queryClient.getQueryData<InfiniteData<{ sessions: Session[] }>>([
      "sessions",
      all,
    ])!.pages[1]!.sessions[0],
  ).toMatchObject({ title: "D" });
  // Sessions that got their messages at the same time are in the order
  // of the server's list.
  keepSession(queryClient, "platform", me, session("g", 45));
  expect(pages(queryClient, all)[0]).toEqual(["b", "e", "g", "f"]);
});

test("leaves a session that is older than a list has read to the page that has it", () => {
  const all = { space: "platform", mine: false };
  const more = read(all, true);
  keepSession(more, "platform", me, session("a", 10));
  expect(pages(more, all)).toEqual([
    ["e", "d"],
    ["c", "b"],
  ]);
  // One of the list that falls behind what was read leaves it.
  keepSession(more, "platform", me, session("d", 5));
  expect(pages(more, all)).toEqual([["e"], ["c", "b"]]);
  // A list that was read to its end has every session.
  const whole = read(all, false);
  keepSession(whole, "platform", me, session("a", 10));
  expect(pages(whole, all)).toEqual([
    ["e", "d", "c"],
    ["b", "a"],
  ]);
});

test("keeps the sessions of others out of the lists of the person's own, and of other spaces", () => {
  const mine = { space: "platform", mine: true };
  const queryClient = read(mine, false);
  const theirs = { owner: { issuer: "idp", subject: "jiwoo" } };
  keepSession(queryClient, "platform", me, session("f", 55, theirs));
  keepSession(queryClient, "payments", me, session("g", 56));
  keepSession(
    queryClient,
    "platform",
    me,
    session("h", 57, { owner: { issuer: "other", subject: "ada" } }),
  );
  expect(pages(queryClient, mine)).toEqual([
    ["e", "d"],
    ["c", "b"],
  ]);
});

test("keeps the newest sessions of an agent, and a session that was read", () => {
  const queryClient = new QueryClient();
  const recent = ["sessions", { agent: "reviewer", mine: false }];
  queryClient.setQueryData(
    recent,
    [50, 40, 30, 20, 10].map((minute) => session(`at-${minute}`, minute)),
  );
  queryClient.setQueryData(["session", "at-30"], session("at-30", 30));
  keepSession(queryClient, "platform", me, session("at-30", 55));
  keepSession(queryClient, "platform", me, session("new", 45));
  keepSession(
    queryClient,
    "platform",
    me,
    session("other", 58, { agent_id: "qa-runner" }),
  );
  expect(
    queryClient.getQueryData<Session[]>(recent)!.map((other) => other.id),
  ).toEqual(["at-30", "at-50", "new", "at-40", "at-20"]);
  expect(queryClient.getQueryData(["session", "at-30"])).toMatchObject({
    active_at: "2026-12-01T09:55:00Z",
  });
  // What was not read is not kept.
  expect(queryClient.getQueryData(["session", "new"])).toBeUndefined();
});

test("keeps the sessions of other agents out of a list of the sessions of chosen ones", () => {
  // The agents of a list are in the order of their IDs, whatever order
  // they were chosen in.
  const chosen = {
    space: "platform",
    mine: false,
    which: "open",
    agents: ["qa-runner", "reviewer"],
  };
  expect(
    sessionsQuery({} as Api, "platform", false, ["reviewer", "qa-runner"])
      .queryKey[1],
  ).toEqual(chosen);
  const queryClient = read(chosen, false);
  keepSession(
    queryClient,
    "platform",
    me,
    session("f", 55, { agent_id: "docs-writer" }),
  );
  keepSession(
    queryClient,
    "platform",
    me,
    session("g", 56, { agent_id: "qa-runner" }),
  );
  expect(pages(queryClient, chosen)).toEqual([
    ["g", "e", "d"],
    ["c", "b"],
  ]);
});

test("moves a session that ends from the lists of those that have not to the lists of those that have", () => {
  const open = { space: "platform", mine: false, which: "open" };
  const ended = { space: "platform", mine: false, which: "ended" };
  const both = { space: "platform", mine: false, which: "both" };
  const queryClient = read(open, false);
  const over = { ended_at: "2026-12-01T09:59:00Z" };
  for (const of of [ended, both]) {
    queryClient.setQueryData(["sessions", of], {
      pages: [{ sessions: [session("a", 10, over)], more: false }],
      pageParams: [undefined],
    });
  }
  keepSession(queryClient, "platform", me, session("d", 40, over));
  expect(pages(queryClient, open)).toEqual([["e"], ["c", "b"]]);
  expect(pages(queryClient, ended)).toEqual([["d", "a"]]);
  expect(pages(queryClient, both)).toEqual([["d", "a"]]);
  // One that has not ended is in no list of those that have.
  keepSession(queryClient, "platform", me, session("f", 55));
  expect(pages(queryClient, open)).toEqual([
    ["f", "e"],
    ["c", "b"],
  ]);
  expect(pages(queryClient, ended)).toEqual([["d", "a"]]);
});

test("forgets a session whose record is deleted", () => {
  const ended = { space: "platform", mine: false, which: "ended" };
  const queryClient = read(ended, false);
  queryClient.setQueryData(["session", "c"], session("c", 30));
  queryClient.setQueryData(["turns", "c"], { pages: [[]], pageParams: [0] });
  dropSession(queryClient, "c");
  expect(pages(queryClient, ended)).toEqual([["e", "d"], ["b"]]);
  expect(queryClient.getQueryData(["session", "c"])).toBeUndefined();
  expect(queryClient.getQueryData(["turns", "c"])).toBeUndefined();
});

test("keys searches by normalized criteria and lets the server decide membership after events", () => {
  const api = {} as Api;
  const key = (q: string) =>
    sessionsQuery(api, "platform", false, [], "open", {
      q,
      status: ["running", "queued"],
    }).queryKey;
  const search = key("  Deploy  ");
  expect(search).toEqual(
    sessionsQuery(api, "platform", false, [], "open", {
      q: "Deploy",
      status: ["queued", "running", "queued"],
    }).queryKey,
  );
  expect(search).not.toEqual(key("other"));
  const requests = sessionsQuery(api, "platform", false, [], "open", {
    needsResponse: true,
  }).queryKey;
  const client = read(requests[1], false);
  const other = session("f", 56);
  client.setQueryData(search, {
    pages: [{ sessions: [], more: false }],
    pageParams: [undefined],
  });
  keepSession(client, "platform", me, other);
  expect(pages(client, search[1])).toEqual([[]]);
  expect(pages(client, requests[1])).toEqual([
    ["e", "d"],
    ["c", "b"],
  ]);
  refreshFilters(client, "platform", new Map([[other.id, other]]));
  expect(client.getQueryState(search)?.isInvalidated).toBe(true);
  expect(client.getQueryState(requests)?.isInvalidated).toBe(false);
  refreshFilters(client, "platform", new Map([["e", session("e", 50)]]));
  expect(client.getQueryState(requests)?.isInvalidated).toBe(true);
});

// Has the server tell of something while a read is on its way that ends with
// what there was before: ahead of its answer, and at each moment as the
// answer is taken in.
async function meanwhile(
  begin: (api: Api) => {
    reading: Promise<unknown>;
    tell: () => void;
    check: () => void;
  },
) {
  for (let moment = -1; moment < 12; moment++) {
    let answer!: (read: unknown) => void;
    const asked = () => new Promise((resolve) => (answer = resolve));
    const { reading, tell, check } = begin({
      session: async () => asked().then(() => session("d", 40)),
      sessions: async (_: string, { before }: { before?: Session }) =>
        asked().then(() =>
          before
            ? [session("c", 30), session("b", 20)]
            : [session("e", 50), session("d", 40)],
        ),
    } as unknown as Api);
    if (moment < 0) tell();
    answer(undefined);
    for (let passed = 0; passed < moment; passed++) await undefined;
    if (moment >= 0) tell();
    await reading;
    await new Promise((resolve) => setTimeout(resolve));
    check();
  }
}

test.each([
  ["a session that is read again", session("d", 40)],
  ["a session that is read first", undefined],
])("keeps what the server tells of %s meanwhile", async (_, had) => {
  await meanwhile((api) => {
    const client = new QueryClient();
    if (had) client.setQueryData(["session", "d"], had);
    return {
      reading: client.fetchQuery(sessionQuery(api, "d")),
      tell: () =>
        keepSession(
          client,
          "platform",
          me,
          session("d", 40, { sandbox: "awake" }),
        ),
      check: () =>
        expect(client.getQueryData(["session", "d"])).toMatchObject({
          sandbox: "awake",
        }),
    };
  });
});

const list = sessionsQuery({} as Api, "platform", false).queryKey;
const over = { ended_at: "2026-12-01T09:59:00Z" };

test.each([
  ["again", false, [["f", "e"]]],
  [
    "further",
    true,
    [
      ["f", "e"],
      ["c", "b"],
    ],
  ],
])(
  "keeps what the server tells while a list is read %s",
  async (_, further, after) => {
    await meanwhile((api) => {
      const client = new QueryClient();
      client.setQueryData(list, {
        pages: [
          { sessions: [session("e", 50), session("d", 40)], more: further },
        ],
        pageParams: [undefined],
      });
      const query = sessionsQuery(api, "platform", false);
      return {
        reading: further
          ? new InfiniteQueryObserver(client, query).fetchNextPage()
          : client.fetchInfiniteQuery(query),
        tell: () => {
          keepSession(client, "platform", me, session("f", 55));
          keepSession(client, "platform", me, session("e", 50, { title: "E" }));
          keepSession(client, "platform", me, session("d", 40, over));
        },
        check: () => {
          expect(pages(client, list[1])).toEqual(after);
          expect(
            client.getQueryData<InfiniteData<{ sessions: Session[] }>>(list)!
              .pages[0]!.sessions[1],
          ).toMatchObject({ title: "E" });
        },
      };
    });
  },
);

test("does not bring back a session that is deleted while a list is read", async () => {
  await meanwhile((api) => {
    const client = new QueryClient();
    return {
      reading: client.fetchInfiniteQuery(sessionsQuery(api, "platform", false)),
      tell: () => dropSession(client, "d"),
      check: () => expect(pages(client, list[1])).toEqual([["e"]]),
    };
  });
});

test("follows short turn pages through the first turn", async () => {
  const seen: (number | undefined)[] = [];
  const api = {
    turns: async (_: string, before?: number) => {
      seen.push(before);
      return [{ seq: (before ?? 4) - 1 }];
    },
  } as Api;
  const data = await new QueryClient().fetchInfiniteQuery({
    ...turnsQuery(api, "s"),
    pages: 5,
  });
  expect(seen).toEqual([undefined, 3, 2]);
  expect(data.pages.flat().map((turn) => turn.seq)).toEqual([3, 2, 1]);
});
