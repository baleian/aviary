import { afterEach, expect, test, vi } from "vitest";
import type { Socket } from "../../../platform/platform.ts";
import { Terminals } from "./terminals.ts";
import { screens } from "./__mocks__/screen.ts";

vi.mock("./screen.ts");

// A socket that the test holds the other end of: what was sent on it,
// whether it was closed, and what tells the shell of the socket's events.
function socket() {
  const events = new EventTarget();
  const sent: string[] = [];
  const held = {
    binaryType: "blob",
    readyState: 0,
    closed: false,
    addEventListener: events.addEventListener.bind(events),
    // A message as its channel and its text.
    send: (message: Uint8Array) =>
      void sent.push(
        `${message[0]}:${new TextDecoder().decode(message.subarray(1))}`,
      ),
    close: () => closed(),
  };
  const told = (channel: number, text: string) =>
    events.dispatchEvent(
      new MessageEvent("message", {
        data: new Uint8Array([channel, ...new TextEncoder().encode(text)])
          .buffer,
      }),
    );
  const opened = () => {
    held.readyState = 1;
    events.dispatchEvent(new Event("open"));
  };
  const closed = (reason = "") => {
    if (held.closed) return;
    held.closed = true;
    held.readyState = 3;
    events.dispatchEvent(new CloseEvent("close", { code: 1000, reason }));
  };
  return { held, sent, told, opened, closed };
}

// The terminals of a window whose sockets the test holds, the newest last.
function window() {
  const sockets: ReturnType<typeof socket>[] = [];
  const terminals = new Terminals(async () => {
    sockets.push(socket());
    return sockets.at(-1)!.held as unknown as Socket;
  });
  const changes: unknown[] = [];
  terminals.watch(() => changes.push(terminals.of("a session")));
  return { terminals, sockets, changes };
}

// A panel, in the document, that shows the session's terminal.
function panel(terminals: Terminals, session = "a session") {
  const within = document.body.appendChild(document.createElement("div"));
  return { within, hide: terminals.show(session, within) };
}

afterEach(() => {
  document.body.replaceChildren();
  screens.length = 0;
});

test("opens a shell for a session, and tells how it is", async () => {
  const { terminals, sockets, changes } = window();
  expect(terminals.of("a session")).toBeUndefined();
  terminals.open("a session");
  // Not another while the first is being opened.
  terminals.open("a session");
  expect(terminals.of("a session")).toEqual({ state: "opening", ran: false });
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.opened();
  expect(terminals.of("a session")).toEqual({ state: "open", ran: true });
  terminals.open("a session");
  sockets[0]!.told(3, JSON.stringify({ status: "Success" }));
  sockets[0]!.closed();
  expect(terminals.of("a session")).toEqual({
    state: "ended",
    ran: true,
    ended: { code: 0 },
  });
  expect(sockets).toHaveLength(1);
  expect(changes).toHaveLength(3);
  expect(terminals.of("another")).toBeUndefined();
});

test("shows what the shell prints on a screen, and sends what the person types there", async () => {
  const { terminals, sockets } = window();
  terminals.open("a session");
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.opened();
  // What it prints before there is a screen shows once there is one.
  sockets[0]!.told(1, "$ ");
  const { within } = panel(terminals);
  await vi.waitFor(() => expect(within.textContent).toBe("$ "));
  const [screen] = screens;
  // The person types on the terminal that they opened.
  expect(screen!.focused).toBe(true);
  // The shell learns the size of its screen, and each size after.
  expect(sockets[0]!.sent).toEqual(['4:{"Width":80,"Height":24}']);
  screen!.resize(120, 40);
  screen!.type("ls\r");
  sockets[0]!.told(1, "ls\r\nREADME.md\r\n$ ");
  expect(sockets[0]!.sent.slice(1)).toEqual([
    '4:{"Width":120,"Height":40}',
    "0:ls\r",
  ]);
  expect(within.textContent).toBe("$ ls\r\nREADME.md\r\n$ ");
});

test("tells a shell that opens after its screen the size of the screen", async () => {
  const { terminals, sockets } = window();
  terminals.open("a session");
  panel(terminals);
  await vi.waitFor(() => expect(screens).toHaveLength(1));
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.opened();
  expect(sockets[0]!.sent).toEqual(['4:{"Width":80,"Height":24}']);
});

test("keeps the shell and its screen while no panel shows them", async () => {
  const { terminals, sockets } = window();
  terminals.open("a session");
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.opened();
  const first = panel(terminals);
  await vi.waitFor(() => expect(screens).toHaveLength(1));
  first.hide();
  expect(first.within.childElementCount).toBe(0);
  sockets[0]!.told(1, "done\r\n");
  expect(sockets[0]!.held.closed).toBe(false);
  // Another panel shows the same screen, with what was printed meanwhile.
  const second = panel(terminals);
  expect(second.within.textContent).toBe("done\r\n");
  expect(screens).toHaveLength(1);
  // A panel that was left does not take the screen from the one that has
  // it.
  first.hide();
  expect(second.within.textContent).toBe("done\r\n");
});

test("opens another shell on a clear screen after one has ended", async () => {
  const { terminals, sockets } = window();
  terminals.open("a session");
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.opened();
  const { within } = panel(terminals);
  sockets[0]!.told(1, "$ exit\r\n");
  await vi.waitFor(() => expect(within.textContent).toBe("$ exit\r\n"));
  // The server closed it, and said why.
  sockets[0]!.closed("no input or output for 5m0s");
  expect(terminals.of("a session")).toEqual({
    state: "ended",
    ran: true,
    ended: { why: "no input or output for 5m0s" },
  });
  // What it printed stays, without a cursor to type at.
  expect(within.textContent).toBe("$ exit\r\n\x1b[?25l");

  screens[0]!.focused = false;
  terminals.open("a session");
  expect(terminals.of("a session")).toEqual({ state: "opening", ran: false });
  expect(within.textContent).toBe("");
  expect(screens[0]!.focused).toBe(true);
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  sockets[1]!.opened();
  sockets[1]!.told(1, "$ ");
  screens[0]!.type("x");
  expect(within.textContent).toBe("$ ");
  expect(sockets[1]!.sent).toEqual(['4:{"Width":80,"Height":24}', "0:x"]);
  expect(sockets[0]!.sent).not.toContain("0:x");
});

test("tells that a shell did not open", async () => {
  const { terminals, sockets } = window();
  terminals.open("a session");
  await vi.waitFor(() => expect(sockets).toHaveLength(1));
  sockets[0]!.closed();
  expect(terminals.of("a session")).toEqual({
    state: "ended",
    ran: false,
    ended: { why: "The server did not open a terminal" },
  });

  // Nor one whose socket could not be asked for.
  const failing = new Terminals(async () => {
    throw new Error("The identity provider could not be reached");
  });
  failing.open("a session");
  await vi.waitFor(() =>
    expect(failing.of("a session")).toEqual({
      state: "ended",
      ran: false,
      ended: { why: "The identity provider could not be reached" },
    }),
  );
});

test("closes every shell and forgets the terminals", async () => {
  const { terminals, sockets, changes } = window();
  terminals.open("a session");
  terminals.open("another");
  await vi.waitFor(() => expect(sockets).toHaveLength(2));
  sockets[0]!.opened();
  const { within } = panel(terminals);
  await vi.waitFor(() => expect(screens).toHaveLength(1));
  changes.length = 0;
  terminals.closeAll();
  expect(sockets.map(({ held }) => held.closed)).toEqual([true, true]);
  expect(terminals.of("a session")).toBeUndefined();
  expect(terminals.of("another")).toBeUndefined();
  expect(within.childElementCount).toBe(0);
  // Those who watched are told once, of terminals that are no more.
  expect(changes).toEqual([undefined]);
});
