import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeAll, expect, onTestFinished, test, vi } from "vitest";
import { decide, pacing, say } from "../../example/a2a.ts";
import { me } from "../../example/installation.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import type { Fetch } from "../../platform/platform.ts";
import { device, listWhose, open, sidebar } from "../../testing.tsx";
import styles from "./Conversation.module.css";

// The renderer of surfaces is read before a test waits for what it draws.
beforeAll(async () => {
  await import("../../a2ui/Surface.tsx");
}, 60_000);

// No PDF is read in a test: one has its pages, with nothing drawn on them.
vi.mock("./files/pdf.ts");

const jiwoo = {
  issuer: "https://idp.example.invalid",
  subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
  name: "Jiwoo Han",
};

const lunch = sessions.find((other) => other.title === "점심 메뉴 추천")!;
const fizz = sessions.find((other) => other.title === "Fizz buzz in Go")!;

const slow =
  (slowly: RegExp): Fetch =>
  async (input, init) => {
    if (slowly.test(new URL(String(input)).pathname)) {
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
    return exampleFetch(input, init);
  };

test("reads a session: what was said, with what was done folded", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(history.location.pathname).toMatch(
    /^\/s\/platform\/chat\/[0-9a-f-]+$/,
  );
  expect(within(session).getByText("backend-engineer")).toBeTruthy();
  const turns = within(session).getAllByRole("article");
  expect(turns).toHaveLength(3);

  // The first turn: the message, the work in a line, and the answer.
  const first = within(turns[0]!);
  expect(
    first.getByText("어젯밤 결제 웹훅이 일부 누락됐어. 원인을 찾아줘."),
  ).toBeTruthy();
  expect(first.getByText("Ran 4 commands, edited a file")).toBeTruthy();
  expect(first.getByRole("cell", { name: "connection reset" })).toBeTruthy();
  expect(first.getByText("webhooks/sender.go").tagName).toBe("CODE");
  // The tokens are those that were new to the model.
  expect(first.getByText("21s · 19.3k tokens").title).toBe(
    "18.4k in, 920 out, 402.4k read from cache",
  );
  const work = first
    .getByText("Ran 4 commands, edited a file")
    .closest("details")!;
  expect(work.open).toBe(false);
  expect(within(work).getByText("cat webhooks/sender.go")).toBeTruthy();
  // Each step in a line: what the tool does, and what it was called on. A
  // line opens to what the call showed.
  await user.click(first.getByText("Ran 4 commands, edited a file"));
  // What the agent thought is a line among them, which names how the
  // thought begins and opens to it: a line of it a block, the empty one
  // too.
  const thought = within(work).getByText("Thought").closest("details")!;
  expect(thought.open).toBe(false);
  expect(
    within(thought).getByText(
      "로그에서 실패한 요청을 시간대별로 모으고, 발송 코드가 실패를 어떻게 다루는지 본다.",
    ),
  ).toBeTruthy();
  expect(
    within(work).queryByText("수신 쪽 장애인지 우리 쪽 문제인지부터 가른다."),
  ).toBeNull();
  await user.click(within(thought).getByText("Thought"));
  expect(thought.open).toBe(true);
  const lines = within(thought).getByText(
    "수신 쪽 장애인지 우리 쪽 문제인지부터 가른다.",
  ).parentElement!;
  expect(
    [...lines.children].map((line) => [
      line.textContent,
      line.querySelector("br") !== null,
    ]),
  ).toEqual([
    [
      "로그에서 실패한 요청을 시간대별로 모으고, 발송 코드가 실패를 어떻게 다루는지 본다.",
      false,
    ],
    ["", true],
    ["수신 쪽 장애인지 우리 쪽 문제인지부터 가른다.", false],
  ]);
  expect(within(work).getAllByText("Ran")).toHaveLength(4);
  expect(within(work).getAllByRole("img", { name: "Done" })).toHaveLength(5);
  const counted = within(work)
    .getByText("grep -c ' 5[0-9][0-9] ' logs/webhook-1207.log")
    .closest("details")!;
  expect(counted.open).toBe(false);
  await user.click(within(counted).getByText("Ran"));
  expect(counted.open).toBe(true);
  expect(within(counted).getByText("37")).toBeTruthy();
  // A call that showed nothing does not open.
  expect(
    within(work).getByText("cat webhooks/sender.go").closest("details"),
  ).toBe(work);
  // A file that was read, by its path.
  const second = within(turns[1]!);
  expect(second.getByText("Read")).toBeTruthy();
  // Files that were changed, with how many lines were put in and taken
  // out, and under each line the change.
  const changed = second
    .getAllByText("Edited")
    .map((verb) => verb.closest("details")!);
  expect(
    changed.map((line) => line.querySelector("summary")!.textContent),
  ).toEqual([
    "Editedwebhooks/sender.go+9 −1",
    "Editedwebhooks/sender.go+1 −0",
    "Editedwebhooks/sender_test.go+7 −0",
    "Editedwebhooks/sender_test.go+4 −0",
  ]);
  await user.click(second.getAllByText("Edited")[0]!);
  expect(changed[0]!.open).toBe(true);
  const put = within(changed[0]!).getByText(
    /for attempt := 0; ; attempt\+\+ \{/,
  );
  expect(put.parentElement!.textContent).toMatch(/^15\+/);
  const taken = within(changed[0]!).getByText(/return s\.post\(ctx, event\)/);
  expect(taken.parentElement!.textContent).toMatch(/^15−/);

  // The turn that runs shows its plan, how far it is, what it does, and
  // that it waits.
  const last = within(turns[2]!);
  const plan = last.getByText("Plan").closest("details")!;
  expect(within(plan).getByText("1 of 3")).toBeTruthy();
  expect(plan.open).toBe(true);
  expect(
    within(plan)
      .getAllByRole("listitem")
      .map((entry) => [entry.textContent, entry.dataset.status]),
  ).toEqual([
    ["브랜치를 만들고 커밋", "completed"],
    ["원격에 푸시", "in_progress"],
    ["PR 열기", "pending"],
  ]);
  // What it did before it asked is there to see.
  const before = last.getByText("git checkout -b retry-backoff");
  expect(
    before.closest("details")!.parentElement!.closest("details")!.open,
  ).toBe(true);
  expect(last.getAllByText("git push origin retry-backoff")).toHaveLength(1);
  expect(last.queryByRole("img", { name: "Running" })).toBeNull();
  // What it waits for: the command that it means to run, and the answers.
  const asked = last.getByRole("group", { name: "Waits for an answer" });
  expect(within(asked).getByText("Run this command?")).toBeTruthy();
  expect(within(asked).getByText("git push origin retry-backoff")).toBeTruthy();
  expect(
    within(asked)
      .getAllByRole("button")
      .map((button) => button.textContent),
  ).toEqual(["Allow once", "Always allow", "Reject"]);
});

test("reads the earlier turns of a session a page at a time", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("link", { name: /incident reports/ }),
  );
  expect(
    await screen.findByText("Summarize incident 34 of last week."),
  ).toBeTruthy();
  expect(screen.getAllByRole("article")).toHaveLength(20);
  expect(screen.queryByText("Summarize incident 14 of last week.")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Earlier turns" }));
  expect(
    await screen.findByText("Summarize incident 1 of last week."),
  ).toBeTruthy();
  const turns = screen.getAllByRole("article");
  expect(turns).toHaveLength(34);
  // The oldest first.
  expect(turns[0]!.textContent).toContain("Summarize incident 1 of last week.");
  expect(screen.queryByRole("button", { name: "Earlier turns" })).toBeNull();
});

test("finds a request in earlier pages and moves focus to its turn", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("link", { name: /incident reports/ }),
  );
  await user.click(await screen.findByRole("button", { name: "Jump to turn" }));
  const list = within(
    await screen.findByRole("dialog", { name: "Jump to turn" }),
  );
  const search = list.getByRole("searchbox");
  await user.type(search, "INCIDENT 3 OF");
  expect(list.getByText("No matches in loaded turns")).toBeTruthy();
  await user.click(list.getByRole("button", { name: "Load earlier turns" }));
  expect(
    await list.findByText("Summarize incident 3 of last week."),
  ).toBeTruthy();
  await user.clear(search);
  await user.keyboard("{ArrowDown}{ArrowDown}");
  expect(document.activeElement?.textContent).toContain(
    "Summarize incident 33",
  );
  await user.keyboard("{ArrowUp}{ArrowUp}");
  expect(document.activeElement).toBe(search);
  await user.type(search, "#14{Enter}");
  await waitFor(() =>
    expect(document.activeElement).toBe(screen.getAllByRole("article")[13]),
  );
});

test("says how a turn that did not complete is", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /payment SDK/ }));
  expect(
    await screen.findByText("the model endpoint refused the request: 429"),
  ).toBeTruthy();
  expect(screen.getByText("Ran go get example.com/payments/v4")).toBeTruthy();
  // The step that failed says so, folded and open.
  expect(
    within(
      screen
        .getByText("Ran go get example.com/payments/v4")
        .closest("summary")!,
    ).getByText("Failed"),
  ).toBeTruthy();
  const failed = screen.getByText("go get example.com/payments/v4");
  expect(
    within(failed.closest("summary")!).getByRole("img", { name: "Failed" }),
  ).toBeTruthy();
  // The MCP server that the agent's harness cannot use.
  expect(
    screen.getByText("The harness cannot use the MCP server issue-tracker"),
  ).toBeTruthy();
  await user.click(screen.getByRole("link", { name: /flaky on CI/ }));
  expect(
    await within(screen.getByRole("main")).findByText("Queued"),
  ).toBeTruthy();
  // Who stopped a turn, if it was someone else.
  await user.click(screen.getByRole("link", { name: /legacy export/ }));
  expect(await screen.findByText("Stopped by Jiwoo Han")).toBeTruthy();
  // A turn that failed with others after it is not sent again from there.
  expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
});

test("turns the MCP servers of a session's next turns on and off, and gives it its agent's again", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  // How many are on, where the person writes: the agent's.
  const servers = within(session).getByRole("button", { name: "MCP servers" });
  expect(servers.textContent).toBe("3 servers");
  // The session's panel names them.
  const named = () =>
    within(
      within(screen.getByRole("region", { name: "Session" }))
        .getByText("MCP servers")
        .closest("details")!,
    )
      .getAllByRole("listitem")
      .map((server) => server.textContent);
  expect(named()).toEqual(["github", "postgres", "sentry"]);

  // The servers of the space: those that are on, and the others.
  await user.click(servers);
  const list = await screen.findByRole("dialog", { name: "MCP servers" });
  const on = await within(list).findByRole("region", { name: "On" });
  expect(within(on).getAllByRole("switch")).toHaveLength(3);
  expect(on.textContent).toContain("githubAgent");
  expect(
    within(within(list).getByRole("region", { name: "Off" })).getAllByRole(
      "switch",
    ).length,
  ).toBeGreaterThan(10);
  expect(within(list).getByText("From the next message")).toBeTruthy();
  // Each says how many tools it lists, and is found by a tool too.
  await waitFor(() => expect(on.textContent).toContain("githubAgent6 tools"));
  const find = within(list).getByPlaceholderText("Find a server or a tool");
  await user.type(find, "sentry_2");
  await waitFor(() =>
    expect(within(list).getAllByRole("switch")).toHaveLength(1),
  );
  expect(within(list).getByRole("switch", { name: "sentry" })).toBeTruthy();
  await user.clear(find);
  // One is found by its name, and turned on. It stays where it was in the
  // list while the list is open.
  await user.type(
    within(list).getByPlaceholderText("Find a server or a tool"),
    "sla",
  );
  expect(within(list).getAllByRole("switch")).toHaveLength(1);
  await user.click(within(list).getByRole("switch", { name: "slack" }));
  await waitFor(() => expect(servers.textContent).toBe("4 servers"));
  expect(within(list).getByRole("region", { name: "Off" })).toBeTruthy();
  expect(named()).toContain("slack");
  // One of the agent's is turned off.
  await user.clear(
    within(list).getByPlaceholderText("Find a server or a tool"),
  );
  await user.click(within(list).getByRole("switch", { name: "github" }));
  await waitFor(() => expect(named()).toEqual(["postgres", "sentry", "slack"]));
  // The agent's again, at once.
  await user.click(
    within(list).getByRole("button", { name: "Reset to the agent's" }),
  );
  await waitFor(() =>
    expect(named()).toEqual(["github", "postgres", "sentry"]),
  );
  expect(
    within(list).queryByRole("button", { name: "Reset to the agent's" }),
  ).toBeNull();
});

test("shows which MCP servers are on to those who may not change them", async () => {
  const user = userEvent.setup();
  // A space of which the person is a member.
  open(`/s/default/chat/${fizz.id}`);
  await screen.findByRole("region", { name: "Fizz buzz in Go" });
  await user.click(await sidebar().findByRole("link", { name: /점심 메뉴/ }));
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.click(
    within(session).getByRole("button", { name: "MCP servers" }),
  );
  const list = await screen.findByRole("dialog", { name: "MCP servers" });
  expect(list.textContent).toBe("searchThe editors of the space change these");
  expect(within(list).queryByRole("switch")).toBeNull();
});

test("says which turns the agent remembers no longer", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /로그 수집/ }));
  const session = await screen.findByRole("region", {
    name: "로그 수집 파이프라인 지연 원인 분석",
  });
  // Once, under the last of the turns that it forgot.
  const forgot = within(session).getByText(
    "The agent no longer remembers these 2 turns",
  );
  const turns = within(session).getAllByRole("article");
  expect(turns).toHaveLength(3);
  expect(turns[1]!.nextElementSibling).toBe(forgot);
  expect(
    within(turns[1]!).getByText("the sandbox of the session is gone"),
  ).toBeTruthy();
});

test("sends a message, and reads the answer as the agent gives it", async () => {
  const user = userEvent.setup();
  pacing.ms = 4;
  open(`/s/default/chat/${lunch.id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const before = within(session).getAllByRole("article").length;
  await user.type(
    within(session).getByRole("textbox", { name: "Message assistant" }),
    "저녁은 뭐 먹지?{Enter}",
  );
  // The message is there at once, and the field is empty for the next.
  expect(await within(session).findByText("저녁은 뭐 먹지?")).toBeTruthy();
  expect(within(session).getByRole<HTMLTextAreaElement>("textbox").value).toBe(
    "",
  );
  // While the turn runs it shows what the agent does, and can be stopped.
  expect(await within(session).findByText("echo ok")).toBeTruthy();
  expect(within(session).getByRole("button", { name: "Stop" })).toBeTruthy();
  // The answer, and then the turn as the server recorded it.
  expect(
    await within(session).findByText(
      "You said: “저녁은 뭐 먹지?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
  await waitFor(() =>
    expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull(),
  );
  expect(within(session).getAllByRole("article")).toHaveLength(before + 1);
  expect(
    within(session).getByText("1.3k tokens", { exact: false }),
  ).toBeTruthy();
  // How full the context of the session's harness is, as the harness told
  // when the turn ended.
  const context = await within(
    screen.getByRole("region", { name: "Session" }),
  ).findByText("Context");
  expect(context.parentElement!.textContent).toMatch(
    /^Context\d+(\.\d)?k \/ 200k\d+%/,
  );
});

test("stops a turn, and takes back a message that waits", async () => {
  const user = userEvent.setup();
  // Long enough to see the sandbox wake, and then until it is stopped.
  pacing.ms = 15;
  pacing.held = true;
  open(`/s/default/chat/${lunch.id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole("textbox");
  await user.type(field, "하나{Enter}");
  // The session's sandbox wakes for the turn, and then the turn runs.
  expect(await within(session).findByText("Waking the sandbox")).toBeTruthy();
  await within(session).findByRole("button", { name: "Stop" });
  // A message to a session whose turn runs waits for that turn, as the
  // conversation shows by itself.
  await user.type(field, "둘{Enter}");
  expect(await within(session).findByText("Queued")).toBeTruthy();
  await user.click(within(session).getByRole("button", { name: "Cancel" }));
  await user.click(within(session).getByRole("button", { name: "Stop" }));
  await within(session).findByText("Stopped before it began");
  await within(session).findByText("Stopped");
  expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull();
});

test("tells what a message waits for, with the way to the sessions at work", async () => {
  const user = userEvent.setup();
  const flaky = sessions.find((other) => /flaky on CI/.test(other.title))!;
  const [turn] = turns.get(flaky.id)!;
  let answer: object | undefined;
  const { history } = open(`/s/platform/chat/${flaky.id}`, {
    send: async (input, init) =>
      answer && new URL(String(input)).pathname.endsWith("/queue")
        ? Response.json(answer)
        : exampleFetch(input, init),
  });
  const session = await screen.findByRole("region", { name: flaky.title });
  // Not before it has waited for a while.
  expect(within(session).getByText("Queued")).toBeTruthy();
  const listed = await within(session).findByRole(
    "list",
    { name: "Your sessions at work" },
    { timeout: 3000 },
  );
  await within(listed).findByText("payments-engineer");
  const held = within(listed).getAllByRole("link");
  expect(
    within(session).getByText(
      `Queued until one of your ${held.length} sessions at work is done`,
    ),
  ).toBeTruthy();
  const states = held.map((link) => link.textContent);
  expect(states).toContain(
    "Count the rate limit for each API keypayments-engineerWorking",
  );
  expect(states).toContain(
    "Add a /healthz probe to the workerbackend-engineerIn background",
  );

  // It is asked for again while it waits, as once the person is back.
  const back = () =>
    act(() => void window.dispatchEvent(new Event("visibilitychange")));
  answer = { waits_for: "worker" };
  back();
  await within(session).findByText("Queued until a worker has room");
  expect(within(session).queryByRole("list", { name: /at work/ })).toBeNull();
  answer = { waits_for: "sender", limit: 10 };
  back();
  await within(session).findByText(
    "Queued behind other sessions of its sender",
  );
  answer = undefined;
  back();
  // One of another space opens there.
  await user.click(
    await within(session).findByRole("link", { name: /Count the rate limit/ }),
  );
  expect(history.location.pathname).toMatch(/^\/s\/payments\/chat\//);
  expect(turn!.state).toBe("queued");
});

test("leaves the person in the field when they send and stop", async () => {
  const user = userEvent.setup();
  pacing.ms = 15;
  open(`/s/default/chat/${lunch.id}`);
  const session = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  const field = session.getByRole("textbox");
  await user.type(field, "하나");
  await user.click(session.getByRole("button", { name: "Send" }));
  expect(document.activeElement).toBe(field);
  await user.click(await session.findByRole("button", { name: "Stop" }));
  await session.findByText("Stopped");
  expect(document.activeElement).toBe(field);

  // From a key on them too, though they go.
  await user.type(field, "둘");
  session.getByRole("button", { name: "Send" }).focus();
  await user.keyboard("{Enter}");
  expect(document.activeElement).toBe(field);
  (await session.findByRole("button", { name: "Stop" })).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => expect(session.getAllByText("Stopped")).toHaveLength(2));
  expect(document.activeElement).toBe(field);
});

test("says why a turn did not stop, for as long as the turn goes on", async () => {
  const user = userEvent.setup();
  pacing.held = true;
  let refuse = true;
  open(`/s/default/chat/${lunch.id}`, {
    send: async (input, init) =>
      refuse && String(input).endsWith(":cancel")
        ? Response.json(
            { error: { code: 503, message: "try again later" } },
            { status: 503 },
          )
        : exampleFetch(input, init),
  });
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole("textbox");
  const press = async (name: string) =>
    user.click(await within(session).findByRole("button", { name }));
  const why = () => within(session).queryByRole("alert")?.textContent;
  await user.type(field, "하나{Enter}");
  await press("Stop");
  await waitFor(() => expect(why()).toBe("Not stopped: try again later"));
  // One that waits is taken back in the same way.
  await user.type(field, "둘{Enter}");
  refuse = false;
  await press("Cancel");
  await within(session).findByText("Stopped before it began");
  expect(why()).toBeUndefined();

  // A turn that ends by itself leaves nothing to stop.
  refuse = true;
  await press("Stop");
  await waitFor(() => expect(why()).toBe("Not stopped: try again later"));
  pacing.held = false;
  expect(await within(session).findByText(/^You said: “하나”/)).toBeTruthy();
  await waitFor(() => expect(why()).toBeUndefined());
});

test("gives a message back that the server did not take, with why", async () => {
  const user = userEvent.setup();
  const send: Fetch = async (input, init) =>
    String(input).endsWith("/message:stream")
      ? Response.json(
          {
            error: {
              code: 400,
              status: "FAILED_PRECONDITION",
              message: "the session has ended",
            },
          },
          { status: 400 },
        )
      : exampleFetch(input, init);
  open(`/s/default/chat/${lunch.id}`, { send });
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole<HTMLTextAreaElement>("textbox");
  await user.type(field, "들리나요?{Enter}");
  expect(
    await within(session).findByText("Not sent: the session has ended"),
  ).toBeTruthy();
  expect(field.value).toBe("들리나요?");
  expect(within(session).queryByText("Sending")).toBeNull();
});

test("writes a line with Shift and Enter, and sends nothing empty", async () => {
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch.id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole<HTMLTextAreaElement>("textbox");
  const before = within(session).getAllByRole("article").length;
  expect(
    within(session).getByRole<HTMLButtonElement>("button", { name: "Send" })
      .disabled,
  ).toBe(true);
  await user.type(field, "  {Enter}");
  await user.clear(field);
  await user.type(field, "첫 줄{Shift>}{Enter}{/Shift}둘째 줄");
  expect(field.value).toBe("첫 줄\n둘째 줄");
  expect(within(session).getAllByRole("article")).toHaveLength(before);
  // A press beside the field is one on the field.
  field.blur();
  await user.click(field.closest("form")!);
  expect(document.activeElement).toBe(field);
});

test("lets only its owner write to a session", async () => {
  const user = userEvent.setup();
  open("/s/payments/chat/" + "0193a8b0-0004-7000-8000-000200000001");
  const session = await screen.findByRole("region", {
    name: "Reconcile the ledger for November",
  });
  expect(within(session).queryByRole("textbox")).toBeNull();
  expect(
    within(session).getByRole("heading", {
      name: "Reconcile the ledger for November",
    }),
  ).toBeTruthy();
  // Anyone pins it, and only its owner does more.
  await user.click(
    within(session).getByRole("button", { name: "Session menu" }),
  );
  await screen.findByRole("menuitem", { name: "Pin" });
  expect(screen.getAllByRole("menuitem")).toHaveLength(1);
});

test("an administrator can stop work in another session without writing to it", async () => {
  const user = userEvent.setup();
  const other = sessions.find(
    (s) => s.title === "Reconcile the ledger for November",
  )!;
  const admin = me.admin;
  me.admin = true;
  try {
    open(`/s/payments/chat/${other.id}`);
    const session = within(
      await screen.findByRole("region", { name: other.title! }),
    );
    expect(session.queryByRole("textbox")).toBeNull();
    expect(session.queryByRole("button", { name: "Terminal" })).toBeNull();
    await user.click(session.getByRole("button", { name: "Session menu" }));
    expect(
      await screen.findByRole("menuitem", { name: "End session" }),
    ).toBeTruthy();
    expect(screen.queryByRole("menuitem", { name: "Rename" })).toBeNull();
    await user.keyboard("{Escape}");
    pacing.ms = 50;
    say(other.id, "Still working", other.owner!);
    await user.click(await session.findByRole("button", { name: "Stop" }));
    expect(await session.findByText(/Stopped/)).toBeTruthy();
  } finally {
    me.admin = admin;
  }
});

test("shows what another client sends to the open session, as the agent answers", async () => {
  pacing.ms = 5;
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  const before = within(session).getAllByRole("article").length;
  say(fizz.id, "And in Zig?", jiwoo);
  // The message, with who sent it, and the answer as the agent gives it.
  expect(await within(session).findByText("And in Zig?")).toBeTruthy();
  const turn = within(session).getAllByRole("article").at(-1)!;
  expect(within(turn).getByText("Jiwoo Han")).toBeTruthy();
  expect(
    await within(session).findByRole("button", { name: "Stop" }),
  ).toBeTruthy();
  expect(
    await within(session).findByText(
      "You said: “And in Zig?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
  await waitFor(() =>
    expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull(),
  );
  expect(within(session).getAllByRole("article")).toHaveLength(before + 1);
});

test("follows a turn that runs already when its session opens", async () => {
  pacing.ms = 10;
  say(fizz.id, "And in Odin?", jiwoo);
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  // What the agent says comes piece by piece.
  await waitFor(() => {
    const turn = within(session).getAllByRole("article").at(-1)!;
    expect(turn.textContent).toContain("You said: “And in Odin?”.");
    expect(turn.textContent).not.toContain("all that I do.");
  });
  expect(
    await within(session).findByText(
      "You said: “And in Odin?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
});

// A session of someone else's, with an agent of the space payments.

test("says what it waits for while the server takes a while", async () => {
  const user = userEvent.setup();
  open("/s/default/agents", { send: slow(/\/v1\/me$/) });
  expect(await screen.findByText("Connecting to the server")).toBeTruthy();
  expect(await screen.findByText("researcher")).toBeTruthy();
  expect(screen.queryByText("Connecting to the server")).toBeNull();
  cleanup();

  open("/s/default/chat/new", { send: slow(/\/turns$/) });
  await user.click(
    await screen.findByRole("link", { name: /Fizz buzz in Go/ }),
  );
  expect(await screen.findByText("Loading the conversation")).toBeTruthy();
  expect(
    await screen.findByRole("region", { name: "Fizz buzz in Go" }),
  ).toBeTruthy();
  expect(screen.queryByText("Loading the conversation")).toBeNull();
  cleanup();

  // The list of sessions says so too.
  open("/s/default/chat/new", { send: slow(/\/sessions$/) });
  expect(await screen.findByText("Loading the sessions")).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /Fizz buzz in Go/ }),
  ).toBeTruthy();
  expect(screen.queryByText("Loading the sessions")).toBeNull();
});

test("keeps what was written with its session until it is sent", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/chat/new", { on });
  const field = async (title: string) =>
    within(
      await screen.findByRole("region", { name: title }),
    ).getByRole<HTMLTextAreaElement>("textbox");
  await user.click(await screen.findByRole("link", { name: /타입 오류/ }));
  await user.type(
    await field("결제 모듈 타입 오류 정리"),
    "아직 보내지 않은 글",
  );
  // Another session has a field of its own.
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  expect((await field("PR #482 리뷰: 캐시 무효화")).value).toBe("");
  await user.click(screen.getByRole("link", { name: /타입 오류/ }));
  expect((await field("결제 모듈 타입 오류 정리")).value).toBe(
    "아직 보내지 않은 글",
  );
  // The window keeps it while it is away, as when the person signs in again.
  close();
  open("/s/platform/chat/new", { on });
  await user.click(await screen.findByRole("link", { name: /타입 오류/ }));
  const written = await field("결제 모듈 타입 오류 정리");
  expect(written.value).toBe("아직 보내지 않은 글");
  await user.type(written, "{Enter}");
  await waitFor(() => expect(written.value).toBe(""));
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  await field("PR #482 리뷰: 캐시 무효화");
  await user.click(screen.getByRole("link", { name: /타입 오류/ }));
  expect((await field("결제 모듈 타입 오류 정리")).value).toBe("");
});

test("quarantine suppresses even a stale approval prompt", async () => {
  const session = sessions.find(
    (s) => s.title === "Rotate the staging DB credentials",
  )!;
  const saved = turns.get(session.id)!;
  turns.set(session.id, [
    { ...saved[0]!, execution: "quarantined", waiting: true },
  ]);
  open("/s/platform/chat/" + session.id);
  expect(await screen.findByText(/Session quarantined/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull();
});

test("an unknown outcome warns about external effects without offering to resend", async () => {
  const sdk = sessions.find((s) => s.title === "Bump the payment SDK to v4")!;
  const saved = turns.get(sdk.id)!;
  turns.set(sdk.id, [{ ...saved[0]!, execution: "unknown", incomplete: true }]);
  open("/s/platform/chat/" + sdk.id);
  expect(
    await screen.findByText(/Outcome unknown. Check whether external actions/),
  ).toBeTruthy();
  expect(screen.getByText("The saved history is incomplete.")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
});

test("says why a turn failed, and nothing of how Aviary ran it", async () => {
  const sdk = sessions.find((s) => s.title === "Bump the payment SDK to v4")!;
  expect(turns.get(sdk.id)![0]!.execution).toBe("granted");
  open("/s/platform/chat/" + sdk.id);
  await screen.findByText("the model endpoint refused the request: 429");
  expect(screen.queryByText(/execution/i)).toBeNull();
});

test("sends the message of the newest turn again, if the turn failed", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /payment SDK/ }));
  const session = await screen.findByRole("region", {
    name: "Bump the payment SDK to v4",
  });
  expect(within(session).getAllByRole("article")).toHaveLength(1);
  await user.click(within(session).getByRole("button", { name: "Send again" }));
  // The same message, as the session's next turn.
  await waitFor(() =>
    expect(within(session).getAllByRole("article")).toHaveLength(2),
  );
  expect(
    within(session).getAllByText("Bump the payment SDK to v4."),
  ).toHaveLength(2);
  expect(
    await within(session).findByText(
      /You said: “Bump the payment SDK to v4\.”/,
    ),
  ).toBeTruthy();
  // The turn that failed is the newest no longer.
  expect(
    within(session).queryByRole("button", { name: "Send again" }),
  ).toBeNull();
});

test("shows the end of what a turn thinks now, under a line that opens to all of it", async () => {
  const user = userEvent.setup();
  open("/s/payments/chat");
  const session = await screen.findByRole("region", {
    name: "Count the rate limit for each API key",
  });
  // What the turn did so far is open, a line each: what it thought before
  // is folded as what it called is.
  const thought = within(session).getByText("Thought");
  const work = thought.closest("details")!.parentElement!.closest("details")!;
  expect(work.open).toBe(true);
  expect(
    within(work)
      .getAllByText(/^(Thought|Ran|Read|Thinking)$/)
      .map((line) => line.textContent),
  ).toEqual(["Thought", "Ran", "Read", "Thinking"]);
  expect(
    within(work).getByText(
      "The limiter is in the gateway, so that is where the keys are read.",
    ),
  ).toBeTruthy();
  // Of what it thinks now, its last three lines are drawn.
  const thinking = within(work).getByText("Thinking").closest("details")!;
  expect(thinking.open).toBe(false);
  const end = within(work).getByText(
    "Reading the header in the limiter is the smaller change.",
  ).parentElement!;
  expect(end.children).toHaveLength(3);
  expect(within(work).queryByText(/^The limiter counts requests/)).toBeNull();
  // Its line opens to all of it.
  await user.click(within(work).getByText("Thinking"));
  expect(thinking.open).toBe(true);
  expect(
    within(thinking).getByText(/^The limiter counts requests/).parentElement!
      .children,
  ).toHaveLength(6);
  expect(
    within(work).getAllByText(
      "Reading the header in the limiter is the smaller change.",
    ),
  ).toHaveLength(1);
});

test("tells a file that is attached in one place from one that was attached in another", async () => {
  const user = userEvent.setup();
  // Attaches a file of the text to the session that shows, opens it, and
  // returns what the app shows of it.
  const shown = async (title: string, text: string) => {
    const session = await screen.findByRole("region", { name: title });
    await user.upload(
      within(session).getByLabelText<HTMLInputElement>("Files to attach"),
      new File([text], "notes.txt", { type: "text/plain" }),
    );
    await user.click(
      await within(session).findByRole("button", { name: "Open notes.txt" }),
    );
    const viewer = await screen.findByRole("dialog", { name: "notes.txt" });
    const read = (await within(viewer).findByText(/^the notes of/)).textContent;
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    return read;
  };
  open(`/s/default/chat/${fizz.id}`);
  expect(await shown("Fizz buzz in Go", "the notes of one session")).toBe(
    "the notes of one session",
  );
  // Another session has a field of its own, with files of its own.
  await user.click(sidebar().getByRole("link", { name: /점심 메뉴 추천/ }));
  expect(await shown("점심 메뉴 추천", "the notes of another")).toBe(
    "the notes of another",
  );
});

test("shows what an agent gives that is not text: a picture, and where something is", async () => {
  inView();
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /p95 latency/ }));
  const session = await screen.findByRole("region", {
    name: "Compare p95 latency before and after the cache",
  });
  // The picture that the agent said, as a card that opens, and what it
  // only names, as a link.
  const [said] = within(session).getAllByRole("list", { name: "Files" });
  expect(said!.textContent).toBe("svgimage.svg409 B");
  expect(
    within(session)
      .getByRole("link", { name: "latency dashboard" })
      .getAttribute("href"),
  ).toBe("https://grafana.example.com/d/latency");
  await user.click(
    within(said!).getByRole("button", { name: "Open image.svg" }),
  );
  expect(await screen.findByRole("dialog", { name: "image.svg" })).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  // The picture that a tool showed is drawn itself under the steps that
  // are folded, and opens over the window, where it is saved.
  const steps = within(session)
    .getAllByText(/render_chart/)[0]!
    .closest("details")!;
  const drawn = within(session).getByRole("list", { name: "Pictures" });
  expect(steps.contains(drawn)).toBe(false);
  const picture = await within(drawn).findByRole("button", {
    name: "Open image.svg",
  });
  expect(picture.textContent).toBe("");
  expect(picture.querySelector("img")).toBeTruthy();
  await user.click(picture);
  const viewer = await screen.findByRole("dialog", { name: "image.svg" });
  expect(within(viewer).getByRole("button", { name: "Save" })).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  // Open, the steps have it under the line of its call, which has nothing
  // else to show.
  await user.click(steps.querySelector("summary")!);
  const [under, ...more] = within(session).getAllByRole("list", {
    name: "Pictures",
  });
  expect(more).toHaveLength(0);
  expect(steps.contains(under!)).toBe(true);
  expect(
    within(steps)
      .getByText("render_chart", { selector: "b" })
      .closest("details"),
  ).toBe(steps);
});

test("answers what a turn asks, and the turn goes on", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  open("/s/platform/chat/new");
  // A turn that the person lets go on.
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const pushed = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(pushed).getByRole("button", { name: "Allow once" }));
  expect(await within(pushed).findByText("Done, as you allowed.")).toBeTruthy();
  expect(
    within(pushed).queryByRole("group", { name: "Waits for an answer" }),
  ).toBeNull();
  // What was asked is a line now, with the answer and who gave it.
  const line = within(pushed).getByText("Asked").parentElement!;
  expect(line.textContent).toBe(
    "Askedgit push origin retry-backoffAllow once · Ada Kim",
  );
  expect(within(line).getByRole("img", { name: "Allowed" })).toBeTruthy();
  await waitFor(() => expect(within(pushed).queryByText("Working")).toBeNull());
  // The session waits for the person no longer.
  const waits = () => screen.getByRole("region", { name: "Needs you" });
  await waitFor(() =>
    expect(
      within(waits()).queryByRole("link", { name: /웹훅 발송/ }),
    ).toBeNull(),
  );

  // A turn that the person does not let do what it asks.
  await user.click(within(waits()).getByRole("link", { name: /Rotate/ }));
  const rotated = await screen.findByRole("region", {
    name: "Rotate the staging DB credentials",
  });
  expect(
    within(rotated).getByText("vault kv get secret/staging/db", {
      selector: "pre",
    }),
  ).toBeTruthy();
  await user.click(within(rotated).getByRole("button", { name: "Reject" }));
  expect(
    await within(rotated).findByText("I left it, as you said."),
  ).toBeTruthy();
  expect(
    within(within(rotated).getByText("Asked").parentElement!).getByRole("img", {
      name: "Not allowed",
    }),
  ).toBeTruthy();
  // The command did not run, which is no failure of it.
  expect(
    within(rotated).getByText("Run vault kv get secret/staging/db"),
  ).toBeTruthy();
  expect(within(rotated).getByText("Not allowed")).toBeTruthy();
  expect(within(rotated).queryByText("Failed")).toBeNull();
});

test("shows what a turn asks to those who may not answer", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await screen.findByRole("region", { name: "Needs you" });
  await listWhose(user, "All");
  // The session of someone else waits for them: it is with its day.
  const theirs = await screen.findByRole("link", { name: /Migrate cron jobs/ });
  expect(theirs.closest("section")!.getAttribute("aria-label")).not.toBe(
    "Needs you",
  );
  expect(
    within(theirs).getByRole("img", { name: "Waits for an answer" }),
  ).toBeTruthy();
  await user.click(theirs);
  const session = await screen.findByRole("region", {
    name: "Migrate cron jobs to the new scheduler",
  });
  const asked = within(session).getByRole("group", {
    name: "Waits for an answer",
  });
  expect(within(asked).getByText("kubectl apply -f cron/")).toBeTruthy();
  expect(within(asked).queryByRole("button")).toBeNull();
  expect(within(session).getByText("Waits for an answer")).toBeTruthy();

  // A message of another client comes after the turn that waits, so that
  // the turn is the session's newest no longer. Then its owner answers,
  // elsewhere: the turn goes on here too.
  const migrated = sessions.find(
    (other) => other.title === "Migrate cron jobs to the new scheduler",
  )!;
  const waited = turns.get(migrated.id)!.at(-1)!;
  say(migrated.id, "And then the alerts.", jiwoo);
  expect(
    await within(session).findByText(/You said: “And then the alerts\.”/),
  ).toBeTruthy();
  expect(
    within(session).getByRole("group", { name: "Waits for an answer" }),
  ).toBeTruthy();
  decide(waited.id, "allow");
  expect(
    await within(session).findByText("Done, as you allowed."),
  ).toBeTruthy();
  expect(
    within(session).queryByRole("group", { name: "Waits for an answer" }),
  ).toBeNull();
});

// Has all that is on the page in view, where nothing is laid out.
function inView() {
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      #seen: () => void;
      constructor(seen: IntersectionObserverCallback) {
        this.#seen = () =>
          seen(
            [{ isIntersecting: true } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          );
      }
      observe() {
        queueMicrotask(this.#seen);
      }
      disconnect() {}
    },
  );
}

test("stays at a request that a long queue follows", async () => {
  inView();
  const asking = sessions.find(
    (other) => other.title === "Rotate the staging DB credentials",
  )!;
  const all = turns.get(asking.id)!;
  const waits = all.at(-1)!;
  for (let seq = waits.seq + 1; seq <= waits.seq + 45; seq++) {
    const { message, created_at } = waits;
    all.push({
      id: `queued-${seq}`,
      seq,
      state: "queued",
      message,
      created_at,
    });
  }
  asking.last_turn = { ...all.at(-1)! };
  const reads: string[] = [];
  const user = userEvent.setup();
  open(`/s/platform/chat/${asking.id}`, {
    send: (input, init) => {
      const { pathname, search } = new URL(String(input));
      if (pathname.endsWith("/turns")) reads.push(search);
      return exampleFetch(input, init);
    },
  });
  expect(
    await screen.findByRole("group", { name: "Waits for an answer" }),
  ).toBeTruthy();
  const shown = () => document.querySelectorAll("[data-turn]").length;
  await waitFor(() => expect(shown()).toBe(21));
  // The rest of the queue would push it out of view. It is read when asked.
  const more = () => reads.filter((search) => search.includes("before="));
  expect(more()).toEqual([]);
  await user.click(screen.getByRole("button", { name: "Earlier turns" }));
  await waitFor(() => expect(shown()).toBe(41));
  expect(more()).toHaveLength(1);
});

test("attaches files to a message, and shows them in the conversation", async () => {
  inView();
  const user = userEvent.setup();
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  const picker =
    within(session).getByLabelText<HTMLInputElement>("Files to attach");
  const send = within(session).getByRole<HTMLButtonElement>("button", {
    name: "Send",
  });
  // The files of a list, each as its card says it: what kind of file it
  // is, its name, and how large it is.
  const cards = (list: string) =>
    within(within(session).getByRole("list", { name: list }))
      .getAllByRole("listitem")
      .map((file) => file.textContent);

  // A file that the server does not take says why, and is not sent.
  await user.upload(
    picker,
    new File([new Uint8Array(1024 * 1024 + 1)], "large.bin"),
  );
  await waitFor(() =>
    expect(cards("Attached")).toEqual([
      "binlarge.binthe file is larger than 1 MiB",
    ]),
  );
  expect(send.disabled).toBe(true);
  await user.click(
    within(session).getByRole("button", { name: "Remove large.bin" }),
  );
  expect(within(session).queryByRole("list", { name: "Attached" })).toBeNull();

  // Files alone are a message.
  await user.upload(picker, [
    new File(["a,b\n1,2\n"], "numbers.csv", { type: "text/csv" }),
    new File([new Uint8Array([137, 80, 78, 71])], "dot.png", {
      type: "image/png",
    }),
    new File([new Uint8Array(3)], "old.zip"),
  ]);
  await waitFor(() =>
    expect(cards("Attached")).toEqual([
      "csvnumbers.csv8 B",
      "pngdot.png4 B",
      "zipold.zip3 B",
    ]),
  );
  await waitFor(() => expect(send.disabled).toBe(false));
  // A file that the app can show opens before it is sent, too.
  await user.click(
    within(session).getByRole("button", { name: "Open numbers.csv" }),
  );
  expect(
    await within(
      await screen.findByRole("dialog", { name: "numbers.csv" }),
    ).findByText(/a,b\s+1,2/),
  ).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  await user.click(send);
  expect(within(session).queryByRole("list", { name: "Attached" })).toBeNull();
  expect(
    await within(session).findByText(
      /with numbers\.csv and dot\.png and old\.zip\./,
    ),
  ).toBeTruthy();
  // The message has them, each a card, with how large the server says
  // each is.
  await waitFor(() =>
    expect(cards("Files")).toEqual([
      "csvnumbers.csv8 B",
      "pngdot.png4 B",
      "zipold.zip3 B",
    ]),
  );
  // One that the app can show opens over the window, among the others
  // that it can show.
  expect(
    within(session).queryByRole("button", { name: "Open old.zip" }),
  ).toBeNull();
  await user.click(
    within(session).getByRole("button", { name: "Open numbers.csv" }),
  );
  const viewer = await screen.findByRole("dialog", { name: "numbers.csv" });
  expect(await within(viewer).findByText(/a,b\s+1,2/)).toBeTruthy();
  expect(within(viewer).getByText("1 / 2")).toBeTruthy();
  await user.click(within(viewer).getByRole("button", { name: "Next" }));
  expect(
    within(await screen.findByRole("dialog", { name: "dot.png" })).getByText(
      "2 / 2",
    ),
  ).toBeTruthy();
  // There is none after the last.
  await user.keyboard("{ArrowRight}");
  expect(screen.getByRole("dialog", { name: "dot.png" })).toBeTruthy();
  await user.keyboard("{ArrowLeft}");
  expect(
    await screen.findByRole("dialog", { name: "numbers.csv" }),
  ).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

test("leads to a request that is out of view, and to where the person answers it", async () => {
  const user = userEvent.setup();
  // The request is laid out below what shows of the conversation.
  const box = vi
    .spyOn(Element.prototype, "getBoundingClientRect")
    .mockImplementation(function (this: Element) {
      return this.hasAttribute("data-asks")
        ? new DOMRect(0, 2000, 700, 140)
        : new DOMRect(0, 0, 700, 800);
    });
  try {
    open("/s/platform/chat");
    await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
    const session = within(
      await screen.findByRole("region", {
        name: "웹훅 발송에 재시도와 백오프 넣기",
      }),
    );
    const asked = session.getByRole("group", { name: "Waits for an answer" });
    fireEvent.scroll(asked.closest("." + styles.thread)!);
    await user.click(
      await session.findByRole("button", { name: "Needs your answer" }),
    );
    expect(document.activeElement).toBe(
      within(asked).getByRole("button", { name: "Allow once" }),
    );
  } finally {
    box.mockRestore();
  }
});

test("says who writes in a session of someone else's", async () => {
  open("/s/payments/sessions?view=open");
  const user = userEvent.setup();
  const list = await screen.findByRole("region", { name: "Sessions" });
  await user.click(await within(list).findByRole("link", { name: /ledger/i }));
  const main = within(screen.getByRole("main"));
  expect(
    await main.findByText(/^Only .+ can write in this session$/),
  ).toBeTruthy();
  expect(main.queryByRole("textbox")).toBeNull();
});

test("copies what the agent said last in a turn that completed", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  const [first] = within(session).getAllByRole("article");
  await user.click(within(first!).getByRole("button", { name: "Copy" }));
  const copied = await navigator.clipboard.readText();
  expect(copied).toMatch(/^어젯밤 23:41부터[\s\S]*고칠까요\?$/);
  expect(copied).not.toContain("로그에서 실패한 요청을");
  expect(within(first!).getByRole("button", { name: "Copied" })).toBeTruthy();
});

test("reads what is said across the whole panel, for every session on the device, until it is a column again", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/chat/new", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const pushed = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  const widen = async (session: HTMLElement) => {
    await user.click(
      within(session).getByRole("button", { name: "View options" }),
    );
    const item = await screen.findByRole("menuitemcheckbox", {
      name: "Full width",
    });
    const was = item.getAttribute("aria-checked");
    await user.click(item);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    return was;
  };
  const kept = () => JSON.parse(on.settings.read("aviary.settings")!).width;
  expect(pushed.dataset.width).toBe("column");
  expect(await widen(pushed)).toBe("false");
  expect(pushed.dataset.width).toBe("full");
  expect(kept()).toBe("full");
  // Another session reads as wide.
  await user.click(sidebar().getByRole("link", { name: /p95 latency/ }));
  const charted = await screen.findByRole("region", {
    name: "Compare p95 latency before and after the cache",
  });
  expect(charted.dataset.width).toBe("full");
  expect(await widen(charted)).toBe("true");
  expect(charted.dataset.width).toBe("column");
  expect(kept()).toBe("column");
});

test("a rejected surface action shows the error and releases the button", async () => {
  const user = userEvent.setup();
  const mail = sessions.find(
    (session) => session.title === "Renewal email to Northwind",
  )!;
  const send: Fetch = async (input, init) =>
    String(input).endsWith("/message:stream")
      ? Response.json(
          {
            error: {
              code: 400,
              status: "FAILED_PRECONDITION",
              message: "The request has closed.",
            },
          },
          { status: 400 },
        )
      : exampleFetch(input, init);
  open(`/s/research/chat/${mail.id}`, { send });
  const surface = await screen.findByRole("region", {
    name: "Waits for your answer",
  });
  const button = await within(surface).findByRole("button", { name: "Send" });
  await user.click(button);
  expect(await within(surface).findByRole("alert")).toBeTruthy();
  expect(button).toHaveProperty("disabled", false);
});

test("answers on a surface on which the agent waits, in words or with its buttons, and folds what came of the answers", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  const mail = sessions.find(
    (other) => other.title === "Renewal email to Northwind",
  )!;
  const answers = () =>
    turns
      .get(mail.id)!
      .at(-1)!
      .items!.filter((item) => item.type === "answer");
  open("/s/research/chat");
  await user.click(
    within(await screen.findByRole("region", { name: "Needs you" })).getByRole(
      "link",
      { name: /Renewal email/ },
    ),
  );
  const session = await screen.findByRole("region", {
    name: "Renewal email to Northwind",
  });
  const surface = within(session).getByRole("region", {
    name: "Waits for your answer",
  });
  // The app reads the renderer with the first surface.
  const send = await within(surface).findByRole("button", { name: "Send" });
  // Words, which the agent takes, and then it waits again.
  await user.type(
    within(surface).getByRole("textbox", { name: "Reply to analyst" }),
    "Mention the new SSO{Enter}",
  );
  await waitFor(() => expect(answers()).toHaveLength(1));
  expect(answers()[0]).toMatchObject({ surface: "mail", request: "1" });
  await waitFor(() => expect(turns.get(mail.id)!.at(-1)!.waiting).toBe(true));
  expect(
    await within(session).findByRole("region", {
      name: "Waits for your answer",
    }),
  ).toBeTruthy();
  // What the agent said stays with the surface while the turn goes on.
  expect(within(session).queryByText(/^You said/)).toBeNull();
  // A button, which ends the turn.
  await user.click(send);
  const folded = (await within(session).findByText("2 answers")).closest(
    "details",
  )!;
  expect(folded.open).toBe(false);
  expect(answers()[1]).toMatchObject({ surface: "mail", request: "2" });
  expect(
    within(session).queryByRole("region", { name: "Waits for your answer" }),
  ).toBeNull();
  // The form keeps what was sent, and takes nothing more.
  expect(send).toHaveProperty("disabled", true);
  // Folded at its foot, the answers and what the agent said of them.
  await user.click(within(folded).getByText("2 answers"));
  expect(within(folded).getByText("Mention the new SSO")).toBeTruthy();
  expect(within(folded).getByText("Send")).toBeTruthy();
  expect(
    within(folded).getByText(
      "You pressed “Send”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
  // The space has no other session that waits for the person.
  await waitFor(() =>
    expect(screen.queryByRole("region", { name: "Needs you" })).toBeNull(),
  );
});

test("sends the press of a button on a surface of an earlier turn as the next message", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  open("/s/research/chat");
  await user.click(
    await screen.findByRole("link", { name: /Sign-ups this month/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Sign-ups this month",
  });
  expect(within(session).getAllByRole("article")).toHaveLength(1);
  await user.click(
    await within(session).findByRole("button", { name: "Open Starter" }),
  );
  await waitFor(() =>
    expect(within(session).getAllByRole("article")).toHaveLength(2),
  );
  const next = within(within(session).getAllByRole("article")[1]!);
  expect(next.getByText("Open Starter")).toBeTruthy();
  expect(
    await next.findByText(
      "You pressed “Open Starter”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
});

// Opens the session with a thread that is as tall as tall says, where nothing
// is laid out, and what has the browser tell that its size changed.
async function threadOf(
  path: string,
  title: string | undefined,
  tall: () => number,
) {
  const seen: ((entries: never[]) => void)[] = [];
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(changed: (entries: never[]) => void) {
        seen.push(changed);
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  onTestFinished(() => void vi.unstubAllGlobals());
  open(path);
  const session = await screen.findByRole("region", { name: title });
  const thread = (await within(session).findAllByRole("article"))[0]!
    .parentElement!.parentElement!;
  Object.defineProperty(thread, "clientHeight", { get: () => 400 });
  Object.defineProperty(thread, "scrollHeight", { get: tall });
  return {
    thread,
    resized: () => act(() => seen.forEach((changed) => changed([]))),
    latest: () =>
      within(session).queryByRole("button", { name: "Back to latest" }),
  };
}

test("stays at the end as what is shown grows, until the person goes up", async () => {
  // The browser tells of a scroll a frame after it, and by then more may be
  // shown, such as a picture that has loaded.
  let tall = 1000;
  const { thread, resized, latest } = await threadOf(
    `/s/default/chat/${fizz.id}`,
    fizz.title,
    () => tall,
  );
  resized();
  expect(thread.scrollTop).toBe(1000);

  tall = 1500;
  fireEvent.scroll(thread);
  resized();
  expect(thread.scrollTop).toBe(1500);
  expect(latest()).toBeNull();

  thread.scrollTop = 300;
  fireEvent.scroll(thread);
  tall = 2000;
  resized();
  expect(thread.scrollTop).toBe(300);
  expect(latest()).toBeTruthy();
});

test("tells a person who reads what was before what the turn is at", async () => {
  const title = "Reply to Northwind about the login loop";
  const { id } = sessions.find((session) => session.title === title)!;
  // As Claude Code tells a call for as long as it goes on.
  Object.assign(turns.get(id)![0]!.items!.at(-1)!, { status: "pending" });
  const { thread, resized, latest } = await threadOf(
    `/s/support/chat/${id}`,
    title,
    () => 1000,
  );
  resized();
  thread.scrollTop = 0;
  fireEvent.scroll(thread);
  expect(latest()!.textContent).toBe(
    "Running node call-agent.mjs bug-reproducer login-loop",
  );
});
