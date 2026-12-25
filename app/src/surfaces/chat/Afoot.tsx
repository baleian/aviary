import { Bot, ChevronRight, SquareTerminal } from "lucide-react";
import type { Work } from "../../client/api.ts";
import { usePanel } from "../../shell/workspace/arrangement.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { useNow } from "../../ui/now.ts";
import { lasted } from "../../ui/when.ts";
import styles from "./Afoot.module.css";
import { nameOf } from "./background.ts";
import { useContext } from "./events.ts";
import { usePointed } from "./pointed.ts";

// How full the context is, of 100, for the person to be told.
const nearlyFull = 80;

// What the person should know of the session as they write in it, over the
// composer: the work that goes on beside the turns, and that the context is
// nearly full. Each opens the panel that tells more. purposeOf tells what a
// command is for, if that is known.
export function Afoot({
  session,
  work,
  purposeOf,
}: {
  session: string;
  work: readonly Work[];
  purposeOf: (work: Work) => string | undefined;
}) {
  const [, , showWork] = usePanel("background");
  const [, , showSession] = usePanel("session");
  const [, point] = usePointed(session, "background");
  const context = useContext(session);
  const full = context?.size ? (100 * context.used) / context.size : 0;
  const [one] = work;
  const waiting = work.filter(({ state }) => state === "waiting").length;
  const running = work.length - waiting;
  if (!one && full < nearlyFull) return null;
  return (
    <div className={styles.afoot}>
      {one && (
        <button
          type="button"
          className={styles.work}
          onClick={() => {
            point(work.length === 1 ? one.id : undefined);
            showWork();
          }}
        >
          <Dot state={waiting ? "waiting" : "background"} silent />
          {work.length === 1 ? (
            <>
              <span>
                {waiting
                  ? "Needs input in background"
                  : "Running in background"}
              </span>
              <Name work={one} purpose={purposeOf(one)} />
              <Since from={one.started_at} />
            </>
          ) : (
            <>
              <span>
                {[
                  running > 0 && `${running} running in background`,
                  waiting > 0 &&
                    `${waiting} ${waiting === 1 ? "needs" : "need"} input`,
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </span>
              <span className={styles.names}>
                {work.map((each) => (
                  <Name key={each.id} work={each} purpose={purposeOf(each)} />
                ))}
              </span>
            </>
          )}
          <Icon glyph={ChevronRight} size={14} />
        </button>
      )}
      {full >= nearlyFull && (
        <button type="button" className={styles.context} onClick={showSession}>
          Context {Math.min(100, Math.round(full))}% full
        </button>
      )}
    </div>
  );
}

function Name({ work, purpose }: { work: Work; purpose?: string }) {
  const terminal = work.kind === "terminal";
  const name = nameOf(work);
  return (
    <span className={styles.name} title={purpose && name}>
      <Icon glyph={terminal ? SquareTerminal : Bot} size={14} />
      <span data-code={(terminal && !purpose) || undefined}>
        {purpose ?? name}
      </span>
    </span>
  );
}

function Since({ from }: { from: string }) {
  return <time dateTime={from}>{lasted(from, useNow())}</time>;
}
