import { Link } from "@tanstack/react-router";
import { Dot } from "../../ui/Dot.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { ago, type Counted, type State } from "./counts.ts";
import styles from "./Overview.module.css";

// The agents of the space, a line each, with a tick for each of their
// sessions, under a legend of what the ticks tell. count is how many
// agents the space has.
export function AgentTicks({
  rows,
  count,
}: {
  rows: Counted[];
  count: number;
}) {
  return (
    <section aria-label="Agents">
      <header className={styles.head}>
        <h2>Agents</h2>
        <span>{count}</span>
        {rows.length > 0 && (
          <p className={styles.legend} aria-hidden>
            <span>
              <i data-state="ended" />
              Ended today
            </span>
            <span>
              <i data-state="idle" />
              Open
            </span>
            <span>
              <i data-state="queued" />
              Waits
            </span>
            <span>
              <i data-state="running" />
              Running
            </span>
            <span>
              <i data-state="needs" />
              Needs you
            </span>
          </p>
        )}
      </header>
      {rows.length === 0 ? (
        <p className={styles.none}>No agents</p>
      ) : (
        <ul className={styles.agents}>
          {rows.map((row) => (
            <AgentRow key={row.agent.id} row={row} />
          ))}
        </ul>
      )}
    </section>
  );
}

// An agent in a line: what it is, a tick for each of its sessions, how
// many are open, what goes on with it, and when it was active last.
function AgentRow({ row }: { row: Counted }) {
  const { agent, needs, waits, running, queued, idle, ended, active } = row;
  const open = agent.open_sessions ?? 0;
  // A tick a session: those that ended today, then the open ones, the
  // more that goes on with them the later.
  const ticks: [State, number][] = [
    ["ended", ended],
    ["idle", idle],
    ["queued", queued + waits],
    ["running", running],
    ["needs", needs],
  ];
  const going = [
    running > 0 && `${running} running`,
    queued > 0 && `${queued} queued`,
    waits > 0 && `${waits} waiting`,
  ].filter(Boolean);
  return (
    <li>
      <Link
        to="/s/$space/agents/$agent"
        params={{ space: agent.space, agent: agent.id }}
      >
        <span className={styles.who}>
          <Mark name={agent.name} />
          <span>
            <b>{agent.name}</b>
            <span>
              {agent.harness} · {agent.model}
            </span>
          </span>
        </span>
        <span className={styles.ticks} aria-hidden>
          {ticks.flatMap(([state, count]) =>
            Array.from({ length: count }, (_, nth) => (
              <i key={`${state}${nth}`} data-state={state} />
            )),
          )}
        </span>
        <span className={styles.open}>
          {open > 0 ? (
            <>
              <b>{open}</b> open
            </>
          ) : (
            "—"
          )}
        </span>
        <span className={styles.goes}>
          {needs > 0 ? (
            <span className={styles.badge}>
              <Dot state="waiting" silent />
              Needs you
            </span>
          ) : going.length > 0 ? (
            <>
              {running > 0 ? (
                <i className={styles.runs} />
              ) : (
                <Dot state="queued" silent />
              )}
              {going.join(", ")}
            </>
          ) : (
            "Idle"
          )}
        </span>
        <span className={styles.time}>{active ? ago(active) : ""}</span>
      </Link>
    </li>
  );
}
