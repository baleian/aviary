import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, onTestFinished, test, vi } from "vitest";
import type { Session } from "../../client/api.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { cells, open, openToAnyone, rows, sidebar } from "../../testing.tsx";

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
        // One was saved by an older release.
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

test("leaves a request that is too long for the list to its conversation, and does not call it a form", async () => {
  const waiting = sessions.find(
    (session) => session.title === "Rotate the staging DB credentials",
  )!;
  const turn = turns.get(waiting.id)!.at(-1)!;
  const item = turn.items!.findIndex(({ type }) => type === "approval") + 1;
  turn.excerpts = [
    {
      turn_id: turn.id,
      item,
      field: "request",
      format: "json",
      generation: 1,
      end: 90_000,
    },
  ];
  open("/s/platform/sessions?view=needs");
  const list = await page();
  // It has waited longest, and is open.
  await within(list).findByRole("link", { name: waiting.title });
  expect(
    await within(list).findByText(/^The request is too long to show here/),
  ).toBeTruthy();
  expect(within(list).getByRole("link", { name: "Answer there" })).toBeTruthy();
  expect(within(list).queryByRole("button", { name: "Allow once" })).toBeNull();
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
