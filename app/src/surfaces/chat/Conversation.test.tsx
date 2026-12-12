import { cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test } from "vitest";
import { pacing, say } from "../../example/a2a.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions } from "../../example/sessions.ts";
import type { Fetch } from "../../platform/platform.ts";
import { device, open, sidebar } from "../../testing.tsx";

// How long the example's agents take, which a test may change.
afterEach(() => void (pacing.ms = 0));

const jiwoo = {
  issuer: "https://idp.example.invalid",
  subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
  name: "Jiwoo Han",
};

const fizz = sessions.find((other) => other.title === "Fizz buzz in Go")!;

const slow =
  (slowly: RegExp): Fetch =>
  async (input, init) => {
    if (slowly.test(new URL(String(input)).pathname)) {
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
    return exampleFetch(input, init);
  };

test("reads a session: what was said, and how its sandbox is", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(history.location.pathname).toMatch(
    /^\/s\/platform\/chat\/[0-9a-f-]+$/,
  );
  expect(within(session).getByText("backend-engineer")).toBeTruthy();
  // How its sandbox is, at its head.
  expect(within(session).getByText("Awake")).toBeTruthy();
  const turns = within(session).getAllByRole("article");
  expect(turns).toHaveLength(3);
  // The first turn: the message, what the agent said, which is Markdown,
  // and what the turn took.
  const first = within(turns[0]!);
  expect(
    first.getByText("어젯밤 결제 웹훅이 일부 누락됐어. 원인을 찾아줘."),
  ).toBeTruthy();
  expect(first.getByRole("cell", { name: "connection reset" })).toBeTruthy();
  expect(first.getByText("webhooks/sender.go").tagName).toBe("CODE");
  expect(first.getByText("21s · 18.4k in · 920 out")).toBeTruthy();
  // The turn that runs waits for an answer.
  expect(within(turns[2]!).getByText("Waits for an answer")).toBeTruthy();
});

test("reads the earlier turns of a session a page at a time", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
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

test("says how a turn that did not complete is", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /payment SDK/ }));
  expect(
    await screen.findByText("the model endpoint refused the request: 429"),
  ).toBeTruthy();
  // The MCP server that the agent's harness cannot use.
  expect(
    screen.getByText("The harness cannot use the MCP server issue-tracker"),
  ).toBeTruthy();
  await user.click(screen.getByRole("link", { name: /flaky on CI/ }));
  expect(await screen.findByText("Queued")).toBeTruthy();
  // Who stopped a turn, if it was someone else.
  await user.click(screen.getByRole("link", { name: /legacy export/ }));
  expect(await screen.findByText("Stopped by Jiwoo Han")).toBeTruthy();
  // A turn that failed with others after it is not sent again from there.
  expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
});

test("turns the MCP servers of a session's next turns on and off, and gives it its agent's again", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  // How many are on, where the person writes: the agent's.
  const servers = within(session).getByRole("button", { name: "MCP servers" });
  expect(servers.textContent).toBe("3");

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
  await waitFor(() => expect(servers.textContent).toBe("4"));
  expect(within(list).getByRole("region", { name: "Off" })).toBeTruthy();
  // One of the agent's is turned off.
  await user.clear(
    within(list).getByPlaceholderText("Find a server or a tool"),
  );
  const github = within(list).getByRole("switch", { name: "github" });
  await user.click(github);
  await waitFor(() =>
    expect(github.getAttribute("aria-checked")).toBe("false"),
  );
  expect(servers.textContent).toBe("3");
  // The agent's again, at once.
  await user.click(
    within(list).getByRole("button", { name: "Reset to the agent's" }),
  );
  await waitFor(() => expect(github.getAttribute("aria-checked")).toBe("true"));
  expect(
    within(list)
      .getByRole("switch", { name: "slack" })
      .getAttribute("aria-checked"),
  ).toBe("false");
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
  open("/s/platform/agents");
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
  open("/s/default/chat");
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
  // While the turn runs it can be stopped.
  expect(
    await within(session).findByRole("button", { name: "Stop" }),
  ).toBeTruthy();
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
    within(session).getByText("1.2k in · 60 out", { exact: false }),
  ).toBeTruthy();
});

test("stops a turn, and takes back a message that waits", async () => {
  const user = userEvent.setup();
  pacing.ms = 15;
  open("/s/default/chat");
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole("textbox");
  await user.type(field, "하나{Enter}");
  // The session's sandbox wakes for the turn, and then the turn runs.
  expect(await within(session).findByText("Waking the sandbox")).toBeTruthy();
  await within(session).findByRole("button", { name: "Stop" });
  // A message to a session whose turn runs waits for that turn.
  await user.type(field, "둘{Enter}");
  expect(await within(session).findByText("Queued")).toBeTruthy();
  await user.click(within(session).getByRole("button", { name: "Cancel" }));
  await user.click(within(session).getByRole("button", { name: "Stop" }));
  await waitFor(() =>
    expect(within(session).getAllByText("Stopped")).toHaveLength(2),
  );
  expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull();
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
  open("/s/default/chat", { send });
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole<HTMLTextAreaElement>("textbox");
  await user.type(field, "들리나요?{Enter}");
  expect(await within(session).findByText(/^Not sent: /)).toBeTruthy();
  expect(field.value).toBe("들리나요?");
  expect(within(session).queryByText("Sending")).toBeNull();
});

test("writes a line with Shift and Enter, and sends nothing empty", async () => {
  const user = userEvent.setup();
  open("/s/default/chat");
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
  open("/s/payments/chat/" + "0193a8b0-0004-7000-8000-000200000001");
  const session = await screen.findByRole("region", {
    name: "Reconcile the ledger for November",
  });
  expect(within(session).queryByRole("textbox")).toBeNull();
  // Nor do others give it another title, or end it.
  expect(
    within(session).getByRole("heading", {
      name: "Reconcile the ledger for November",
    }),
  ).toBeTruthy();
  expect(
    within(session).queryByRole("button", {
      name: "Reconcile the ledger for November",
    }),
  ).toBeNull();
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

  open("/s/default/agents", { send: slow(/\/turns$/) });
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
  open("/s/default/agents", { send: slow(/\/sessions$/) });
  expect(await screen.findByText("Loading the sessions")).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /Fizz buzz in Go/ }),
  ).toBeTruthy();
  expect(screen.queryByText("Loading the sessions")).toBeNull();
});

test("keeps what was written with its session until it is sent", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/agents", { on });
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
  open("/s/platform/agents", { on });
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

test("sends the message of the newest turn again, if the turn failed", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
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
