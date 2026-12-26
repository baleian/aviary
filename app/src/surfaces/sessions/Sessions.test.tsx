import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, onTestFinished, test, vi } from "vitest";
import type { Session } from "../../client/api.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import {
  cells,
  hold,
  open,
  openToAnyone,
  rows,
  sidebar,
} from "../../testing.tsx";

const page = () => screen.findByRole("region", { name: "Sessions" });
const titles = (list: HTMLElement) => rows(list).map((row) => cells(row)[0]);

test("lists the sessions of a space, whoever opened them, with how each is", async () => {
  open("/s/payments/sessions");
  const list = await page();
  await within(list).findByRole("table");
  const row = rows(list).find((row) =>
    row.textContent!.includes("Count the rate limit for each API key"),
  )!;
  const [, agent, owner, status] = cells(row);
  expect(agent).toContain("payments-engineer");
  expect(owner).toContain("Ada Kim");
  expect(status).toBe("Running");
  // The tokens are those that were new to the model.
  expect(rows(list).map((row) => cells(row)[5])).toContain("19.3k");
  // How many are how, of all that the space has.
  expect(
    await within(list).findByRole("radio", { name: /^Running ?1$/ }),
  ).toBeTruthy();
});

test("has the sessions that agents opened, and marks them", async () => {
  open("/s/research/sessions");
  const list = await page();
  await within(list).findByRole("table");
  const marked = rows(list).filter((row) =>
    within(row).queryByRole("img", { name: "Called by an agent" }),
  );
  expect(marked.map((row) => cells(row)[0])).toEqual([
    "dense-retrieval.pdf를 세 문장으로 요약해줘.",
    "late-interaction.pdf를 세 문장으로 요약해줘.",
  ]);
});

test("tells under the title of a session what it asks, or why it failed", async () => {
  open("/s/platform/sessions");
  const list = await page();
  await within(list).findByRole("table");
  const told = (title: string) =>
    cells(
      rows(list).find((row) => row.textContent!.includes(title))!,
    )[0]!.slice(title.length);
  expect(told("Rotate the staging DB credentials")).toBe(
    "Run vault kv get secret/staging/db",
  );
  expect(told("Bump the payment SDK to v4")).toBe(
    "the model endpoint refused the request: 429",
  );
  expect(told("Why is the checkout test flaky on CI?")).toBe("");
});

test("narrows the sessions in the address, which leads back to the same list", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/sessions");
  const list = await page();
  await user.click(await within(list).findByRole("radio", { name: /^Queued/ }));
  await waitFor(() => expect(history.location.search).toBe("?view=queued"));
  await user.type(
    within(list).getByRole("textbox", { name: "Find a session" }),
    "flaky",
  );
  await waitFor(() =>
    expect(history.location.search).toBe("?view=queued&q=flaky"),
  );
  await waitFor(() => expect(rows(list)).toHaveLength(1));
  const [title] = titles(list);

  await user.click(within(list).getByRole("link", { name: title }));
  await screen.findByRole("region", { name: title });
  history.back();
  const again = await page();
  expect(
    within(again).getByRole<HTMLInputElement>("textbox", {
      name: "Find a session",
    }).value,
  ).toBe("flaky");
  await waitFor(() => expect(rows(again)).toHaveLength(1));

  // What finds nothing says so, and is cleared at once.
  await user.type(
    within(again).getByRole("textbox", { name: "Find a session" }),
    " nowhere",
  );
  expect(await within(again).findByText("No matching sessions")).toBeTruthy();
  await user.click(
    within(again).getByRole("button", { name: "Clear filters" }),
  );
  await waitFor(() => expect(rows(again).length).toBeGreaterThan(10));
  expect(history.location.search).toBe("");
});

test("answers what waits for the person, one after another", async () => {
  const user = userEvent.setup();
  open("/s/platform/sessions?view=needs");
  const list = await page();
  const lines = () => within(list).getAllByRole("listitem");
  await waitFor(() => expect(lines()).toHaveLength(2));
  const asked = () =>
    within(list).queryAllByRole("group", { name: "Waits for an answer" });
  // The first is open, and the other tells what it is of.
  await waitFor(() => expect(asked()).toHaveLength(1));
  expect(lines()[0]!.contains(asked()[0]!)).toBe(true);
  const [first, second] = lines().map(
    (line) =>
      within(line).queryByRole("link") ??
      within(line).getAllByRole("button")[0]!,
  );
  const names = [first!.textContent, second!.textContent];
  expect(names).toContain("Rotate the staging DB credentials");

  // One opens in place of another, and what follows it once it is answered.
  await user.click(second!);
  await waitFor(() => expect(lines()[1]!.contains(asked()[0]!)).toBe(true));
  expect(asked()).toHaveLength(1);
  await user.click(
    within(lines()[0]!).getByRole("button", { name: names[0]! }),
  );
  await waitFor(() => expect(lines()[0]!.contains(asked()[0]!)).toBe(true));
  await waitFor(() => expect(asked()[0]!.closest("[inert]")).toBeNull());
  await user.click(
    within(asked()[0]!).getByRole("button", { name: "Allow once" }),
  );
  await waitFor(() => expect(lines()).toHaveLength(1));
  expect(within(list).getByRole("link", { name: names[1]! })).toBeTruthy();
  await waitFor(() => expect(asked()).toHaveLength(1));
});

test("reads the request that is open and the one after it, and of the others only what the list does not tell", async () => {
  // All of them are in view.
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      readonly #seen: (entries: { isIntersecting: boolean }[]) => void;
      constructor(seen: (entries: { isIntersecting: boolean }[]) => void) {
        this.#seen = seen;
      }
      observe() {
        this.#seen([{ isIntersecting: true }]);
      }
      disconnect() {}
    },
  );
  const { length } = sessions;
  onTestFinished(() => {
    sessions.splice(length);
    vi.unstubAllGlobals();
  });
  const waiting = sessions.find(
    (session) => session.title === "Rotate the staging DB credentials",
  )!;
  for (let nth = 1; nth <= 6; nth++) {
    const id = `asks-${nth}`;
    turns.set(id, turns.get(waiting.id)!);
    sessions.push({
      ...waiting,
      id,
      title: `Asked ${nth}`,
      waiting_since: new Date(Date.now() - (9 - nth) * 3_600_000).toISOString(),
      waiting_for: {
        kind: "approval",
        // The harness did not name one of the calls.
        ...(nth !== 5 && { tool_kind: "execute", title: `make part-${nth}` }),
      },
    });
  }
  const read = new Set<string>();
  open("/s/platform/sessions?view=needs", {
    send: (input, init) => {
      const { pathname, searchParams } = new URL(String(input));
      if (searchParams.has("turn")) read.add(pathname.split("/")[3]!);
      return exampleFetch(input, init);
    },
  });
  const list = await page();
  const lines = () =>
    within(list)
      .getAllByRole("listitem")
      .map((line) => line.textContent!);
  await waitFor(() => expect(lines()).toHaveLength(8));
  await waitFor(() =>
    expect(lines()[4]).toContain("Run vault kv get secret/staging/db"),
  );
  expect(lines()[1]).toContain("Run make part-2");
  expect(lines()[5]).toContain("Run make part-6");
  expect([...read].sort()).toEqual(["asks-1", "asks-2", "asks-5"]);
  // Only where all of the request shows is there an answer to give.
  expect(
    within(list).getAllByRole("button", { name: "Allow once" }),
  ).toHaveLength(1);
});

test("reads all of a long request in the list before it takes an answer", async () => {
  const waiting = sessions.find(
    (session) => session.title === "Rotate the staging DB credentials",
  )!;
  const turn = turns.get(waiting.id)!.at(-1)!;
  const item = turn.items!.findIndex(({ type }) => type === "approval") + 1;
  const text = JSON.stringify({ reason: "a".repeat(9000) + " and the last" });
  turn.excerpts = [
    {
      turn_id: turn.id,
      item,
      at: "/tool_call/input",
      body: "7",
      json: true,
      end: text.length,
    },
  ];
  const { pending, release } = hold();
  open("/s/platform/sessions?view=needs", {
    send: async (input, init) => {
      if (!String(input).includes(`/turns/${turn.id}/bodies/7`))
        return exampleFetch(input, init);
      await pending;
      return new Response(text);
    },
  });
  const list = await page();
  // It has waited longest, and is open.
  await within(list).findByRole("link", { name: waiting.title });
  expect(await within(list).findByText("Loading…")).toBeTruthy();
  const allow = { name: "Allow once" };
  expect(within(list).queryByRole("button", allow)).toBeNull();
  release();
  expect(await within(list).findByText(/ and the last/)).toBeTruthy();
  expect(within(list).getByRole("button", allow)).toBeTruthy();
});

test("begins with what has waited longest where it is answered, and in the chat with what is newest", async () => {
  const user = userEvent.setup();
  const { length } = sessions;
  const waiting = sessions.find(
    (session) => session.title === "Rotate the staging DB credentials",
  )!;
  const hours = (ago: number) =>
    new Date(Date.now() - ago * 3_600_000).toISOString();
  const asked = (ago: number) => `Asked ${ago} hours ago`;
  // With the two that asked just now they are more than a page has. The one
  // that has waited longest got a message since.
  for (let ago = 1; ago <= 50; ago++) {
    sessions.push({
      ...waiting,
      id: `asks-${ago}`,
      title: asked(ago),
      active_at: hours(ago === 50 ? 0 : ago),
      waiting_since: hours(ago),
    } satisfies Session);
  }
  const app = open("/s/platform/sessions?view=needs");
  try {
    const list = await page();
    const lines = () => within(list).getAllByRole("listitem");
    await waitFor(() => expect(lines()).toHaveLength(50));
    expect(lines()[0]!.textContent).toContain(asked(50));
    expect(within(lines()[0]!).getByText("2d").title).toMatch(/^Waiting since/);
    expect(lines()[1]!.textContent).toContain(asked(49));
    expect(lines()[49]!.textContent).toContain(asked(1));
    await user.click(within(list).getByRole("button", { name: "Show more" }));
    await waitFor(() => expect(lines()).toHaveLength(52));
    expect(lines()[50]!.textContent).toContain(waiting.title);

    await user.click(sidebar().getByRole("link", { name: "Overview" }));
    const needs = within(
      await screen.findByRole("region", { name: "Needs you" }),
    );
    expect(
      needs.getAllByRole("link", { name: /^Asked/ }).map((a) => a.textContent),
    ).toEqual([asked(50), asked(49)]);

    app.history.push("/s/platform/chat/new");
    const group = within(
      await sidebar().findByRole("region", { name: "Needs you" }),
    );
    const titles = group.getAllByRole("link").map((link) => link.textContent);
    expect(titles[0]).toContain(asked(50));
    expect(titles.slice(1)).not.toContainEqual(
      expect.stringContaining(asked(49)),
    );
    expect(titles.at(-1)).toContain(asked(2));
    // All of them are there to be gone through from the first.
    await user.click(group.getByRole("button", { name: "+47 more" }));
    const found = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    const [first, second] = await found.findAllByRole("option");
    expect(first!.textContent).toContain(asked(50));
    expect(second!.textContent).toContain(asked(49));
  } finally {
    app.close();
    sessions.splice(length);
  }
});

test("leads from a figure of the overview to the sessions that it counts", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/overview");
  const now = within(
    await screen.findByRole("region", { name: "Sessions now" }),
  );
  await user.click(now.getByRole("link", { name: "Failed" }));
  const list = await page();
  expect(history.location.search).toBe("?view=failed");
  await waitFor(() =>
    expect(titles(list)[0]).toContain("Bump the payment SDK to v4"),
  );
  // Why it failed is told with it.
  expect(titles(list)[0]).toContain("429");

  // One in which only work beside its turns goes on is not among the idle.
  const count = async (name: RegExp) =>
    (await within(list).findByRole("radio", { name })).textContent;
  expect(await count(/^In background/)).toBe("In background1");
  await user.click(within(list).getByRole("radio", { name: /^In back/ }));
  await waitFor(() =>
    expect(titles(list)).toEqual(["Add a /healthz probe to the worker"]),
  );
  await user.click(within(list).getByRole("radio", { name: /^Idle/ }));
  await waitFor(() => expect(rows(list).length).toBeGreaterThan(10));
  expect(titles(list)).not.toContain("Add a /healthz probe to the worker");
});

test("puts the sessions in the order of a column, which the address keeps", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/sessions?mine=true");
  const list = await page();
  await within(list).findByRole("table");
  const newest = titles(list);
  const press = (name: string) =>
    user.click(within(list).getByRole("button", { name }));
  const sorted = () =>
    within(list)
      .getAllByRole("columnheader")
      .flatMap((head) => {
        const sort = head.getAttribute("aria-sort");
        return sort ? [`${head.firstChild?.textContent} ${sort}`] : [];
      });
  expect(sorted()).toEqual(["Last active descending"]);

  await press("Tokens");
  await waitFor(() =>
    expect(titles(list)[0]).toBe("Summarize last week's incident reports"),
  );
  expect(history.location.search).toBe("?mine=true&order=tokens");
  expect(sorted()).toEqual(["Tokens descending"]);
  expect(cells(rows(list)[1]!)[5]).toBe("58k");

  // The time of the last activity goes both ways.
  await press("Last active");
  await waitFor(() => expect(titles(list)).toEqual(newest));
  expect(history.location.search).toBe("?mine=true");
  await press("Last active");
  await waitFor(() => expect(titles(list)).toEqual(newest.toReversed()));
  expect(history.location.search).toBe("?mine=true&order=inactive");
  expect(sorted()).toEqual(["Last active ascending"]);
});

test("ends the sessions that the person picks, each by itself, and tells which did not end and why", async () => {
  const user = userEvent.setup();
  const reached = hold();
  const asked: string[] = [];
  open("/s/platform/sessions?mine=true&view=idle&order=inactive", {
    send: async (input, init) => {
      if (init?.method === "DELETE") {
        asked.push(new URL(String(input)).pathname);
        await reached.pending;
      }
      return exampleFetch(input, init);
    },
  });
  const list = await page();
  await within(list).findByRole("table");
  const before = titles(list);
  expect(before[0]).toBe("Explain the slow query on orders_by_day");
  await user.click(within(list).getByRole("button", { name: "Select" }));
  // A row picks its session in place of leading to it.
  expect(within(list).queryAllByRole("link")).toEqual([]);
  const status = () => within(list).getByRole("status").textContent;
  expect(status()).toBe("0 selected");
  const [first, second, third] = before as [string, string, string];
  for (const name of [first, second, third])
    await user.click(within(list).getByRole("checkbox", { name }));
  await user.click(within(list).getByRole("checkbox", { name: third }));
  expect(status()).toBe("2 selected");
  await user.click(within(list).getByRole("checkbox", { name: third }));

  // A turn of one of them begins, which nobody has told the app yet.
  const busy = sessions.find(({ title }) => title === second)!;
  const said = turns.get(busy.id)!;
  said.push({ ...said.at(-1)!, state: "running", ended_at: undefined });
  await user.click(
    within(list).getByRole("button", { name: "End 3 sessions" }),
  );
  const dialog = await screen.findByRole("alertdialog", {
    name: "End 3 sessions?",
  });
  await user.click(
    within(dialog).getByRole("button", { name: "End 3 sessions" }),
  );
  await waitFor(() => expect(status()).toBe("Ended 0 of 3"));
  expect(asked).toHaveLength(3);
  const row = (name: string) =>
    rows(list).find((row) => row.textContent!.includes(name));
  expect(cells(row(first)!)[3]).toBe("Ending");
  expect(within(list).queryByRole("button", { name: /^End/ })).toBeNull();

  reached.release();
  await waitFor(() => expect(status()).toBe("2 ended · 1 not ended"));
  expect(row(first)).toBeUndefined();
  expect(row(third)).toBeUndefined();
  expect(cells(row(second)!)[0]).toBe(
    second + "Not ended: a turn of the session runs",
  );
  // It is still picked, to be tried again.
  expect(
    within(list).getByRole("button", { name: "End session" }),
  ).toBeTruthy();
  await user.click(within(list).getByRole("button", { name: "Done" }));
  expect(within(list).queryByRole("checkbox")).toBeNull();
  expect(cells(row(second)!)[0]).toBe(second);
});

test("lets the person pick what they may end, and nothing where nothing ends", async () => {
  const user = userEvent.setup();
  open("/s/platform/sessions");
  const list = await page();
  await within(list).findByRole("table");
  await user.click(within(list).getByRole("button", { name: "Select" }));
  const box = (name: RegExp) =>
    within(list).getByRole<HTMLInputElement>("checkbox", { name });
  // It is someone else's, or a turn of it goes on.
  expect(box(/^Review: rate limiter/).disabled).toBe(true);
  expect(box(/^Why is the checkout/).disabled).toBe(true);
  expect(box(/^Add a .healthz probe/).disabled).toBe(false);
  await user.click(within(list).getByRole("button", { name: "Select all" }));
  const picked = within(list)
    .getAllByRole<HTMLInputElement>("checkbox")
    .filter(({ checked }) => checked);
  expect(picked.length).toBeGreaterThan(10);
  expect(picked.every(({ disabled }) => !disabled)).toBe(true);
  await user.click(within(list).getByRole("button", { name: "Select none" }));
  expect(box(/^Add a .healthz probe/).checked).toBe(false);

  await user.click(within(list).getByRole("radio", { name: /^Ended/ }));
  await waitFor(() => expect(within(list).queryByRole("checkbox")).toBeNull());
  expect(within(list).queryByRole("button", { name: "Select" })).toBeNull();
});

test("offers whose sessions only where callers sign in", async () => {
  const signedIn = open("/s/platform/sessions");
  const user = userEvent.setup();
  const list = await page();
  await within(list).findByRole("table");
  const all = rows(list).length;
  await user.click(within(list).getByRole("radio", { name: "Mine" }));
  await waitFor(() => expect(rows(list).length).toBeLessThan(all));
  expect(rows(list).every((row) => cells(row)[2]!.includes("Ada Kim"))).toBe(
    true,
  );
  signedIn.close();
  open("/s/platform/sessions", { send: openToAnyone });
  const toAll = await page();
  expect(within(toAll).queryByRole("radio", { name: "Mine" })).toBeNull();
  // Nor has a session an owner to be found by.
  expect(
    within(toAll)
      .getByRole("textbox", { name: "Find a session" })
      .getAttribute("placeholder"),
  ).toBe("Title, agent or ID");
});

test("goes between the pages and the chat, which is where the person left it", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/sessions");
  await page();
  expect(sidebar().queryByRole("link", { name: "New chat" })).toBeNull();
  await user.click(sidebar().getByRole("link", { name: /^Chat/ }));
  await user.click(
    await sidebar().findByRole("link", { name: /incident reports/ }),
  );
  await screen.findByRole("region", {
    name: "Summarize last week's incident reports",
  });
  const chat = history.location.pathname;
  await user.click(sidebar().getByRole("link", { name: "Sessions" }));
  await page();
  expect(history.location.pathname).toBe("/s/platform/sessions");
  await user.click(sidebar().getByRole("link", { name: /^Chat/ }));
  await waitFor(() => expect(history.location.pathname).toBe(chat));
});
