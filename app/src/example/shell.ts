// A shell of the example installation, as the API runs one in a session's
// sandbox over a socket that speaks Kubernetes' exec protocol: it knows a
// few commands, enough to see a terminal work.
import type { Socket } from "../platform/platform.ts";

const prompt = "\x1b[32magent@sandbox\x1b[0m:\x1b[1m~/workspace\x1b[0m$ ";

// What the commands that it knows print.
const printed: Record<string, string> = {
  pwd: "/home/workspace",
  whoami: "agent",
  ls: "README.md  go.mod  logs  webhooks",
  "ls webhooks": "sender.go  sender_test.go",
  "git status --short": " M webhooks/sender.go\r\n?? webhooks/sender_test.go",
  "go test ./webhooks/...": "ok  \texample.com/shop/webhooks\t2.104s",
};

// Opens the socket of a shell, which the app holds as it holds a
// WebSocket.
export function exampleShell(): Socket {
  const events = new EventTarget();
  const encoder = new TextEncoder();
  let state = 0;
  let line = "";
  // Sends the app a message of the protocol: its channel, and then what
  // it tells.
  const tell = (channel: number, text: string) => {
    const told = encoder.encode(text);
    const message = new Uint8Array(told.length + 1);
    message[0] = channel;
    message.set(told, 1);
    events.dispatchEvent(new MessageEvent("message", { data: message.buffer }));
  };
  const print = (text: string) => tell(1, text);
  const close = (reason = "") => {
    if (state === 3) return;
    state = 3;
    events.dispatchEvent(new CloseEvent("close", { code: 1000, reason }));
  };
  // Runs the line that the person entered.
  const run = () => {
    const command = line.trim();
    line = "";
    print("\r\n");
    if (command === "exit") {
      tell(3, JSON.stringify({ status: "Success" }));
      return close();
    }
    if (command === "clear") print("\x1b[2J\x1b[H");
    else if (command.startsWith("echo ")) print(`${command.slice(5)}\r\n`);
    else if (command in printed) print(`${printed[command]}\r\n`);
    else if (command) print(`sh: ${command.split(" ")[0]}: not found\r\n`);
    print(prompt);
  };
  // It opens a moment later, as a socket does: what holds it hears of it.
  setTimeout(() => {
    if (state !== 0) return;
    state = 1;
    events.dispatchEvent(new Event("open"));
    print(prompt);
  });
  return {
    binaryType: "arraybuffer",
    get readyState() {
      return state;
    },
    addEventListener: events.addEventListener.bind(events),
    close: () => close(),
    send(message) {
      const bytes = new Uint8Array(message as ArrayBuffer);
      // Only what the person types: the size of the terminal changes
      // nothing here.
      if (bytes[0] !== 0) return;
      for (const key of new TextDecoder().decode(bytes.subarray(1))) {
        if (key === "\r") run();
        else if (key === "\x7f") {
          if (line) {
            line = line.slice(0, -1);
            print("\b \b");
          }
        } else if (key === "\x03") {
          line = "";
          print(`^C\r\n${prompt}`);
        } else if (key === "\x04") {
          if (!line) {
            line = "exit";
            run();
          }
        } else if (key >= " ") {
          line += key;
          print(key);
        }
      }
    },
  } as Socket;
}
