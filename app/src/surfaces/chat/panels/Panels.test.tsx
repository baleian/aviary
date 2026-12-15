import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { sessions } from "../../../example/sessions.ts";
import styles from "../../../shell/workspace/Workspace.module.css";
import { device, open, sidebar } from "../../../testing.tsx";
import { screens } from "./__mocks__/screen.ts";

// No terminal draws in a test: its screen is one that a test reads and
// types on.
vi.mock("./screen.ts");
afterEach(() => void (screens.length = 0));

// A session of someone else's, with an agent of the space payments, and
// one of the person's own.
const ledger = "/s/payments/chat/0193a8b0-0004-7000-8000-000200000001";
const lunch = sessions.find((other) => other.title === "점심 메뉴 추천")!;

test("tells of a session in a panel beside its conversation, which closes and opens", async () => {
  const user = userEvent.setup();
  open(ledger);
  const panel = await screen.findByRole("region", { name: "Session" });
  expect(within(panel).getByText("Asleep")).toBeTruthy();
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
    await user.click(within(panel).getByRole("button", { name: "Move" }));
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
  open("/s/platform/agents", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  await user.click(within(session).getByRole("button", { name: "Changes" }));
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

test("opens a terminal in the session's sandbox under the conversation, and again once its shell has ended", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch.id}`);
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
    within(terminal).getByText(
      "Only the session's owner and administrators open a terminal",
    ),
  ).toBeTruthy();
  expect(within(terminal).queryByRole("button", { name: /Open/ })).toBeNull();
  expect(sockets).toHaveLength(0);
});

test("keeps a session's shell while another session shows, where no terminal opens by itself", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch.id}`);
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

test("keeps an unsent message while switching panels on a narrow screen", async () => {
  // happy-dom does not lay out the split. Give its observer a phone width.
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
        const entry = {
          target,
          contentRect: new DOMRect(0, 0, 390, 760),
        } as ResizeObserverEntry;
        this.notify([entry], this);
      }
    },
  );
  const user = userEvent.setup();
  open(`/s/default/chat/${lunch.id}`);
  const tabs = within(
    await screen.findByRole("navigation", { name: "Session panels" }),
  );
  const message = () =>
    screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Message assistant",
    });
  await user.type(message(), "draft");
  const info = tabs.getByRole("button", { name: "Session" });
  await user.click(info);
  expect(info.getAttribute("aria-pressed")).toBe("true");
  expect(screen.getByRole("region", { name: "Session" })).toBeTruthy();
  await user.click(tabs.getByRole("button", { name: "Conversation" }));
  expect(message().value).toBe("draft");
});
