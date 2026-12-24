import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import type { Session } from "../../../client/api.ts";
import { happened } from "../../../example/events.ts";
import { exampleFetch } from "../../../example/fetch.ts";
import { sessions } from "../../../example/sessions.ts";
import styles from "../../../shell/workspace/Workspace.module.css";
import { device, hold, open, sidebar } from "../../../testing.tsx";
import { screens } from "./__mocks__/screen.ts";

// No terminal draws in a test: its screen is one that a test reads and
// types on.
vi.mock("./screen.ts");
afterEach(() => void (screens.length = 0));

// A session of someone else's, with an agent of the space payments, and
// one of the person's own.
const ledger = "/s/payments/chat/0193a8b0-0004-7000-8000-000200000001";
const lunch = () => sessions.find((other) => other.title === "점심 메뉴 추천")!;

test("tells of a session in a panel beside its conversation, which closes and opens", async () => {
  const user = userEvent.setup();
  open(ledger);
  const panel = await screen.findByRole("region", { name: "Session" });
  expect(within(panel).getByText("Asleep")).toBeTruthy();
  // Its sandbox sleeps: none of it is in use.
  expect(within(panel).queryByRole("group", { name: "Resources" })).toBeNull();
  expect(
    within(panel).queryByRole("button", { name: "Manage MCP servers" }),
  ).toBeNull();
  expect(
    within(panel)
      .getByRole("link", { name: /ledger-auditor/ })
      .getAttribute("href"),
  ).toMatch(/^\/s\/payments\/agents\//);
  expect(within(panel).getByText("ledger-auditor")).toBeTruthy();
  expect(within(panel).getByText("codex · gpt-5.2")).toBeTruthy();
  expect(within(panel).getByText("Jiwoo Han")).toBeTruthy();
  expect(
    within(panel).getByText("0193a8b0-0004-7000-8000-000200000001"),
  ).toBeTruthy();

  await user.click(within(panel).getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("region", { name: "Session" })).toBeNull();
  const toggle = screen.getByRole("button", { name: "Session" });
  expect(toggle.getAttribute("aria-pressed")).toBe("false");
  await user.click(toggle);
  expect(await screen.findByRole("region", { name: "Session" })).toBeTruthy();
  expect(toggle.getAttribute("aria-pressed")).toBe("true");
});

test("separates the context window, usage totals and what the sandbox uses", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const panel = within(await screen.findByRole("region", { name: "Session" }));
  expect(
    (await panel.findByRole("meter", { name: "Context used" })).getAttribute(
      "aria-valuenow",
    ),
  ).toBe("38");
  expect(panel.getByText("98.2k / 258k")).toBeTruthy();
  expect(panel.getByText("38.6k tokens")).toBeTruthy();
  expect(panel.getByText("36.8k")).toBeTruthy();
  // A turn runs: its sandbox tells how much of its CPU and memory it uses.
  const resources = within(
    await panel.findByRole("group", { name: "Resources" }),
  );
  expect(resources.getByText("Resources")).toBeTruthy();
  expect(
    resources
      .getByRole("meter", { name: "CPU used" })
      .getAttribute("aria-valuenow"),
  ).toBe("21");
  expect(resources.getByText("0.42 / 2 cores")).toBeTruthy();
  expect(
    resources
      .getByRole("meter", { name: "Memory used" })
      .getAttribute("aria-valuenow"),
  ).toBe("60");
  expect(resources.getByText("1.2 / 2 GiB")).toBeTruthy();
  await user.click(panel.getByRole("button", { name: "Manage MCP servers" }));
  const dialog = await screen.findByRole("dialog", { name: "MCP servers" });
  expect(
    await within(dialog).findByRole("switch", { name: "github" }),
  ).toBeTruthy();
});

test("tells the memory that a sandbox uses between turns, and its CPU only while one runs", async () => {
  // A sandbox that is still awake after the session's last turn has ended.
  lunch().sandbox = "awake";
  open(`/s/default/chat/${lunch().id}`);
  const panel = within(await screen.findByRole("region", { name: "Session" }));
  const resources = within(
    await panel.findByRole("group", { name: "Resources" }),
  );
  expect(resources.getByText("1.2 / 2 GiB")).toBeTruthy();
  // Its CPU keeps its line, with no value on it.
  expect(resources.getByText("— / 2 cores")).toBeTruthy();
  expect(resources.queryByRole("meter", { name: "CPU used" })).toBeNull();
});

test("folds a section of a panel into a line, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open(ledger, { on });
  const sandbox = async () =>
    within(await screen.findByRole("region", { name: "Session" }))
      .getByText("Sandbox")
      .closest("details")!;
  const section = await sandbox();
  expect(section.open).toBe(true);
  await user.click(within(section).getByText("Sandbox"));
  await waitFor(() => expect(section.open).toBe(false));
  // The line says what matters most of the section.
  expect(
    within(section.querySelector("summary")!).getByText("Asleep"),
  ).toBeTruthy();
  close();
  open(ledger, { on });
  expect((await sandbox()).open).toBe(false);
});

test("moves a panel under the conversation and back, and the device keeps where it is", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open(ledger, { on });
  const move = async (where: string) => {
    const panel = await screen.findByRole("region", { name: "Session" });
    await user.click(
      within(panel).getByRole("button", { name: "Panel options" }),
    );
    await user.click(await screen.findByRole("menuitem", { name: where }));
  };
  // The gap between two panels resizes them: beside one another, and then
  // one under the other.
  const gap = () =>
    screen.getByRole("separator").getAttribute("aria-orientation");
  await screen.findByRole("region", { name: "Session" });
  expect(gap()).toBe("vertical");
  await move("Move under Conversation");
  await waitFor(() => expect(gap()).toBe("horizontal"));

  // A panel that was closed opens where it was, in another window too.
  await user.click(
    within(screen.getByRole("region", { name: "Session" })).getByRole(
      "button",
      { name: "Close" },
    ),
  );
  close();
  open(ledger, { on });
  await user.click(await screen.findByRole("button", { name: "Session" }));
  await waitFor(() => expect(gap()).toBe("horizontal"));
  await move("Move to a new column");
  await waitFor(() => expect(gap()).toBe("vertical"));
});

test("shows what the newest turn changed in a panel beside the conversation: the files, and their changes", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/chat/new", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  await user.click(within(session).getByRole("button", { name: "Changes 2" }));
  const changes = await screen.findByRole("region", { name: "Changes" });
  // It opens beside the conversation, before the session's panel.
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat|changes|session",
  );
  // The files that the turn changed, in a list, each with how many lines
  // the turn put in and took out of it in all: not the file that a turn
  // before it wrote. The list marks the file whose change is at the top.
  const files = within(changes).getByRole("navigation", { name: "Files" });
  expect(
    within(files)
      .getAllByRole("button")
      .map((file) => [file.textContent, file.getAttribute("aria-current")]),
  ).toEqual([
    ["sender.gowebhooks+10 −1", "true"],
    ["sender_test.gowebhooks+11 −0", null],
  ]);
  // The changes of the files, one under another, each under its name. The
  // two changes of a file are one, in the order of the file, with the
  // numbers that the lines have after both.
  const [sender, tests] = within(changes).getAllByRole(
    "group",
  ) as HTMLDetailsElement[];
  const numbered = (file: HTMLElement, text: RegExp) =>
    within(file).getByText(text).parentElement!.textContent;
  expect(numbered(sender!, /"time"/)).toMatch(/^6\+/);
  expect(numbered(sender!, /for attempt := 0/)).toMatch(/^16\+/);
  expect(numbered(sender!, /return s\.post\(ctx, event\)/)).toMatch(/^15−/);
  // A file that the turn wrote and then changed, as the turn left it.
  expect(numbered(tests!, /func TestSendRetries/)).toMatch(/^5\+/);
  expect(numbered(tests!, /newSender\(failing\(2\)\)/)).toMatch(/^7\+/);

  // A change folds under the name of its file, and the list shows it
  // again.
  await user.click(within(sender!).getByText("sender.go"));
  await waitFor(() => expect(sender!.open).toBe(false));
  expect(within(sender!).queryByText(/for attempt := 0/)).toBeNull();
  await user.click(within(files).getByRole("button", { name: /sender\.go/ }));
  await waitFor(() => expect(sender!.open).toBe(true));
  // The list is put away, which the device keeps.
  await user.click(within(changes).getByRole("button", { name: "Files" }));
  expect(within(changes).queryByRole("navigation")).toBeNull();
  expect(JSON.parse(on.settings.read("aviary.settings")!).folded).toContain(
    "changes.files",
  );

  // A session that changed no file.
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  expect(
    await within(
      await screen.findByRole("region", { name: "Changes" }),
    ).findByText("No changes"),
  ).toBeTruthy();
});

test("reviews an earlier turn and follows the latest edits again", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  await user.click(await screen.findByRole("button", { name: /^Changes/ }));
  const panel = within(await screen.findByRole("region", { name: "Changes" }));
  const history = () =>
    panel.getByRole("button", { name: "Choose a turn to review" });
  expect(history().textContent).toBe("Turn #2");
  expect(panel.getByText("+21")).toBeTruthy();
  await user.click(history());
  await user.click(await screen.findByRole("button", { name: /Turn #1 ·/ }));
  expect(history().textContent).toBe("Turn #1");
  expect(panel.queryByText("sender.go")).toBeNull();
  expect(
    panel.getByRole("button", { name: /Open missed-events.txt in workspace/ }),
  ).toBeTruthy();
  await user.click(history());
  await user.click(
    await screen.findByRole("button", { name: "Follow latest changes" }),
  );
  expect(history().textContent).toBe("Turn #2");
  await user.click(panel.getByRole("button", { name: "Wrap lines" }));
  expect(
    panel
      .getByRole("button", { name: "Wrap lines" })
      .getAttribute("aria-pressed"),
  ).toBe("false");
  await user.click(panel.getByRole("button", { name: "Collapse all" }));
  expect(panel.queryByText(/func TestSendRetries/)).toBeNull();
  await user.click(panel.getByRole("button", { name: "Expand all" }));
  expect(panel.getByText(/func TestSendRetries/)).toBeTruthy();
});

test("opens what a turn changed from its end, and the latest changes from the head", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const changed = await screen.findByRole("button", {
    name: /^missed-events\.txt \+37/,
  });
  // The one after it has its own, and the one that waits has not ended.
  expect(screen.getAllByRole("button", { name: /\+\d+ −\d+$/ })).toHaveLength(
    2,
  );
  await user.click(changed);
  const history = async () =>
    within(await screen.findByRole("region", { name: "Changes" })).getByRole(
      "button",
      { name: "Choose a turn to review" },
    ).textContent;
  expect(await history()).toBe("Turn #1");
  expect(changed.getAttribute("aria-pressed")).toBe("true");
  const head = screen.getByRole("button", { name: "Changes 2" });
  await user.click(head);
  expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  await user.click(head);
  expect(await history()).toBe("Turn #2");
});

test("says over the composer that the context is nearly full, and opens how full", async () => {
  const user = userEvent.setup();
  const session = sessions.find(
    ({ title }) => title === "결제 모듈 타입 오류 정리",
  )!;
  open(`/s/platform/chat/${session.id}`);
  const region = await screen.findByRole("region", { name: "Session" });
  await user.click(within(region).getByRole("button", { name: "Close" }));
  const full = () => screen.queryByRole("button", { name: /^Context/ });
  const tell = (used: number) =>
    act(() => happened(session.id, "context", { used, size: 200_000 }));
  await waitFor(() => {
    tell(168_000);
    expect(full()?.textContent).toBe("Context 84% full");
  });
  await user.click(full()!);
  expect(await screen.findByRole("region", { name: "Session" })).toBeTruthy();
  // The harness made room.
  tell(40_000);
  await waitFor(() => expect(full()).toBeNull());
});

test("narrows the list and diffs by path, then opens the current workspace file", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(
    await screen.findByRole("link", { name: /API 문서의 예제 코드/ }),
  );
  await user.click(await screen.findByRole("button", { name: /^Changes/ }));
  const panel = within(await screen.findByRole("region", { name: "Changes" }));
  const files = within(panel.getByRole("navigation", { name: "Files" }));
  expect(files.getAllByRole("button")).toHaveLength(23);
  const filter = panel.getByRole("searchbox", { name: "Filter files" });
  await user.type(filter, "NO_MATCH");
  expect(panel.getByText("No matching files")).toBeTruthy();
  await user.click(panel.getByRole("button", { name: "Clear filter" }));
  await user.type(filter, "WEBHOOKS");
  expect(files.getAllByRole("button")).toHaveLength(3);
  expect(panel.getAllByRole("group")).toHaveLength(3);
  expect(panel.getByText("+3")).toBeTruthy();
  await user.click(
    panel.getByRole("button", {
      name: /Open docs\/api\/webhooks\/verify.md in workspace/,
    }),
  );
  const session = within(screen.getByRole("region", { name: "Session" }));
  expect(await session.findByText("Awake")).toBeTruthy();
  const file = within(await screen.findByRole("region", { name: "File" }));
  expect(
    await file.findByRole("heading", { name: "webhooks/verify" }),
  ).toBeTruthy();
});

test("shows that a sandbox is awake when an answer from before it woke comes last", async () => {
  const user = userEvent.setup();
  const answer = hold();
  let asleep = 0;
  open("/s/platform/chat/new", {
    send: async (input, init) => {
      const response = await exampleFetch(input, init);
      const { pathname } = new URL(String(input));
      if (!vi.isFakeTimers() || !/^\/v1\/sessions\/[^/]+$/.test(pathname)) {
        return response;
      }
      const session = (await response.json()) as Session;
      if (session.sandbox === "asleep") asleep++;
      await answer.pending;
      return Response.json(session);
    },
  });
  await user.click(
    await screen.findByRole("link", { name: /API 문서의 예제 코드/ }),
  );
  await user.click(await screen.findByRole("button", { name: /^Changes/ }));
  const changes = within(
    await screen.findByRole("region", { name: "Changes" }),
  );
  const session = within(screen.getByRole("region", { name: "Session" }));
  expect(session.getByText("Asleep")).toBeTruthy();
  // A second after it was read, a session is read again as a file opens,
  // which wakes the sandbox.
  vi.useFakeTimers({ toFake: ["Date"], now: Date.now() + 1500 });
  try {
    await user.click(
      changes.getAllByRole("button", { name: /^Open .* in workspace/ })[0]!,
    );
    expect(await session.findByText("Awake")).toBeTruthy();
    expect(asleep).toBeGreaterThan(0);
    answer.release();
    await expect(
      session.findByText("Asleep", undefined, { timeout: 200 }),
    ).rejects.toThrow();
  } finally {
    vi.useRealTimers();
  }
});

test("opens a terminal in the session's sandbox under the conversation, and again once its shell has ended", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch().id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  // No shell opens until the person opens a terminal.
  expect(screen.queryByRole("region", { name: "Terminal" })).toBeNull();
  const toggle = within(session).getByRole("button", { name: "Terminal" });
  await user.click(toggle);
  const terminal = await screen.findByRole("region", { name: "Terminal" });
  expect(await within(terminal).findByText("Connected")).toBeTruthy();
  expect(toggle.getAttribute("aria-pressed")).toBe("true");
  // Under the conversation, which the session's panel is beside.
  expect(
    screen
      .getAllByRole("separator")
      .map((gap) => gap.getAttribute("aria-orientation")),
  ).toContain("horizontal");
  // The socket speaks the protocol of commands, and tells the person's
  // token.
  expect(sockets).toHaveLength(1);
  expect(sockets[0]!.protocols[0]).toBe("v5.channel.k8s.io");
  expect(sockets[0]!.protocols[1]).toMatch(
    /^base64url\.bearer\.authorization\.k8s\.io\.[\w-]+$/,
  );

  // The person types on it at once, and it shows what the shell prints.
  await waitFor(() => expect(terminal.textContent).toContain("~/workspace"));
  expect(screens[0]!.focused).toBe(true);
  screens[0]!.type("pwd\r");
  await waitFor(() =>
    expect(terminal.textContent).toContain("/home/workspace"),
  );

  // What a shell that has ended printed stays, until another opens.
  screens[0]!.type("exit\r");
  expect(await within(terminal).findByText("The shell ended")).toBeTruthy();
  expect(within(terminal).queryByText("Connected")).toBeNull();
  expect(terminal.textContent).toContain("/home/workspace");
  await user.click(
    within(terminal).getByRole("button", { name: "Open again" }),
  );
  expect(await within(terminal).findByText("Connected")).toBeTruthy();
  expect(within(terminal).queryByText("The shell ended")).toBeNull();
  expect(terminal.textContent).not.toContain("/home/workspace");
  expect(sockets).toHaveLength(2);

  // The panel closes as the others do, and the shell goes on.
  await user.click(within(terminal).getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("region", { name: "Terminal" })).toBeNull();
  expect(sockets[1]!.socket.readyState).toBe(1);
  await user.click(toggle);
  expect(
    await within(
      await screen.findByRole("region", { name: "Terminal" }),
    ).findByText("Connected"),
  ).toBeTruthy();
  expect(sockets).toHaveLength(2);
});

test("opens no terminal for those who do not act in a session", async () => {
  const on = device();
  // The panel is open, as the person left it at a session of their own.
  on.settings.write(
    "aviary.settings",
    JSON.stringify({ panels: "chat,terminal|session" }),
  );
  const { sockets } = open(ledger, { on });
  const terminal = await screen.findByRole("region", { name: "Terminal" });
  expect(
    within(terminal).getByText("Only the session's owner can open a terminal"),
  ).toBeTruthy();
  expect(within(terminal).queryByRole("button", { name: /Open/ })).toBeNull();
  expect(sockets).toHaveLength(0);
});

test("keeps a session's shell while another session shows, where no terminal opens by itself", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch().id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.click(within(session).getByRole("button", { name: "Terminal" }));
  const terminal = () => screen.findByRole("region", { name: "Terminal" });
  expect(await within(await terminal()).findByText("Connected")).toBeTruthy();
  screens[0]!.type("echo kept\r");
  await waitFor(async () =>
    expect((await terminal()).textContent).toContain("kept\r\n"),
  );

  // Another session has no shell: the panel offers to open one.
  await user.click(sidebar().getByRole("link", { name: /Fizz buzz in Go/ }));
  await screen.findByRole("region", { name: "Fizz buzz in Go" });
  await waitFor(async () =>
    expect(
      within(await terminal()).getByRole("button", {
        name: "Open a terminal",
      }),
    ).toBeTruthy(),
  );
  expect(within(await terminal()).queryByText("Connected")).toBeNull();
  expect((await terminal()).textContent).not.toContain("kept");
  expect(sockets).toHaveLength(1);

  // Back at the first, its shell runs as it was left.
  await user.click(sidebar().getByRole("link", { name: /점심 메뉴 추천/ }));
  await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await waitFor(async () =>
    expect((await terminal()).textContent).toContain("kept\r\n"),
  );
  expect(within(await terminal()).getByText("Connected")).toBeTruthy();
  expect(sockets[0]!.socket.readyState).toBe(1);

  // Signing out closes it.
  await user.click(await screen.findByRole("button", { name: "Ada Kim" }));
  await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
  expect(await screen.findByText("Signed out")).toBeTruthy();
  expect(sockets[0]!.socket.readyState).toBe(3);
});

// happy-dom doesn't size the workspace. Simulate the area remaining after
// the sidebar, without changing the sizes of the individual split panes.
function viewport(width: number, height: number) {
  let resize: (width: number, height: number) => void;
  vi.stubGlobal(
    "ResizeObserver",
    class extends ResizeObserver {
      private readonly notify: ResizeObserverCallback;
      constructor(callback: ResizeObserverCallback) {
        super(callback);
        this.notify = callback;
      }
      override observe(target: Element) {
        if (!target.classList.contains(styles.workspace!)) return;
        resize = (width, height) => {
          const entry = {
            target,
            contentRect: new DOMRect(0, 0, width, height),
          } as ResizeObserverEntry;
          this.notify([entry], this);
        };
        resize(width, height);
      }
    },
  );
  return (width: number, height: number) => act(() => resize(width, height));
}

test("reflows open panels across desktops until the person chooses a position", async () => {
  const resize = viewport(1628, 1080);
  const user = userEvent.setup();
  const on = device();
  const { sockets } = open(`/s/default/chat/${lunch().id}`, { on });
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  await user.click(chat.getByRole("button", { name: "Changes" }));
  await user.click(chat.getByRole("button", { name: "Terminal" }));
  await screen.findByText("Connected");
  const order = () =>
    Array.from(document.querySelectorAll("[data-slot]"), (el) =>
      el.getAttribute("data-slot"),
    );
  const standard = ["chat", "terminal", "changes", "session"];
  expect(order()).toEqual(standard);
  const saved = on.settings.read("aviary.settings");
  resize(2268, 1440);
  expect(order()).toEqual(["chat", "changes", "terminal", "session"]);
  resize(3548, 2160);
  expect(order()).toEqual(["chat", "changes", "terminal", "session"]);
  resize(1628, 1080);
  expect(order()).toEqual(standard);
  expect(on.settings.read("aviary.settings")).toBe(saved);
  const terminal = within(screen.getByRole("region", { name: "Terminal" }));
  await user.click(terminal.getByRole("button", { name: "Panel options" }));
  await user.click(
    await screen.findByRole("menuitem", { name: "Move under Session" }),
  );
  expect(JSON.parse(on.settings.read("aviary.settings")!)).toMatchObject({
    autoPanels: false,
    panels: "chat|changes|session,terminal",
  });
  resize(2268, 1440);
  expect(order()).toEqual(["chat", "changes", "session", "terminal"]);
  expect(sockets).toHaveLength(1);
});

test("shows where a dragged panel goes: half of the one under the pointer, or the tabs that it joins where there is no room for more", async () => {
  viewport(1082, 884);
  const boxes: Record<string, DOMRect> = {
    chat: new DOMRect(0, 0, 702, 884),
    changes: new DOMRect(710, 0, 372, 412),
    session: new DOMRect(710, 420, 372, 464),
  };
  const measured = vi
    .spyOn(Element.prototype, "getBoundingClientRect")
    .mockImplementation(function (this: Element) {
      const pane = boxes[this.getAttribute("data-pane") ?? ""];
      return pane ?? new DOMRect(0, 0, 1082, 884);
    });
  try {
    const user = userEvent.setup();
    const on = device();
    on.settings.write(
      "aviary.settings",
      JSON.stringify({ panels: "chat|changes,session", autoPanels: false }),
    );
    open(ledger, { on });
    const panel = await screen.findByRole("region", { name: "Session" });
    const target = panel.querySelector("header")!;
    const goesTo = (label: string) => {
      const place = screen.getByText(label).closest("[aria-hidden]")!
        .firstElementChild as HTMLElement;
      const { left, top, width, height } = place.style;
      return [left, top, width, height].map(parseFloat);
    };
    await user.pointer([
      { keys: "[MouseLeft>]", target, coords: { clientX: 900, clientY: 440 } },
      { target, coords: { clientX: 880, clientY: 460 } },
      { target, coords: { clientX: 351, clientY: 750 } },
    ]);
    expect(goesTo("Below")).toEqual([0, 442, 702, 442]);
    await user.pointer({ target, coords: { clientX: 70, clientY: 442 } });
    expect(goesTo("Group as tabs")).toEqual([710, 0, 372, 412]);
    await user.pointer({ keys: "[/MouseLeft]", target });
    expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
      "session|chat|changes",
    );
  } finally {
    measured.mockRestore();
  }
});

test("keeps an unsent message while switching panels on a narrow screen", async () => {
  viewport(390, 760);
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch().id}`);
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  // The conversation has the screen to itself until another panel opens.
  expect(
    screen.queryByRole("navigation", { name: "Session panels" }),
  ).toBeNull();
  const message = () =>
    screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Message assistant",
    });
  await user.type(message(), "draft");
  await user.click(chat.getByRole("button", { name: "View options" }));
  await user.click(
    await screen.findByRole("menuitemcheckbox", { name: "Session" }),
  );
  const tabs = within(
    await screen.findByRole("navigation", { name: "Session panels" }),
  );
  const info = tabs.getByRole("button", { name: "Session" });
  expect(info.getAttribute("aria-pressed")).toBe("true");
  expect(screen.getByRole("region", { name: "Session" })).toBeTruthy();
  await user.click(tabs.getByRole("button", { name: "Conversation" }));
  expect(message().value).toBe("draft");
});

test("opens the panels from the menu of a conversation that has no room for their buttons", async () => {
  viewport(390, 760);
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch().id}`);
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  expect(chat.queryByRole("button", { name: "Files" })).toBeNull();
  await user.click(chat.getByRole("button", { name: "View options" }));
  await user.click(
    await screen.findByRole("menuitemcheckbox", { name: "Files" }),
  );
  expect(await screen.findByRole("region", { name: "Files" })).toBeTruthy();
  const tabs = within(
    screen.getByRole("navigation", { name: "Session panels" }),
  );
  expect(
    tabs.getByRole("button", { name: "Files" }).getAttribute("aria-pressed"),
  ).toBe("true");
});

test("gives a panel the whole workspace as its head is pressed twice, and takes that back", async () => {
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch().id}`);
  const session = await screen.findByRole("region", { name: "Session" });
  const head = within(session).getByRole("heading", { name: "Session" });
  await user.dblClick(head);
  expect(screen.queryByRole("separator")).toBeNull();
  await user.dblClick(
    within(screen.getByRole("region", { name: "Session" })).getByRole(
      "heading",
      { name: "Session" },
    ),
  );
  expect(screen.getByRole("separator")).toBeTruthy();
  // What is in the head keeps its own presses.
  await user.dblClick(
    within(screen.getByRole("region", { name: "점심 메뉴 추천" })).getByRole(
      "button",
      { name: "Jump to turn" },
    ),
  );
  expect(screen.getByRole("separator")).toBeTruthy();
});

test("searches and copies the terminal's output without sending the search to the shell", async () => {
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch().id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.click(within(session).getByRole("button", { name: "Terminal" }));
  const panel = within(await screen.findByRole("region", { name: "Terminal" }));
  await panel.findByText("80 × 24");
  const view = screens[0]!;
  view.type("pwd\r");
  await waitFor(() => expect(view.output()).toContain("/home/workspace"));
  const output = view.output();
  act(() => {
    view.resize(94, 30);
    view.scroll(true);
  });
  expect(panel.getByText("94 × 30")).toBeTruthy();
  await user.click(panel.getByRole("button", { name: "Latest output" }));
  expect(panel.queryByText("Latest output")).toBeNull();
  await user.click(panel.getByRole("button", { name: "Find in terminal" }));
  const search = panel.getByRole("textbox", { name: "Find in terminal" });
  await user.type(search, "/home/workspace");
  expect(panel.getByText("1 / 1")).toBeTruthy();
  await user.keyboard("x{Enter}");
  expect(panel.getByText("No matches")).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(panel.queryByRole("textbox", { name: "Find in terminal" })).toBeNull();
  await user.click(
    panel.getByRole("button", { name: "Copy the terminal output" }),
  );
  expect(await navigator.clipboard.readText()).toBe(output);
  expect(view.output()).toBe(output);
});

test("maximizes a panel without saving the temporary view and restores focus to a draft", async () => {
  const user = userEvent.setup();
  const on = device();
  const panels = "chat|session";
  const sizes = { "w:session": 360 };
  on.settings.write("aviary.settings", JSON.stringify({ panels, sizes }));
  open(`/s/default/chat/${lunch().id}`, { on });
  const message = await screen.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Message assistant",
  });
  await user.type(message, "a draft");
  const keys = async (key: string) =>
    user.keyboard(`{Alt>}{Shift>}{${key}}{/Shift}{/Alt}`);
  await keys("Enter");
  expect(screen.queryByRole("separator")).toBeNull();
  expect(screen.getByRole("button", { name: "Restore layout" })).toBeTruthy();
  expect(document.activeElement).toBe(message);
  await keys("ArrowRight");
  const session = await screen.findByRole("region", { name: "Session" });
  await user.click(
    within(session).getByRole("button", { name: "Restore layout" }),
  );
  expect(screen.getByRole("separator")).toBeTruthy();
  expect(JSON.parse(on.settings.read("aviary.settings")!)).toMatchObject({
    panels,
    sizes,
  });
  await keys("ArrowLeft");
  expect(document.activeElement).toBe(message);
  expect(message.value).toBe("a draft");
  await keys("w");
  expect(screen.getByRole("separator")).toBeTruthy();
  await keys("ArrowRight");
  await keys("w");
  expect(screen.queryByRole("region", { name: "Session" })).toBeNull();
  expect(document.activeElement).toBe(message);
});

test("offers the panel before or after in the menu only where that one does not show", async () => {
  const resize = viewport(1628, 1080);
  const user = userEvent.setup();
  const on = device();
  on.settings.write(
    "aviary.settings",
    JSON.stringify({ panels: "chat|changes|session", autoPanels: false }),
  );
  open(ledger, { on });
  await screen.findByRole("region", { name: "Session" });
  const showing = () =>
    Array.from(document.querySelectorAll("[data-slot]"), (el) =>
      el.getAttribute("data-slot"),
    );
  const menu = async (button: string, at = 0) => {
    await user.click(screen.getAllByRole("button", { name: button })[at]!);
    const items = await screen.findAllByRole("menuitem");
    return items.map((item) => item.textContent!.replace(/Alt Shift.*/, ""));
  };
  // Beside each other, all show: the keyboard alone goes from one to the next.
  expect(showing()).toEqual(["chat", "changes", "session"]);
  const beside = await menu("Panel options");
  expect(beside).toContain("Close panel");
  expect(beside.filter((item) => /^(Previous|Next) /.test(item))).toEqual([]);
  await user.keyboard("{Escape}");

  // One with the whole workspace hides both others.
  await user.keyboard("{Alt>}{Shift>}{Enter}{/Shift}{/Alt}");
  expect(showing()).toHaveLength(1);
  expect(await menu("Panel options")).toEqual(
    expect.arrayContaining(["Previous panel", "Next panel"]),
  );
  await user.click(screen.getByRole("menuitem", { name: /^Next panel/ }));
  expect(showing()).toEqual(["session"]);
  await user.keyboard("{Alt>}{Shift>}{Enter}{/Shift}{/Alt}");

  // Of two that share a place as tabs, one shows, and the other is offered.
  resize(1000, 800);
  expect(showing()).toEqual(["chat", "session"]);
  const grouped = await menu("Panel options");
  expect(grouped).toContain("Previous panel");
  expect(grouped).not.toContain("Next panel");
  await user.click(screen.getByRole("menuitem", { name: /^Previous panel/ }));
  expect(showing()).toEqual(["chat", "changes"]);
});

test("resets only panel positions, closed locations and sizes, leaving the shell running", async () => {
  const user = userEvent.setup();
  const on = device();
  on.settings.write(
    "aviary.settings",
    JSON.stringify({
      panels: "chat",
      closed: { terminal: "bottom chat" },
      sizes: { "h:terminal": 280 },
      width: "full",
    }),
  );
  const { sockets } = open(`/s/default/chat/${lunch().id}`, { on });
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  await user.click(chat.getByRole("button", { name: "Terminal" }));
  await screen.findByText("Connected");
  await user.click(chat.getByRole("button", { name: "View options" }));
  await user.click(
    await screen.findByRole("menuitem", { name: "Reset layout" }),
  );
  expect(await screen.findByRole("region", { name: "Session" })).toBeTruthy();
  expect(screen.queryByRole("region", { name: "Terminal" })).toBeNull();
  expect(JSON.parse(on.settings.read("aviary.settings")!)).toMatchObject({
    panels: "",
    closed: {},
    sizes: {},
    width: "full",
  });
  await user.click(chat.getByRole("button", { name: "Terminal" }));
  expect(await screen.findByText("Connected")).toBeTruthy();
  expect(sockets).toHaveLength(1);
});

test.each([false, true])(
  "review all edits only on demand, including later pages (failure %s)",
  async (fail) => {
    const user = userEvent.setup();
    const diff = (path: string, old_text: string, new_text: string) => ({
      type: "diff",
      path,
      old_text,
      new_text,
    });
    const call = (id: string, ...content: ReturnType<typeof diff>[]) => ({
      type: "tool_call",
      status: "completed",
      id,
      content,
    });
    const middle = "intermediate".repeat(550);
    const body = JSON.stringify(diff("a.ts", "original", middle)) + "\n";
    const source = {
      turn_id: "long",
      item: 1,
      field: "content",
      format: "blocks",
      generation: 7,
      end: body.length,
    };
    const requests: string[] = [];
    open(ledger, {
      send: async (input, init) => {
        const url = new URL(String(input));
        if (url.pathname.endsWith("/turns"))
          return Response.json({
            turns: [
              {
                id: "long",
                state: "completed",
                created_at: "2025-01-01T00:00:00Z",
                seq: 1,
                message: {
                  role: "ROLE_USER",
                  messageId: "m",
                  parts: [{ text: "Review my edits" }],
                },
                revision: 9,
                next_item: 2,
                items: [call("1"), call("2", diff("b.ts", "before", "after"))],
                excerpts: [
                  source,
                  { ...source, field: "input", format: "json" },
                ],
              },
            ],
          });
        if (url.pathname.endsWith("/long/items")) {
          requests.push(
            "items:" +
              url.searchParams.get("after") +
              ":" +
              url.searchParams.get("revision"),
          );
          return Response.json({
            revision: 9,
            items: [
              call("3", diff("a.ts", middle, "final")),
              call("4", diff("later.ts", "", "created")),
              {
                ...call("5"),
                content: [
                  {
                    type: "diff",
                    changes: [
                      {
                        operation: "move",
                        oldPath: "/old.ts",
                        path: "/new.ts",
                      },
                    ],
                  },
                ],
              },
            ],
          });
        }
        if (url.pathname.endsWith("/long/source")) {
          requests.push(
            url.searchParams.get("field") +
              ":" +
              url.searchParams.get("generation"),
          );
          return fail
            ? new Response(null, { status: 409 })
            : new Response(body);
        }
        return exampleFetch(input, init);
      },
    });
    await screen.findByText("Review my edits");
    await waitFor(() => expect(requests).toEqual(["items:2:9"]));
    await user.click(await screen.findByRole("button", { name: /^Changes/ }));
    const panel = within(
      await screen.findByRole("region", { name: "Changes" }),
    );
    if (fail) {
      expect(await panel.findByRole("alert")).toBeTruthy();
      expect(panel.queryByText("b.ts")).toBeNull();
    } else {
      await panel.findByRole("button", { name: /Open a\.ts in workspace/ });
      expect(
        panel.getByRole("button", { name: /Open b\.ts in workspace/ }),
      ).toBeTruthy();
      expect(
        panel.getByRole("button", { name: /Open later\.ts in workspace/ }),
      ).toBeTruthy();
      expect(
        panel.getByText("Moved from /old.ts · Line changes unavailable"),
      ).toBeTruthy();
      expect(panel.queryByText("No net line changes")).toBeNull();
      expect(panel.getByText(/original/)).toBeTruthy();
      expect(panel.getByText(/final/)).toBeTruthy();
      expect(panel.queryByText(/intermediate/)).toBeNull();
      expect(requests).toEqual(["items:2:9", "content:7"]);
    }
    expect(panel.queryByText("No changes")).toBeNull();
  },
);

test("a turn that is chosen shows neither the changes nor the search of the last one while it is read", async () => {
  const user = userEvent.setup();
  const release: Record<string, () => void> = {};
  const body = (name: string) =>
    [1, 2, 3, 4, 5, 6]
      .map((at) => ({
        type: "diff",
        path: `${name}${at}.ts`,
        old_text: "old",
        new_text: name,
      }))
      .map((block) => JSON.stringify(block) + "\n")
      .join("");
  const turn = (seq: number, id: string) => ({
    id,
    seq,
    state: "completed",
    created_at: "2025-01-01T00:00:00Z",
    message: { role: "ROLE_USER", messageId: id, parts: [{ text: id }] },
    items: [{ type: "tool_call", status: "completed", id }],
    excerpts: [
      {
        turn_id: id,
        item: 1,
        field: "content",
        format: "blocks",
        generation: 1,
        end: body(id).length,
      },
    ],
  });
  open(ledger, {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/turns"))
        return Response.json({ turns: [turn(2, "second"), turn(1, "first")] });
      const id = /(first|second)\/source$/.exec(url.pathname)?.[1];
      if (!id) return exampleFetch(input, init);
      await new Promise<void>((resolve) => (release[id] = resolve));
      return new Response(body(id));
    },
  });
  await user.click(await screen.findByRole("button", { name: /^Changes/ }));
  const panel = within(await screen.findByRole("region", { name: "Changes" }));
  const history = () =>
    panel.getByRole("button", { name: "Choose a turn to review" });
  await waitFor(() => release.second!());
  await panel.findByText("6 / 6");
  await user.type(panel.getByRole("searchbox"), "second1");
  expect(panel.getByText("1 / 6")).toBeTruthy();

  await user.click(history());
  await user.click(await screen.findByRole("button", { name: /Turn #1 ·/ }));
  expect(await panel.findByText("Checking for changes…")).toBeTruthy();
  expect(history().textContent).toBe("Turn #1");
  expect(panel.queryByText("second1.ts")).toBeNull();
  await waitFor(() => release.first!());
  expect(await panel.findByText("6 / 6")).toBeTruthy();
  expect(panel.getByRole<HTMLInputElement>("searchbox").value).toBe("");
});

test("counts what the last turn changed once that is read, and never an earlier one's in its place", async () => {
  // All that is drawn is in view.
  vi.stubGlobal("IntersectionObserver", undefined);
  const change = (path: string) => ({
    type: "diff",
    path,
    old_text: "old",
    new_text: "new",
  });
  const left = [change("a.ts"), change("b.ts")]
    .map((block) => JSON.stringify(block) + "\n")
    .join("");
  const turn = (seq: number, more: object) => ({
    id: `t${seq}`,
    seq,
    state: "completed",
    created_at: "2025-01-01T00:00:00Z",
    message: { role: "ROLE_USER", messageId: `m${seq}`, parts: [] },
    ...more,
  });
  const call = { type: "tool_call", status: "completed", id: "1" };
  let release: (() => void) | undefined;
  open(ledger, {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/turns"))
        return Response.json({
          turns: [
            turn(2, {
              items: [call],
              excerpts: [
                {
                  turn_id: "t2",
                  item: 1,
                  field: "content",
                  format: "blocks",
                  generation: 1,
                  end: left.length,
                },
              ],
            }),
            turn(1, {
              items: [{ ...call, kind: "edit", content: [change("c.ts")] }],
            }),
          ],
        });
      if (!url.pathname.endsWith("/t2/source"))
        return exampleFetch(input, init);
      await new Promise<void>((resolve) => (release = resolve));
      return new Response(left);
    },
  });
  expect(await screen.findByRole("button", { name: /^c\.ts/ })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Changes" })).toBeTruthy();
  await waitFor(() => release!());
  expect(await screen.findByRole("button", { name: "Changes 2" })).toBeTruthy();
});
