import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { printed } from "../../../client/work.ts";
import type { Read } from "../background.ts";
import { Earlier } from "../Earlier.tsx";
import type { Screen } from "./screen.ts";
import { Find, Latest } from "./ScreenTools.tsx";
import terminal from "./Terminal.module.css";
import styles from "./Background.module.css";

const cursorAway = new TextEncoder().encode("\x1b[?25l");

// What a command printed, as a terminal shows it. onScreen is told the
// screen that shows it, once there is one.
export function Output({
  read,
  over,
  truncated,
  finding,
  onFindClose,
  onScreen,
  onEarlier,
}: {
  read: Read;
  over: boolean;
  truncated: boolean;
  finding: boolean;
  onFindClose: () => void;
  onScreen: (screen?: Screen) => void;
  onEarlier: () => Promise<void>;
}) {
  const host = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const [screen, setScreen] = useState<Screen>();
  useEffect(() => {
    let shown: Screen | undefined;
    let gone = false;
    // The code of the screen is read when one first shows.
    void import("./screen.ts")
      .then(({ screenIn }) => screenIn(host.current!))
      .then((made) => {
        if (gone) return made.dispose();
        shown = made;
        setScreen(made);
        onScreen(made);
      });
    return () => {
      gone = true;
      shown?.dispose();
      onScreen(undefined);
    };
  }, [onScreen]);

  // The screen goes on from what it shows, unless earlier output comes
  // before that.
  const wrote = useRef<{ first: number; last: number }>(undefined);
  useLayoutEffect(() => {
    if (!screen || read.first === undefined || read.last === undefined) return;
    const had = wrote.current;
    const goesOn = had && read.first >= had.first;
    const output = read.events
      .filter(({ seq }) => !goesOn || seq > had.last)
      .flatMap((event) => printed(event) ?? []);
    wrote.current = { first: read.first, last: read.last };
    const anew = output.findLastIndex((piece) => piece.anew);
    if (goesOn && anew < 0) {
      for (const { bytes } of output) screen.write(bytes);
      return;
    }
    screen.replace([
      cursorAway,
      ...output.slice(Math.max(anew, 0)).map(({ bytes }) => bytes),
    ]);
  }, [screen, read]);

  const silent =
    !truncated &&
    !read.earlier &&
    !read.events.some((event) => printed(event)?.bytes.length);
  return (
    <>
      {finding && screen && (
        <Find
          label="Find in output"
          screen={screen}
          input={search}
          close={onFindClose}
        />
      )}
      {read.earlier && !screen?.full && (
        <Earlier what="output" onRead={onEarlier} />
      )}
      <div className={terminal.console}>
        <div
          ref={host}
          className={`${terminal.screen} ${styles.output}`}
          role="log"
          aria-label="Output"
        />
        {silent && (
          <p className={styles.silent}>
            {over ? "No output" : "No output yet"}
          </p>
        )}
        {screen && <Latest screen={screen} />}
      </div>
    </>
  );
}
