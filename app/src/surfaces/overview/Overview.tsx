import {
  useInfiniteQuery,
  useQuery,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Link, useParams } from "@tanstack/react-router";
import { ChevronRight } from "lucide-react";
import { useEffect, useState } from "react";
import type { Approval, Session } from "../../client/api.ts";
import { Panel } from "../../shell/Panel.tsx";
import { useApi, useMe, useTalk } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Mark } from "../../ui/Mark.tsx";
import { Segmented } from "../../ui/Segmented.tsx";
import { agentsQuery } from "../agents/queries.ts";
import { Ask } from "../chat/Ask.tsx";
import { sessionsQuery } from "../chat/queries.ts";
import { daysAgo } from "../chat/when.ts";
import {
  ago,
  type Counted,
  counted,
  type Happened,
  happened,
  type State,
} from "./counts.ts";
import styles from "./Overview.module.css";

// How many of the sessions that were active last the overview reads at
// most, and how far back.
const most = 200;

const filters = [
  { value: "all", name: "All" },
  { value: "needs", name: "Needs you" },
  { value: "failed", name: "Failed" },
  { value: "ended", name: "Ended" },
] as const;

// What goes on in a space: how many sessions need the person, run, are
// open and ended today, the agents with a tick for each of their sessions,
// and what happened last in the sessions. It counts the sessions that were
// active within a day, as many as it reads at most, and takes how many
// each agent has open from the server, which counts them all.
export function Overview() {
  const { space } = useParams({ from: "/window/s/$space/overview" });
  const api = useApi();
  const me = useMe();
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const read = useInfiniteQuery(sessionsQuery(api, space, false, [], "both"));
  const sessions = (read.data?.pages ?? []).flatMap((page) => page.sessions);
  // More of them are read until they reach back a day.
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = read;
  const oldest = sessions.at(-1)?.active_at;
  useEffect(() => {
    if (
      hasNextPage &&
      !isFetchingNextPage &&
      sessions.length < most &&
      oldest !== undefined &&
      daysAgo(oldest) < 1
    ) {
      void fetchNextPage();
    }
  }, [hasNextPage, isFetchingNextPage, fetchNextPage, sessions.length, oldest]);

  const acts = (session: Session) => actsIn(me, session);
  const rows = counted(agents, sessions, acts);
  const sum = (of: (row: Counted) => number) =>
    rows.reduce((total, row) => total + of(row), 0);
  const [filter, setFilter] =
    useState<(typeof filters)[number]["value"]>("all");
  const told = happened(sessions, acts).filter(
    ({ state }) => filter === "all" || state === filter,
  );
  const names = new Map(agents.map((agent) => [agent.id, agent.name]));
  // The sessions that wait for the person, the one that waited longest
  // first.
  const needing = sessions
    .filter((session) => !session.ended_at && session.last_turn?.waiting)
    .filter(acts)
    .toReversed();
  return (
    <Panel title="Overview">
      <div className={styles.overview}>
        <dl className={styles.stats}>
          <Stat name="Need you" count={sum((row) => row.needs)} dot="waiting" />
          <Stat
            name="Running"
            count={sum((row) => row.running)}
            dot="running"
          />
          <Stat
            name="Open sessions"
            count={sum((row) => row.agent.open_sessions ?? 0)}
          />
          <Stat name="Ended today" count={sum((row) => row.ended)} />
        </dl>
        <div className={styles.grid}>
          <section aria-label="Agents">
            <header className={styles.head}>
              <h2>Agents</h2>
              <span>{agents.length}</span>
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
          <div className={styles.beside}>
            {needing.length > 0 && (
              <section aria-label="Needs you" className={styles.needing}>
                <header className={styles.head}>
                  <h2>Needs you</h2>
                  <span>{needing.length}</span>
                </header>
                <ul className={styles.needs}>
                  {needing.map((session) => (
                    <Waits
                      key={session.id}
                      space={space}
                      session={session}
                      agent={names.get(session.agent_id) ?? ""}
                    />
                  ))}
                </ul>
              </section>
            )}
            <section aria-label="Activity">
              <header className={styles.head}>
                <h2>Activity</h2>
                <span className={styles.tools}>
                  <Segmented
                    small
                    label="Which activity"
                    value={filter}
                    choices={filters}
                    onChange={setFilter}
                  />
                </span>
              </header>
              {told.length === 0 ? (
                <p className={styles.none}>
                  {read.isPending ? "Loading" : "Nothing"}
                </p>
              ) : (
                <ol className={styles.activity}>
                  {folded(told).map((entry) =>
                    "count" in entry ? (
                      <li key={entry.first} className={styles.fold}>
                        <span />
                        <span />
                        <span>{entry.count} turns ended</span>
                        <span />
                      </li>
                    ) : (
                      <Event
                        key={entry.session.id}
                        space={space}
                        entry={entry}
                        agent={names.get(entry.session.agent_id) ?? ""}
                      />
                    ),
                  )}
                </ol>
              )}
            </section>
          </div>
        </div>
      </div>
    </Panel>
  );
}

// A session that waits for the person's answer: what its turn asks, with
// the answers to give here. It reads the session's newest turns for the
// one that waits.
function Waits({
  space,
  session,
  agent,
}: {
  space: string;
  session: Session;
  agent: string;
}) {
  const api = useApi();
  const talk = useTalk();
  const turns = useQuery({
    queryKey: ["waiting", session.id, session.last_turn?.id],
    queryFn: ({ signal }) => api.turns(session.id, undefined, signal),
  });
  const turn = turns.data?.find((other) => other.waiting);
  const request = turn?.items?.find(
    (item): item is Approval =>
      item.type === "approval" && item.outcome === undefined,
  );
  return (
    <li>
      <p>
        <b>{agent}</b>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          {session.title || "Untitled"}
        </Link>
        <span className={styles.time}>{ago(session.active_at)}</span>
      </p>
      {turn && request && (
        <Ask
          request={request}
          onAnswer={(option) =>
            talk.answer(
              session.agent_id,
              session.id,
              turn.id,
              request.id,
              option,
            )
          }
        />
      )}
    </li>
  );
}

// One of the numbers at the top, over what it counts.
function Stat({
  name,
  count,
  dot,
}: {
  name: string;
  count: number;
  dot?: "waiting" | "running";
}) {
  return (
    <div>
      <dd>{count}</dd>
      <dt>
        {dot === "waiting" && <Dot state="waiting" silent />}
        {dot === "running" && <i className={styles.runs} />}
        {name}
      </dt>
    </div>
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

// What is told of what happened: one that is plain is told with those
// around it, as how many they are.
function folded(
  told: Happened[],
): (Happened | { count: number; first: string })[] {
  const entries: (Happened | { count: number; first: string })[] = [];
  for (const entry of told) {
    const last = entries.at(-1);
    if (!entry.plain) entries.push(entry);
    else if (last && "count" in last) last.count++;
    else entries.push({ count: 1, first: entry.session.id });
  }
  // One alone is told as itself.
  return entries.map((entry) =>
    "count" in entry && entry.count === 1
      ? told.find((other) => other.session.id === entry.first)!
      : entry,
  );
}

const says: Record<State, string> = {
  needs: "waits for you",
  waits: "waits for an answer",
  running: "runs",
  queued: "waits in the queue",
  failed: "failed",
  idle: "ended its turn",
  ended: "ended",
};

// What happened last in a session, in a line: how it is, its agent, the
// session by its title with what happened, and when. It leads to the
// session.
function Event({
  space,
  entry: { session, state, at },
  agent,
}: {
  space: string;
  entry: Happened;
  agent: string;
}) {
  const failure = session.last_turn?.failure;
  return (
    <li>
      <span className={styles.glyph}>
        {state === "needs" ? (
          <Dot state="waiting" silent />
        ) : state === "running" ? (
          <Dot state="running" silent />
        ) : state === "failed" ? (
          <Dot state="failed" silent />
        ) : state === "queued" || state === "waits" ? (
          <Dot state="queued" silent />
        ) : (
          <i data-state={state} />
        )}
      </span>
      <span className={styles.agent}>{agent}</span>
      <span className={styles.what}>
        <Link
          to="/s/$space/chat/$session"
          params={{ space, session: session.id }}
        >
          <b>{session.title || "Untitled"}</b>
        </Link>{" "}
        {state === "waits" && session.owner?.name
          ? `waits for ${session.owner.name}`
          : state === "ended" && session.end_reason === "expired"
            ? "expired"
            : says[state]}
        {state === "failed" && (failure?.message ?? failure?.reason) && (
          <span className={styles.sub}>
            {failure?.message ?? failure?.reason}
          </span>
        )}
        {state === "needs" && (
          <Link
            to="/s/$space/chat/$session"
            params={{ space, session: session.id }}
            className={styles.review}
          >
            Review
            <Icon glyph={ChevronRight} size={14} />
          </Link>
        )}
      </span>
      <span className={styles.time}>{ago(at)}</span>
    </li>
  );
}
