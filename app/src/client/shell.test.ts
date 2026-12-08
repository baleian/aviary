// @vitest-environment node
import { expect, test } from "vitest";
import { exampleShell } from "../example/shell.ts";
import type { Socket } from "../platform/platform.ts";
import { type Ended, Shell, shellAddress } from "./shell.ts";

// A socket that the test holds the other end of: what was sent on it, and
// what tells the shell of the socket's events.
function socket() {
  const events = new EventTarget();
  const sent: number[][] = [];
  const held = {
    binaryType: "blob",
    readyState: 0,
    addEventListener: events.addEventListener.bind(events),
    send: (message: Uint8Array) => void sent.push([...message]),
    close: () => {},
  };
  // A message of the protocol: its channel, and what it tells.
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
    held.readyState = 3;
    events.dispatchEvent(new CloseEvent("close", { code: 1000, reason }));
  };
  return { held: held as unknown as Socket, sent, told, opened, closed };
}

// A shell over the socket, and what it told.
function over(held: Socket) {
  const log: (string | Ended)[] = [];
  const shell = new Shell(held, {
    opened: () => log.push("opened"),
    output: (bytes) => log.push(new TextDecoder().decode(bytes)),
    ended: (how) => log.push(how),
  });
  return { shell, log };
}

test("names the socket of a shell in a terminal, at the server", () => {
  expect(shellAddress("https://aviary.example.com", "a session")).toBe(
    "wss://aviary.example.com/v1/sessions/a%20session/exec?tty=true&stdin=true",
  );
  expect(shellAddress("http://localhost:8080", "s")).toMatch(/^ws:\/\//);
});

test("passes what the person types and what the command prints, each on its channel", () => {
  const { held, sent, told, opened, closed } = socket();
  const { shell, log } = over(held);
  // Nothing is sent before the socket is open.
  shell.type("ls");
  expect(sent).toEqual([]);
  opened();
  expect(held.binaryType).toBe("arraybuffer");
  shell.type("ls\r");
  shell.resize(120, 40);
  expect(sent[0]).toEqual([0, 108, 115, 13]);
  expect(new TextDecoder().decode(new Uint8Array(sent[1]!.slice(1)))).toBe(
    '{"Width":120,"Height":40}',
  );
  expect(sent[1]![0]).toBe(4);
  told(1, "README.md\r\n");
  // In a terminal the error output is output too.
  told(2, "sh: x: not found\r\n");
  // How the command ended, and then the socket closes.
  told(3, '{"status": "Success"}');
  closed();
  expect(log).toEqual([
    "opened",
    "README.md\r\n",
    "sh: x: not found\r\n",
    { code: 0 },
  ]);
});

test("says how a command ended, or why its socket closed before", () => {
  const ended = (tell: (held: ReturnType<typeof socket>) => void) => {
    const held = socket();
    const { log } = over(held.held);
    tell(held);
    return log.at(-1);
  };
  expect(
    ended(({ opened, told, closed }) => {
      opened();
      told(
        3,
        JSON.stringify({
          status: "Failure",
          message: "command terminated with non-zero exit code",
          details: { causes: [{ reason: "ExitCode", message: "2" }] },
        }),
      );
      closed();
    }),
  ).toEqual({ code: 2 });
  // The server says why it closed the socket of a command that went on.
  expect(
    ended(({ opened, closed }) => {
      opened();
      closed("the command was idle for too long");
    }),
  ).toEqual({ why: "the command was idle for too long" });
  expect(
    ended(({ opened, closed }) => {
      opened();
      closed();
    }),
  ).toEqual({ why: "The connection was lost" });
  // A socket that never opened.
  expect(ended(({ closed }) => closed())).toEqual({
    why: "The server did not open a terminal",
  });
});

test("runs a shell of the example installation", async () => {
  const { shell, log } = over(exampleShell());
  await new Promise((resolve) => setTimeout(resolve));
  shell.type("pwd\r");
  shell.type("exit\r");
  const printed = log.filter((told) => typeof told === "string").join("");
  expect(log[0]).toBe("opened");
  expect(printed).toContain("pwd\r\n/home/workspace\r\n");
  expect(log.at(-1)).toEqual({ code: 0 });
});
