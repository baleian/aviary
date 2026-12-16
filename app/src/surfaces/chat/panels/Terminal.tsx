import { useSuspenseQuery } from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  ArrowDownToLine,
  ChevronDown,
  ChevronUp,
  Search,
  SquareTerminal,
  X,
} from "lucide-react";
import { useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import type { Ended } from "../../../client/shell.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi, useMe, useTerminals } from "../../../shell/queries.ts";
import { actsIn } from "../../../shell/roles.ts";
import { Button } from "../../../ui/Button.tsx";
import { CopyButton } from "../../../ui/CopyButton.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import { sessionQuery } from "../queries.ts";
import type { Screen } from "./screen.ts";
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
  return <SessionTerminal key={id} id={id} />;
}

function SessionTerminal({ id }: { id: string }) {
  const session = useSuspenseQuery(sessionQuery(useApi(), id)).data;
  const me = useMe();
  const terminals = useTerminals();
  const terminal = useSyncExternalStore(terminals.watch, () =>
    terminals.of(id),
  );
  const view = useSyncExternalStore(terminals.watch, () =>
    terminals.screen(id),
  );
  const [finding, setFinding] = useState(false);
  const search = useRef<HTMLInputElement>(null);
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
    <Panel
      name="terminal"
      title="Terminal"
      glyph={SquareTerminal}
      tools={
        shows &&
        view && (
          <span className={styles.tools}>
            <IconButton
              label="Find in terminal"
              glyph={Search}
              pressed={finding}
              onClick={() => {
                setFinding(!finding);
                if (finding) view.focus();
              }}
            />
            <CopyButton text={() => view.output()} what="terminal output" />
          </span>
        )
      }
      state={
        terminal?.state === "opening" ? (
          <>
            <Dot state="running" silent />
            {session.sandbox === "asleep" ? "Waking the sandbox" : "Connecting"}
          </>
        ) : (
          shows && (
            <span className={styles.connection}>
              <span
                className={styles.badge}
                data-ended={terminal.state === "ended" || undefined}
              >
                <i aria-hidden />
                <span>
                  {terminal.state === "open" ? "Connected" : "Disconnected"}
                </span>
              </span>
              {view && <Dimensions screen={view} />}
            </span>
          )
        )
      }
      flat
    >
      {shows ? (
        <>
          {finding && view && (
            <Find
              screen={view}
              input={search}
              close={() => {
                setFinding(false);
                view.focus();
              }}
            />
          )}
          <div
            className={styles.console}
            onKeyDownCapture={(event) => {
              if (
                view &&
                event.key.toLowerCase() === "f" &&
                (event.metaKey || (event.ctrlKey && event.shiftKey))
              ) {
                event.preventDefault();
                event.stopPropagation();
                setFinding(true);
                search.current?.select();
              }
            }}
          >
            {/* A press beside the letters is a press on the screen too. */}
            <div
              ref={screen}
              className={styles.screen}
              onClick={() => terminals.focus(id)}
            />
            {view && <Latest screen={view} />}
          </div>
          {terminal.state === "ended" && (
            <footer className={styles.ended}>
              <span>{none ?? endedAs(terminal.ended)}</span>
              {!none && (
                <Button
                  onClick={() => {
                    setFinding(false);
                    terminals.open(id);
                  }}
                >
                  Open again
                </Button>
              )}
            </footer>
          )}
        </>
      ) : (
        <div className={styles.none}>
          <Icon glyph={SquareTerminal} size={24} />
          {(none ?? terminal?.ended) ? (
            <p>{none ?? endedAs(terminal?.ended)}</p>
          ) : (
            <p>
              Opening a shell keeps the sandbox awake. Closing this panel leaves
              the shell running.
            </p>
          )}
          {!none && (
            <Button tone="primary" onClick={() => terminals.open(id)}>
              Open a terminal
            </Button>
          )}
        </div>
      )}
    </Panel>
  );
}

function Dimensions({ screen }: { screen: Screen }) {
  const size = useSyncExternalStore(
    screen.watch,
    () => `${screen.columns} × ${screen.rows}`,
  );
  return (
    <span className={styles.dimensions} title="Columns × rows">
      {size}
    </span>
  );
}

function Latest({ screen }: { screen: Screen }) {
  const above = useSyncExternalStore(screen.watch, () => screen.aboveBottom);
  return (
    above && (
      <button
        type="button"
        className={styles.latest}
        onClick={() => screen.latest()}
      >
        <Icon glyph={ArrowDownToLine} size={14} />
        Latest output
      </button>
    )
  );
}

// Search only the current terminal's scrollback. Dismissing the bar
// removes the matches and hands keyboard input back to the shell.
function Find({
  screen,
  input,
  close,
}: {
  screen: Screen;
  input: React.RefObject<HTMLInputElement | null>;
  close: () => void;
}) {
  const [words, setWords] = useState("");
  const [{ resultCount, resultIndex }, setResults] = useState({
    resultCount: 0,
    resultIndex: -1,
  });
  useLayoutEffect(() => screen.results(setResults), [screen]);
  const move = (back: boolean) => {
    screen.find(words, back ? "previous" : "next");
    input.current?.focus();
  };
  return (
    <div
      className={styles.search}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          close();
        }
      }}
    >
      <div className={styles.field}>
        <Icon glyph={Search} size={15} />
        <input
          ref={input}
          autoFocus
          aria-label="Find in terminal"
          placeholder="Find in terminal"
          autoComplete="off"
          spellCheck={false}
          value={words}
          onChange={(e) => {
            setWords(e.currentTarget.value);
            screen.find(e.currentTarget.value, "first");
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) {
              event.preventDefault();
              move(event.shiftKey);
            }
          }}
        />
        {words && (
          <span role="status">
            {resultCount === 0
              ? "No matches"
              : resultCount >= 1000
                ? "1,000+"
                : resultIndex < 0
                  ? resultCount
                  : `${resultIndex + 1} / ${resultCount}`}
          </span>
        )}
      </div>
      <IconButton
        label="Previous match"
        glyph={ChevronUp}
        disabled={!words || !resultCount}
        onClick={() => move(true)}
      />
      <IconButton
        label="Next match"
        glyph={ChevronDown}
        disabled={!words || !resultCount}
        onClick={() => move(false)}
      />
      <IconButton label="Close search" glyph={X} onClick={close} />
    </div>
  );
}

// How a shell ended, in words: by itself, or else why.
function endedAs(ended?: Ended): string {
  const why = ended?.why;
  return why ? why[0]!.toUpperCase() + why.slice(1) : "The shell ended";
}
