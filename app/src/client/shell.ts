import type { Socket } from "../platform/platform.ts";

// The protocol of the socket over which a command runs in a sandbox:
// Kubernetes' exec protocol.
export const execProtocol = "v5.channel.k8s.io";

// The channels of the protocol: each message begins with its channel.
const input = 0;
const output = 1;
const errorOutput = 2;
const status = 3;
const resize = 4;

// How a command ended: with its exit code, or else with why it has none,
// as when its socket closed before it ended.
export interface Ended {
  code?: number;
  why?: string;
}

// The address of the socket of a shell in the session's sandbox, in a
// terminal, at the server.
export function shellAddress(server: string, session: string): string {
  const address = new URL(
    `/v1/sessions/${encodeURIComponent(session)}/exec?tty=true&stdin=true`,
    server,
  );
  address.protocol = address.protocol === "https:" ? "wss:" : "ws:";
  return address.href;
}

// A command that runs in a session's sandbox, over the socket: a shell in
// a terminal. opened is called once the command runs, output with what it
// prints, and ended once, when it has ended or its socket has closed.
export class Shell {
  readonly #socket: Socket;
  readonly #encoder = new TextEncoder();

  constructor(
    socket: Socket,
    told: {
      opened: () => void;
      output: (bytes: Uint8Array) => void;
      ended: (how: Ended) => void;
    },
  ) {
    this.#socket = socket;
    socket.binaryType = "arraybuffer";
    let opened = false;
    let how: Ended | undefined;
    socket.addEventListener("open", () => {
      opened = true;
      told.opened();
    });
    socket.addEventListener("message", ({ data }) => {
      if (!(data instanceof ArrayBuffer) || data.byteLength === 0) return;
      const bytes = new Uint8Array(data);
      // In a terminal the error output comes with the output.
      if (bytes[0] === output || bytes[0] === errorOutput) {
        told.output(bytes.subarray(1));
      } else if (bytes[0] === status) {
        how = endedAs(new TextDecoder().decode(bytes.subarray(1)));
      }
    });
    socket.addEventListener("close", ({ reason }) =>
      told.ended(
        how ?? {
          // A socket that closes before the command's status says why, if
          // the server closed it. A browser does not tell why a socket
          // did not open.
          why:
            reason ||
            (opened
              ? "The connection was lost"
              : "The server did not open a terminal"),
        },
      ),
    );
  }

  // Sends the command what the person types.
  type(text: string) {
    this.#send(input, this.#encoder.encode(text));
  }

  // Tells the command the size of its terminal, in columns and rows.
  resize(columns: number, rows: number) {
    this.#send(
      resize,
      this.#encoder.encode(JSON.stringify({ Width: columns, Height: rows })),
    );
  }

  // Ends the command, with every process that it started.
  close() {
    this.#socket.close();
  }

  #send(channel: number, data: Uint8Array) {
    // Not before the socket is open, nor after it has closed.
    if (this.#socket.readyState !== 1) return;
    const message = new Uint8Array(data.length + 1);
    message[0] = channel;
    message.set(data, 1);
    this.#socket.send(message);
  }
}

// How a command ended, as the status that the protocol tells, a Status of
// Kubernetes, has it.
function endedAs(told: string): Ended {
  try {
    const ended = JSON.parse(told) as {
      status?: string;
      message?: string;
      details?: { causes?: { reason?: string; message?: string }[] };
    };
    if (ended.status === "Success") return { code: 0 };
    const code = ended.details?.causes?.find(
      (cause) => cause.reason === "ExitCode",
    )?.message;
    if (code !== undefined && /^\d+$/.test(code)) return { code: Number(code) };
    return { why: ended.message || "The command did not start" };
  } catch {
    return { why: "The command did not say how it ended" };
  }
}
