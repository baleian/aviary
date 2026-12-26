import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  afterEach,
  beforeEach,
  expect,
  onTestFinished,
  test,
  vi,
} from "vitest";
import {
  add,
  begin,
  beside,
  print,
  told,
} from "../../../example/background.ts";
import { happened } from "../../../example/events.ts";
import { exampleFetch } from "../../../example/fetch.ts";
import { sessions, turns } from "../../../example/sessions.ts";
import type { Fetch } from "../../../platform/platform.ts";
import { open, sidebar } from "../../../testing.tsx";
import { screens } from "./__mocks__/screen.ts";

// No terminal draws in a test: its screen is one that a test reads.
vi.mock("./screen.ts");

// Nothing is laid out here: all counts as in view.
beforeEach(() => vi.stubGlobal("IntersectionObserver", undefined));
afterEach(() => void (screens.length = 0));

const titled = (title: string) =>
  sessions.find((session) => session.title === title)!;
const probes = () => titled("Add a /healthz probe to the worker");
const chat = (session: { id: string }, space = "platform") =>
  `/s/${space}/chat/${session.id}`;
const keptAs = (title: string) =>
  beside.get(probes().id)!.kept.find(({ work }) => work.title === title)!;

const server = "npm run dev -- --host 0.0.0.0 --port 5173";
const watcher = "gotestsum --watch --format testname ./services/worker/...";
// What the agent told that they are for, as it ran them.
const serves = "Start the dev server of the admin";
const watches = "Watch the tests of the worker";
// The row of a command, whatever it is called.
const runs = (command: string) => (title: string) => title.endsWith(command);
const search = "Check search for a readiness probe";
const shipping = "Review the probe of shipping against the runbook";

// Opens the panel beside the conversation of the session.
async function panel(path: string, send?: Fetch) {
  const user = userEvent.setup();
  const app = open(path, { send });
  await user.click(await screen.findByRole("button", { name: /^Background/ }));
  const region = await screen.findByRole("region", { name: "Background" });
  return { user, app, region: within(region) };
}

// The names of the works of a part of the list, in order.
const listed = (part: string) =>
  within(screen.getByRole("region", { name: part }))
    .getAllByRole("button")
    .filter((button) => button.dataset.work)
    .map((button) => button.title.split("\n")[0]);

test("lists what goes on in a session and what has ended, and shows what each did", async () => {
  const user = userEvent.setup();
  open(chat(probes()));
  await user.click(await screen.findByRole("button", { name: "Background 4" }));
  const region = within(
    await screen.findByRole("region", { name: "Background" }),
  );
  // What has ended is folded, and says how many there are.
  const ended = await region.findByRole("button", { name: "Ended 22" });
  expect(listed("Running")).toEqual([serves, watches, search, shipping]);
  expect(listed("Ended")).toEqual([]);
  await user.click(ended);
  // What ended last is first.
  expect(listed("Ended").slice(0, 2)).toEqual([
    "Check payments for a readiness probe",
    "Check orders for a readiness probe",
  ]);
  expect(listed("Ended")).toHaveLength(22);
  await user.click(ended);
  expect(listed("Ended")).toEqual([]);

  // A subagent has what it was told, and what it did with that.
  await user.click(region.getByTitle(new RegExp(`^${search}`)));
  let detail = within(await region.findByRole("region", { name: search }));
  expect(await detail.findByText(/^Find how services\/search/)).toBeTruthy();
  expect(detail.getByText("services/search/warmup.go")).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() =>
    expect(document.activeElement).toBe(
      region.getByTitle(new RegExp(`^${search}`)),
    ),
  );

  // A command has what it printed, which can be searched.
  await user.type(
    region.getByRole("textbox", { name: "Find background work" }),
    "dev server",
  );
  expect(screen.queryByRole("region", { name: "Ended" })).toBeNull();
  await user.click(region.getByTitle(runs(server)));
  detail = within(await region.findByRole("region", { name: serves }));
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("VITE"));
  expect(detail.getByText("/workspace/shop")).toBeTruthy();
  await user.click(detail.getByRole("button", { name: "Find in output" }));
  await user.type(
    detail.getByRole("textbox", { name: "Find in output" }),
    "vite{Enter}",
  );
  expect(await detail.findByText("2 / 2")).toBeTruthy();
  // The search closes first, and then the command.
  await user.keyboard("{Escape}");
  expect(detail.queryByRole("textbox")).toBeNull();
  await user.keyboard("{Escape}");
  expect(await region.findByTitle(runs(server))).toBeTruthy();

  // What is looked for is looked for in what has ended too.
  const find = region.getByRole("textbox", { name: "Find background work" });
  await user.clear(find);
  await user.type(find, "check payments");
  expect(listed("Ended")).toEqual(["Check payments for a readiness probe"]);
  expect(region.getByRole("button", { name: "Ended 1" })).toBeTruthy();
});

test("stops one command, and what else goes on stays under the pointer as it was", async () => {
  const sent: string[] = [];
  const { user, region } = await panel(chat(probes()), (input, init) => {
    const { pathname } = new URL(String(input));
    if (pathname.endsWith("/cancel")) sent.push(pathname);
    return exampleFetch(input, init);
  });
  const running = await region.findByRole("region", { name: "Running" });
  await user.pointer({ target: running });
  await user.click(region.getByRole("button", { name: `Stop ${watches}` }));
  expect(await within(running).findByText("Ended after stop")).toBeTruthy();
  expect(sent).toEqual([
    `/v1/sessions/${probes().id}/work/${keptAs(watcher).work.id}/cancel`,
  ]);
  expect(listed("Running")).toEqual([serves, watches, search, shipping]);
  expect(region.queryByRole("button", { name: `Stop ${watches}` })).toBeNull();
  expect(
    await screen.findByRole("button", { name: "Background 3" }),
  ).toBeTruthy();

  fireEvent.pointerLeave(running);
  expect(listed("Running")).toEqual([serves, search, shipping]);
  await user.click(region.getByRole("button", { name: /^Ended/ }));
  expect(listed("Ended")[0]).toBe(watches);
  expect(keptAs(server).work.state).toBe("running");
});

test("tells an answer that did not come in time from one that was refused, and asks again", async () => {
  let refuse = true;
  const { user, region } = await panel(chat(probes()), (input, init) => {
    if (!String(input).endsWith("/cancel") || !refuse)
      return exampleFetch(input, init);
    refuse = false;
    return Promise.resolve(
      Response.json(
        { code: "busy", message: "try again later" },
        { status: 503 },
      ),
    );
  });
  const stop = { name: `Stop ${watches}` };
  const row = within(
    (await region.findByTitle(runs(watcher))).closest<HTMLElement>("div")!,
  );
  await user.click(row.getByRole("button", stop));
  expect((await row.findByRole("alert")).textContent).toBe(
    "Not stopped: try again later",
  );

  // The harness took a request and did not end the command in its time.
  const kept = keptAs(watcher);
  kept.work.cancel = {
    at: new Date(Date.now() - 60_000).toISOString(),
    confirm_by: new Date(Date.now() - 30_000).toISOString(),
  };
  act(() => told(probes(), kept));
  expect(await row.findByText("Stop not confirmed")).toBeTruthy();
  // The keyboard goes on from the work as what stops it goes.
  row.getByRole("button", stop).focus();
  await user.keyboard("{Enter}");
  expect(await row.findByText("Ended after stop")).toBeTruthy();
  expect(row.queryByRole("alert")).toBeNull();
  expect(document.activeElement).toBe(region.getByTitle(runs(watcher)));
});

test("says where the output of a command was cut off", async () => {
  const { user, region } = await panel(chat(probes()));
  await user.click(await region.findByTitle(runs(server)));
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("VITE"));
  const note = "Later output was not kept";
  expect(region.queryByText(note)).toBeNull();
  // The command goes on, and so does what it printed before.
  const kept = keptAs(server);
  kept.work.output_truncated = true;
  act(() => told(probes(), kept));
  expect(await region.findByText(note)).toBeTruthy();
  expect(screens.at(-1)!.output()).toContain("VITE");
  expect(region.getByRole("button", { name: /^Stop/ })).toBeTruthy();
});

test("does not say that a command printed nothing when its output was not kept", async () => {
  const kept = begin(probes().id, {
    kind: "terminal",
    title: "make watch",
    started_at: new Date().toISOString(),
  });
  add(kept, "terminal.update", { terminalId: "watch", command: "make watch" });
  const { user, region } = await panel(chat(probes()));
  await user.click(await region.findByTitle("make watch"));
  expect(await region.findByText("No output yet")).toBeTruthy();
  kept.work.output_truncated = true;
  act(() => told(probes(), kept));
  expect(await region.findByText("Later output was not kept")).toBeTruthy();
  expect(region.queryByText(/^No output/)).toBeNull();
});

test("says what its harness cannot stop, and has nothing to stop for those who may not", async () => {
  const { user, region } = await panel(chat(probes()));
  await user.click(await region.findByTitle(shipping));
  const note = "The agent’s harness cannot stop this separately.";
  expect(await region.findByText(note)).toBeTruthy();
  expect(region.queryByRole("button", { name: /^Stop/ })).toBeNull();
});

test("shows someone else's background work without what stops it", async () => {
  probes().owner = { issuer: "idp", subject: "jiwoo", name: "Jiwoo Han" };
  const { user, region } = await panel(chat(probes()));
  await user.click(await region.findByTitle(runs(server)));
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("VITE"));
  expect(region.queryByRole("button", { name: /^Stop/ })).toBeNull();
  await user.keyboard("{Escape}");
  await user.click(region.getByTitle(shipping));
  expect(region.queryByText(/harness cannot stop/)).toBeNull();
});

test("reads on from what it has while a work shows, and nothing while none does", async () => {
  const asked: string[] = [];
  const { user, region } = await panel(chat(probes()), (input, init) => {
    const { pathname, search: query } = new URL(String(input));
    if (/\/work\/[^/]+\/events/.test(pathname)) asked.push(query);
    return exampleFetch(input, init);
  });
  await user.click(await region.findByTitle(runs(server)));
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("VITE"));
  const kept = keptAs(server);
  const read = kept.events.length;
  asked.length = 0;
  print(kept, "page reloaded");
  act(() => happened(probes().id, "output", {}));
  await waitFor(() =>
    expect(screens.at(-1)!.output()).toContain("page reloaded"),
  );
  expect(asked).toEqual([`?after=${read}`]);
  expect(screens).toHaveLength(1);

  await user.click(region.getByRole("button", { name: "Close" }));
  asked.length = 0;
  print(kept, "page reloaded again");
  act(() => happened(probes().id, "output", {}));
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)));
  expect(asked).toEqual([]);
  // It has what came meanwhile once it opens again.
  await user.click(screen.getByRole("button", { name: /^Background/ }));
  const again = within(
    await screen.findByRole("region", { name: "Background" }),
  );
  await user.click(await again.findByTitle(runs(server)));
  await waitFor(() =>
    expect(screens.at(-1)!.output()).toContain("page reloaded again"),
  );
});

// Refuses the first request of each kind, and passes on the others.
function refusingFirst(...kinds: RegExp[]): Fetch {
  const left = new Set(kinds);
  return (input, init) => {
    const kind = [...left].find((one) => one.test(String(input)));
    if (!kind) return exampleFetch(input, init);
    left.delete(kind);
    return Promise.resolve(
      Response.json({ code: "busy", message: "busy" }, { status: 503 }),
    );
  };
}

test("reads what a command printed before, once it is asked for", async () => {
  const kept = keptAs(server);
  for (let at = 0; at < 500; at++) print(kept, `line ${at}`);
  const { user, region } = await panel(
    chat(probes()),
    refusingFirst(/\/work\/[^/]+\/events$/, /\/events\?before=/),
  );
  await user.click(await region.findByTitle(runs(server)));
  const failed = "Could not load what it did";
  expect((await region.findByRole("alert")).textContent).toContain(failed);
  await user.click(region.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("line 499"));
  expect(screens.at(-1)!.output()).not.toContain("VITE");

  await user.click(region.getByRole("button", { name: "Earlier output" }));
  await user.click(
    await region.findByRole("button", {
      name: "Could not load earlier output · Retry",
    }),
  );
  await waitFor(() => expect(screens.at(-1)!.output()).toContain("VITE"));
  const output = screens.at(-1)!.output();
  expect(output.indexOf("VITE")).toBeLessThan(output.indexOf("line 0"));
  expect(output.match(/line 499\b/g)).toHaveLength(1);
  expect(region.queryByRole("button", { name: /earlier output/i })).toBeNull();
});

test("reads what a subagent did before, and what the list left out of a call", async () => {
  const kept = keptAs(search);
  const result = `matched ${"x".repeat(9_000)} to the end`;
  add(kept, "tool.call", {
    id: "big",
    kind: "search",
    title: "grep -rn ready",
  });
  add(kept, "tool.update", {
    id: "big",
    status: "completed",
    content: [{ type: "text", text: result }],
  });
  for (let at = 0; at < 498; at++) {
    add(kept, "message.delta", { text: `${at} `, message_id: "said" });
  }
  const { user, region } = await panel(
    chat(probes()),
    refusingFirst(/\/bodies\//),
  );
  await user.click(await region.findByTitle(new RegExp(`^${search}`)));
  const detail = within(await region.findByRole("region", { name: search }));
  expect(await detail.findByText(/^0 1 2 .* 497$/)).toBeTruthy();
  expect(detail.queryByText(/^Find how services\/search/)).toBeNull();
  await user.click(detail.getByRole("button", { name: "Earlier steps" }));
  expect(await detail.findByText(/^Find how services\/search/)).toBeTruthy();
  expect(detail.getByText(/^0 1 2 .* 497$/)).toBeTruthy();
  expect(detail.queryByRole("button", { name: "Earlier steps" })).toBeNull();

  expect(detail.queryByText(result)).toBeNull();
  const whole = { name: /^Show full result/ };
  await user.click(detail.getByRole("button", whole));
  expect(await detail.findByRole("alert")).toBeTruthy();
  await user.click(detail.getByRole("button", whole));
  expect(await detail.findByText(result)).toBeTruthy();
  expect(detail.queryByRole("button", whole)).toBeNull();
});

test("tells in the lists that work goes on, and that it ends with its session", async () => {
  const { user } = await panel(chat(probes()));
  expect(sidebar().getByRole("img", { name: "In background" })).toBeTruthy();
  const session = screen.getByRole("region", { name: probes().title! });
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  await user.click(
    await screen.findByRole("menuitem", { name: "End session" }),
  );
  const asked = await screen.findByRole("alertdialog");
  expect(asked.textContent).toContain("stops the 4 tasks in the background");
  await user.click(within(asked).getByRole("button", { name: "End session" }));
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: /^Background \d/ })).toBeNull(),
  );
});

test("goes to the turn that started a work, though it has not been read yet", async () => {
  const all = turns.get(probes().id)!;
  const newest = all.at(-1)!;
  for (let seq = newest.seq + 1; seq <= newest.seq + 25; seq++) {
    all.push({ ...newest, id: `turn-${seq}`, seq, follow_ups: undefined });
  }
  const { user, region } = await panel(chat(probes()));
  await user.click(await region.findByTitle(runs(server)));
  const article = () =>
    document.querySelector<HTMLElement>(`[data-turn="${all[0]!.id}"]`);
  expect(article()).toBeNull();
  await user.click(await region.findByRole("button", { name: "Turn #1" }));
  await waitFor(() => expect(document.activeElement).toBe(article()));
  expect(article()).toBeTruthy();
  // It is marked until the person goes on, and a press in it marks nothing.
  await user.click(screen.getByRole("textbox", { name: /^Message / }));
  await user.click(article()!.querySelector("p")!);
  expect(document.activeElement).not.toBe(article());
});

test("reads a turn that is far before the others alone, and leaves it for the latest", async () => {
  const session = probes();
  const all = turns.get(session.id)!;
  const newest = all.at(-1)!;
  const [said] = newest.follow_ups!;
  all[0]!.follow_ups = [{ ...said!, id: "first", turn_id: all[0]!.id }];
  for (let seq = newest.seq + 1; seq <= 130; seq++) {
    all.push({ ...newest, id: `turn-${seq}`, seq, follow_ups: undefined });
  }
  const reads: string[] = [];
  let refuse = true;
  const { user, region } = await panel(chat(session), async (input, init) => {
    const { pathname, search } = new URL(String(input));
    if (pathname.endsWith("/turns")) reads.push(search);
    return refuse && search.startsWith("?turn=")
      ? Response.json({ code: "busy", message: "busy" }, { status: 503 })
      : exampleFetch(input, init);
  });
  await user.click(await region.findByTitle(runs(server)));
  await user.click(await region.findByRole("button", { name: "Turn #1" }));
  const failed = await screen.findByRole("alert");
  expect(failed.textContent).toContain("Could not load turn #1");
  refuse = false;
  await user.click(within(failed).getByRole("button", { name: "Retry" }));

  const article = () =>
    document.querySelector<HTMLElement>(`[data-turn="${all[0]!.id}"]`);
  await waitFor(() => expect(document.activeElement).toBe(article()));
  expect(article()).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  // It is shown with what followed it, and none of those between are read.
  expect(
    within(article()!).getByRole("article", { name: "Answer, continued" }),
  ).toBeTruthy();
  expect(reads.filter((search) => search.includes("before="))).toEqual([]);
  expect(document.querySelectorAll("[data-turn]")).toHaveLength(21);

  // It is read again as the person returns to the window. It stays, and
  // nothing is said, if that fails.
  const before = reads.length;
  refuse = true;
  act(() => void window.dispatchEvent(new Event("visibilitychange")));
  await waitFor(() =>
    expect(reads.slice(before).some((one) => one.startsWith("?turn="))).toBe(
      true,
    ),
  );
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
  expect(article()).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();

  // Nothing is laid out here: the thread is as tall as this, and the person
  // goes up from its end to its top.
  const thread = article()!.parentElement!.parentElement!;
  Object.defineProperty(thread, "scrollHeight", { value: 1000 });
  fireEvent.scroll(thread, { target: { scrollTop: 1000 } });
  fireEvent.scroll(thread, { target: { scrollTop: 0 } });
  await user.click(screen.getByRole("button", { name: "Back to latest" }));
  await waitFor(() => expect(article()).toBeNull());
});

test("reads what ended a page at a time, and says so where the harness tells of none", async () => {
  const session = titled("Fizz buzz in Go");
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  for (let at = 0; at < 60; at++) {
    const minute = new Date(Date.UTC(2026, 11, 1, 9, at)).toISOString();
    begin(session.id, {
      kind: "terminal",
      title: `make part-${at}`,
      started_at: minute,
      ended_at: minute,
    });
  }
  const pages: string[] = [];
  const { user, region } = await panel(
    chat(session, "default"),
    (input, init) => {
      const { pathname, search } = new URL(String(input));
      if (pathname.endsWith("/work") && search) pages.push(search);
      return exampleFetch(input, init);
    },
  );
  // While they are folded their count is known, and no more of them is read.
  const ended = await region.findByRole("button", { name: "Ended 60" });
  expect(region.queryByRole("button", { name: "Show older" })).toBeNull();
  expect(pages.filter((search) => search.includes("before"))).toEqual([]);
  await user.click(ended);
  await waitFor(() => expect(listed("Ended")).toHaveLength(50));
  await user.click(region.getByRole("button", { name: "Show older" }));
  await waitFor(() => expect(listed("Ended")).toHaveLength(60));
  expect(listed("Ended").at(-1)).toBe("make part-0");
  expect(region.queryByRole("button", { name: "Show older" })).toBeNull();

  beside.set(session.id, { kept: [], approvals: [], tracked: false });
  await user.click(sidebar().getByRole("link", { name: /점심 메뉴/ }));
  expect(
    await screen.findByText(
      "The agent’s harness does not report its background work.",
    ),
  ).toBeTruthy();
});

test("answers what a subagent asks, in the panel", async () => {
  const session = titled("Sort this morning's tickets");
  const { user, region } = await panel(chat(session, "support"));
  await user.click(await region.findByTitle(/^Find what the login tickets/));
  await user.click(await region.findByRole("button", { name: "Allow once" }));
  expect(
    await region.findByText(/^The status page has an outage/),
  ).toBeTruthy();
  expect(await region.findByText("Ended")).toBeTruthy();
  // The agent says what came of it in the conversation, by itself.
  const followUp = await screen.findByRole("article", {
    name: "Answer, continued",
  });
  expect(
    await within(followUp).findByText(/All 15 login tickets/),
  ).toBeTruthy();
});

test("shows all of what a subagent asks before it takes an answer", async () => {
  const session = titled("Sort this morning's tickets");
  const [approval] = beside.get(session.id)!.approvals;
  const text = "the first line\n" + "x".repeat(9000) + "\nand the last";
  approval!.tool_call!.input = { ...approval!.tool_call!.input!, body: "the" };
  approval!.bodies = [
    { at: "/tool_call/input/body", body: "12", end: text.length },
  ];
  let fails = true;
  const { region, user } = await panel(
    chat(session, "support"),
    async (input, init) => {
      const { pathname } = new URL(String(input));
      if (!pathname.endsWith(`/approvals/${approval!.id}/bodies/12`))
        return exampleFetch(input, init);
      return fails
        ? Response.json({ code: "busy", message: "try later" }, { status: 503 })
        : new Response(text);
    },
  );
  await user.click(await region.findByTitle(/^Find what the login tickets/));
  expect((await region.findByRole("alert")).textContent).toBe("try later");
  expect(region.queryByRole("button", { name: "Allow once" })).toBeNull();
  fails = false;
  await user.click(region.getByRole("button", { name: "Retry" }));
  expect(await region.findByText(/and the last/)).toBeTruthy();
  await user.click(region.getByRole("button", { name: "Allow once" }));
  expect(
    await region.findByText(/^The status page has an outage/),
  ).toBeTruthy();
});

test("takes away what a subagent asks once it is stopped", async () => {
  const { user, region } = await panel(
    chat(titled("Sort this morning's tickets"), "support"),
  );
  expect(
    await screen.findByRole("group", { name: "Waits for an answer" }),
  ).toBeTruthy();
  await user.click(await region.findByRole("button", { name: /^Stop / }));
  await waitFor(() =>
    expect(
      screen.queryByRole("group", { name: "Waits for an answer" }),
    ).toBeNull(),
  );
  expect(await region.findByText("Stopped")).toBeTruthy();
});

test("tells over the composer what goes on beside the turns, and opens it", async () => {
  const user = userEvent.setup();
  open(chat(probes()));
  const strip = await screen.findByRole("button", {
    name: /^4 running in background/,
  });
  expect(strip.textContent).toContain(serves);
  await user.click(strip);
  expect(
    await screen.findByRole("region", { name: "Background" }),
  ).toBeTruthy();
  expect(await screen.findByRole("region", { name: "Running" })).toBeTruthy();
});

test("calls a command by what the agent ran it for, as soon as its call shows", async () => {
  const session = titled("Fizz buzz in Go");
  const turn = turns.get(session.id)!.at(-1)!;
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  const { user, region } = await panel(chat(session, "default"));
  // The agent runs it as it says something by itself, and tells what it is
  // for only after the command has begun.
  const response = begin(session.id, {
    kind: "response",
    turn_id: turn.id,
    turn_seq: turn.seq,
    started_at: new Date().toISOString(),
  });
  const wait = begin(session.id, {
    kind: "terminal",
    title: "sleep 45; echo waited",
    started_at: new Date().toISOString(),
    cancellable: true,
  });
  const call = { id: "wait", kind: "execute", title: "sleep 45; echo waited" };
  const content = [{ type: "terminal", terminal_id: wait.work.terminal_id }];
  add(response, "tool.update", { ...call, status: "pending", content });
  act(() => told(session, response));
  act(() => told(session, wait));
  const bar = () =>
    screen.getByRole("button", { name: /^Running in background/ }).textContent;
  await waitFor(() => expect(bar()).toContain("sleep 45; echo waited"));
  expect(listed("Running")).toEqual(["sleep 45; echo waited"]);

  const input = {
    command: "sleep 45; echo waited",
    description: "Wait 45 seconds for the renders",
  };
  add(response, "tool.update", { id: "wait", input });
  act(() => happened(session.id, "output", {}));
  await waitFor(() => expect(bar()).toContain(input.description));
  expect(bar()).not.toContain("sleep");
  expect(listed("Running")).toEqual([input.description]);
  // It is found by either, and has both once it opens.
  await user.click(region.getByTitle(runs(input.command)));
  const detail = within(
    await region.findByRole("region", { name: input.description }),
  );
  expect(detail.getByText(input.command)).toBeTruthy();
  expect(
    detail.getByRole("button", { name: `Stop ${input.description}` }),
  ).toBeTruthy();
});

test("still calls a command by that long after its session has ended", async () => {
  const session = probes();
  const of = beside.get(session.id)!;
  const now = new Date().toISOString();
  for (const { work } of of.kept) {
    if (!work.ended_at) Object.assign(work, { state: "ended", ended_at: now });
  }
  session.ended_at = now;
  vi.useFakeTimers({ shouldAdvanceTime: true });
  onTestFinished(() => void vi.useRealTimers());
  open(chat(session));
  await screen.findByText(/^Ended /);
  await act(() => vi.advanceTimersByTimeAsync(3_600_000));
  fireEvent.click(screen.getByRole("button", { name: /^Background/ }));
  fireEvent.click(await screen.findByRole("button", { name: /^Ended \d/ }));
  expect(listed("Ended")).toContain(serves);
});

test("opens the only work that goes on from over the composer, which is gone with it", async () => {
  const session = titled("Fizz buzz in Go");
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  const kept = begin(session.id, {
    kind: "terminal",
    title: "make watch",
    started_at: new Date().toISOString(),
  });
  const user = userEvent.setup();
  open(chat(session, "default"));
  const strip = () => screen.queryByRole("button", { name: /in background/ });
  await waitFor(() => expect(strip()?.textContent).toContain("make watch"));
  await user.click(strip()!);
  // What it did shows, and not the list of all that there is.
  expect(
    await screen.findByRole("region", { name: "make watch" }),
  ).toBeTruthy();

  kept.work.ended_at = new Date().toISOString();
  kept.work.state = "ended";
  act(() => told(session, kept));
  await waitFor(() => expect(strip()).toBeNull());
});
