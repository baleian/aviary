// @vitest-environment happy-dom
import { focusManager } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { a2a } from "../../api/a2a.ts";
import { api, ApiError } from "../../api/client.ts";
import { backend } from "../../api/fake.ts";
import { transport } from "../../api/transport.ts";
import type { Session, Turn } from "../../api/types.ts";
import { queryClient } from "../../query.ts";
import { elsewhere, fast, leave, open, titled } from "../../testing.tsx";

beforeAll(fast);
afterEach(async () => {
  vi.restoreAllMocks();
  await leave();
});

const BACKEND = "/p/storefront/agents/backend-engineer";
// The example session whose turn waits for approval.
const RETRY = "Add retry with backoff to the webhook sender";
const REVIEWER = "/p/storefront/agents/reviewer";

const box = () =>
  screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Message" });

const bar = () => document.querySelector(".composer .bar")!;

// said returns the bar's text without the MCP servers button.
const said = () => {
  const words = bar().cloneNode(true) as Element;
  words.querySelector(".mcp-b")?.remove();
  return words.textContent;
};

// pathOf returns the path of the backend engineer's session with the title.
async function pathOf(title: string) {
  const mock = await backend();
  const request = (path: string) =>
    mock.request("GET", path, { token: "alice", body: null }).body;
  const { projects } = request("/v1/projects") as {
    projects: { id: string; slug: string }[];
  };
  const storefront = projects.find((each) => each.slug === "storefront")!;
  const { agents } = request(`/v1/projects/${storefront.id}/agents`) as {
    agents: { id: string; slug: string }[];
  };
  const agent = agents.find((each) => each.slug === "backend-engineer")!;
  const { sessions } = request(`/v1/agents/${agent.id}/sessions?limit=100`) as {
    sessions: { id: string; title: string }[];
  };
  return `${BACKEND}/s/${sessions.find((each) => each.title === title)!.id}`;
}

// list waits for the session list to have rows, and returns it.
async function list() {
  const nav = await screen.findByRole("navigation", { name: "Sessions" });
  await within(nav).findAllByRole("link");
  return within(nav);
}

// talk starts a session of a Storefront agent as if from elsewhere: the
// reviewer, who works without asking, unless another is named.
async function talk(title: string, slug = "reviewer") {
  const mock = await backend();
  const request = (method: string, path: string, body: unknown = null) =>
    mock.request(method, path, { token: "alice", body }).body;
  const { projects } = request("GET", "/v1/projects") as {
    projects: { id: string; slug: string }[];
  };
  const storefront = projects.find((each) => each.slug === "storefront")!;
  const { agents } = request("GET", `/v1/projects/${storefront.id}/agents`) as {
    agents: { id: string; slug: string }[];
  };
  const agent = agents.find((each) => each.slug === slug)!;
  const session = request("POST", `/v1/agents/${agent.id}/sessions`, {
    title,
  }) as { id: string };
  const others = await elsewhere("alice");
  // send sends a message, and returns its turn.
  const send = (text: string) => others.send(agent.id, session.id, text);
  return {
    id: session.id,
    agent: agent.id,
    path: `/p/storefront/agents/${slug}/s/${session.id}`,
    request,
    send,
    // turn reads a turn of the session, and turns its turns, newest first.
    turn: (id: string) => others.turn(agent.id, id),
    turns: () => others.turns(agent.id, session.id),
    // say sends a message, and waits for its turn to end.
    async say(text: string) {
      const turn = send(text);
      await waitFor(() =>
        expect(others.turn(agent.id, turn.id).ended_at).toBeTruthy(),
      );
    },
  };
}

// deafen makes the project's stream deliver nothing from now on, as when its
// connection hangs.
async function deafen() {
  const carrier = await transport();
  const stream = carrier.stream.bind(carrier);
  vi.spyOn(carrier, "stream").mockImplementation((path, options, handlers) =>
    path.startsWith("/v1/projects/")
      ? stream(path, options, { ...handlers, onEvent: () => {} })
      : stream(path, options, handlers),
  );
}

// queuedFirst makes every turn that is sent be told at a place in the queue,
// as the agent tells a turn that waits for nothing but its start, and no
// more: what becomes of the turn is then for its session to say.
function queuedFirst() {
  const send = a2a.send.bind(a2a);
  const queued = new Map<string, Turn>();
  vi.spyOn(a2a, "send").mockImplementation(async (...sent) => {
    const turn = await send(...sent);
    queued.set(turn.id, { ...turn, state: "queued", position: 1 });
    return queued.get(turn.id)!;
  });
  vi.spyOn(a2a, "follow").mockImplementation((_agent, turn, stream) => {
    queueMicrotask(() => stream.onTurn(queued.get(turn)!));
    return () => {};
  });
}

// refocus makes the window lose the focus and get it back, on which the web
// UI reads again what no stream keeps up to date.
async function refocus() {
  focusManager.setFocused(false);
  focusManager.setFocused(true);
  await new Promise((done) => setTimeout(done, 50));
  focusManager.setFocused(undefined);
}

it("shows an agent with its sessions, and the start of a new one", async () => {
  open(BACKEND, "alice");
  const sessions = (await list()).getAllByRole("link");
  expect(sessions.length).toBe(20);
  expect(sessions[0].textContent).toContain(
    "Explain the bundle rule in the cart",
  );
  expect(sessions[0].textContent).toContain("Completed");
  expect(sessions[1].textContent).toContain("Needs approval");
  expect(sessions[1].querySelector(".ring")).toBeTruthy();
  expect(
    sessions[0].querySelector('[aria-label="Sandbox awake"]'),
  ).toBeTruthy();
  expect(screen.getByRole("heading", { name: "New session" })).toBeTruthy();
  const welcome = document.querySelector(".welcome")!.textContent;
  expect(welcome).toBe(
    "Backend engineerFeatures, fixes and tests for the storefront backend.opencodecoder-large",
  );
  await titled("Backend engineer · Storefront · Aviary");
  expect(
    screen.getByRole("link", { name: /New session/ }).getAttribute("href"),
  ).toBe(BACKEND);
  expect(screen.getByRole("link", { name: "Agents" }).className).toBe("on");
});

it("reads older sessions when asked, until there are no more", async () => {
  const user = open(BACKEND, "alice");
  const sessions = await list();
  const before = sessions.getAllByRole("link").length;
  await user.click(screen.getByRole("button", { name: "Load older" }));
  await waitFor(() =>
    expect(sessions.getAllByRole("link").length).toBeGreaterThan(before),
  );
  // The agent has fewer than two pages of sessions.
  expect(sessions.getAllByRole("link").length).toBeLessThan(2 * before);
  expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
  const ids = sessions
    .getAllByRole("link")
    .map((link) => link.getAttribute("href"));
  expect(new Set(ids).size).toBe(ids.length);

  // The older ones stay when the list is read again.
  await refocus();
  expect(sessions.getAllByRole("link").length).toBe(ids.length);
  expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
});

it("offers no older sessions of an agent that has none", async () => {
  await talk("One of a few");
  open("/p/storefront/agents/reviewer", "alice");
  const sessions = (await list()).getAllByRole("link");
  expect(sessions.length).toBeLessThan(20);
  expect(screen.queryByRole("button", { name: "Load older" })).toBeNull();
});

it("says whose session each is, and shows only the caller's when asked", async () => {
  const user = open(BACKEND, "alice");
  const sessions = await list();
  const all = sessions.getAllByRole("link");
  expect(all.some((link) => link.textContent?.includes("Bob Lee"))).toBe(true);
  // The caller's own are not marked.
  expect(all[0].textContent).not.toContain("Alice Kim");
  await user.click(screen.getByRole("button", { name: "Mine" }));
  const mine = sessions.getAllByRole("link");
  expect(mine.length).toBeLessThan(all.length);
  expect(mine.some((link) => link.querySelector(".own"))).toBe(false);
  await user.click(screen.getByRole("button", { name: "All" }));
  expect(sessions.getAllByRole("link").length).toBe(all.length);
});

it("shows a member who reads only their own sessions just those", async () => {
  open(BACKEND, "bob");
  const sessions = (await list()).getAllByRole("link");
  expect(sessions.some((link) => link.querySelector(".own"))).toBe(false);
  expect(screen.queryByRole("button", { name: "Mine" })).toBeNull();
  // A user of the project does not manage its agents.
  expect(screen.queryByRole("button", { name: "More" })).toBeNull();
  expect(screen.getByRole("link", { name: /New session/ })).toBeTruthy();
});

it("opens a session at its newest turn", async () => {
  const read = vi.spyOn(a2a, "turn");
  const user = open(BACKEND, "alice");
  const sessions = await list();
  await user.click(
    sessions.getByRole("link", { name: /Why does the checkout test flake/ }),
  );
  expect(
    await screen.findByRole("heading", {
      name: "Why does the checkout test flake on CI?",
    }),
  ).toBeTruthy();
  const head = document.querySelector(".conv-h .tx")!.textContent;
  expect(head).toContain("Completed");
  expect(head).toContain("Asleep");
  expect(head).toMatch(/Started .* · 2 turns$/);
  const turns = await waitFor(() => {
    const found = document.querySelectorAll(".turn");
    expect(found.length).toBe(2);
    return found;
  });
  expect(turns[1].querySelector(".bub-u")!.textContent).toBe("Fix it.");
  expect(turns[1].querySelectorAll(".step").length).toBe(2);
  expect(turns[1].querySelector(".step .answer")!.textContent).toMatch(
    /by Alice Kim$/,
  );
  expect(turns[1].querySelector(".bub-a")!.textContent).toContain(
    "Changed and green",
  );
  // The list marks the open session.
  const current = sessions.getByRole("link", { current: "page" });
  expect(current.textContent).toContain("Why does the checkout test flake");
  // The turns came with their list; none was read on its own.
  expect(read).not.toHaveBeenCalled();
});

it("reads the earlier turns of a long conversation when asked", async () => {
  const session = await talk("A long one");
  for (let seq = 1; seq <= 22; seq++) await session.say("Message " + seq);

  const user = open(session.path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(20),
  );
  const sent = () =>
    [...document.querySelectorAll(".turn .bub-u")].map(
      (bubble) => bubble.textContent,
    );
  expect(sent()[0]).toBe("Message 3");
  expect(sent()[19]).toBe("Message 22");
  expect(document.querySelector(".conv-h")!.textContent).toContain("22 turns");
  await user.click(screen.getByRole("button", { name: /Earlier turns/ }));
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(22),
  );
  expect(sent().slice(0, 3)).toEqual(["Message 1", "Message 2", "Message 3"]);
  expect(screen.queryByRole("button", { name: /Earlier turns/ })).toBeNull();

  // The earlier turns stay when the window gets the focus back.
  await refocus();
  expect(document.querySelectorAll(".turn").length).toBe(22);
});

it("reads the turns of a session again when it is opened again", async () => {
  const session = await talk("Twice");
  await session.say("First");

  const user = open(session.path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(1),
  );
  await user.click(screen.getByRole("link", { name: /New session/ }));
  await screen.findByRole("heading", { name: "New session" });
  await session.say("Second");
  await user.click((await list()).getByRole("link", { name: /Twice/ }));
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(2),
  );
});

it("shows what the agent has said and done so far in a turn that has not ended", async () => {
  const user = open(BACKEND, "alice");
  const sessions = await list();
  const row = () =>
    sessions
      .getAllByRole("link")
      .find((link) => link.textContent?.includes("Add retry with backoff"))!;
  expect(row().textContent).toContain("Needs approval");
  const id = row().getAttribute("href")!.split("/").pop()!;
  await user.click(row());
  const newest = await waitFor(() => {
    const turns = document.querySelectorAll(".turn");
    expect(turns.length).toBe(3);
    return turns[2];
  });
  // The turn has not ended: it comes with what the agent has said so far.
  await waitFor(() =>
    expect(newest.querySelector(".bub-a")?.textContent).toBe(
      "I will create the branch and push it.",
    ),
  );
  expect(newest.querySelector(".chip")!.textContent).toBe("Needs approval");
  expect(newest.textContent).toContain("is waiting for an answer");
  const head = () => document.querySelector(".conv-h .chip")!.textContent;
  expect(head()).toBe("Waiting for approval");
  // Alice allowed the branch. The push waits for an answer.
  const steps = () => newest.querySelectorAll(".step");
  expect(steps().length).toBe(1);
  expect(steps()[0].textContent).toContain("git checkout -b retry-backoff");
  expect(steps()[0].querySelector(".answer")!.textContent).toMatch(
    /by Alice Kim$/,
  );

  // Someone answers elsewhere, and the turn goes on to its end.
  const mock = await backend();
  const request = (method: string, path: string, body: unknown = null) =>
    mock.request(method, path, { token: "alice", body }).body;
  const { agent_id: agent, last_turn: waiting } = request(
    "GET",
    "/v1/sessions/" + id,
  ) as Session;
  const [asked] = waiting!.approvals!;
  (await elsewhere("alice")).choose(agent, waiting!.id, asked.options[0].id);
  await waitFor(() => expect(head()).toBe("Completed"));
  expect(newest.querySelector(".chip")!.textContent).toBe("Completed");
  expect(steps().length).toBe(2);
  expect(steps()[1].textContent).toContain("git push origin retry-backoff");
  expect(newest.textContent).toContain("Pushed. The branch");
  expect(newest.querySelector(".typing")).toBeNull();
  await waitFor(() => expect(row().textContent).toContain("Completed"));
});

it("shows a turn that begins elsewhere, and follows it", async () => {
  const session = await talk("Joined");
  await session.say("First");
  open(session.path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(1),
  );
  // The agent takes a moment over this one, as agents do.
  const { mock } = await backend();
  mock.speed = 0.05;
  try {
    await session.say("Second?");
  } finally {
    mock.speed = 0;
  }
  const second = await waitFor(() => {
    const turns = document.querySelectorAll(".turn");
    expect(turns.length).toBe(2);
    return turns[1];
  });
  expect(second.querySelector(".bub-u")!.textContent).toBe("Second?");
  await waitFor(() =>
    expect(second.querySelector(".chip")!.textContent).toBe("Completed"),
  );
  expect(second.querySelector(".bub-a")!.textContent).toContain(
    "You said: “Second?”",
  );
  expect(second.querySelector(".done-l")!.textContent).toMatch(/tokens in/);
  const head = document.querySelector(".conv-h")!;
  expect(head.textContent).toContain("2 turns");
  expect(head.querySelector(".chip")!.textContent).toBe("Completed");
});

// sized gives the conversation's turns and its view a height, since happy-dom
// does no layout. It returns the view, grow, which changes the turns' height
// as more is written, and scroll.
function sized(turns: number, shown: number) {
  const view = document.querySelector<HTMLElement>(".conv-s")!;
  let top = 0;
  Object.defineProperties(view, {
    clientHeight: { configurable: true, get: () => shown },
    scrollHeight: { configurable: true, get: () => turns },
    scrollTop: {
      configurable: true,
      get: () => top,
      set: (to: number) => {
        top = Math.max(0, Math.min(to, turns - shown));
      },
    },
  });
  return {
    view,
    grow(by: number) {
      turns += by;
    },
    // scroll moves the view, as a person does.
    scroll(to: number) {
      view.scrollTop = to;
      fireEvent.scroll(view);
    },
  };
}

it("stays at the end of a conversation as it grows, unless it was taken back", async () => {
  const session = await talk("Grows");
  await session.say("One");
  open(session.path, "alice");
  const turns = () => document.querySelectorAll(".turn").length;
  await waitFor(() => expect(turns()).toBe(1));
  const { view, grow, scroll } = sized(1000, 400);
  // more has the agent answer once more, which makes the turns taller.
  const more = async (text: string) => {
    const before = turns();
    grow(300);
    await session.say(text);
    await waitFor(() => expect(turns()).toBe(before + 1));
  };
  scroll(600);
  await more("Two");
  expect(view.scrollTop).toBe(900);

  // Scrolled up, however little, it stays where it is.
  scroll(890);
  await more("Three");
  expect(view.scrollTop).toBe(890);
  scroll(700);
  await more("Four");
  expect(view.scrollTop).toBe(700);

  // Scrolled down, it stays where it is until it is near the end.
  scroll(1300);
  await more("Five");
  expect(view.scrollTop).toBe(1300);
  scroll(1750);
  await more("Six");
  expect(view.scrollTop).toBe(2100);
});

it("stays where it was taken back to before its scroll is heard", async () => {
  const session = await talk("Taken back");
  await session.say("One");
  open(session.path, "alice");
  const turns = () => document.querySelectorAll(".turn").length;
  await waitFor(() => expect(turns()).toBe(1));
  const { view, grow, scroll } = sized(1000, 400);
  const more = async (text: string, taller: number) => {
    const before = turns();
    grow(taller);
    await session.say(text);
    await waitFor(() => expect(turns()).toBe(before + 1));
  };
  scroll(600);
  await more("Two", 300);
  expect(view.scrollTop).toBe(900);
  // The agent writes between the scroll and its event.
  view.scrollTop = 890;
  await more("Three", 20);
  expect(view.scrollTop).toBe(890);
  // The event brings nothing new: the view is still near the end, but was
  // not scrolled there.
  fireEvent.scroll(view);
  await more("Four", 300);
  expect(view.scrollTop).toBe(890);
});

it("stays at the end of a conversation that gets shorter", async () => {
  const session = await talk("Shorter");
  await session.say("One");
  open(session.path, "alice");
  const turns = () => document.querySelectorAll(".turn").length;
  await waitFor(() => expect(turns()).toBe(1));
  const { view, grow, scroll } = sized(1000, 400);
  scroll(600);
  // When content folds away, the browser moves the view up with the end,
  // which is not the caller scrolling up.
  grow(-50);
  view.scrollTop = 550;
  await session.say("Two");
  await waitFor(() => expect(turns()).toBe(2));
  expect(view.scrollTop).toBe(550);
  grow(300);
  await session.say("Three");
  await waitFor(() => expect(turns()).toBe(3));
  expect(view.scrollTop).toBe(850);

  // The same when its scroll event comes first.
  grow(-50);
  scroll(800);
  grow(300);
  await session.say("Four");
  await waitFor(() => expect(turns()).toBe(4));
  expect(view.scrollTop).toBe(1100);
});

it("offers the way to the end of a turn that goes on out of view", async () => {
  const user = open(await pathOf(RETRY), "alice");
  await card();
  const { view, grow, scroll } = sized(1000, 400);
  scroll(600);
  expect(screen.queryByRole("button", { name: "Latest" })).toBeNull();
  scroll(580);
  await user.click(await screen.findByRole("button", { name: "Latest" }));
  expect(view.scrollTop).toBe(600);
  expect(screen.queryByRole("button", { name: "Latest" })).toBeNull();

  // It is at the end again, and stays there.
  grow(300);
  await user.click(screen.getByRole("button", { name: "Allow once" }));
  await waitFor(() =>
    expect(document.querySelector(".conv-h .chip")!.textContent).toBe(
      "Completed",
    ),
  );
  expect(view.scrollTop).toBe(900);
});

it("says where a turn that waits is in the queue", async () => {
  const session = await talk("In the queue");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "In the queue" });
  const { mock } = await backend();
  // The turn waits long enough to be seen waiting.
  mock.speed = 5;
  mock.scenario = "queue";
  try {
    const turn = session.send("Wait for it.");
    const shown = await waitFor(() => {
      const found = document.querySelector(".turn");
      expect(found).toBeTruthy();
      return found!;
    });
    await waitFor(() =>
      expect(shown.querySelector(".chip")!.textContent).toBe("Queued · 3"),
    );
    expect(shown.querySelector(".state span + span")!.textContent).toBe(
      "In the queue, 2 ahead",
    );
    const head = document.querySelector(".conv-h .chip")!;
    expect(head.textContent).toBe("Queued");
    expect(said()).toBe("QueuedCancel turn");
    expect(turn.id).toBeTruthy();
    await user.click(within(shown as HTMLElement).getByText("Cancel"));
    await waitFor(() =>
      expect(shown.querySelector(".fail")!.textContent).toBe(
        "Cancelled before it started",
      ),
    );
    expect(head.textContent).toBe("Cancelled");
  } finally {
    mock.speed = 0;
    mock.scenario = "auto";
  }
});

it("sends the first message of a new session, which names it", async () => {
  const user = open(REVIEWER, "alice");
  await list();
  expect(document.activeElement).toBe(box());
  // The agent holds the message until the test accepts it.
  const tell = a2a.send.bind(a2a);
  let accept: (() => void) | undefined;
  vi.spyOn(a2a, "send").mockImplementation(async (...sent) => {
    await new Promise<void>((resolve) => {
      accept = resolve;
    });
    return tell(...sent);
  });
  const message = "What does the cart do with an empty bundle?";
  await user.type(box(), message + "{Enter}");
  // The session is created, titled after the message, and opened.
  expect(await screen.findByRole("heading", { name: message })).toBeTruthy();
  // Until the message is accepted it stays in the box, being sent.
  await waitFor(() => expect(accept).toBeTruthy());
  expect(box().value).toBe(message);
  const send = screen.getByRole<HTMLButtonElement>("button", { name: "Send" });
  expect(send.querySelector(".ring")).toBeTruthy();
  expect(document.querySelectorAll(".turn").length).toBe(0);
  accept!();
  const current = (await list()).getByRole("link", { current: "page" });
  expect(current.textContent).toContain(message);
  const turn = await waitFor(() => {
    const found = document.querySelector(".turn");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(turn.querySelector(".bub-u")!.textContent).toBe(message);
  await waitFor(() =>
    expect(turn.querySelector(".chip")!.textContent).toBe("Completed"),
  );
  expect(turn.querySelector(".bub-a")!.textContent).toContain("You said:");
  expect(document.querySelectorAll(".turn").length).toBe(1);
  // The box is ready for the next message.
  expect(box().value).toBe("");
  expect(document.activeElement).toBe(box());
  expect(bar().textContent).toContain("Enter to send");
});

it("sends a message to a session, and shows the turn that it begins", async () => {
  const session = await talk("Typed");
  await session.say("First?");
  const user = open(session.path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(1),
  );
  await user.type(box(), "One{Shift>}{Enter}{/Shift}two?");
  expect(box().value).toBe("One\ntwo?");
  expect(document.querySelectorAll(".turn").length).toBe(1);
  await user.click(screen.getByRole("button", { name: "Send" }));
  const second = await waitFor(() => {
    const turns = document.querySelectorAll(".turn");
    expect(turns.length).toBe(2);
    return turns[1];
  });
  expect(second.querySelector(".bub-u")!.textContent).toBe("One\ntwo?");
  expect(box().value).toBe("");
  await waitFor(() =>
    expect(second.querySelector(".chip")!.textContent).toBe("Completed"),
  );
  expect(document.querySelector(".conv-h")!.textContent).toContain("2 turns");
  // A message begun here does not carry over to another session.
  await user.type(box(), "Left behind");
  await user.click(screen.getByRole("link", { name: /New session/ }));
  await screen.findByRole("heading", { name: "New session" });
  expect(box().value).toBe("");
});

// chosen returns the text of the composer's file cards, and carried that of
// the cards of a turn's message.
const chosen = () =>
  [...document.querySelectorAll(".composer .file .what")].map(
    (file) => file.textContent,
  );
const carried = (turn: Element) =>
  [...turn.querySelectorAll(".said-u .file .what")].map(
    (file) => file.textContent,
  );
// picker returns the composer's file input, once the limits allow files.
async function picker() {
  await screen.findByRole("button", { name: "Attach files" });
  return document.querySelector<HTMLInputElement>(
    ".composer input[type=file]",
  )!;
}
// toasts returns the text of the newest toasts. At most two show, and an
// older one may be left from earlier.
const toasts = (newest: number) =>
  [...document.querySelectorAll(".toast")]
    .slice(-newest)
    .map((toast) => toast.textContent);
const log = () =>
  new File(["an error\n"], "checkout-errors.log", { type: "text/plain" });
const shot = () =>
  new File([new Uint8Array(2048)], "image.png", { type: "image/png" });

it("sends a message with the files that were attached, which its turn then shows", async () => {
  const session = await talk("With files");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "With files" });
  fireEvent.change(await picker(), { target: { files: [log(), shot()] } });
  expect(chosen()).toEqual(["checkout-errors.log9 bytes", "image.png2 KB"]);
  // One is removed again, and another is pasted in.
  await user.click(screen.getByRole("button", { name: "Remove image.png" }));
  expect(chosen()).toEqual(["checkout-errors.log9 bytes"]);
  const notes = new File(["to do"], "notes.md", { type: "text/markdown" });
  fireEvent.paste(box(), {
    clipboardData: { files: [notes], types: ["Files"] },
  });
  expect(chosen()).toEqual(["checkout-errors.log9 bytes", "notes.md5 bytes"]);
  const upload = vi.spyOn(api, "upload");
  await user.type(box(), "Which of these is new?{Enter}");
  const turn = await waitFor(() => {
    const found = document.querySelector(".turn");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(turn.querySelector(".bub-u")!.textContent).toBe(
    "Which of these is new?",
  );
  expect(carried(turn)).toEqual([
    "checkout-errors.log9 bytes",
    "notes.md5 bytes",
  ]);
  // The files were uploaded one at a time, in order.
  expect(upload.mock.calls.map(([path]) => path)).toEqual([
    `/v1/sessions/${session.id}/attachments?name=checkout-errors.log`,
    `/v1/sessions/${session.id}/attachments?name=notes.md`,
  ]);
  // The box is ready for the next message, without the files.
  expect(box().value).toBe("");
  expect(document.querySelector(".composer .files")).toBeNull();
  // A file that the turn shows is the one that was attached.
  const [newest] = session.turns();
  const kept = await api.download(
    "/v1/attachments/" + newest.attachments![0].id,
  );
  expect(await kept.text()).toBe("an error\n");
});

it("shows the picture that was drawn of a chosen file with its message, without reading the file", async () => {
  const session = await talk("With a picture");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "With a picture" });
  fireEvent.change(await picker(), { target: { files: [shot()] } });
  // The composer's thumbnail of the file, set here because the tests draw
  // nothing.
  const [drawn] = queryClient
    .getQueryCache()
    .findAll({ queryKey: ["thumbnail"] })
    .filter((query) => String(query.queryKey[1]).startsWith("chosen-"));
  queryClient.setQueryData(drawn.queryKey, "data:,drawn");
  const picture = () =>
    document.querySelector(".composer .file img")?.getAttribute("src");
  await waitFor(() => expect(picture()).toBe("data:,drawn"));
  const download = vi.spyOn(api, "download");
  await user.click(screen.getByRole("button", { name: "Send" }));
  const turn = await waitFor(() => {
    const found = document.querySelector(".turn");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(turn.querySelector(".file img")!.getAttribute("src")).toBe(
    "data:,drawn",
  );
  expect(download).not.toHaveBeenCalled();
});

it("begins a session with files alone, which is named after the first", async () => {
  const user = open(REVIEWER, "alice");
  await list();
  await picker();
  const composer = document.querySelector(".composer")!;
  const first = new File(["k"], "notes-k.txt", { type: "text/plain" });
  const second = new File(["a"], "notes-a.txt", { type: "text/plain" });
  fireEvent.drop(composer, {
    dataTransfer: { files: [first, second], types: ["Files"] },
  });
  expect(chosen()).toEqual(["notes-k.txt1 byte", "notes-a.txt1 byte"]);
  // A message with only files can be sent.
  await user.click(screen.getByRole("button", { name: "Send" }));
  expect(
    await screen.findByRole("heading", { name: "notes-k.txt" }),
  ).toBeTruthy();
  const turn = await waitFor(() => {
    const found = document.querySelector(".turn");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(turn.querySelector(".bub-u")).toBeNull();
  // In the order they were attached, not by name.
  expect(carried(turn)).toEqual(["notes-k.txt1 byte", "notes-a.txt1 byte"]);
  expect(chosen()).toEqual([]);
});

it("takes no more and no larger files than a message may carry, and says so", async () => {
  (await backend()).setLimits(2048, 3);
  const session = await talk("Too much");
  open(session.path, "alice");
  await screen.findByRole("heading", { name: "Too much" });
  const large = new File([new Uint8Array(2049)], "large.bin");
  const files = ["a", "b", "c", "d"].map((name) => new File([name], name));
  fireEvent.change(await picker(), { target: { files: [large, files[0]] } });
  expect(chosen()).toEqual(["a1 byte"]);
  expect(toasts(1)).toEqual(["large.bin is larger than 2 KB."]);
  fireEvent.change(await picker(), {
    target: { files: [large, large, ...files.slice(1)] },
  });
  // As many as fit are taken, in order.
  expect(chosen()).toEqual(["a1 byte", "b1 byte", "c1 byte"]);
  expect(toasts(2)).toEqual([
    "2 files are larger than 2 KB.",
    "A message carries up to 3 files.",
  ]);
  await leave();

  // An installation that takes no files offers none to attach.
  (await backend()).setLimits(2048, 0);
  const closed = await talk("No files");
  open(closed.path, "alice");
  await screen.findByRole("heading", { name: "No files" });
  await waitFor(() => expect(said()).toContain("Enter to send"));
  expect(queryClient.getQueryData(["limits"])).toMatchObject({
    max_attachment_bytes: 0,
    max_attachments: 0,
  });
  expect(screen.queryByRole("button", { name: "Attach files" })).toBeNull();
});

it("keeps a message whose file could not be uploaded, and uploads only what has not gone when it is sent again", async () => {
  const session = await talk("Half way");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "Half way" });
  fireEvent.change(await picker(), { target: { files: [log(), shot()] } });
  const real = api.upload.bind(api);
  const full = {
    code: "storage_full",
    message: "the installation has no room for the file",
  };
  const upload = vi
    .spyOn(api, "upload")
    .mockImplementationOnce(real)
    .mockRejectedValueOnce(new ApiError(507, full, {}));
  await user.type(box(), "Look{Enter}");
  await waitFor(() =>
    expect(toasts(1)).toEqual(["The installation has no room for the file."]),
  );
  // The message stays as it was, and the uploaded file is marked.
  expect(box().value).toBe("Look");
  expect(chosen()).toEqual(["checkout-errors.log9 bytes", "image.png2 KB"]);
  const gone = () =>
    [...document.querySelectorAll(".composer .file")].map(
      (file) => !!file.querySelector('small use[href="#i-check"]'),
    );
  expect(gone()).toEqual([true, false]);
  expect(document.querySelectorAll(".turn").length).toBe(0);
  expect(upload).toHaveBeenCalledTimes(2);

  // The API forgets an attachment that no message carries for long: all
  // are uploaded again.
  const send = a2a.send.bind(a2a);
  const forgotten = {
    code: "unknown_attachment",
    message: "an attachment is not one of the session",
  };
  vi.spyOn(a2a, "send").mockImplementation((...sent) =>
    upload.mock.calls.length === 3
      ? Promise.reject(new ApiError(400, forgotten, {}))
      : send(...sent),
  );
  await user.type(box(), "{Enter}");
  await waitFor(() => expect(gone()).toEqual([false, false]));
  // Only the file that had failed was uploaded.
  expect(upload).toHaveBeenCalledTimes(3);
  expect(upload.mock.calls[2][0]).toContain("name=image.png");
  expect(box().value).toBe("Look");

  await user.type(box(), "{Enter}");
  const turn = await waitFor(() => {
    const found = document.querySelector(".turn");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(upload).toHaveBeenCalledTimes(5);
  expect(carried(turn)).toEqual([
    "checkout-errors.log9 bytes",
    "image.png2 KB",
  ]);
  expect(chosen()).toEqual([]);
});

it("says what the turn is doing where the message is written, and stops it", async () => {
  const session = await talk("To be stopped");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "To be stopped" });
  const { mock } = await backend();
  // The agent takes long enough over this to be seen working.
  mock.speed = 5;
  mock.scenario = "long";
  try {
    await user.type(box(), "Read all of it.{Enter}");
    await waitFor(() => expect(bar().textContent).toContain("Starting…"));
    const send = screen.getByRole<HTMLButtonElement>("button", {
      name: "Send",
    });
    expect(send.disabled).toBe(true);
    await user.click(within(bar() as HTMLElement).getByText("Stop turn"));
    await waitFor(() => expect(bar().textContent).toContain("Stopping…"));
    expect(within(bar() as HTMLElement).queryByText("Stop turn")).toBeNull();
    const turn = document.querySelector(".turn")!;
    expect(turn.querySelector(".chip")!.textContent).toBe("Stopping");
  } finally {
    mock.speed = 0;
    mock.scenario = "auto";
  }
});

it("waits before it sends again when the queue is full", async () => {
  const session = await talk("Busy times");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "Busy times" });
  const refusal = { code: "queue_full", message: "too many turns are queued" };
  const send = vi
    .spyOn(a2a, "send")
    .mockRejectedValueOnce(new ApiError(500, refusal, { "retry-after": "1" }));
  await user.type(box(), "Now?{Enter}");
  await waitFor(() =>
    expect(said()).toBe("The queue is full. Try again in 1 s."),
  );
  // The message stays, and is not sent before the wait is over.
  expect(box().value).toBe("Now?");
  await user.type(box(), "{Enter}");
  expect(send).toHaveBeenCalledTimes(1);
  await waitFor(() => expect(bar().textContent).toContain("Enter to send"), {
    timeout: 3000,
  });
  // An answer that does not say when to try again, as the agent's own does
  // not, has the wait be a few seconds.
  send.mockRejectedValueOnce(new ApiError(500, refusal, {}));
  await user.type(box(), "{Enter}");
  await waitFor(() =>
    expect(said()).toBe("The queue is full. Try again in 5 s."),
  );
  expect(document.querySelectorAll(".turn").length).toBe(0);
});

it("reads a session again that is not as the web UI has it", async () => {
  // The stream tells the web UI nothing of what happens elsewhere.
  await deafen();
  const busy = await talk("Sent to twice");
  let user = open(busy.path, "alice");
  await screen.findByRole("heading", { name: "Sent to twice" });
  const { mock } = await backend();
  // The agent takes its time over the message from elsewhere.
  mock.speed = 5;
  try {
    busy.send("From elsewhere?");
    await user.type(box(), "From here{Enter}");
    expect(
      await screen.findByText("The session has an unfinished turn."),
    ).toBeTruthy();
    // The turn from elsewhere shows, and the message stays to be sent.
    await waitFor(() =>
      expect(document.querySelector(".turn .bub-u")?.textContent).toBe(
        "From elsewhere?",
      ),
    );
    expect(box().value).toBe("From here");
    await waitFor(() => expect(bar().textContent).toContain("Starting…"));
  } finally {
    mock.speed = 0;
  }
  await leave();

  const ended = await talk("Ended elsewhere");
  user = open(ended.path, "alice");
  await screen.findByRole("heading", { name: "Ended elsewhere" });
  ended.request("DELETE", "/v1/sessions/" + ended.id);
  await user.type(box(), "Still there?{Enter}");
  expect(await screen.findByText("The session has ended.")).toBeTruthy();
  await waitFor(() =>
    expect(document.querySelector(".gate")?.textContent).toBe(
      "This session has ended.New session",
    ),
  );
});

it("leaves the workspace of an agent that was deleted meanwhile", async () => {
  await deafen();
  const session = await talk("Of an agent that goes");
  const user = open(REVIEWER, "alice");
  await list();
  session.request("DELETE", "/v1/agents/" + session.agent);
  await user.type(box(), "Anyone?{Enter}");
  expect(await screen.findByText("Reviewer was deleted.")).toBeTruthy();
  await titled("Agents · Storefront · Aviary");
  // The agents are read again, without the deleted one.
  await screen.findByText("Backend engineer");
  expect(screen.queryByText("Reviewer")).toBeNull();
});

it("offers to stop a turn only to who may", async () => {
  const session = await talk("Not hers to stop");
  const { mock } = await backend();
  mock.speed = 5;
  mock.scenario = "queue";
  try {
    session.send("Wait for it.");
    // Erin can read every Storefront session, and controls her own.
    open(session.path, "erin");
    const shown = await waitFor(() => {
      const found = document.querySelector<HTMLElement>(".turn");
      expect(found?.querySelector(".chip")?.textContent).toBe("Queued · 3");
      return found!;
    });
    expect(within(shown).queryByText("Cancel")).toBeNull();
    expect(document.querySelector(".gate")).toBeTruthy();
  } finally {
    mock.speed = 0;
    mock.scenario = "auto";
  }
});

it("shows the files of the messages of a session, and saves the one that is clicked", async () => {
  let saved: { name: string; file: Blob } | undefined;
  const files = new Map<string, Blob>();
  vi.spyOn(URL, "createObjectURL").mockImplementation((file) => {
    files.set("blob:" + files.size, file as Blob);
    return "blob:" + (files.size - 1);
  });
  vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    saved = {
      name: this.download,
      file: files.get(this.getAttribute("href")!)!,
    };
  });
  const user = open(
    await pathOf("Triage last night's checkout errors"),
    "alice",
  );
  const first = await waitFor(() => {
    const turn = document.querySelector<HTMLElement>("#turn-1 .said-u");
    expect(turn).toBeTruthy();
    return turn!;
  });
  expect(carried(first.parentElement!)).toEqual([
    "checkout-errors.log1.8 MB",
    "error-monitor-export.csv412 KB",
    "image.png94 KB",
  ]);
  // The next turn's message has none.
  expect(document.querySelector("#turn-2 .files")).toBeNull();
  await user.click(
    within(first).getByRole("button", {
      name: "Download error-monitor-export.csv",
    }),
  );
  await waitFor(() => expect(saved?.name).toBe("error-monitor-export.csv"));
  expect([saved!.file.size, saved!.file.type]).toEqual([421888, "text/csv"]);

  // A file that can be shown opens over the page, among its message's
  // files.
  await user.click(
    within(first).getByRole("button", {
      name: "Open error-monitor-export.csv",
    }),
  );
  const viewer = screen.getByRole("dialog", {
    name: "error-monitor-export.csv",
  });
  expect(viewer.querySelector(".vw-n")!.textContent).toBe("2 / 3");
  await waitFor(() =>
    expect(viewer.querySelector(".vw-text pre")!.textContent).toMatch(
      /^id,plan,region,/,
    ),
  );
  fireEvent(viewer, new Event("cancel", { cancelable: true }));
  expect(screen.queryByRole("dialog")).toBeNull();
  await leave();

  // The files of a session that has ended are not kept.
  open(await pathOf("Rename the env vars to STOREFRONT_*"), "alice");
  const gone = await waitFor(() => {
    const file = document.querySelector("#turn-1 .files .file");
    expect(file).toBeTruthy();
    return file!;
  });
  expect(gone.querySelector(".what")!.textContent).toBe("env.example612 bytes");
  expect(gone.querySelector("button")).toBeNull();
});

it("says why a message cannot be sent, in the place of its box", async () => {
  const gate = () => document.querySelector(".gate")?.textContent;
  open(await pathOf("Rename the env vars to STOREFRONT_*"), "alice");
  await waitFor(() =>
    expect(gate()).toBe("This session has ended.New session"),
  );
  expect(screen.queryByRole("textbox", { name: "Message" })).toBeNull();
  await leave();

  // Erin can read every Storefront session, and runs her own.
  open(await pathOf("Summarise the open TODOs in src/cart"), "erin");
  await waitFor(() =>
    expect(gate()).toBe("Only Bob Lee can send messages here."),
  );
  await leave();

  // A turn that failed is not hers to send again.
  open(await pathOf("Bump the payment SDK to v4 and fix what breaks"), "erin");
  await waitFor(() =>
    expect(document.querySelector(".turn .fail")).toBeTruthy(),
  );
  expect(gate()).toBe("Only its creator can send messages here.");
  expect(screen.queryByRole("button", { name: /Send again/ })).toBeNull();
  await leave();

  // She is an auditor in Data Platform, and cannot run sessions there.
  open("/p/data-platform/agents/sql-analyst", "erin");
  await waitFor(() =>
    expect(gate()).toBe("Your role cannot run sessions here."),
  );
  expect(screen.queryByRole("link", { name: /New session/ })).toBeNull();
});

it("takes the message of a turn that failed, to send it again", async () => {
  const user = open(
    await pathOf("Bump the payment SDK to v4 and fix what breaks"),
    "alice",
  );
  const again = await screen.findByRole("button", { name: /Send again/ });
  expect(box().value).toBe("");
  await user.click(again);
  const failed = again.closest(".turn")!.querySelector(".bub-u")!.textContent;
  expect(failed).toBeTruthy();
  expect(box().value).toBe(failed);
  expect(document.activeElement).toBe(box());
});

it("says that a turn starts once its session says that it left the queue", async () => {
  queuedFirst();
  const session = await talk("Left the queue");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "Left the queue" });
  const { mock } = await backend();
  // The agent takes long enough to start for it to be seen starting.
  mock.speed = 5;
  try {
    await user.type(box(), "Take your time.{Enter}");
    const turn = await waitFor(() => {
      const found = document.querySelector(".turn");
      expect(found).toBeTruthy();
      return found!;
    });
    // The agent tells the turn's place in the queue, but not that it has
    // left the queue.
    await waitFor(() => {
      const [told] = queryClient.getQueryData<Turn[]>(["turns", session.id])!;
      expect(told.position).toBe(1);
    });
    await waitFor(() =>
      expect(turn.querySelector(".chip")!.textContent).toBe("Starting"),
    );
    expect(turn.querySelector(".state")!.textContent).toBe("Starting…");
    expect(said()).toBe("Starting…Stop turn");
    expect(document.querySelector(".conv-h .chip")!.textContent).toBe(
      "Starting",
    );
  } finally {
    mock.speed = 0;
  }
});

it("says that a turn waits for a sandbox that sleeps to wake", async () => {
  queuedFirst();
  const user = open(
    await pathOf("Why does the checkout test flake on CI?"),
    "alice",
  );
  await waitFor(() =>
    expect(document.querySelector(".conv-h")!.textContent).toContain("Asleep"),
  );
  const { mock } = await backend();
  mock.speed = 5;
  try {
    await user.type(box(), "And now?{Enter}");
    await waitFor(() =>
      expect(
        document.querySelector(".turn:last-of-type .state")?.textContent,
      ).toBe("Waking up…"),
    );
  } finally {
    mock.speed = 0;
  }
});

// card waits for the approval request in the conversation, and returns it.
const card = () => screen.findByRole("group", { name: "Request for approval" });

// A message that is not a question makes the mock's agents use their tools.
// In the approval scenario, the harness asks before it changes a file and
// before it runs a command.
const WORK = "Note down that the total rounds twice, and run the tests.";

it("answers a request for approval, and the turn goes on", async () => {
  const user = open(await pathOf(RETRY), "alice");
  const asking = await card();
  expect(asking.querySelector("h3")!.textContent).toBe(
    "May I run this command?",
  );
  expect(asking.querySelector(".cmd")!.textContent).toBe(
    "$git push origin retry-backoffexecute",
  );
  expect(said()).toBe("Waiting for approvalStop turn");
  await user.click(within(asking).getByRole("button", { name: "Allow once" }));
  // The harness has its answer, and goes on to the end of the turn.
  await waitFor(() =>
    expect(document.querySelector(".conv-h .chip")!.textContent).toBe(
      "Completed",
    ),
  );
  expect(
    screen.queryByRole("group", { name: "Request for approval" }),
  ).toBeNull();
  const newest = [...document.querySelectorAll(".turn")].at(-1)!;
  const pushed = [...newest.querySelectorAll(".step")].at(-1)!;
  expect(pushed.textContent).toContain("git push origin retry-backoff");
  expect(pushed.querySelector(".answer")!.textContent).toBe(
    "Allow once by Alice Kim",
  );
  expect(newest.textContent).toContain("Pushed. The branch");
});

it("shows what a turn that waits asks before its stream tells", async () => {
  // The turn's stream never tells.
  vi.spyOn(a2a, "follow").mockReturnValue(() => {});
  open(await pathOf(RETRY), "alice");
  const asking = await card();
  expect(asking.querySelector(".cmd")!.textContent).toBe(
    "$git push origin retry-backoffexecute",
  );
});

it("refuses what an agent asks to do, one request after another", async () => {
  const session = await talk("Asked twice", "backend-engineer");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "Asked twice" });
  (await backend()).mock.scenario = "approval";
  await user.type(box(), WORK + "{Enter}");
  // The file change comes first.
  let asking = await card();
  expect(asking.querySelector("h3")!.textContent).toBe(
    "May I change this file?",
  );
  expect(asking.querySelector(".cmd")!.textContent).toBe(
    "›/home/workspace/NOTES.mdedit",
  );
  expect(asking.querySelector(".code .ad")).toBeTruthy();
  await user.click(within(asking).getByRole("button", { name: "Allow once" }));
  // Then the command, which is refused.
  await waitFor(async () =>
    expect((await card()).querySelector(".cmd")!.textContent).toBe(
      "$npm testexecute",
    ),
  );
  asking = await card();
  await user.click(within(asking).getByRole("button", { name: "Reject" }));
  const turn = document.querySelector(".turn")!;
  await waitFor(() =>
    expect(turn.querySelector(".chip")!.textContent).toBe("Completed"),
  );
  const answers = [...turn.querySelectorAll(".step .answer")];
  expect(answers.map((answer) => answer.textContent)).toEqual([
    "Allow once by Alice Kim",
    "Reject by Alice Kim",
  ]);
  expect(answers[1].className).toContain("no");
});

it("says so when someone else has answered a request first", async () => {
  const user = open(await pathOf(RETRY), "alice");
  const asking = await card();
  const taken = {
    code: "unsupported_operation",
    message: "the task waits for no answer",
  };
  const approve = vi
    .spyOn(a2a, "approve")
    .mockRejectedValueOnce(new ApiError(400, taken, {}));
  await user.click(within(asking).getByRole("button", { name: "Allow once" }));
  expect(
    await screen.findByText("Someone has already answered this request."),
  ).toBeTruthy();
  // The request waits for the harness to confirm the answer.
  expect(asking.querySelector(".appr-w")!.textContent).toBe("Allow once");
  expect(approve).toHaveBeenCalledTimes(1);
});

it("offers the answers again when one could not be sent", async () => {
  const user = open(await pathOf(RETRY), "alice");
  const asking = await card();
  const refusal = { code: "forbidden", message: "you may not answer this" };
  vi.spyOn(a2a, "approve").mockRejectedValueOnce(
    new ApiError(403, refusal, {}),
  );
  await user.click(within(asking).getByRole("button", { name: "Reject" }));
  expect(await screen.findByText("You may not answer this.")).toBeTruthy();
  await waitFor(() => expect(asking.querySelector(".appr-a")).toBeTruthy());
});

it("stops a turn from its request for approval", async () => {
  const user = open(await pathOf(RETRY), "alice");
  const asking = await card();
  await user.click(within(asking).getByRole("button", { name: "Stop turn" }));
  const newest = () => [...document.querySelectorAll(".turn")].at(-1)!;
  await waitFor(() =>
    expect(newest().querySelector(".fail")?.textContent).toBe("Stopped"),
  );
  expect(
    screen.queryByRole("group", { name: "Request for approval" }),
  ).toBeNull();
  // The request that was not answered says so.
  expect(newest().querySelector(".answer.no")!.textContent).toBe(
    "Not answered",
  );
});

it("tells a caller who may not answer whose answer a turn waits for", async () => {
  // Erin can read every Storefront session, and controls her own.
  open(await pathOf(RETRY), "erin");
  const asking = await card();
  expect(asking.querySelector(".appr-w")!.textContent).toMatch(
    /^Waiting for .+ to answer$/,
  );
  expect(within(asking).queryByRole("button")).toBeNull();
});

it("tells the caller of a request that waits in another session", async () => {
  const user = open("/p/storefront", "alice");
  await screen.findByRole("heading", { name: /Storefront/ });
  const session = await talk("Asks elsewhere", "backend-engineer");
  (await backend()).mock.scenario = "approval";
  session.send(WORK);
  const told = await screen.findByText("is waiting for you");
  expect(told.textContent).toBe("Backend engineer is waiting for you");
  // A request is announced once, however its session changes meanwhile.
  session.request("PATCH", "/v1/sessions/" + session.id, {
    title: "Asks elsewhere",
  });
  session.request("PATCH", "/v1/sessions/" + session.id, {
    title: "Still asks elsewhere",
  });
  await new Promise((resolve) => setTimeout(resolve, 150));
  expect(screen.getAllByText("is waiting for you").length).toBe(1);
  await user.click(screen.getByRole("link", { name: "Review" }));
  // The request is in the conversation that opens, and is not announced
  // again there.
  expect(
    await screen.findByRole("heading", { name: "Still asks elsewhere" }),
  ).toBeTruthy();
  const asking = await card();
  expect(screen.queryByText("is waiting for you")).toBeNull();
  await user.click(within(asking).getByRole("button", { name: "Allow once" }));
  await waitFor(async () =>
    expect((await card()).querySelector(".cmd")!.textContent).toBe(
      "$npm testexecute",
    ),
  );
  await new Promise((resolve) => setTimeout(resolve, 120));
  expect(screen.queryByText("is waiting for you")).toBeNull();
});

it("tells nobody of a request that is not theirs to answer", async () => {
  open("/p/storefront", "erin");
  await screen.findByRole("heading", { name: /Storefront/ });
  const session = await talk("Not hers to answer", "backend-engineer");
  (await backend()).mock.scenario = "approval";
  const turn = session.send(WORK);
  await waitFor(() => expect(session.turn(turn.id).approvals?.length).toBe(1));
  await new Promise((resolve) => setTimeout(resolve, 150));
  expect(screen.queryByText("is waiting for you")).toBeNull();
});

// details returns the details pane, and the text of each row by its name.
function details() {
  const pane = document.querySelector<HTMLElement>(".pane.details")!;
  const rows = new Map<string, string>();
  for (const name of pane.querySelectorAll("dt")) {
    rows.set(name.textContent, name.nextElementSibling!.textContent);
  }
  return { pane, rows };
}

it("shows the details of a session and of its agent beside the conversation", async () => {
  const path = await pathOf("Why does the checkout test flake on CI?");
  open(path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(2),
  );
  const { pane, rows } = details();
  expect(within(pane).getByRole("heading", { level: 2 }).textContent).toBe(
    "Session details",
  );
  expect(pane.querySelector(".idb span")!.textContent).toBe(
    path.split("/").pop(),
  );
  expect(rows.get("Owner")).toBe("AKAlice Kim");
  // The session began hours ago, which is yesterday soon after midnight.
  expect(rows.get("Started")).toMatch(/^(Today|Yesterday) \d\d:\d\d$/);
  expect(rows.get("Turns")).toBe("22 completed");
  expect(rows.get("Sandbox")).toBe("Asleep");
  expect(rows.has("Ended")).toBe(false);
  // The tokens are the sum over its turns.
  const mock = await backend();
  const id = path.split("/").pop()!;
  const session = mock.request("GET", "/v1/sessions/" + id, {
    token: "alice",
    body: null,
  }).body as Session;
  // The conversation has read the session's newest turns.
  const turns = (await elsewhere("alice")).turns(session.agent_id, id, 20);
  const sum = (field: "input_tokens" | "output_tokens") =>
    turns
      .reduce((total, turn) => total + turn.usage![field], 0)
      .toLocaleString("en-US");
  expect(pane.querySelector(".tok")!.textContent).toBe(
    `${sum("input_tokens")}in${sum("output_tokens")}out`,
  );
  // And of the agent.
  expect(rows.get("Slug")).toBe("backend-engineer");
  expect(rows.get("Harness")).toBe("opencode");
  expect(rows.get("Model")).toBe("coder-large");
  expect(rows.get("Provider")).toBe("Company gateway");
  expect(pane.querySelector(".about")!.textContent).toBe(
    "Features, fixes and tests for the storefront backend.",
  );
});

it("leaves the details empty while a session is read, and when there is none", async () => {
  const session = await talk("Read slowly");
  const get = api.get;
  let answer: (() => void) | undefined;
  vi.spyOn(api, "get").mockImplementation(async (asked: string) => {
    if (asked === "/v1/sessions/" + session.id) {
      await new Promise<void>((resolve) => {
        answer = resolve;
      });
    }
    return get(asked);
  });
  open(session.path, "alice");
  await waitFor(() => expect(answer).toBeTruthy());
  expect(details().pane.textContent).toBe("");
  answer!();
  await waitFor(() => expect(details().rows.get("Turns")).toBe("0"));
  await leave();

  open(`${REVIEWER}/s/019b0000-0000-7000-8000-000000000000`, "alice");
  await screen.findByRole("heading", { name: "No such session" });
  expect(details().pane.textContent).toBe("");
});

it("tells of the agent beside the start of a new session", async () => {
  open(REVIEWER, "alice");
  await list();
  const { pane, rows } = details();
  expect(within(pane).getByRole("heading", { level: 2 }).textContent).toBe(
    "About this agent",
  );
  // The one address is the agent's: no session has an ID to show.
  const boxes = [...pane.querySelectorAll(".idb")];
  expect(boxes.map((box) => box.getAttribute("title"))).toEqual([
    "A2A address",
  ]);
  expect(boxes[0].textContent).toMatch(/\/a2a\/agents\/[0-9a-f-]{36}$/);
  expect([...rows.keys()]).toEqual(["Slug", "Harness", "Model", "Provider"]);
});

// servers returns the MCP servers section of the session's details.
const servers = () =>
  [...document.querySelectorAll<HTMLElement>(".details .r-s")].find((part) =>
    part.querySelector("h4")?.textContent?.startsWith("MCP servers"),
  )!;

it("begins a session with the MCP servers chosen before its first message", async () => {
  const user = open("/p/storefront/agents/backend-engineer", "alice");
  const button = await screen.findByRole("button", { name: "MCP servers" });
  // A new session starts with its agent's servers.
  expect(button.textContent).toBe("5");
  await user.click(button);
  await user.type(
    screen.getByRole("textbox", { name: "Find an MCP server" }),
    "docs",
  );
  await user.click(screen.getByRole("checkbox", { name: "Docs search" }));
  expect(button.textContent).toBe("6");
  expect(
    screen.getByRole("menuitem", { name: "Use the agent's servers" }),
  ).toBeTruthy();
  await user.keyboard("{Escape}");
  await user.type(
    screen.getByRole("textbox", { name: "Message" }),
    "What tools do you have?{Enter}",
  );
  // The agent has the server in the turn, and the session keeps it.
  await waitFor(() =>
    expect(document.querySelector(".bub-a")?.textContent).toContain(
      "Docs search",
    ),
  );
  expect(servers().querySelector("h4 small")!.textContent).toBe("6 on");
  const docs = [...servers().querySelectorAll("li")].find((item) =>
    item.textContent!.includes("Docs search"),
  )!;
  expect(docs.querySelector(".tag")!.textContent).toBe("added");
});

it("turns the MCP servers of a session off and on from its details", async () => {
  const path = await pathOf("Triage last night's checkout errors");
  const user = open(path, "alice");
  await waitFor(() => expect(servers()).toBeTruthy());
  expect(servers().querySelector("h4 small")!.textContent).toBe("5 on");
  // The session turned on a server of its own, and turned off one of its
  // agent's.
  const errors = [...servers().querySelectorAll("li")].find((item) =>
    item.textContent!.includes("Error monitor"),
  )!;
  expect(errors.querySelector(".tag")!.textContent).toBe("added");
  expect(servers().querySelector(".mcp-n")!.textContent).toBe(
    "1 server of the agent is off.",
  );
  await user.click(
    within(errors).getByRole("button", { name: "Turn off Error monitor" }),
  );
  await waitFor(() =>
    expect(servers().querySelector("h4 small")!.textContent).toBe("4 on"),
  );
  expect(servers().textContent).not.toContain("Error monitor");

  await user.click(within(servers()).getByRole("button", { name: "Change" }));
  await user.click(
    screen.getByRole("menuitem", { name: "Use the agent's servers" }),
  );
  await waitFor(() =>
    expect(servers().querySelector("h4 small")!.textContent).toBe("5 on"),
  );
  expect(servers().querySelector(".tag")).toBeNull();
  expect(servers().querySelector(".mcp-n")).toBeNull();
});

it("says of how many turns the details tell when not all were read", async () => {
  const session = await talk("A long one in detail");
  for (let seq = 1; seq <= 22; seq++) await session.say("Message " + seq);
  const user = open(session.path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(20),
  );
  expect(details().rows.get("Turns")).toBe("22of those shown: 20 completed");
  // tokens returns the heading of the session's tokens.
  const tokens = () =>
    [...details().pane.querySelectorAll(".r-s h4")].find((head) =>
      head.textContent!.startsWith("Tokens"),
    )!;
  expect(tokens().querySelector("small")!.textContent).toBe(
    "of the turns shown",
  );
  await user.click(screen.getByRole("button", { name: /Earlier turns/ }));
  await waitFor(() =>
    expect(details().rows.get("Turns")).toBe("2222 completed"),
  );
  expect(tokens().querySelector("small")).toBeNull();
});

it("hides the details, and keeps them so", async () => {
  const path = await pathOf("Why does the checkout test flake on CI?");
  let user = open(path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(2),
  );
  const button = () => screen.getByRole("button", { name: "Details" });
  expect(button().getAttribute("aria-pressed")).toBe("true");
  expect(document.querySelector(".pane.details")).not.toBeNull();
  await user.click(button());
  expect(document.querySelector(".pane.details")).toBeNull();
  expect(button().getAttribute("aria-pressed")).toBe("false");
  // Also at the start of a new session, and when the web UI is opened
  // again.
  await user.click(screen.getByRole("link", { name: /New session/ }));
  await screen.findByRole("heading", { name: "New session" });
  expect(document.querySelector(".pane.details")).toBeNull();
  cleanup();
  user = open(path, "alice");
  await waitFor(() =>
    expect(document.querySelectorAll(".turn").length).toBe(2),
  );
  expect(document.querySelector(".pane.details")).toBeNull();
  await user.click(button());
  expect(details().rows.get("Sandbox")).toBe("Asleep");
  // The pane's own button closes it too.
  await user.click(
    within(details().pane).getByRole("button", { name: "Close" }),
  );
  expect(document.querySelector(".pane.details")).toBeNull();
  cleanup();
  open(REVIEWER, "alice");
  await list();
  expect(document.querySelector(".pane.details")).toBeNull();
});

// heading returns the open session's title, as its header shows it.
const heading = () => document.querySelector(".conv-h h1")!.textContent;

it("renames a session where its title is", async () => {
  const session = await talk("Before");
  const user = open(session.path, "alice");
  await user.click(await screen.findByTitle("Rename the session"));
  const field = () =>
    screen.getByRole<HTMLInputElement>("textbox", {
      name: "Title of the session",
    });
  // The title is selected, ready to be typed over.
  expect(document.activeElement).toBe(field());
  expect(field().value).toBe("Before");
  expect([field().selectionStart, field().selectionEnd]).toEqual([0, 6]);
  // Input methods use Enter while composing.
  await user.keyboard("  After ");
  fireEvent.keyDown(field(), { key: "Enter", isComposing: true });
  expect(field().value).toBe("  After ");
  // Enter saves the title, trimmed. Losing the focus before the API has
  // answered does not save it again.
  const patched = api.patch;
  let answer: (() => void) | undefined;
  const patch = vi.spyOn(api, "patch").mockImplementation(async (at, body) => {
    await new Promise<void>((resolve) => {
      answer = resolve;
    });
    return patched(at, body);
  });
  await user.keyboard("{Enter}");
  await waitFor(() => expect(answer).toBeTruthy());
  fireEvent.blur(field());
  answer!();
  await waitFor(() => expect(heading()).toBe("After"));
  expect(patch).toHaveBeenCalledTimes(1);
  patch.mockRestore();
  expect(
    screen.queryByRole("textbox", { name: "Title of the session" }),
  ).toBeNull();
  const current = (await list()).getByRole("link", { current: "page" });
  expect(current.textContent).toContain("After");
  const read = () =>
    (session.request("GET", "/v1/sessions/" + session.id) as { title: string })
      .title;
  expect(read()).toBe("After");

  // Escape leaves the title as it was.
  await user.click(screen.getByTitle("Rename the session"));
  await user.keyboard("Not this{Escape}");
  expect(heading()).toBe("After");
  expect(read()).toBe("After");

  // Leaving the field saves what was written, even an empty title.
  await user.click(screen.getByTitle("Rename the session"));
  await user.clear(field());
  await user.click(box());
  await waitFor(() => expect(heading()).toBe("Untitled session"));
  expect(read()).toBe("");
});

it("says so when a session could not be renamed", async () => {
  const session = await talk("Kept");
  const user = open(session.path, "alice");
  await user.click(await screen.findByTitle("Rename the session"));
  const refusal = { code: "forbidden", message: "you may not rename this" };
  const patch = vi
    .spyOn(api, "patch")
    .mockRejectedValueOnce(new ApiError(403, refusal, {}));
  await user.keyboard("Changed{Enter}");
  expect(await screen.findByText("You may not rename this.")).toBeTruthy();
  await waitFor(() => expect(heading()).toBe("Kept"));
  // A title that was not changed is not sent.
  await user.click(screen.getByTitle("Rename the session"));
  await user.keyboard("{Enter}");
  await waitFor(() => expect(heading()).toBe("Kept"));
  expect(patch).toHaveBeenCalledTimes(1);
});

// more opens the menu of the session in view, and returns its items.
async function more(user: ReturnType<typeof open>) {
  const head = document.querySelector<HTMLElement>(".conv-h")!;
  await user.click(within(head).getByRole("button", { name: "More" }));
  return screen.getAllByRole("menuitem").map((item) => item.textContent);
}

it("ends a session from its menu, once its turn has ended", async () => {
  const session = await talk("To be ended");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "To be ended" });
  const { mock } = await backend();
  mock.speed = 5;
  try {
    await user.type(box(), "Take your time.{Enter}");
    await waitFor(() => expect(bar().textContent).toContain("Starting…"));
    expect(await more(user)).toEqual([
      "Rename",
      "Copy the link",
      "Copy the session ID",
      "End the session…",
    ]);
    await user.click(
      screen.getByRole("menuitem", { name: "End the session…" }),
    );
    const dialog = within(
      screen.getByRole("dialog", { name: "End this session?" }),
    );
    await user.click(dialog.getByRole("button", { name: "End session" }));
    expect((await dialog.findByRole("alert")).textContent).toBe(
      "Stop the running turn first.",
    );
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    mock.speed = 0;
    await user.click(within(bar() as HTMLElement).getByText("Stop turn"));
    await waitFor(() => expect(bar().textContent).toContain("Enter to send"));
  } finally {
    mock.speed = 0;
  }
  await more(user);
  await user.click(screen.getByRole("menuitem", { name: "End the session…" }));
  await user.click(
    within(screen.getByRole("dialog")).getByRole("button", {
      name: "End session",
    }),
  );
  expect(await screen.findByText("The session has ended")).toBeTruthy();
  expect(screen.queryByRole("dialog")).toBeNull();
  // The conversation stays, and takes no more messages.
  expect(document.querySelector(".gate")!.textContent).toBe(
    "This session has ended.New session",
  );
  expect(document.querySelector(".conv-h .chip")!.textContent).toBe("Ended");
  expect(details().rows.has("Ended")).toBe(true);
  expect(details().rows.get("Sandbox")).toBe("Deleted");
  expect(document.querySelectorAll(".turn").length).toBe(1);
  const current = (await list()).getByRole("link", { current: "page" });
  expect(current.textContent).toContain("Ended");
  // A session ends once.
  await more(user);
  const end = screen.getByRole<HTMLButtonElement>("menuitem", {
    name: "End the session…",
  });
  expect(end.disabled).toBe(true);
});

it("copies the link and the ID of a session", async () => {
  const session = await talk("Copied");
  const user = open(session.path, "alice");
  await screen.findByRole("heading", { name: "Copied" });
  const writeText = vi.fn((text: string) => Promise.resolve(text));
  vi.spyOn(navigator.clipboard, "writeText").mockImplementation(
    async (text) => {
      await writeText(text);
    },
  );
  await more(user);
  await user.click(
    screen.getByRole("menuitem", { name: "Copy the session ID" }),
  );
  expect(writeText).toHaveBeenLastCalledWith(session.id);
  expect(await screen.findByText("Copied the session ID")).toBeTruthy();
  await more(user);
  await user.click(screen.getByRole("menuitem", { name: "Copy the link" }));
  expect(writeText.mock.calls.at(-1)![0]).toMatch(
    new RegExp(session.path + "$"),
  );
  expect(await screen.findByText("Copied the link")).toBeTruthy();
});

it("lets only who controls a session rename and end it", async () => {
  // Erin can read every Storefront session, and controls her own.
  const path = await pathOf("Summarise the open TODOs in src/cart");
  const user = open(path, "erin");
  await screen.findByRole("heading", {
    name: "Summarise the open TODOs in src/cart",
  });
  expect(screen.queryByTitle("Rename the session")).toBeNull();
  expect(await more(user)).toEqual(["Copy the link", "Copy the session ID"]);
});

it("takes the title that the harness suggests, but not over a person's", async () => {
  const user = open(REVIEWER, "alice");
  await list();
  const { mock } = await backend();
  // The harness names the session a moment after its turn began, when the
  // turn's stream is open: a stream tells what happens from its beginning
  // on.
  mock.speed = 0.25;
  try {
    // The session is titled after its first message, and then by its
    // harness.
    mock.scenario = "retitle";
    await user.type(box(), "What is in the cart?{Enter}");
    const settled = { timeout: 5000 };
    await waitFor(
      () => expect(heading()).toBe("A title that the harness wrote"),
      settled,
    );
    const current = (await list()).getByRole("link", { current: "page" });
    expect(current.textContent).toContain("A title that the harness wrote");
    await waitFor(
      () => expect(bar().textContent).toContain("Enter to send"),
      settled,
    );

    // A title that a person wrote stays.
    await user.click(screen.getByTitle("Rename the session"));
    await user.keyboard("Mine{Enter}");
    await waitFor(() => expect(heading()).toBe("Mine"));
    mock.scenario = "retitle";
    await user.type(box(), "And now?{Enter}");
    await waitFor(
      () => expect(document.querySelectorAll(".turn .done-l").length).toBe(2),
      settled,
    );
    expect(heading()).toBe("Mine");
    await leave();

    // So does one that the session came with.
    const session = await talk("Named elsewhere");
    const again = open(session.path, "alice");
    await screen.findByRole("heading", { name: "Named elsewhere" });
    mock.scenario = "retitle";
    await again.type(box(), "And this one?{Enter}");
    await waitFor(
      () => expect(document.querySelectorAll(".turn .done-l").length).toBe(1),
      settled,
    );
    expect(heading()).toBe("Named elsewhere");
  } finally {
    mock.speed = 0;
  }
}, 20000);

it("keeps the head of the conversation as its session is", async () => {
  const user = open(BACKEND, "alice");
  const sessions = await list();
  const link = sessions.getByRole("link", { name: /Explain the bundle rule/ });
  const id = link.getAttribute("href")!.split("/").pop()!;
  await user.click(link);
  await screen.findByRole("heading", {
    name: "Explain the bundle rule in the cart",
  });
  const mock = await backend();
  mock.request("PATCH", "/v1/sessions/" + id, {
    token: "alice",
    body: { title: "Renamed elsewhere" },
  });
  expect(
    await screen.findByRole("heading", { name: "Renamed elsewhere" }),
  ).toBeTruthy();
});

it("reads the sessions once the stream of the project is open, and not before", async () => {
  const session = await talk("Read late");
  const carrier = await transport();
  const stream = carrier.stream.bind(carrier);
  // The project's stream opens when the test says so.
  let opened: (() => void) | undefined;
  vi.spyOn(carrier, "stream").mockImplementation((path, options, handlers) =>
    path.startsWith("/v1/projects/")
      ? stream(path, options, {
          ...handlers,
          onOpen: () => {
            opened = handlers.onOpen;
          },
        })
      : stream(path, options, handlers),
  );
  const get = vi.spyOn(api, "get");
  open(session.path, "alice");
  await waitFor(() => expect(opened).toBeTruthy());
  await new Promise((resolve) => setTimeout(resolve, 60));
  const read = () =>
    get.mock.calls
      .map(([path]) => path)
      .filter(
        (path) =>
          path === "/v1/sessions/" + session.path.split("/").pop() ||
          path.startsWith("/v1/agents/"),
      );
  expect(read()).toEqual([]);
  act(() => opened!());
  expect(
    await screen.findByRole("heading", { name: "Read late" }),
  ).toBeTruthy();
  await list();
  expect(read().length).toBe(2);
});

it("shows a session as the stream told it while it was read", async () => {
  const session = await talk("Before the read");
  const path = "/v1/sessions/" + session.path.split("/").pop();
  const get = api.get;
  vi.spyOn(api, "get").mockImplementation(async (asked: string) => {
    const body = await get(asked);
    if (asked === path) {
      // The stream reports the change before the response arrives, which
      // holds the session as it was.
      session.request("PATCH", path, { title: "Renamed during the read" });
      await new Promise((resolve) => setTimeout(resolve, 120));
    }
    return body;
  });
  open(session.path, "alice");
  expect(
    await screen.findByRole("heading", { name: "Renamed during the read" }),
  ).toBeTruthy();
});

it("says why the newest turn of a session failed, in the list and in the conversation", async () => {
  const user = open(BACKEND, "alice");
  const failed = (await list()).getByRole("link", {
    name: /Bump the payment SDK/,
  });
  expect(failed.querySelector(".err")!.textContent).toContain(
    "the model endpoint answered 401",
  );
  await user.click(failed);
  const block = await waitFor(() => {
    const found = document.querySelector(".turn .fail");
    expect(found).toBeTruthy();
    return found!;
  });
  expect(block.textContent).toContain("the model endpoint answered 401");
  expect(document.querySelector(".conv-h .chip")!.textContent).toBe("Failed");
});

it("does not open a session that is not of the agent, or that is not there", async () => {
  open(BACKEND, "alice");
  const first = (await list()).getAllByRole("link")[0];
  const id = first.getAttribute("href")!.split("/").pop()!;
  await leave();

  open(`/p/storefront/agents/reviewer/s/${id}`, "alice");
  expect(
    await screen.findByRole("heading", { name: "No such session" }),
  ).toBeTruthy();
  expect(
    screen
      .getByRole("link", { name: "Start a new session" })
      .getAttribute("href"),
  ).toBe("/p/storefront/agents/reviewer");
  await leave();

  open(`${BACKEND}/s/019b0000-0000-7000-8000-000000000000`, "alice");
  expect(
    await screen.findByRole("heading", { name: "No such session" }),
  ).toBeTruthy();
  await leave();

  // Nor does the web UI find an agent that the project does not have.
  open("/p/storefront/agents/nobody", "alice");
  expect(
    await screen.findByRole("heading", { name: "Not found" }),
  ).toBeTruthy();
});

it("lists a session that is created elsewhere, and how it changes", async () => {
  const user = open(BACKEND, "alice");
  const sessions = await list();
  const mock = await backend();
  const request = (method: string, path: string, body: unknown = null) =>
    mock.request(method, path, { token: "alice", body }).body;
  const first = sessions.getAllByRole("link")[0];
  const known = request(
    "GET",
    "/v1/sessions/" + first.getAttribute("href")!.split("/").pop(),
  ) as { agent_id: string };
  const made = request("POST", `/v1/agents/${known.agent_id}/sessions`, {
    title: "Made elsewhere",
  }) as { id: string };
  expect(await sessions.findByText("Made elsewhere")).toBeTruthy();
  expect(sessions.getAllByRole("link")[0].textContent).toContain(
    "Made elsewhereToday",
  );
  expect(sessions.getAllByRole("link")[0].textContent).toContain(
    "No messages yet",
  );
  request("PATCH", "/v1/sessions/" + made.id, { title: "Renamed elsewhere" });
  const renamed = await sessions.findByText("Renamed elsewhere");
  expect(sessions.queryByText("Made elsewhere")).toBeNull();

  // A session without a turn opens, and says so.
  await user.click(renamed);
  await screen.findByRole("heading", { name: "Renamed elsewhere" });
  expect(document.querySelector(".conv-h .chip")!.textContent).toBe(
    "No messages yet",
  );
  expect(
    await within(document.querySelector<HTMLElement>(".thread")!).findByText(
      "No messages yet",
    ),
  ).toBeTruthy();
  expect(document.querySelectorAll(".turn").length).toBe(0);
  expect(screen.queryByRole("button", { name: /Earlier turns/ })).toBeNull();
});

it("lets a caller who manages the agents change the agent from its workspace", async () => {
  const user = open(BACKEND, "alice");
  await list();
  await user.click(screen.getByRole("button", { name: "More" }));
  expect(screen.getByRole("menuitem", { name: "Edit agent" })).toBeTruthy();
  expect(screen.getByRole("menuitem", { name: "Delete agent…" })).toBeTruthy();
});

// sessionAt returns the path of the agent's session with the title, as the
// user finds it.
async function sessionAt(user: string, agent: string, title: string) {
  const mock = await backend();
  const request = (path: string) =>
    mock.request("GET", path, { token: user, body: null }).body;
  const [, , project, , slug] = agent.split("/");
  const { projects } = request("/v1/projects") as {
    projects: { id: string; slug: string }[];
  };
  const { id } = projects.find((each) => each.slug === project)!;
  const { agents } = request(`/v1/projects/${id}/agents`) as {
    agents: { id: string; slug: string }[];
  };
  const of = agents.find((each) => each.slug === slug)!;
  const { sessions } = request(`/v1/agents/${of.id}/sessions?limit=100`) as {
    sessions: { id: string; title: string }[];
  };
  return `${agent}/s/${sessions.find((each) => each.title === title)!.id}`;
}

it("answers a form that an agent waits on, and follows the agent as it goes on", async () => {
  const user = open(
    await sessionAt(
      "alice",
      "/p/storefront/agents/release-helper",
      "Get 4.2 ready to ship",
    ),
    "alice",
  );
  const form = await waitFor(() => {
    const asked = document.querySelector<HTMLElement>(".a2-ask");
    expect(asked).toBeTruthy();
    return asked!;
  });
  expect(
    document.querySelector(".turn:last-child .turn-h .chip")!.textContent,
  ).toBe("Needs input");
  const go = within(form).getByRole<HTMLButtonElement>("button", {
    name: "Schedule the rollout",
  });
  // The form needs a note for the changelog before it can be sent.
  expect(go.disabled).toBe(true);
  await user.type(
    within(form).getByRole("textbox", { name: "Note for the changelog" }),
    "Retries and rounding.",
  );
  await user.click(go);
  // The agent goes on, and asks before it runs what it was told to.
  const asking = await screen.findByRole("group", {
    name: "Request for approval",
  });
  await user.click(
    within(asking).getByRole("button", { name: "Yes, proceed" }),
  );
  await waitFor(() =>
    expect(document.querySelector(".turn:last-child .done-l")).toBeTruthy(),
  );
  // The answer stays with the form, in the turn that waited for it.
  const trail = document.querySelector(".turn:last-child .a2-trail")!;
  expect(trail.querySelector("summary")!.textContent).toBe("1 answer");
  expect(trail.querySelector(".a2-reply")!.textContent).toBe(
    "Roll out 4.2 to canary at 10% · Alice Kim",
  );
  expect(document.querySelectorAll(".turn")).toHaveLength(3);
  expect(go.disabled).toBe(true);
  expect(screen.getByText("Healthy")).toBeTruthy();
});

it("talks a draft over with its agent in the draft, in one turn, until it is sent", async () => {
  const mock = await backend();
  const user = open(
    await sessionAt(
      "carol",
      "/p/data-platform/agents/sql-analyst",
      "Weekly churn by plan",
    ),
    "carol",
  );
  // A button on a dashboard that its agent never waited on sends the next
  // message, in whose turn the agent drafts the email and waits on it. Its
  // harness asks before it runs a command.
  const dashboard = await waitFor(() => {
    const found = document.querySelector<HTMLElement>(
      '[data-surface="churn_q3"]',
    );
    expect(found).toBeTruthy();
    return found!;
  });
  mock.mock.scenario = "approval";
  await user.click(
    within(dashboard).getAllByRole("button", { name: "Win back" })[0],
  );
  const waiting = () =>
    document.querySelector<HTMLElement>(".turn:last-child .a2-ask");
  await waitFor(() => expect(waiting()).toBeTruthy());
  const turns = document.querySelectorAll(".turn").length;
  // A button on the draft answers it, and the agent changes the draft.
  await user.click(
    within(waiting()!).getByRole("button", { name: "Make it shorter" }),
  );
  await waitFor(() =>
    expect(waiting()?.textContent).toContain("20 minutes on Tuesday?"),
  );
  // So does text written in the draft. Meanwhile the message box waits, as
  // it does while the agent works.
  const box = screen.getByRole<HTMLTextAreaElement>("textbox", {
    name: "Message",
  });
  await user.type(box, "And the other accounts?{Enter}");
  const reply = within(waiting()!).getByRole("textbox", { name: "Answer" });
  expect(reply.getAttribute("placeholder")).toBe("Reply to SQL analyst…");
  await user.type(reply, "mention the Tuesday call{Enter}");
  await waitFor(() =>
    expect(waiting()?.textContent).toContain("P.S. Mention the Tuesday call"),
  );
  expect(box.value).toBe("And the other accounts?");
  await user.click(
    within(waiting()!).getByRole("button", {
      name: "Send it from my address",
    }),
  );
  // What the agent then asks shows with the draft.
  const asking = await screen.findByRole("group", {
    name: "Request for approval",
  });
  expect(asking.closest(".a2-form")).toBeTruthy();
  await user.click(within(asking).getByRole("button", { name: "Allow once" }));
  await waitFor(() =>
    expect(document.querySelector(".turn:last-child .done-l")).toBeTruthy(),
  );
  const last = document.querySelector<HTMLElement>(".turn:last-child")!;
  expect(document.querySelectorAll(".turn")).toHaveLength(turns);
  // The answers are folded inside the draft, and started no other turn.
  expect(last.querySelector(".a2-trail summary")!.textContent).toBe(
    "3 answers",
  );
  expect(
    [...last.querySelectorAll(".a2-trail .a2-reply")].map(
      (each) => each.textContent,
    ),
  ).toEqual([
    "Make the email shorter · Carol Park",
    "mention the Tuesday call · Carol Park",
    "Send the win-back email to Acme Corp · Carol Park",
  ]);
  expect(last.querySelectorAll(".a2-reply")).toHaveLength(3);
  expect(
    last.querySelector('[data-surface^="win_back"]')!.textContent,
  ).toContain("Sent to Acme Corp");
});
