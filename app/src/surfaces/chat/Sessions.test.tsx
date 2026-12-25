import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { pacing, say } from "../../example/a2a.ts";
import { changed, happened } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { agents, me } from "../../example/installation.ts";
import { accessToken } from "../../example/provider.ts";
import { sessions, turns } from "../../example/sessions.ts";
import type { Fetch } from "../../platform/platform.ts";
import {
  device,
  filters,
  listWhich,
  listWhose,
  open,
  openToAnyone,
  sidebar,
} from "../../testing.tsx";

const jiwoo = {
  issuer: "https://idp.example.invalid",
  subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
  name: "Jiwoo Han",
};

const fizz = sessions.find((other) => other.title === "Fizz buzz in Go")!;

const paper = "Summarize the retrieval paper";

// The example installation, the titles that the app gave sessions there, and
// the sessions whose events it follows.
function watched() {
  const given: string[] = [];
  const followed = new Set<string>();
  const send: Fetch = async (input, init) => {
    if (init?.method === "PUT") {
      given.push((JSON.parse(String(init.body)) as { title: string }).title);
    }
    const response = await exampleFetch(input, init);
    const [, , , id, part] = new URL(String(input)).pathname.split("/");
    if (part === "events") followed.add(id!);
    return response;
  };
  return { given, followed, send };
}

// Chooses from the menu beside the title at the head of the conversation.
async function fromTitle(
  user: ReturnType<typeof userEvent.setup>,
  title: string,
  item: string,
) {
  const session = await screen.findByRole("region", { name: title });
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: item }));
  return session;
}

// Chooses from the menu of the session's line in the list.
async function fromLine(
  user: ReturnType<typeof userEvent.setup>,
  title: string,
  item: string,
) {
  const line = within(sidebar().getByText(title).closest("div")!);
  await user.click(line.getByRole("button", { name: "Session menu" }));
  await user.click(await screen.findByRole("menuitem", { name: item }));
}

test("lists the sessions of the space: those that wait first, then by day", async () => {
  open("/s/platform/chat/new");
  const waiting = await screen.findByRole("region", { name: "Needs you" });
  expect(
    within(waiting)
      .getAllByRole("link")
      .map((link) => link.getAttribute("title")?.split("\n")[0]),
  ).toEqual([
    "웹훅 발송에 재시도와 백오프 넣기",
    "Rotate the staging DB credentials",
  ]);
  expect(
    within(waiting).getAllByRole("img", { name: "Waits for an answer" }),
  ).toHaveLength(2);
  // What each asks is under its title, and in full for those who point at it.
  const [asking] = within(waiting).getAllByRole("link");
  expect(
    within(asking!).getByText("Run git push origin retry-backoff"),
  ).toBeTruthy();
  expect(asking!.title.split("\n").at(-1)).toBe(
    "Asks to run git push origin retry-backoff",
  );
  expect(
    within(waiting).queryByRole("button", { name: /more|next/i }),
  ).toBeNull();
  // The newest message first.
  const list = sidebar().getByRole("region", { name: "Your sessions" });
  const groups = within(list)
    .getAllByRole("region")
    .map((group) => group.getAttribute("aria-label"));
  expect(groups[0]).toBe("Needs you");
  // Which days there are depends on the time of day.
  const days = ["Today", "Yesterday", "Last 7 days", "Last 30 days", "Older"];
  expect(groups.filter((group) => days.includes(group!))).toEqual(
    days.filter((day) => groups.includes(day)),
  );
  const sessions = screen.getAllByRole("link").map((link) => link.textContent);
  expect(
    sessions.findIndex((text) => text?.includes("incident reports")),
  ).toBeLessThan(sessions.findIndex((text) => text?.includes("타입 오류")));
  expect(screen.getByRole("img", { name: "Queued" })).toBeTruthy();
  expect(screen.getByRole("img", { name: "Failed" })).toBeTruthy();
});

test("tells what a session asks only where those that wait are first, if the server tells it", async () => {
  const user = userEvent.setup();
  const webhooks = "웹훅 발송에 재시도와 백오프 넣기";
  const credentials = "Rotate the staging DB credentials";
  delete sessions.find(({ title }) => title === credentials)!.waiting_for;
  open("/s/platform/chat/new");
  const lines = (group: string) =>
    within(sidebar().getByRole("region", { name: group }))
      .getAllByRole("link")
      .map((link) => link.textContent);
  await screen.findByRole("region", { name: "Needs you" });
  await fromLine(user, webhooks, "Pin");
  await screen.findByRole("region", { name: "Pinned" });
  expect(lines("Pinned")).toEqual([webhooks]);
  expect(lines("Needs you")).toEqual([
    `${webhooks}Run git push origin retry-backoff`,
    credentials,
  ]);
});

test("lists the person's own sessions, or everyone's, a page at a time", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/chat/new", { on });
  await screen.findByRole("region", { name: "Needs you" });
  expect(screen.queryByText(/rate limiter/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Show older" })).toBeNull();
  await listWhose(user, "All");
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
  // What another client opened is named after what it sent.
  const nightly = () =>
    screen.getAllByRole("link", { name: /^Run the nightly regression suite/ });
  const before = nightly().length;
  await user.click(screen.getByRole("button", { name: "Show older" }));
  await waitFor(() => expect(nightly().length).toBeGreaterThan(before));
  expect(screen.queryByRole("button", { name: "Show older" })).toBeNull();

  // The device keeps whose sessions the person looks at.
  close();
  open("/s/platform/chat/new", { on });
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
});

test("keeps the sessions that the person pins at the top, whatever else the list has", async () => {
  const user = userEvent.setup();
  const on = device();
  const pinned = () =>
    within(sidebar().getByRole("region", { name: "Pinned" }))
      .getAllByRole("link")
      .map((link) => link.getAttribute("title")?.split("\n")[0]);
  const limiter = "Review: rate limiter for the public API";
  const reports = "Summarize last week's incident reports";
  const { close } = open("/s/platform/chat/new", { on });
  await screen.findByRole("region", { name: "Needs you" });
  await fromLine(user, reports, "Pin");
  await waitFor(() => expect(pinned()).toEqual([reports]));
  // It is there in place of its day.
  expect(sidebar().getAllByText(reports)).toHaveLength(1);
  await listWhose(user, "All");
  await screen.findByText(limiter);
  await fromLine(user, limiter, "Pin");
  await waitFor(() => expect(pinned()).toEqual([reports, limiter]));

  // One that the list does not have, being another's, stays.
  await listWhose(user, "Mine");
  await waitFor(() => expect(sidebar().queryByText(/pagination/)).toBeTruthy());
  expect(pinned()).toEqual([reports, limiter]);

  // The device keeps them, and one that is no more is pinned no more.
  close();
  const kept = JSON.parse(on.settings.read("aviary.settings")!);
  const { platform: ids } = kept.pinned;
  expect(ids).toHaveLength(2);
  const gone = "0193a8b0-0004-7000-8000-00ffffffffff";
  kept.pinned.platform = [gone, ...ids];
  on.settings.write("aviary.settings", JSON.stringify(kept));
  open("/s/platform/chat/new", { on });
  await screen.findByRole("region", { name: "Pinned" });
  await waitFor(() => expect(pinned()).toEqual([reports, limiter]));
  await waitFor(() =>
    expect(
      JSON.parse(on.settings.read("aviary.settings")!).pinned.platform,
    ).toEqual(ids),
  );

  // What is unpinned here is unpinned, and what another tab changed stays.
  kept.pinned.platform = [...ids].reverse();
  on.settings.write(
    "aviary.settings",
    JSON.stringify({ ...kept, theme: "dark" }),
  );
  window.dispatchEvent(new StorageEvent("storage", { key: "aviary.settings" }));
  await waitFor(() => expect(pinned()).toEqual([limiter, reports]));
  await fromLine(user, reports, "Unpin");
  await waitFor(() => expect(pinned()).toEqual([limiter]));
  expect(JSON.parse(on.settings.read("aviary.settings")!).theme).toBe("dark");
});

test("reads what is pinned at once, and lets go only of what is gone", async () => {
  const user = userEvent.setup();
  const on = device();
  const titles = [
    "Explain the slow query on orders_by_day",
    "Summarize last week's incident reports",
  ];
  const ids = titles.map(
    (title) => sessions.find((other) => other.title === title)!.id,
  );
  const gone = "0193a8b0-0004-7000-8000-00ffffffffff";
  on.settings.write(
    "aviary.settings",
    JSON.stringify({ pinned: { platform: [ids[0], gone, ids[1]] } }),
  );
  const together: string[][] = [];
  const alone: string[] = [];
  // What is refused: the one that is gone, then all at once, then nothing.
  let refused: "one" | "all" | undefined = "one";
  const send: Fetch = async (input, init) => {
    const { pathname, searchParams } = new URL(String(input));
    const named = searchParams.getAll("id");
    const single = /^\/v1\/sessions\/([^/]+)$/.exec(pathname)?.[1];
    if (named.length) together.push(named);
    if (single) alone.push(single);
    if (named.length && refused === "all")
      return Response.json({ error: { code: "not_found" } }, { status: 404 });
    if (single === gone && refused)
      return Response.json({ error: { code: "internal" } }, { status: 503 });
    return exampleFetch(input, init);
  };
  const kept = () =>
    JSON.parse(on.settings.read("aviary.settings")!).pinned.platform;
  const pinned = async () =>
    within(await sidebar().findByRole("region", { name: "Pinned" }))
      .getAllByRole("link")
      .map((link) => link.textContent);
  open("/s/platform/chat/new", { on, send });
  await waitFor(async () => expect(await pinned()).toEqual(titles));
  await sidebar().findByText(/Could not load pinned sessions/);
  // One request had them all, and only the one that it lacked was read again.
  expect(together[0]).toEqual([ids[0], gone, ids[1]]);
  expect(new Set(alone)).toEqual(new Set([gone]));
  expect(kept()).toHaveLength(3);

  // That there is no such list does not mean that its sessions are gone.
  cleanup();
  refused = "all";
  open("/s/platform/chat/new", { on, send });
  await waitFor(async () => expect(await pinned()).toEqual(titles));
  const again = await sidebar().findByText(/Could not load pinned sessions/);
  expect(kept()).toHaveLength(3);

  refused = undefined;
  await user.click(within(again).getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(kept()).toEqual(ids));
  expect(await pinned()).toEqual(titles);
});

test("leaves out the sessions that agents opened until the person wants them, but for those that wait", async () => {
  const user = userEvent.setup();
  const on = device();
  const called = sessions.find(({ parent_session }) => parent_session)!;
  const own = sessions.find(({ title }) => title === paper)!;
  const title = called.title!;
  const { close } = open("/s/research/chat/new", { on });
  await screen.findByRole("region", { name: "Needs you" });
  await sidebar().findByText(paper);
  expect(sidebar().queryByText(title)).toBeNull();
  // One that changes stays out. The change after it tells that it was seen.
  act(() => {
    changed(called);
    own.title = "Retrieval, again";
    changed(own);
  });
  await sidebar().findByText("Retrieval, again");
  expect(sidebar().queryByText(title)).toBeNull();

  // The search has it, and tells it from the others.
  const marked = (element: Element) =>
    within(element as HTMLElement).getByRole("img", {
      name: "Called by an agent",
    });
  await user.click(screen.getByRole("button", { name: "Find a session" }));
  const found = within(
    await screen.findByRole("dialog", { name: "Find a session" }),
  );
  marked((await found.findByText(title)).closest("[role=option]")!);
  await user.keyboard("{Escape}");

  // While it waits for the person it is with the others that do.
  called.waiting_turn_id = called.last_turn!.id;
  act(() => changed(called));
  const needs = within(
    await sidebar().findByRole("region", { name: "Needs you" }),
  );
  marked((await needs.findByText(title)).closest("a")!);
  delete called.waiting_turn_id;
  act(() => changed(called));
  await waitFor(() => expect(sidebar().queryByText(title)).toBeNull());

  const narrowed = await filters(user);
  await user.click(narrowed.getByRole("radio", { name: "Show" }));
  marked((await sidebar().findByText(title)).closest("a")!);
  close();
  // The device keeps that the person wants them.
  open("/s/research/chat/new", { on });
  await screen.findByRole("region", { name: "Needs you" });
  expect(await sidebar().findByText(title)).toBeTruthy();
  own.title = paper;
});

test("lists the sessions of the agents that the person chooses, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/chat/new", { on });
  // The sessions that the list has, each by its title and its agent.
  const listed = () =>
    sidebar()
      .queryAllByRole("link")
      .filter((row) => /\/chat\/[0-9a-f-]{36}$/.test(row.getAttribute("href")!))
      .map((row) => {
        const [title, about] = row.getAttribute("title")!.split("\n");
        return { title, agent: about!.split(" · ")[0] };
      });
  await screen.findByRole("region", { name: "Needs you" });
  const all = listed().length;

  // The agents of the space, found by their names: any number of them.
  const byAgent = async () =>
    (await filters(user)).getByRole("combobox", { name: "Filter by agent" });
  await user.click(await byAgent());
  await user.type(await screen.findByPlaceholderText("Find an agent"), "docs");
  expect(
    screen.getAllByRole("option").map((agent) => agent.textContent),
  ).toEqual(["docs-writer"]);
  await user.click(screen.getByRole("option", { name: /docs-writer/ }));
  await waitFor(() => expect(listed()).toHaveLength(4));
  expect(new Set(listed().map(({ agent }) => agent))).toEqual(
    new Set(["docs-writer"]),
  );
  await user.clear(screen.getByPlaceholderText("Find an agent"));
  await user.click(screen.getByRole("option", { name: /translator/ }));
  await waitFor(() => expect(listed()).toHaveLength(5));
  expect(listed().at(-1)).toEqual({
    title: "릴리스 노트 한국어 번역",
    agent: "translator",
  });
  await user.keyboard("{Escape}{Escape}");

  // The device keeps them, for the space, and the list says that it lacks
  // the others.
  close();
  open("/s/platform/chat/new", { on });
  await waitFor(() => expect(listed()).toHaveLength(5));
  expect(sidebar().getByText("2 agents")).toBeTruthy();
  // What is chosen is cleared at once where it is chosen: the sessions of
  // all the agents again.
  await user.click(await byAgent());
  await user.click(await screen.findByRole("button", { name: "Clear" }));
  await waitFor(() => expect(listed()).toHaveLength(all));
  expect(screen.queryAllByRole("option", { selected: true })).toEqual([]);
  // And where the list names what it is of, without opening anything.
  await user.click(screen.getByRole("option", { name: /translator/ }));
  await user.keyboard("{Escape}{Escape}");
  await waitFor(() => expect(listed()).toHaveLength(1));
  expect(sidebar().getByText("translator")).toBeTruthy();
  const clear = { name: "Clear the filters" };
  await user.click(sidebar().getByRole("button", clear));
  await waitFor(() => expect(listed()).toHaveLength(all));
  expect(sidebar().queryByRole("button", clear)).toBeNull();
});

test("lists everyone's sessions where callers do not sign in", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new", { send: openToAnyone });
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
  const open_ = await filters(user);
  expect(open_.getByRole("radio", { name: "Open" })).toBeTruthy();
  expect(open_.queryByRole("radio", { name: "Mine" })).toBeNull();
});

test("goes to the newest session of the person's own", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: "Chat" }));
  expect(
    await screen.findByRole("region", {
      name: "웹훅 발송에 재시도와 백오프 넣기",
    }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(/^\/s\/platform\/chat\//);
});

test("begins with what the person did last, not with what an agent opened since", async () => {
  const called = sessions.find(({ title }) => title?.startsWith("Reproduce"))!;
  const { active_at } = called;
  called.active_at = new Date().toISOString();
  const { close } = open("/s/support/chat");
  expect(
    await screen.findByRole("region", { name: "Sort this morning's tickets" }),
  ).toBeTruthy();
  close();
  open("/s/support/chat/new");
  expect(
    await screen.findByRole("textbox", { name: "Message ticket-triager" }),
  ).toBeTruthy();
  called.active_at = active_at;
});

test("stays in the open session as its place is pressed, and comes back to where the chat was left", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  await screen.findByRole("region", { name: "New chat" });
  const press = async (name: string | RegExp) =>
    user.click(await sidebar().findByRole("link", { name }));
  // Not the newest of them.
  await press(/incident reports/);
  const name = "Summarize last week's incident reports";
  await screen.findByRole("region", { name });
  const session = history.location.pathname;
  const { length } = history;
  await press("Chat");
  expect(history.location.pathname).toBe(session);
  expect(history.length).toBe(length);

  // A new chat that was left is there again, and leads back to the session.
  await press("New chat");
  await screen.findByRole("region", { name: "New chat" });
  await press("Agents");
  await screen.findByRole("region", { name: "Agents" });
  await press(/^Chat/);
  await screen.findByRole("region", { name: "New chat" });
  expect(history.location.pathname).toBe("/s/platform/chat/new");
  await press("Chat");
  expect(await screen.findByRole("region", { name })).toBeTruthy();

  // An address that leads to no session is not where the chat was left.
  history.push("/s/platform/chat/0193a8b0-0000-7000-8000-000000000000");
  await screen.findByText("No such session");
  await press("Chat");
  expect(await screen.findByRole("region", { name })).toBeTruthy();
  expect(history.location.pathname).toBe(session);
});

test("says that the space has no sessions, or no such session", async () => {
  // A space without sessions opens at a new chat, and this one has no
  // agent to begin one with.
  const { history } = open("/s/growth");
  expect(await screen.findByText("No agents")).toBeTruthy();
  expect(await screen.findByText("No sessions")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/growth/chat/new");
  cleanup();
  open("/s/platform/chat/0193a8b0-0000-7000-8000-000000000000");
  expect(await screen.findByText("No such session")).toBeTruthy();
  cleanup();
  // A session of another space's agent.
  const other = open("/s/default/chat");
  await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const session = other.history.location.pathname.split("/").at(-1);
  cleanup();
  open(`/s/platform/chat/${session}`);
  expect(await screen.findByText("No such session")).toBeTruthy();
});

test("begins a new chat with an agent, and names the session after the message", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  const { history } = open("/s/default/chat");
  await user.click(await screen.findByRole("link", { name: "New chat" }));
  const chat = await screen.findByRole("region", { name: "New chat" });
  expect(history.location.pathname).toBe("/s/default/chat/new");
  // It begins with the agent that the person talked to last, and where
  // they write to it has the focus.
  expect(within(chat).getByRole("textbox", { name: "Message assistant" })).toBe(
    document.activeElement,
  );

  // Search includes model names and descriptions, as well as agent names.
  await user.click(within(chat).getByRole("combobox", { name: "Agent" }));
  const picker = await screen.findByPlaceholderText("Find an agent");
  await user.type(picker, "cod");
  expect(screen.getByRole("option", { name: /researcher/ })).toBeTruthy();
  await user.clear(picker);
  await user.type(picker, "writes and runs");
  expect(screen.queryByRole("option", { name: /researcher/ })).toBeNull();
  await user.keyboard("{Enter}");
  expect(within(chat).getByText("Writes and runs code")).toBeTruthy();
  expect(within(chat).getByRole("textbox", { name: "Message coder" })).toBe(
    document.activeElement,
  );

  await user.type(
    within(chat).getByRole("textbox", { name: "Message coder" }),
    "피보나치를 Go로 써 줘.{Shift>}{Enter}{/Shift}재귀 없이.{Enter}",
  );
  // The session opens, with the answer as the agent gives it, under the
  // first line of the message for a title.
  const session = await screen.findByRole("region", {
    name: "피보나치를 Go로 써 줘.",
  });
  expect(history.location.pathname).toMatch(/^\/s\/default\/chat\/[0-9a-f-]+$/);
  expect(within(session).getByText("coder")).toBeTruthy();
  // The next message is written without a press on its field.
  expect(within(session).getByRole("textbox", { name: "Message coder" })).toBe(
    document.activeElement,
  );
  expect(
    await within(session).findByText(/^You said: “피보나치를/),
  ).toBeTruthy();
  const created = await screen.findByRole("link", {
    name: /피보나치를 Go로 써 줘\./,
  });
  // Finish the example's stream before the next test watches this space.
  await waitFor(() =>
    expect(within(created).queryByRole("img", { name: "Running" })).toBeNull(),
  );
});

test("names a session after the file of a first message without a text", async () => {
  const user = userEvent.setup();
  open("/s/default/chat/new");
  await user.upload(
    await screen.findByLabelText("Files to attach"),
    new File(["Ship it."], "plan.txt", { type: "text/plain" }),
  );
  const button = screen.getByRole<HTMLButtonElement>("button", {
    name: "Send",
  });
  await waitFor(() => expect(button.disabled).toBe(false));
  await user.click(button);
  expect(await screen.findByRole("region", { name: "plan.txt" })).toBeTruthy();
  const line = await sidebar().findByRole("link", { name: /^plan\.txt/ });
  // Finish the example's stream before the next test watches this space.
  await waitFor(() =>
    expect(within(line).queryByRole("img", { name: "Running" })).toBeNull(),
  );
});

test("has the newest sessions with the agent of a new chat to go back to", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  const chat = await screen.findByRole("region", { name: "New chat" });
  const recent = await within(chat).findByRole("region", {
    name: "Recent with backend-engineer",
  });
  expect(
    within(recent)
      .getAllByRole("link")
      .map((link) => link.textContent),
  ).toHaveLength(5);
  await user.click(within(recent).getByRole("link", { name: /타입 오류/ }));
  expect(
    await screen.findByRole("region", { name: "결제 모듈 타입 오류 정리" }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(
    /^\/s\/platform\/chat\/[0-9a-f-]+$/,
  );
});

test("opens a space without sessions at a new chat", async () => {
  const send: Fetch = async (input, init) =>
    new URL(String(input)).pathname.endsWith("/sessions")
      ? Response.json({ sessions: [] })
      : exampleFetch(input, init);
  const { history } = open("/s/default", { send });
  const chat = await screen.findByRole("region", { name: "New chat" });
  expect(history.location.pathname).toBe("/s/default/chat/new");
  // No session tells which agent: the first by name.
  expect(
    within(chat).getByRole("textbox", { name: "Message assistant" }),
  ).toBeTruthy();
  expect(within(chat).queryByText(/^Recent with/)).toBeNull();
});

// Someone else, who sends from another client.

test("keeps the list of sessions as other clients change them", async () => {
  pacing.ms = 15;
  open("/s/default/chat/new");
  await screen.findByRole("link", { name: /Fizz buzz in Go/ });
  // A message from elsewhere: the session comes first, and runs.
  say(fizz.id, "And in Rust?", jiwoo);
  await waitFor(() => {
    const today = screen.getByRole("region", { name: "Today" });
    const [first] = within(today).getAllByRole("link");
    expect(first!.textContent).toContain("Fizz buzz in Go");
    expect(within(first!).getByRole("img", { name: "Running" })).toBeTruthy();
  });
  const link = screen.getByRole("link", { name: /Fizz buzz in Go/ });
  await waitFor(() => expect(within(link).queryByRole("img")).toBeNull());
  // Another title.
  const retitle = (title: string) =>
    exampleFetch(`http://example.invalid/v1/sessions/${fizz.id}`, {
      method: "PUT",
      headers: { authorization: `Bearer ${accessToken}` },
      body: JSON.stringify({ title }),
    });
  await retitle("Fizz buzz in Rust");
  expect(
    await screen.findByRole("link", { name: /Fizz buzz in Rust/ }),
  ).toBeTruthy();
  await retitle("Fizz buzz in Go");
});

test("gives a session another title at the head of its conversation", async () => {
  const user = userEvent.setup();
  const { given, send } = watched();
  open("/s/research/chat", { send });
  const session = await fromTitle(user, paper, "Rename");
  // Escape leaves the title as it was.
  await user.type(
    within(session).getByRole("textbox", { name: "Title" }),
    "Never{Escape}",
  );
  // The keyboard is back on the menu.
  expect(document.activeElement).toBe(
    within(session).getByRole("button", { name: "Session menu" }),
  );

  await fromTitle(user, paper, "Rename");
  const field = within(session).getByRole<HTMLInputElement>("textbox", {
    name: "Title",
  });
  expect(field.value).toBe(paper);
  await user.clear(field);
  await user.type(field, "  Retrieval, in short  {Enter}");
  // The head has it, and the list of sessions.
  expect(
    await screen.findByRole("region", { name: "Retrieval, in short" }),
  ).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /Retrieval, in short/ }),
  ).toBeTruthy();

  // An empty field leaves it as it is.
  await fromTitle(user, "Retrieval, in short", "Rename");
  await user.clear(within(session).getByRole("textbox", { name: "Title" }));
  await user.click(within(session).getByRole("textbox", { name: /^Message/ }));
  expect(
    within(session).getByRole("heading", { name: "Retrieval, in short" }),
  ).toBeTruthy();

  await fromTitle(user, "Retrieval, in short", "Rename");
  await user.clear(within(session).getByRole("textbox", { name: "Title" }));
  await user.type(
    within(session).getByRole("textbox", { name: "Title" }),
    `${paper}{Enter}`,
  );
  expect(await screen.findByRole("region", { name: paper })).toBeTruthy();
  expect(given).toEqual(["Retrieval, in short", paper]);
});

test("takes the title of the harness while the session has that of its first message", async () => {
  const { given, followed, send } = watched();
  // Opens the conversation. Its harness can then tell a title, which the app
  // has seen to once it shows how full the context is, which comes after.
  const conversation = async (title: string) => {
    const { id, agent_id } = sessions.find((other) => other.title === title)!;
    const { space } = agents.find((other) => other.id === agent_id)!;
    const { close } = open(`/s/${space}/chat/${id}`, { send });
    await waitFor(() => expect(followed.has(id)).toBe(true));
    let used = 80;
    const tell = async (title: string) => {
      used += 1;
      happened(id, "title", { title });
      happened(id, "context", { used, size: 100 });
      await screen.findByText(`Context ${used}% full`);
    };
    return { tell, close };
  };
  const first = "late-interaction.pdf를 세 문장으로 요약해줘.";
  const own = await conversation(first);
  await own.tell(first);
  await own.tell("In brief");
  await screen.findByRole("region", { name: "In brief" });
  await own.tell("Another");
  own.close();
  // A title that somebody chose stays, and so does that of someone else's
  // session.
  for (const title of [paper, "Run the nightly regression suite."]) {
    const other = await conversation(title);
    await other.tell("Another");
    other.close();
  }
  expect(given).toEqual(["In brief"]);
});

test("ends a session once the person has said that they mean it", async () => {
  const user = userEvent.setup();
  open("/s/research/chat");
  const session = await fromTitle(user, paper, "End session");
  const asked = await screen.findByRole("alertdialog", {
    name: "End this session?",
  });
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(within(session).getByRole("textbox")).toBeTruthy();

  await fromTitle(user, paper, "End session");
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", {
      name: "End session",
    }),
  );
  expect(await within(session).findByText(/^Ended /)).toBeTruthy();
  expect(
    within(session).getByRole("link", { name: /^New chat with/ }),
  ).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  // No one writes to a session that has ended, or ends it again.
  expect(within(session).queryByRole("textbox")).toBeNull();
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  expect(await screen.findByRole("menuitem", { name: "Rename" })).toBeTruthy();
  expect(screen.queryByRole("menuitem", { name: "End session" })).toBeNull();
});

test("says why a session did not end, and ends none while a turn of it goes on", async () => {
  const user = userEvent.setup();
  const send: Fetch = async (input, init) =>
    init?.method === "DELETE"
      ? Response.json(
          { code: "unavailable", message: "the sandbox is not reached" },
          { status: 503 },
        )
      : exampleFetch(input, init);
  open(`/s/default/chat/${fizz.id}`, { send });
  await fromTitle(user, "Fizz buzz in Go", "End session");
  const asked = await screen.findByRole("alertdialog");
  await user.click(within(asked).getByRole("button", { name: "End session" }));
  expect(
    await within(asked).findByText("Not ended: the sandbox is not reached"),
  ).toBeTruthy();
  cleanup();

  // A turn of this session waits for an answer.
  const title = "Rotate the staging DB credentials";
  const waits = sessions.find((other) => other.title === title)!;
  open(`/s/platform/chat/${waits.id}`);
  const session = await screen.findByRole("region", { name: title });
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  expect(
    (await screen.findByRole("menuitem", { name: "End session" })).getAttribute(
      "aria-disabled",
    ),
  ).toBe("true");
});

test("ends a session whose turn could not be confirmed to stop", async () => {
  const user = userEvent.setup();
  const title = "Count the rate limit for each API key";
  const session = sessions.find((other) => other.title === title)!;
  const saved = turns.get(session.id)!;
  turns.set(session.id, [{ ...saved[0]!, execution: "quarantined" }]);
  open(`/s/payments/chat/${session.id}`);
  const shown = await screen.findByRole("region", { name: title });
  await within(shown).findByText(/You can end the session instead/);
  await user.click(within(shown).getByRole("button", { name: "Session menu" }));
  await user.click(
    await screen.findByRole("menuitem", { name: "End session" }),
  );
  await user.click(await screen.findByRole("button", { name: "End session" }));
  await within(shown).findByText(/^Ended/);
  // The turn ends with the sandbox, which can take longer.
  expect(within(shown).getByText(/Session quarantined/)).toBeTruthy();
  expect(within(shown).queryByText(/You can end the session/)).toBeNull();
});

// The example installation, as one that takes a while to answer requests
// for the paths that slowly matches.

test("keeps the sessions that have ended out of the list, and turns the list to them, where what is kept of each is deleted", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  await screen.findByText(/incident reports/);
  const cron = "Move the cron jobs off the old host";
  const review = "Review: retry budget for the mailer";
  expect(sidebar().queryByText(cron)).toBeNull();
  // The titles of the sessions that the list has.
  const titles = () =>
    sidebar()
      .queryAllByRole("link")
      .filter((row) => /\/chat\/[0-9a-f-]{36}$/.test(row.getAttribute("href")!))
      .map((row) => row.children[1]!.textContent);

  // The list turns to those that have ended, where the window stays: the
  // person's own, those that got a message last first.
  await listWhich(user, "Ended");
  await waitFor(() =>
    expect(titles()).toEqual([cron, review, "10월 릴리스 노트 초안"]),
  );
  expect(history.location.pathname).toBe("/s/platform/chat/new");
  expect(sidebar().getByText("Ended")).toBeTruthy();
  // Everyone's: only the person's own are theirs to delete.
  await listWhose(user, "All");
  await waitFor(() => expect(titles()).toHaveLength(5));
  expect(titles().slice(3)).toEqual([
    "Nightly regression, Nov 12",
    "Postmortem: checkout outage",
  ]);
  const other = sidebar().getByText("Nightly regression, Nov 12");
  await user.click(
    within(other.closest("div")!).getByRole("button", { name: "Session menu" }),
  );
  await screen.findByRole("menuitem", { name: "Pin" });
  expect(screen.queryByRole("menuitem", { name: "Delete" })).toBeNull();
  await user.keyboard("{Escape}");

  // What is kept of one is deleted once the person has said that they mean
  // it.
  await fromLine(user, cron, "Delete");
  const asked = await screen.findByRole("alertdialog", {
    name: `Delete “${cron}”?`,
  });
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(titles()).toContain(cron);
  await fromLine(user, cron, "Delete");
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", {
      name: "Delete",
    }),
  );
  await waitFor(() => expect(titles()).not.toContain(cron));
  expect(sessions.some((session) => session.title === cron)).toBe(false);

  // One that ended opens to be read, and is deleted at its head too: the
  // window goes to a new chat.
  await user.click(sidebar().getByText(review));
  const session = await screen.findByRole("region", { name: review });
  expect(await within(session).findByText(/^Ended /)).toBeTruthy();
  expect(
    within(session).getByRole("link", { name: /^New chat with/ }),
  ).toBeTruthy();
  expect(within(session).queryByRole("textbox")).toBeNull();
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Delete this session?" }),
    ).getByRole("button", { name: "Delete" }),
  );
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/platform/chat/new"),
  );
  await waitFor(() =>
    expect(titles()).toEqual([
      "10월 릴리스 노트 초안",
      "Nightly regression, Nov 12",
      "Postmortem: checkout outage",
    ]),
  );

  // What another client deletes goes from the list as the server tells.
  const notes = sessions.find(
    (other) => other.title === "10월 릴리스 노트 초안",
  )!;
  await exampleFetch(`http://example.invalid/v1/sessions/${notes.id}/record`, {
    method: "DELETE",
    headers: { authorization: `Bearer ${accessToken}` },
  });
  await waitFor(() => expect(titles()).toHaveLength(2));

  // The list turns back to those that have not ended.
  await listWhich(user, "Open");
  await waitFor(() =>
    expect(titles()).not.toContain("Postmortem: checkout outage"),
  );
  expect(titles().length).toBeGreaterThan(2);
  expect(sidebar().queryByText("Ended")).toBeNull();
});

test("ends a session from its line in the list, unless a turn of it goes on", async () => {
  const user = userEvent.setup();
  open("/s/support/chat/new");
  const title = "Sort this morning's tickets";
  await screen.findByText(title);
  await fromLine(user, title, "End session");
  const asked = await screen.findByRole("alertdialog", {
    name: `End “${title}”?`,
  });
  expect(
    within(asked).getByText(/deletes its sandbox and workspace files/),
  ).toBeTruthy();
  await user.click(within(asked).getByRole("button", { name: "End session" }));
  // It leaves the list for the sessions that have ended.
  await waitFor(() => expect(sidebar().queryByText(title)).toBeNull());
  expect(
    sessions.find((session) => session.title === title)!.ended_at,
  ).toBeTruthy();
  await listWhich(user, "Ended");
  expect(await sidebar().findByText(title)).toBeTruthy();
  cleanup();

  // A session whose turn goes on has no action to end it.
  const busy = sessions.find(
    (session) =>
      session.owner?.subject === me.subject &&
      !session.ended_at &&
      session.last_turn !== undefined &&
      !session.last_turn.ended_at &&
      agents.some(
        (agent) => agent.id === session.agent_id && agent.space === "platform",
      ),
  )!;
  open("/s/platform/chat/new");
  const going = (await screen.findByText(busy.title!)).closest("div")!;
  await user.click(within(going).getByRole("button", { name: "Session menu" }));
  await screen.findByRole("menuitem", { name: "Pin" });
  expect(screen.queryByRole("menuitem", { name: "End session" })).toBeNull();
});

// Add newer requests before the two that already wait in this space.
function withRequests(extra: number, openFirst = false, send?: Fetch) {
  const first = sessions.find(
    (s) => s.title === "웹훅 발송에 재시도와 백오프 넣기",
  )!;
  const length = sessions.length;
  const newer = new Date().toISOString();
  for (let n = 0; n < extra; n++) {
    sessions.push({
      ...first,
      id: "request-" + n,
      active_at: newer,
      title: "Incoming " + n,
    });
  }
  const page = open(
    openFirst ? "/s/platform/chat/" + first.id : "/s/platform/chat/new",
    { send },
  );
  return {
    first,
    history: page.history,
    close() {
      page.close();
      sessions.splice(length);
    },
  };
}

test("keeps all five requests visible without offering more", async () => {
  const page = withRequests(3);
  try {
    const group = within(
      await screen.findByRole("region", { name: "Needs you" }),
    );
    expect(group.getAllByRole("link")).toHaveLength(5);
    expect(group.queryByRole("button", { name: /more/i })).toBeNull();
  } finally {
    page.close();
  }
});

test("opens the full Needs you search and counts only requests outside the sidebar preview", async () => {
  const user = userEvent.setup();
  const second = sessions.find(
    (s) => s.title === "Rotate the staging DB credentials",
  )!;
  const page = withRequests(49, true);
  const { first } = page;
  try {
    await screen.findByRole("region", { name: first.title! });
    const group = within(
      await sidebar().findByRole("region", { name: "Needs you" }),
    );
    expect(await group.findByText("51")).toBeTruthy();
    expect(group.getAllByRole("link")).toHaveLength(5);
    expect(group.getByText(first.title!)).toBeTruthy();
    const more = group.getByRole("button", { name: "+46 more" });
    await user.click(more);
    const picker = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    expect(
      picker.getByRole("button", { name: "Needs you", pressed: true }),
    ).toBeTruthy();
    expect(
      picker.getByRole("radio", { name: "Mine", checked: true }),
    ).toBeTruthy();
    expect(picker.getAllByRole("option")).toHaveLength(50);
    expect(picker.getByText("51 sessions")).toBeTruthy();
    await user.click(picker.getByRole("button", { name: "Show more results" }));
    expect(await picker.findByText(second.title!)).toBeTruthy();
    expect(picker.getByText("51 sessions")).toBeTruthy();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(more));
    expect(page.history.location.pathname).toBe("/s/platform/chat/" + first.id);
    expect(group.getByRole("button", { name: "+46 more" })).toBeTruthy();
    expect(group.getAllByRole("link")).toHaveLength(5);
  } finally {
    page.close();
  }
});

test("does not offer an empty second page when the count matches a full page", async () => {
  const user = userEvent.setup();
  const page = withRequests(48);
  try {
    await user.click(await screen.findByRole("button", { name: "+45 more" }));
    const picker = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    expect(await picker.findByText("50 sessions")).toBeTruthy();
    expect(
      picker.queryByRole("button", { name: "Show more results" }),
    ).toBeNull();
  } finally {
    page.close();
  }
});

test("keeps search and pagination without guessing a total when statistics fail", async () => {
  const user = userEvent.setup();
  const page = withRequests(49, false, (input, init) =>
    new URL(String(input)).pathname.endsWith("/sessions/stats")
      ? Promise.resolve(new Response(null, { status: 503 }))
      : exampleFetch(input, init),
  );
  try {
    const group = within(
      await screen.findByRole("region", { name: "Needs you" }),
    );
    expect(group.queryByText("50+")).toBeNull();
    expect(group.queryByRole("button", { name: /more/i })).toBeNull();
    await user.click(group.getByRole("button", { name: "View all" }));
    const picker = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    expect(picker.queryByText(/50\+? sessions/)).toBeNull();
    await user.click(picker.getByRole("button", { name: "Show more results" }));
    expect(await picker.findByText("51 sessions")).toBeTruthy();
    await user.keyboard("{Escape}");
    expect(await group.findByRole("button", { name: "View all" })).toBeTruthy();
  } finally {
    page.close();
  }
});

test("opens extra requests with the sidebar's scope and keeps changes local to search", async () => {
  const user = userEvent.setup();
  const page = withRequests(5);
  try {
    await screen.findByRole("region", { name: "Needs you" });
    await listWhose(user, "All");
    await sidebar().findByText(/Migrate cron jobs/);
    await user.click(
      (await filters(user)).getByRole("combobox", { name: "Filter by agent" }),
    );
    await user.type(
      await screen.findByPlaceholderText("Find an agent"),
      "backend",
    );
    await user.click(screen.getByRole("option", { name: /backend-engineer/ }));
    await user.keyboard("{Escape}{Escape}");
    const more = await sidebar().findByRole("button", { name: "+1 more" });
    await user.click(more);
    const picker = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    expect(
      picker.getByRole("radio", { name: "All", checked: true }),
    ).toBeTruthy();
    expect(picker.getAllByRole("option")).toHaveLength(6);
    expect(picker.queryByText(/Rotate the staging/)).toBeNull();
    await user.click(
      picker.getByRole("button", { name: "Clear agent filter" }),
    );
    expect(await picker.findByText(/Rotate the staging/)).toBeTruthy();
    expect(picker.queryByText(/Migrate cron jobs/)).toBeNull();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(more));
    await user.keyboard("{Control>}k{/Control}");
    const again = within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
    expect(
      again.getByRole("button", { name: "All sessions", pressed: true }),
    ).toBeTruthy();
    expect(await again.findByText(/Migrate cron jobs/)).toBeTruthy();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(document.activeElement).toBe(more));
    expect(sidebar().queryByText(/Rotate the staging/)).toBeNull();
  } finally {
    page.close();
  }
});

test("tells in the search what the sessions that wait ask", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("button", { name: "Find a session" }),
  );
  const found = within(
    await screen.findByRole("dialog", { name: "Find a session" }),
  );
  const option = async (title: string) =>
    (await found.findByText(title)).closest("[role=option]")!.textContent;
  expect(await option("웹훅 발송에 재시도와 백오프 넣기")).toContain(
    "Run git push origin retry-backoff",
  );
  expect(await option("Why is the checkout test flaky on CI?")).toMatch(
    /^Why is the checkout test flaky on CI\?qa-runner/,
  );
});

test("switches sessions from the keyboard, respects ownership, and returns to the draft on Escape", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  const message = await screen.findByRole("textbox", {
    name: "Message backend-engineer",
  });
  await user.type(message, "draft");
  const summon = async () => {
    await user.keyboard("{Control>}k{/Control}");
    return within(
      await screen.findByRole("dialog", { name: "Find a session" }),
    );
  };
  const picker = await summon();
  await user.click(picker.getByRole("radio", { name: "All" }));
  expect(
    await picker.findByRole("option", {
      name: /Migrate cron jobs.*Waiting on others/,
    }),
  ).toBeTruthy();
  await user.click(picker.getByRole("button", { name: "Needs you" }));
  expect(picker.getAllByRole("option")).toHaveLength(2);
  await user.keyboard("{Escape}");
  await waitFor(() => expect(document.activeElement).toBe(message));
  // The search has a scope of its own, which leaves that of the list.
  expect(sidebar().queryByText(/Migrate cron jobs/)).toBeNull();
  const again = await summon();
  const target = sessions.find((s) => s.title === "결제 모듈 타입 오류 정리")!;
  await user.type(again.getByRole("combobox"), target.id);
  expect(await again.findAllByRole("option")).toHaveLength(1);
  await user.keyboard("{Enter}");
  await waitFor(() =>
    expect(history.location.pathname).toBe(`/s/platform/chat/${target.id}`),
  );
});

test("searches all history by owner, then scopes the search to ended or open sessions", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("button", { name: "Find a session" }),
  );
  const picker = within(
    await screen.findByRole("dialog", { name: "Find a session" }),
  );
  await user.click(picker.getByRole("radio", { name: "All" }));
  await picker.findByRole("button", { name: "Show more results" });
  const field = picker.getByRole("combobox");
  await user.type(field, "ci-bot");
  expect(
    await picker.findByRole("option", { name: /Nightly regression/ }),
  ).toBeTruthy();
  await user.click(
    picker.getByRole("button", { name: "More session statuses" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Open" }));
  await waitFor(() => expect(picker.getAllByRole("option")).toHaveLength(40));
  expect(
    picker.queryByRole("button", { name: "Show more results" }),
  ).toBeNull();
  await user.click(picker.getByRole("button", { name: "Ended" }));
  expect(
    await picker.findByRole("option", { name: /Nightly regression/ }),
  ).toBeTruthy();
});

test("cancels a pending search and combines its replacement with the active states", async () => {
  const user = userEvent.setup();
  let pending: AbortSignal | null | undefined;
  const requests: URLSearchParams[] = [];
  open("/s/platform/chat/new", {
    send: (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/sessions") && url.searchParams.has("q")) {
        requests.push(url.searchParams);
        if (url.searchParams.get("q") === "hold") {
          pending = init?.signal;
          return new Promise<Response>((_, reject) =>
            pending?.addEventListener("abort", () => reject(pending?.reason), {
              once: true,
            }),
          );
        }
      }
      return exampleFetch(input, init);
    },
  });
  await user.click(
    await screen.findByRole("button", { name: "Find a session" }),
  );
  const picker = within(
    await screen.findByRole("dialog", { name: "Find a session" }),
  );
  await user.click(picker.getByRole("button", { name: "Active" }));
  const field = picker.getByRole("combobox");
  await user.type(field, "hold");
  await waitFor(() => expect(pending?.aborted).toBe(false));
  await user.clear(field);
  await user.type(field, "FLAKY");
  expect(
    await picker.findByRole("option", { name: /flaky.*Queued/ }),
  ).toBeTruthy();
  expect(pending?.aborted).toBe(true);
  expect(requests.at(-1)?.getAll("status")).toEqual([
    "background",
    "queued",
    "running",
  ]);
  expect(requests.at(-1)?.get("q")).toBe("FLAKY");
  expect(requests.at(-1)?.has("before")).toBe(false);
  expect(picker.queryByText("Search unavailable")).toBeNull();
});

test("keeps the chosen agent with the draft and asks before dropping its uploads", async () => {
  const user = userEvent.setup();
  const on = device();
  const page = open("/s/platform/chat/new", { on });
  const chat = within(await screen.findByRole("region", { name: "New chat" }));
  await user.click(chat.getByRole("button", { name: "Agent configuration" }));
  expect(await screen.findByText("github, postgres, sentry")).toBeTruthy();
  await user.keyboard("{Escape}");
  await user.type(chat.getByRole("textbox"), "Review the change");
  await user.upload(
    chat.getByLabelText("Files to attach"),
    new File(["example"], "notes.txt", { type: "text/plain" }),
  );
  const choose = async () => {
    await user.click(chat.getByRole("combobox", { name: "Agent" }));
    await user.click(await screen.findByRole("option", { name: /^reviewer/ }));
  };
  await choose();
  await user.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(chat.getByRole("button", { name: "Remove notes.txt" })).toBeTruthy();
  await choose();
  await user.click(await screen.findByRole("button", { name: "Switch agent" }));
  await chat.findByRole("textbox", { name: "Message reviewer" });
  expect(chat.queryByRole("button", { name: "Remove notes.txt" })).toBeNull();
  page.close();
  open("/s/platform/chat/new", { on });
  const restored = await screen.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Message reviewer",
  });
  expect(restored.value).toBe("Review the change");
});
