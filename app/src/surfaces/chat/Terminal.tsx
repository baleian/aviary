import { useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { useLayoutEffect, useRef, useSyncExternalStore } from "react";
import type { Ended } from "../../client/shell.ts";
import { useApi, useMe, useTerminals } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Button } from "../../ui/Button.tsx";
import { Dot } from "../../ui/Dot.tsx";
import sheet from "../../ui/sheet.module.css";
import { sessionQuery } from "./queries.ts";
import styles from "./Terminal.module.css";

// A terminal in the session's sandbox: a shell, as the agent's user, for
// those who act in the session. Its shell goes on while the panel shows
// another session or is closed. A session's terminal does not open by
// itself, as a shell wakes a sandbox that sleeps and keeps it awake: the
// person opens it.
export function Terminal() {
  const { session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const session = useSuspenseQuery(sessionQuery(useApi(), id)).data;
  const me = useMe();
  const terminals = useTerminals();
  const terminal = useSyncExternalStore(terminals.watch, () =>
    terminals.of(id),
  );
  // Why no terminal opens in the session, if none does.
  const none = session.ended_at
    ? "The session has ended"
    : !actsIn(me, session)
      ? "Only the session's owner and administrators open a terminal"
      : !session.sandbox || session.sandbox === "lost"
        ? "The session has no sandbox: its next message starts one"
        : undefined;
  // The screen shows once a shell has run: what one that has ended
  // printed stays to be read.
  const shows =
    terminal !== undefined && (terminal.state !== "ended" || terminal.ran);
  const screen = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (shows && screen.current) return terminals.show(id, screen.current);
  }, [terminals, id, shows]);

  return (
    <section
      className={`${sheet.sheet} ${styles.terminal}`}
      aria-label="Terminal"
    >
      <header className={styles.head}>
        <h2>Terminal</h2>
        {terminal?.state === "opening" && (
          <span className={styles.state}>
            <Dot state="running" silent />
            {session.sandbox === "asleep" ? "Waking the sandbox" : "Connecting"}
          </span>
        )}
        {terminal?.state === "open" && (
          <span className={styles.state}>
            <i className={styles.live} aria-hidden />
            Connected
          </span>
        )}
        <span className={styles.tools}>
          <PanelTools name="terminal" />
        </span>
      </header>
      {shows ? (
        <>
          {/* A press beside the letters is a press on the screen too. */}
          <div
            ref={screen}
            className={styles.screen}
            onClick={() => terminals.focus(id)}
          />
          {terminal.state === "ended" && (
            <footer className={styles.ended}>
              <span>{none ?? endedAs(terminal.ended)}</span>
              {!none && (
                <Button onClick={() => terminals.open(id)}>Open again</Button>
              )}
            </footer>
          )}
        </>
      ) : (
        <div className={styles.none}>
          {(none ?? terminal?.ended) && (
            <p>{none ?? endedAs(terminal?.ended)}</p>
          )}
          {!none && (
            <Button onClick={() => terminals.open(id)}>Open a terminal</Button>
          )}
        </div>
      )}
    </section>
  );
}

// How a shell ended, in words: by itself, or else why.
function endedAs(ended?: Ended): string {
  const why = ended?.why;
  return why ? why[0]!.toUpperCase() + why.slice(1) : "The shell ended";
}
