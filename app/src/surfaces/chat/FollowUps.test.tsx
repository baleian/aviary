import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, test, vi } from "vitest";
import { say } from "../../example/a2a.ts";
import {
  add,
  backgroundOf,
  begin,
  beside,
  listed,
  told,
} from "../../example/background.ts";
import { happened } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { hold, open } from "../../testing.tsx";

// Nothing is laid out here: all counts as in view.
beforeEach(() => vi.stubGlobal("IntersectionObserver", undefined));

const titled = (title: string) =>
  sessions.find((session) => session.title === title)!;
const tickets = () => titled("Sort this morning's tickets");

// A session whose harness tells what it does between turns, with what the
// agent can say by itself after its newest turn.
function lunch() {
  const session = titled("점심 메뉴 추천");
  const turn = turns.get(session.id)!.at(-1)!;
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  const respond = (ended?: string) =>
    begin(session.id, {
      kind: "response",
      turn_id: turn.id,
      turn_seq: turn.seq,
      started_at: new Date().toISOString(),
      ...(ended ? { ended_at: ended } : { cancellable: true }),
    });
  return { session, turn, respond };
}

test("adds what the agent says by itself after the turn that it follows, as it says it, and stops that", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const sent: string[] = [];
  open(`/s/default/chat/${session.id}`, {
    send: (input, init) => {
      const { pathname } = new URL(String(input));
      if (pathname.endsWith("/cancel")) sent.push(pathname);
      return exampleFetch(input, init);
    },
  });
  const region = within(
    await screen.findByRole("region", { name: session.title! }),
  );
  await region.findByText("점심 뭐 먹지?");
  expect(region.queryByRole("button", { name: "Stop" })).toBeNull();

  const response = respond();
  const says = (text: string) => {
    add(response, "message.delta", { text, message_id: "a" });
    act(() => happened(session.id, "output", {}));
  };
  act(() => told(session, response));
  const followUp = within(
    await region.findByRole("article", { name: "Follow-up" }),
  );
  expect(followUp.getByText("Working")).toBeTruthy();
  says("칼국숫집은 ");
  expect(await followUp.findByText("칼국숫집은")).toBeTruthy();
  says("열두 시부터 붐빕니다.");
  expect(
    await followUp.findByText("칼국숫집은 열두 시부터 붐빕니다."),
  ).toBeTruthy();

  await user.click(region.getByRole("button", { name: "Stop" }));
  expect(sent).toEqual([
    `/v1/sessions/${session.id}/work/${response.work.id}/cancel`,
  ]);
  expect(await followUp.findByText("Stopped")).toBeTruthy();
  expect(region.queryByRole("button", { name: "Stop" })).toBeNull();

  // The next message comes after it.
  say(session.id, "그럼 냉면", session.owner!);
  const next = await region.findByText("그럼 냉면");
  expect(
    followUp.getByText("Stopped").compareDocumentPosition(next) &
      Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy();
});

// What the articles beside the turns, or in the last of them, show, in order.
const articles = (name: string) =>
  screen.queryAllByRole("article", { name }).map((one) => one.textContent);

test("goes on with the answer of a turn in it, until a response is about something else", async () => {
  const user = userEvent.setup();
  const { session, turn, respond } = lunch();
  const ended = Date.parse(turn.ended_at!);
  const after = (seconds: number) =>
    new Date(ended + seconds * 1000).toISOString();
  const took = {
    total_tokens: 90_300,
    input_tokens: 200,
    output_tokens: 100,
    cached_read_tokens: 90_000,
  };
  for (const [at, continues] of [true, true, false, true].entries()) {
    const response = respond(after(at * 60 + 10));
    Object.assign(response.work, {
      started_at: after(at * 60),
      continues,
      usage: took,
    });
    add(response, "thought.delta", { text: "Look.", message_id: "t" });
    add(response, "message.delta", { text: `알림 ${at}.`, message_id: "a" });
    add(response, "tool.call", { id: "look", title: "look_around" });
    add(response, "message.delta", { text: `끝 ${at}.`, message_id: "b" });
  }
  listed(session.id, turns.get(session.id)!);
  open(`/s/default/chat/${session.id}`);
  const answer = within(
    (await screen.findByText("알림 0.")).closest<HTMLElement>("[data-turn]")!,
  );
  const parts = answer.getAllByRole("article", { name: "Answer, continued" });
  expect(parts.map((part) => /알림 \d/.exec(part.textContent!)![0])).toEqual([
    "알림 0",
    "알림 1",
  ]);
  // What the agent thought before it spoke is where it was, without its words.
  const lines = [...parts[0]!.querySelectorAll("details")].filter(
    (one) => !one.parentElement!.closest("details"),
  );
  expect(lines.map((one) => one.querySelector("summary")!.textContent)).toEqual(
    ["Thought", "look_around"],
  );
  // Nothing calls them follow-ups, but for the others.
  expect(answer.queryByText("Follow-up")).toBeNull();
  expect(articles("Follow-up")).toEqual([
    expect.stringContaining("알림 2."),
    expect.stringContaining("알림 3."),
  ]);
  // What all of it took is told once, at its end: the turn took 21 seconds,
  // and the last part ended 70 seconds after it.
  const foot = answer.getByText("1m 31s · 19.9k tokens");
  expect(foot.title).toBe("18.8k in, 1.1k out, 582.4k read from cache");
  expect(answer.getAllByText(/tokens$/)).toEqual([foot]);

  // What each part said last can be copied, as before it went on.
  const copied = vi.spyOn(navigator.clipboard, "writeText");
  const above = answer.getAllByRole("button", {
    name: "Copy the answer above",
  });
  expect(above).toHaveLength(2);
  for (const button of above) await user.click(button);
  await user.click(answer.getByRole("button", { name: "Copy" }));
  const said = turn.items!.at(-1) as { text: string };
  expect(copied.mock.calls.flat()).toEqual([said.text, "끝 0.", "끝 1."]);
});

test("says what an answer that went on took only once it is over, and if all of it is known", async () => {
  const { session, respond } = lunch();
  open(`/s/default/chat/${session.id}`);
  const asked = await screen.findByText("점심 뭐 먹지?");
  const turn = within(asked.closest<HTMLElement>("[data-turn]")!);
  const foot = () => turn.queryByText(/tokens$/);
  expect(foot()).toBeTruthy();

  const response = respond();
  response.work.continues = true;
  act(() => told(session, response));
  const part = await turn.findByRole("article", { name: "Answer, continued" });
  expect(within(part).getByText("Working")).toBeTruthy();
  expect(foot()).toBeNull();
  Object.assign(response.work, {
    state: "ended",
    ended_at: new Date().toISOString(),
  });
  act(() => told(session, response));
  // Its harness did not tell what the response took.
  await waitFor(() => expect(within(part).queryByText("Working")).toBeNull());
  expect(foot()).toBeNull();
  expect(within(part).getByText(/^\d+[hms]/)).toBeTruthy();
});

test("leaves what follows a turn that did not end well apart", async () => {
  const { session, turn, respond } = lunch();
  Object.assign(turn, { state: "cancelled" });
  respond(new Date().toISOString()).work.continues = true;
  listed(session.id, turns.get(session.id)!);
  open(`/s/default/chat/${session.id}`);
  const followUp = await screen.findByRole("article", { name: "Follow-up" });
  expect(followUp.closest("[data-turn]")).toBeNull();
  expect(articles("Answer, continued")).toEqual([]);
});

test("reads the earlier parts of an answer that went on many times", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  for (let at = 1; at <= 14; at++) {
    const response = respond(new Date().toISOString());
    const usage = { total_tokens: 1000 };
    Object.assign(response.work, { continues: true, usage });
    add(response, "message.delta", { text: `알림 ${at}.`, message_id: "a" });
  }
  listed(session.id, turns.get(session.id)!);
  open(`/s/default/chat/${session.id}`);
  const answer = within(
    (await screen.findByText("알림 14.")).closest<HTMLElement>("[data-turn]")!,
  );
  expect(articles("Answer, continued")).toHaveLength(10);
  // It is not known yet what all of them took.
  expect(answer.queryByText(/tokens$/)).toBeNull();
  await user.click(answer.getByRole("button", { name: "Earlier follow-ups" }));
  await waitFor(() => expect(articles("Answer, continued")).toHaveLength(14));
  expect(articles("Answer, continued")[0]).toContain("알림 1.");
  expect(answer.queryByRole("button", { name: /Earlier/ })).toBeNull();
  expect(answer.getByText(/ · 33.3k tokens$/)).toBeTruthy();
});

test("tells that a follow-up did not stop in time, and stops it again", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const { work } = respond();
  work.cancel = {
    at: new Date(Date.now() - 60_000).toISOString(),
    confirm_by: new Date(Date.now() - 30_000).toISOString(),
  };
  open(`/s/default/chat/${session.id}`);
  const followUp = within(
    await screen.findByRole("article", { name: "Follow-up" }),
  );
  expect(followUp.getByText("Stop not confirmed")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Stop" }));
  expect(await followUp.findByText("Stopped")).toBeTruthy();
});

test("stops a follow-up again in time though the clock here is behind", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const { work } = respond();
  // The server's clock is an hour ahead, and it gave the harness this long.
  const at = Date.now() + 3_600_000;
  work.cancel = {
    at: new Date(at).toISOString(),
    confirm_by: new Date(at + 300).toISOString(),
  };
  open(`/s/default/chat/${session.id}`);
  const followUp = within(
    await screen.findByRole("article", { name: "Follow-up" }),
  );
  expect(followUp.getByText("Stopping")).toBeTruthy();
  expect(await followUp.findByText("Stop not confirmed")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Stop" }));
  expect(await followUp.findByText("Stopped")).toBeTruthy();
});

test("says why a follow-up did not stop", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  respond();
  let refuse = true;
  open(`/s/default/chat/${session.id}`, {
    send: async (input, init) =>
      refuse && String(input).endsWith("/cancel")
        ? Response.json(
            { code: "busy", message: "try again later" },
            { status: 503 },
          )
        : exampleFetch(input, init),
  });
  await user.click(await screen.findByRole("button", { name: "Stop" }));
  expect((await screen.findByRole("alert")).textContent).toBe(
    "Not stopped: try again later",
  );
  refuse = false;
  await user.click(screen.getByRole("button", { name: "Stop" }));
  expect(await screen.findByText("Stopped")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("does not go on with a follow-up that ended unseen, many turns ago", async () => {
  const { session, turn, respond } = lunch();
  const { work } = respond();
  open(`/s/default/chat/${session.id}`);
  expect(await screen.findByRole("button", { name: "Stop" })).toBeTruthy();
  expect(screen.getByText("Working")).toBeTruthy();

  // While the stream is cut, it ends, and more turns come than a page has.
  Object.assign(work, { state: "ended", ended_at: new Date().toISOString() });
  const all = turns.get(session.id)!;
  for (let seq = turn.seq + 1; seq <= turn.seq + 25; seq++) {
    all.push({ ...turn, id: `turn-${seq}`, seq, follow_ups: undefined });
  }
  const now = { ...backgroundOf(session), response: undefined };
  act(() => happened(session.id, "background", now));
  await waitFor(() =>
    expect(document.querySelector('[data-turn="turn-26"]')).toBeTruthy(),
  );
  expect(document.querySelector(`[data-turn="${turn.id}"]`)).toBeNull();
  expect(screen.queryByRole("button", { name: "Stop" })).toBeNull();
  expect(screen.queryByText("Working")).toBeNull();
});

test("reads the earlier of many that follow one turn", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  for (let at = 1; at <= 14; at++) {
    const response = respond(new Date().toISOString());
    add(response, "message.delta", { text: `알림 ${at}.`, message_id: "a" });
  }
  listed(session.id, turns.get(session.id)!);
  open(`/s/default/chat/${session.id}`);
  const region = within(
    await screen.findByRole("region", { name: session.title! }),
  );
  const names = () =>
    region
      .getAllByRole("article", { name: "Follow-up" })
      .map((one) => /알림 \d+\./.exec(one.textContent!)![0]);
  expect(await region.findByText("알림 14.")).toBeTruthy();
  expect(names()).toHaveLength(10);
  expect(names()[0]).toBe("알림 5.");
  await user.click(region.getByRole("button", { name: "Earlier follow-ups" }));
  await waitFor(() => expect(names()).toHaveLength(14));
  expect(names()[0]).toBe("알림 1.");
  expect(
    region.queryByRole("button", { name: "Earlier follow-ups" }),
  ).toBeNull();
});

test("reads what a follow-up said that the turns had no room for", async () => {
  const { session, respond } = lunch();
  const ended = () => respond(new Date().toISOString());
  add(ended(), "message.delta", { text: "먼저 끝난 일.", message_id: "a" });
  add(ended(), "message.delta", {
    text: "가".repeat(400_000),
    message_id: "a",
  });
  listed(session.id, turns.get(session.id)!);
  const [first] = turns.get(session.id)!.at(-1)!.follow_ups!;
  expect(first!.events).toBeUndefined();
  const comes = new Map<Element, () => void>();
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      readonly #seen: IntersectionObserverCallback;
      constructor(seen: IntersectionObserverCallback) {
        this.#seen = seen;
      }
      observe(element: Element) {
        const entry = { isIntersecting: true } as IntersectionObserverEntry;
        const self = this as unknown as IntersectionObserver;
        comes.set(element, () => this.#seen([entry], self));
      }
      disconnect() {}
    },
  );
  const reads: string[] = [];
  open(`/s/default/chat/${session.id}`, {
    send: (input, init) => {
      const { pathname } = new URL(String(input));
      if (pathname.endsWith("/events") && pathname.includes("/work/"))
        reads.push(pathname);
      return exampleFetch(input, init);
    },
  });
  // It is read as the person comes to it, and not all at once.
  const [followUp] = await screen.findAllByRole("article", {
    name: "Follow-up",
  });
  expect(within(followUp!).getByText("Loading…")).toBeTruthy();
  expect(reads).toEqual([]);
  act(() => comes.get(followUp!)!());
  expect(await screen.findByText("먼저 끝난 일.")).toBeTruthy();
  expect(reads).toHaveLength(1);
});

test("shows the pictures that a follow-up got before what it says, whether its steps are open or not", async () => {
  const user = userEvent.setup();
  open(`/s/research/chat/${titled("Posters for the research day").id}`);
  const followUp = within(
    await screen.findByRole("article", { name: "Answer, continued" }),
  );
  const names = ["dawn", "tide", "forest", "night"].map(
    (name) => `Open poster-${name}.svg`,
  );
  const pictures = () => followUp.getAllByRole("list", { name: "Pictures" });
  const named = (list: HTMLElement) =>
    within(list)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label"));
  // The agent read each again from where it was saved.
  const [drawn] = pictures();
  await waitFor(() => expect(named(drawn!)).toEqual(names));
  expect(within(drawn!).getAllByRole("listitem")).toHaveLength(4);
  const answer = followUp.getByText(/Here are four ideas/);
  const isBefore = (one: Element, other: Element) =>
    one.compareDocumentPosition(other) & Node.DOCUMENT_POSITION_FOLLOWING;
  expect(isBefore(drawn!, answer)).toBeTruthy();
  expect(isBefore(followUp.getByText(/I'll get them/), drawn!)).toBeTruthy();

  const steps = followUp.getByText(/read 4 files/).closest("summary")!;
  expect(steps.parentElement!.hasAttribute("open")).toBe(false);
  await user.click(steps);
  expect(pictures()).toHaveLength(8);
  await user.click(steps);
  expect(pictures().map(named)).toEqual([names]);
});

test("tells what of a follow-up there was no room to keep", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const response = respond(new Date().toISOString());
  const image = { type: "image", mimeType: "image/png" };
  const last = () => response.events.at(-1)!;
  // The agent gets each picture, and then reads it from where it was saved.
  const got = (name: string, dropped: [boolean, boolean]) => {
    const how = [
      { input: { filename: `${name}.png` } },
      { kind: "read", locations: [{ path: `/home/workspace/${name}.png` }] },
    ];
    for (const [at, call] of how.entries()) {
      const body = `${name}-${at}`;
      add(response, "tool.update", {
        ...call,
        id: body,
        title: "get_image",
        status: "completed",
        content: [{ ...image, data: "" }],
      });
      last().bodies = [
        {
          at: "/content/0/data",
          body,
          end: 90_000,
          sha256: name,
          ...(dropped[at] && { dropped: true }),
        },
        // What the tool gave it as has it too.
        { at: "/output", body: `${body}-raw`, end: 90_000, dropped: true },
      ];
    }
  };
  got("dawn", [false, false]);
  got("tide", [false, true]);
  got("forest", [true, true]);
  got("night", [true, true]);
  const long = (title: string, call: object, ...at: string[]) => {
    add(response, "tool.update", { id: title, title, ...call });
    last().bodies = at.map((at) => ({
      at,
      body: title,
      end: 90_000,
      dropped: true,
    }));
  };
  const content = [{ type: "text", text: "make: Entering directory" }];
  long("build log", { content }, "/content/0/text", "/output");
  long("raw log", {}, "/output");
  add(response, "message.delta", {
    content: { type: "audio", mimeType: "audio/wav", data: "" },
  });
  last().bodies = [
    { at: "/content/data", body: "audio", end: 90_000, dropped: true },
  ];
  listed(session.id, turns.get(session.id)!);
  const read: string[] = [];
  open(`/s/default/chat/${session.id}`, {
    send: (input, init) => {
      const body = /\/bodies\/(.*)$/.exec(new URL(String(input)).pathname)?.[1];
      if (!body) return exampleFetch(input, init);
      read.push(body);
      return Promise.resolve(new Response(body));
    },
  });
  const followUp = within(
    await screen.findByRole("article", { name: "Follow-up" }),
  );
  const drawn = followUp.getByRole("list", { name: "Pictures" });
  await waitFor(() =>
    expect(within(drawn).getAllByRole("listitem")).toHaveLength(2),
  );
  // What is folded does not show.
  const told = () =>
    followUp
      .queryAllByText(/^There was no room to keep/)
      .filter((note) => !note.closest("details:not([open])"))
      .map((note) =>
        note.textContent!.replace(/^There was no room to keep /, ""),
      );
  const audio = "audio.wav. Ask the agent for it again.";
  expect(told()).toEqual([
    "forest.png and 1 more. Ask the agent for them again.",
    audio,
  ]);
  // Nor does it show by what it is.
  expect(followUp.queryByText("audio")).toBeNull();

  // Each step tells what it is without.
  await user.click(followUp.getByText(/read 4 files/));
  const lost = ["tide", "forest", "forest", "night", "night"].map(
    (name) => `${name}.png. Ask the agent for it again.`,
  );
  expect(told()).toEqual([...lost, audio]);
  await user.click(followUp.getByText("build log"));
  await user.click(followUp.getByText("raw log"));
  expect(told()).toEqual([...lost, "the result", "the output", audio]);
  // The beginning of it was kept.
  expect(followUp.getByText("make: Entering directory")).toBeTruthy();
  expect(followUp.queryByRole("button", { name: /^Show full/ })).toBeNull();
  await waitFor(() =>
    expect([...new Set(read)].sort()).toEqual(["dawn-0", "dawn-1", "tide-0"]),
  );
});

test("reads all of a follow-up without being asked, but for a very long one", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const response = respond(new Date().toISOString());
  const says = (text: string) =>
    add(response, "message.delta", { text, message_id: text });
  const goesOn = (events: number) => {
    for (let at = 0; at < events; at++) add(response, "context.update", {});
  };
  says("처음에 한 말.");
  goesOn(900);
  says("중간에 한 말.");
  goesOn(1400);
  says("끝에 한 말.");
  listed(session.id, turns.get(session.id)!);
  let refuse = true;
  open(`/s/default/chat/${session.id}`, {
    send: async (input, init) =>
      refuse && new URL(String(input)).searchParams.has("before")
        ? Response.json({ code: "x", message: "no" }, { status: 500 })
        : exampleFetch(input, init),
  });
  expect(await screen.findByText("끝에 한 말.")).toBeTruthy();
  const failed = await screen.findByRole("button", {
    name: "Could not load earlier steps · Retry",
  });
  refuse = false;
  await user.click(failed);
  expect(await screen.findByText("중간에 한 말.")).toBeTruthy();
  // The person asks for what is before that much.
  const more = await screen.findByRole("button", { name: "Earlier steps" });
  expect(screen.queryByText("처음에 한 말.")).toBeNull();
  await user.click(more);
  expect(await screen.findByText("처음에 한 말.")).toBeTruthy();
  expect(screen.queryByRole("button", { name: /earlier steps/i })).toBeNull();
});

test("leaves what shows of a follow-up as it is when the steps before it are read", async () => {
  const user = userEvent.setup();
  const { session, respond } = lunch();
  const response = respond(new Date().toISOString());
  const says = (text: string) =>
    add(response, "message.delta", { text, message_id: text });
  const runs = (command: string) =>
    add(response, "tool.call", {
      id: command,
      kind: "execute",
      title: command,
      status: "completed",
      input: { command },
    });
  says("먼저 한 말.");
  runs("ls earlier");
  says("다음에 한 말.");
  // The rest is what a page of the last events has.
  says("그다음 말.");
  runs("ls later");
  says("마지막 말.");
  for (let at = 0; at < 497; at++) add(response, "context.update", {});
  listed(session.id, turns.get(session.id)!);
  const { pending, release } = hold();
  open(`/s/default/chat/${session.id}`, {
    send: async (input, init) => {
      if (new URL(String(input)).searchParams.has("before")) await pending;
      return exampleFetch(input, init);
    },
  });
  const said = await screen.findByText("마지막 말.");
  // The line that the steps are folded into comes before their own.
  const steps = (command: RegExp) =>
    screen.getAllByText(command)[0]!.closest("details")!;
  const later = steps(/ls later/);
  await user.click(later.querySelector("summary")!);
  expect(later.open).toBe(true);
  expect(screen.queryByText("먼저 한 말.")).toBeNull();

  release();
  expect(await screen.findByText("먼저 한 말.")).toBeTruthy();
  expect(said.isConnected && said.textContent).toBe("마지막 말.");
  expect(later.isConnected && later.open).toBe(true);
  expect(later.textContent).toContain("ls later");
  expect(steps(/ls earlier/).open).toBe(false);
});

test("keeps what the agent said by itself as it goes on to the next", async () => {
  const { session, respond } = lunch();
  const never = hold();
  let read = false;
  open(`/s/default/chat/${session.id}`, {
    send: async (input, init) => {
      if (/\/turns$/.test(new URL(String(input)).pathname)) {
        // The window has them without reading the turns again.
        if (read) await never.pending;
        read = true;
      }
      return exampleFetch(input, init);
    },
  });
  await screen.findByText("점심 뭐 먹지?");
  for (const text of ["첫 일이 끝났습니다.", "다음 일도 끝났습니다."]) {
    const response = respond();
    add(response, "message.delta", { text, message_id: "a" });
    act(() => told(session, response));
    expect(await screen.findByText(text)).toBeTruthy();
    Object.assign(response.work, {
      state: "ended",
      ended_at: new Date().toISOString(),
    });
    act(() => told(session, response));
  }
  expect(screen.getByText("첫 일이 끝났습니다.")).toBeTruthy();
  expect(screen.getAllByRole("article", { name: "Follow-up" })).toHaveLength(2);
});

test("shows what the agent said by itself while no stream told of it", async () => {
  const { session, respond } = lunch();
  open(`/s/default/chat/${session.id}`);
  await screen.findByText("점심 뭐 먹지?");
  const missed = respond(new Date().toISOString());
  add(missed, "message.delta", { text: "그사이 끝난 일.", message_id: "a" });
  const response = respond();
  listed(session.id, turns.get(session.id)!);
  // The next stream begins with the response that goes on.
  act(() => happened(session.id, "background", backgroundOf(session)));
  expect(await screen.findByText("그사이 끝난 일.")).toBeTruthy();
  expect(screen.getAllByText("Working")).toHaveLength(1);

  // It ends as the stream is cut again, with nothing after it.
  Object.assign(response.work, {
    state: "ended",
    ended_at: new Date().toISOString(),
  });
  listed(session.id, turns.get(session.id)!);
  act(() =>
    happened(session.id, "background", {
      ...backgroundOf(session),
      response: undefined,
    }),
  );
  await waitFor(() => expect(screen.queryByText("Working")).toBeNull());
  expect(screen.getAllByRole("article", { name: "Follow-up" })).toHaveLength(2);
});

test.each(["chat", "overview"])(
  "answers what background work asks in the %s",
  async (place) => {
    const user = userEvent.setup();
    const { id } = tickets();
    open(`/s/support/${place === "chat" ? `chat/${id}` : place}`);
    const asked = await screen.findByRole("group", {
      name: "Waits for an answer",
    });
    expect(
      within(asked).getByText("Find what the login tickets have in common"),
    ).toBeTruthy();
    await user.click(within(asked).getByRole("button", { name: "Reject" }));
    await waitFor(() =>
      expect(
        screen.queryByRole("group", { name: "Waits for an answer" }),
      ).toBeNull(),
    );
    await waitFor(() => expect(tickets().background).toBeUndefined());
    if (place === "chat") {
      expect(
        await screen.findByText(/Without the status page I cannot say why/),
      ).toBeTruthy();
    }
  },
);

test("sends an answer again only if the harness did not take it in time", async () => {
  const user = userEvent.setup();
  const { id } = tickets();
  const approval = beside.get(id)!.approvals[0]!;
  const answered = (seconds: number) =>
    Object.assign(approval, {
      option_id: "allow",
      answered_at: new Date(Date.now() + (seconds - 30) * 1000).toISOString(),
      confirm_by: new Date(Date.now() + seconds * 1000).toISOString(),
    });
  answered(30);
  open(`/s/support/chat/${id}`);
  await screen.findByRole("group", { name: "Waits for an answer" });
  const enabled = () =>
    within(screen.getByRole("group", { name: "Waits for an answer" }))
      .getAllByRole<HTMLButtonElement>("button")
      .filter((button) => !button.disabled)
      .map((button) => button.textContent);
  expect(enabled()).toEqual([]);
  answered(-1);
  act(() => happened(id, "approval", approval));
  expect(await screen.findByText(/The answer was not confirmed/)).toBeTruthy();
  expect(enabled()).toEqual(["Allow once"]);
  await user.click(screen.getByRole("button", { name: "Allow once" }));
  expect(await screen.findByText(/All 15 login tickets/)).toBeTruthy();
});

test("shows what background work asks to those who may not answer", async () => {
  tickets().owner = { issuer: "idp", subject: "jiwoo", name: "Jiwoo Han" };
  open(`/s/support/chat/${tickets().id}`);
  const asked = await screen.findByRole("group", {
    name: "Waits for an answer",
  });
  expect(within(asked).queryByRole("button")).toBeNull();
});
