import { type Ended, Shell } from "../../../client/shell.ts";
import type { Socket } from "../../../platform/platform.ts";
import type { Screen } from "./screen.ts";

// How the terminal of a session is: its shell is being opened, runs, or
// has ended, and then how. ran tells whether the shell has run at all.
export interface Terminal {
  state: "opening" | "open" | "ended";
  ran: boolean;
  ended?: Ended;
}

// The terminal of a session, as the window holds it.
interface Held {
  told: Terminal;
  // The shell, while it is being opened or runs.
  shell?: Shell;
  // What the screen draws in. A panel that shows the terminal takes it in.
  host: HTMLElement;
  screen?: Screen;
  // Whether the code of the screen is being read.
  reading: boolean;
  // What the shell printed before there was a screen.
  printed: Uint8Array[];
  // Whether the person is to type on the screen once it is there.
  focus: boolean;
  // Counts the shells that were opened: what an earlier one tells is not
  // heard any more.
  shells: number;
  dropped: boolean;
}

// What hides the cursor of a screen, as a program prints it.
const cursorAway = new TextEncoder().encode("\x1b[?25l");

// Prints on the terminal's screen, once it has one.
function print(held: Held, bytes: Uint8Array) {
  if (held.screen) held.screen.write(bytes);
  else held.printed.push(bytes);
}

// The terminals of the sessions, one for each, for as long as the window
// is open: a shell in a session's sandbox goes on while the person looks at
// something else, until it ends or the server closes it, as it does one
// that has been quiet for long.
export class Terminals {
  readonly #open: (session: string) => Promise<Socket>;
  readonly #held = new Map<string, Held>();
  readonly #watching = new Set<() => void>();

  // open opens the socket of a shell in the session's sandbox.
  constructor(open: (session: string) => Promise<Socket>) {
    this.#open = open;
  }

  // Calls changed whenever a terminal changes, until the function that it
  // returns is called.
  readonly watch = (changed: () => void) => {
    this.#watching.add(changed);
    return () => void this.#watching.delete(changed);
  };

  // The terminal of the session, if it has had one.
  of(session: string): Terminal | undefined {
    return this.#held.get(session)?.told;
  }

  // The screen lives with the shell, even while its panel is closed.
  screen(session: string): Screen | undefined {
    return this.#held.get(session)?.screen;
  }

  // Opens a shell in the session's sandbox, for the person to type in,
  // unless one runs there or is being opened. A new shell has a screen
  // that is clear.
  open(session: string) {
    const held = this.#held.get(session) ?? this.#hold(session);
    held.focus = true;
    this.#focus(held);
    if (held.told.state !== "ended" || held.shell) return;
    held.screen?.reset();
    held.printed = [];
    const nth = ++held.shells;
    const tell = (told: Terminal) => {
      if (nth === held.shells && !held.dropped) this.#tell(held, told);
    };
    tell({ state: "opening", ran: false });
    this.#open(session).then(
      (socket) => {
        if (held.dropped) return socket.close();
        const shell = new Shell(socket, {
          opened: () => {
            tell({ state: "open", ran: true });
            // The shell learns how large its screen is.
            const { screen } = held;
            if (screen) shell.resize(screen.columns, screen.rows);
          },
          output: (bytes) => print(held, bytes),
          ended: (how) => {
            if (held.shell === shell) held.shell = undefined;
            // Nothing is typed on the screen of a shell that has ended.
            print(held, cursorAway);
            tell({ state: "ended", ran: held.told.ran, ended: how });
          },
        });
        held.shell = shell;
      },
      (error: unknown) =>
        tell({
          state: "ended",
          ran: false,
          ended: { why: error instanceof Error ? error.message : undefined },
        }),
    );
  }

  // Shows the session's terminal in the element, until the function that
  // it returns is called.
  show(session: string, within: HTMLElement): () => void {
    const held = this.#held.get(session);
    if (!held) return () => {};
    within.append(held.host);
    this.#focus(held);
    if (!held.screen && !held.reading) {
      held.reading = true;
      // The code of the screen is read when a terminal first shows.
      import("./screen.ts")
        .then(({ screenIn }) =>
          screenIn(held.host, {
            typed: (text) => held.shell?.type(text),
            sized: (columns, rows) => held.shell?.resize(columns, rows),
          }),
        )
        .then(
          (screen) => {
            if (held.dropped) return screen.dispose();
            held.screen = screen;
            for (const changed of this.#watching) changed();
            for (const bytes of held.printed) screen.write(bytes);
            held.printed = [];
            // A shell that runs already learns how large its screen is.
            held.shell?.resize(screen.columns, screen.rows);
            this.#focus(held);
          },
          () => {
            // Without its screen a terminal is of no use.
            held.reading = false;
            held.shell?.close();
          },
        );
    }
    return () => {
      if (held.host.parentElement === within) held.host.remove();
    };
  }

  // Has the person type on the session's terminal.
  focus(session: string) {
    this.#held.get(session)?.screen?.focus();
  }

  // Closes every shell and forgets the terminals, as when the person
  // signs out.
  closeAll() {
    for (const held of this.#held.values()) {
      held.dropped = true;
      held.shell?.close();
      held.screen?.dispose();
      held.host.remove();
    }
    this.#held.clear();
    for (const changed of this.#watching) changed();
  }

  // Has the person type on the terminal that they opened, once its screen
  // shows.
  #focus(held: Held) {
    if (!held.focus || !held.screen || !held.host.isConnected) return;
    held.focus = false;
    held.screen.focus();
  }

  #hold(session: string): Held {
    const host = document.createElement("div");
    // As large as what takes it in.
    host.style.cssText = "flex: 1; min-width: 0; min-height: 0;";
    const held: Held = {
      // Without a shell yet: what holds it opens one at once.
      told: { state: "ended", ran: false },
      host,
      reading: false,
      printed: [],
      focus: false,
      shells: 0,
      dropped: false,
    };
    this.#held.set(session, held);
    return held;
  }

  #tell(held: Held, told: Terminal) {
    held.told = told;
    for (const changed of this.#watching) changed();
  }
}
