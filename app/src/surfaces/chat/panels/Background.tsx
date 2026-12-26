import {
  useInfiniteQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  Activity,
  ArrowLeft,
  Bot,
  ChevronRight,
  CircleStop,
  Search,
  SquareTerminal,
} from "lucide-react";
import {
  type KeyboardEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { type Work, type WorkApproval, workOf } from "../../../client/api.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi, useMe } from "../../../shell/queries.ts";
import { actsIn, isMe, manages } from "../../../shell/roles.ts";
import { useArrangement } from "../../../shell/workspace/arrangement.ts";
import { CopyButton } from "../../../ui/CopyButton.tsx";
import { Find } from "../../../ui/Find.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import { few, finds } from "../../../ui/lists.ts";
import { useNow } from "../../../ui/now.ts";
import { useSeen } from "../../../ui/seen.ts";
import { dayAndTime, lasted, when } from "../../../ui/when.ts";
import {
  endedQuery,
  nameOf,
  once,
  useBackground,
  useStoppable,
  useWorkActions,
  useWorkEvents,
} from "../background.ts";
import earlierStyles from "../Earlier.module.css";
import { usePointed } from "../pointed.ts";
import { usePurposes } from "../purposes.ts";
import { sessionQuery } from "../queries.ts";
import { Asking } from "../turn/Asking.tsx";
import { Transcript } from "../turn/Transcript.tsx";
import { seekTurn } from "../turns.ts";
import { WorkState } from "../WorkState.tsx";
import styles from "./Background.module.css";
import { Output } from "./Output.tsx";
import type { Screen } from "./screen.ts";
import { Tail } from "./Tail.tsx";

// The commands and subagents of a session, which go on as its turns end:
// how each is, what it printed or did, and what stops it alone.
export function Background() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  return <SessionBackground key={session} id={session} />;
}

// How wide the panel is, in pixels, for a work to show beside the list.
const beside = 740;

function SessionBackground({ id }: { id: string }) {
  const api = useApi();
  const me = useMe();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const { work: told, approvals, tracked } = useBackground(id);
  const read = useInfiniteQuery(endedQuery(api, id));
  const pages = read.data?.pages ?? [];
  const all = once([...told, ...pages.flatMap((page) => page.work)]);
  const stops = useStops(id, manages(me, session));
  const mine = actsIn(me, session);
  const { answer } = useWorkActions(id);
  const purposeOf = usePurposes(id);

  const [wide, setWide] = useState(false);
  const sized = useCallback((element: HTMLElement | null) => {
    if (!element) return;
    const observer = new ResizeObserver(() =>
      setWide(element.clientWidth >= beside),
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // What the person chose, or until they do, the first where there is room
  // for it: it stays as others begin and end.
  const [chosen, choose] = usePointed(id, "background");
  const [first, setFirst] = useState<string>();
  // A work that has just ended is between the lists while one is read.
  const [last, setLast] = useState<Work>();
  const found = (id?: string) =>
    all.find((work) => work.id === id) ??
    (last?.id === id && read.isFetching ? last : undefined);
  const shown = found(chosen) ?? (wide ? found(first) : undefined);
  if (shown && shown !== last) setLast(shown);
  if (wide && !shown && all[0] && !all[0].ended_at) setFirst(all[0].id);
  // What has ended is folded until the person opens it or looks for a work.
  const [unfolded, unfold] = useState(false);
  const list = useRef<HTMLDivElement>(null);
  const back = () => {
    const from = chosen;
    if (shown?.ended_at) unfold(true);
    choose(undefined);
    requestAnimationFrame(() =>
      list.current
        ?.querySelector<HTMLElement>(`[data-work="${from}"]`)
        ?.focus(),
    );
  };

  const [words, seek] = useState("");
  const listed = words.trim()
    ? all.filter((work) =>
        finds(words, [
          work.title,
          work.description,
          purposeOf(work),
          work.turn_seq ? `#${work.turn_seq}` : undefined,
        ]),
      )
    : all;
  // While the person is on the works that go on, one that ends stays where
  // it is, so that what stops the next does not move under the pointer.
  const [held, hold] = useState<readonly string[]>();
  const goes = (work: Work) => !work.ended_at || held?.includes(work.id);
  const going = listed.filter(goes).toSorted((a, b) => (a.id < b.id ? -1 : 1));
  const ended = listed.filter((work) => !goes(work));
  // The list has a page of them. The server counts them all.
  const total = words.trim()
    ? ended.length
    : Math.max(pages[0]?.total ?? 0, ended.length);
  const enter = () => hold(going.map((work) => work.id));
  const older = useSeen(() => {
    if (!read.isFetchingNextPage) void read.fetchNextPage();
  });
  const rows = (works: Work[]) =>
    works.map((work) => (
      <Row
        key={work.id}
        work={work}
        purpose={purposeOf(work)}
        chosen={wide && work.id === shown?.id}
        stops={stops}
        onChoose={() => choose(work.id)}
      />
    ));
  const open = told.filter((work) => !work.ended_at).length;

  return (
    <Panel name="background" title="Background" count={open || undefined} flat>
      <div
        ref={sized}
        className={styles.background}
        data-wide={wide && !!shown}
      >
        {all.length === 0 ? (
          <Nothing
            state={
              read.isPending ? "reading" : read.isError ? "failed" : "none"
            }
            tracked={tracked ?? pages[0]?.tracked}
            retry={() => void read.refetch()}
          />
        ) : (
          <>
            {(wide || !shown) && (
              <div className={styles.list} ref={list} onKeyDown={moves}>
                {(all.length > few || words) && (
                  <div className={styles.find}>
                    <Find
                      label="Find background work"
                      placeholder="Command, subagent or #turn"
                      value={words}
                      onChange={(words) => {
                        seek(words);
                        if (words) unfold(true);
                      }}
                    />
                  </div>
                )}
                <div className={styles.rows}>
                  {going.length > 0 && (
                    <section
                      aria-label="Running"
                      onPointerEnter={enter}
                      onPointerLeave={() => hold(undefined)}
                      onFocus={({ target }) => {
                        if (!held && target.matches(":focus-visible")) enter();
                      }}
                      onBlur={({ currentTarget, relatedTarget }) => {
                        if (!currentTarget.contains(relatedTarget))
                          hold(undefined);
                      }}
                    >
                      {rows(going)}
                    </section>
                  )}
                  {ended.length > 0 && (
                    <section aria-label="Ended">
                      <h3>
                        <button
                          type="button"
                          aria-expanded={unfolded}
                          onClick={() => unfold(!unfolded)}
                        >
                          Ended <span>{total.toLocaleString("en-US")}</span>
                          <Icon glyph={ChevronRight} size={14} />
                        </button>
                      </h3>
                      {unfolded && rows(ended)}
                    </section>
                  )}
                  {listed.length === 0 && (
                    <p className={styles.note}>Nothing found</p>
                  )}
                  {read.isError && (
                    <p className={styles.note} role="alert">
                      Could not load what ended
                      <button type="button" onClick={() => void read.refetch()}>
                        Retry
                      </button>
                    </p>
                  )}
                  {unfolded && read.hasNextPage && !read.isError && (
                    <button
                      // Seen anew after each page, in case it is still in view.
                      key={pages.length}
                      ref={older}
                      type="button"
                      className={earlierStyles.earlier}
                      disabled={read.isFetchingNextPage}
                      onClick={() => void read.fetchNextPage()}
                    >
                      Show older
                    </button>
                  )}
                </div>
              </div>
            )}
            {shown && (
              <Detail
                key={shown.id}
                session={id}
                work={shown}
                purpose={purposeOf(shown)}
                approvals={approvals.filter((one) => one.work_id === shown.id)}
                stops={stops}
                onBack={wide ? undefined : back}
                onAnswer={mine ? answer : undefined}
              />
            )}
          </>
        )}
      </div>
    </Panel>
  );
}

// The arrows go from row to row of the list.
function moves(event: KeyboardEvent<HTMLElement>) {
  const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
  if (!step || event.target instanceof HTMLInputElement) return;
  const rows = [
    ...event.currentTarget.querySelectorAll<HTMLElement>("[data-work]"),
  ];
  const at = rows.findIndex((row) =>
    row.parentElement!.contains(document.activeElement),
  );
  event.preventDefault();
  rows[Math.min(Math.max(at + step, 0), rows.length - 1)]?.focus();
}

function Nothing({
  state,
  tracked,
  retry,
}: {
  state: "reading" | "failed" | "none";
  tracked?: boolean;
  retry: () => void;
}) {
  return (
    <div className={styles.none}>
      <Icon glyph={Activity} size={24} />
      {state === "reading" ? (
        <p role="status">Loading…</p>
      ) : state === "failed" ? (
        <>
          <strong role="alert">Could not load the background work</strong>
          <button type="button" onClick={retry}>
            Retry
          </button>
        </>
      ) : tracked === false ? (
        <>
          <strong>Not reported</strong>
          <p>The agent’s harness does not report its background work.</p>
        </>
      ) : (
        <>
          <strong>No background work</strong>
          <p>Commands and subagents that outlast a reply appear here.</p>
        </>
      )}
    </div>
  );
}

// What stops the works of the session, for those who may, and why it did
// not take the last request for each.
interface Stops {
  may: boolean;
  asking: ReadonlySet<string>;
  refused: ReadonlyMap<string, string>;
  stop: (work: Work) => void;
}

function useStops(session: string, may: boolean): Stops {
  const { stop } = useWorkActions(session);
  const [asking, setAsking] = useState<ReadonlySet<string>>(new Set());
  const [refused, setRefused] = useState<ReadonlyMap<string, string>>(
    new Map(),
  );
  return {
    may,
    asking,
    refused,
    stop: (work) => {
      const without = <K,>(all: Iterable<K>, other: (one: K) => boolean) =>
        [...all].filter((one) => !other(one));
      setAsking((all) => new Set(all).add(work.id));
      setRefused((all) => new Map(without(all, ([id]) => id === work.id)));
      stop(work)
        .catch((error: unknown) =>
          setRefused((all) =>
            new Map(all).set(
              work.id,
              error instanceof Error ? error.message : String(error),
            ),
          ),
        )
        .finally(() =>
          setAsking((all) => new Set(without(all, (id) => id === work.id))),
        );
    },
  };
}

// onLeave takes the focus of the keyboard as the button goes.
function Stop({
  work,
  name,
  stops,
  onLeave,
}: {
  work: Work;
  name: string;
  stops: Stops;
  onLeave: () => void;
}) {
  const stoppable = useStoppable(work);
  return (
    stops.may &&
    stoppable && (
      <IconButton
        label={`Stop ${name}`}
        glyph={CircleStop}
        disabled={stops.asking.has(work.id)}
        onClick={({ detail: clicks }) => {
          stops.stop(work);
          if (clicks === 0) onLeave();
        }}
      />
    )
  );
}

function Refused({ work, stops }: { work: Work; stops: Stops }) {
  const why = stops.refused.get(work.id);
  return (
    why && (
      <p role="alert" className={styles.refused}>
        Not stopped: {why}
      </p>
    )
  );
}

// How long the work took, or has gone on.
function Took({ work }: { work: Work }) {
  return work.ended_at ? (
    lasted(work.started_at, work.ended_at)
  ) : (
    <Going from={work.started_at} />
  );
}

function Going({ from }: { from: string }) {
  return lasted(from, useNow());
}

// purpose is what the agent said that the command is for.
function Row({
  work,
  purpose,
  chosen,
  stops,
  onChoose,
}: {
  work: Work;
  purpose?: string;
  chosen: boolean;
  stops: Stops;
  onChoose: () => void;
}) {
  const button = useRef<HTMLButtonElement>(null);
  const name = purpose ?? nameOf(work);
  const more = purpose ? work.title : work.description;
  const terminal = work.kind === "terminal";
  return (
    <div className={styles.row} aria-current={chosen || undefined}>
      <button
        ref={button}
        type="button"
        data-work={work.id}
        title={more ? `${name}\n${more}` : name}
        onClick={onChoose}
      >
        <Icon glyph={terminal ? SquareTerminal : Bot} />
        <span
          className={styles.title}
          data-code={(terminal && !purpose) || undefined}
        >
          {name}
        </span>
        <span className={styles.facts}>
          <WorkState work={work} />
          {work.turn_seq !== undefined && <span>#{work.turn_seq}</span>}
          <span>
            <Took work={work} />
          </span>
        </span>
      </button>
      {work.ended_at ? (
        <time dateTime={work.ended_at}>{when(work.ended_at)}</time>
      ) : (
        <Stop
          work={work}
          name={name}
          stops={stops}
          onLeave={() => button.current?.focus()}
        />
      )}
      <Refused work={work} stops={stops} />
    </div>
  );
}

function Detail({
  session,
  work,
  purpose,
  approvals,
  stops,
  onBack,
  onAnswer,
}: {
  session: string;
  work: Work;
  purpose?: string;
  approvals: WorkApproval[];
  stops: Stops;
  onBack?: () => void;
  onAnswer?: (approval: string, option: string) => Promise<void>;
}) {
  const client = useQueryClient();
  const { visible, focusPanel } = useArrangement();
  const { read, error, retry, ...more } = useWorkEvents(session, work);
  const [finding, setFinding] = useState(false);
  const [screen, setScreen] = useState<Screen>();
  const area = useRef<HTMLElement>(null);
  // One that opens in the place of the list takes the keyboard from it.
  const [alone] = useState(!!onBack);
  useEffect(() => {
    if (alone) area.current?.focus({ preventScroll: true });
  }, [alone]);
  const terminal = work.kind === "terminal";
  const whole = (terminal && read?.command.command) || nameOf(work);
  const name = purpose ?? whole;
  const { turn_id: turn } = work;
  const facts: ReactNode[] = [
    <WorkState key="state" work={work} />,
    work.description && work.description !== name && (
      <span key="description">{work.description}</span>
    ),
    turn && work.turn_seq !== undefined && (
      <button
        key="turn"
        type="button"
        onClick={() => {
          if (!visible.includes("chat")) focusPanel("chat");
          seekTurn(client, session, { id: turn, seq: work.turn_seq! });
        }}
      >
        Turn #{work.turn_seq}
      </button>
    ),
    <span key="began">Started {dayAndTime(work.started_at)}</span>,
    <span key="took">
      <Took work={work} />
    </span>,
    exitOf(read?.command.exitStatus),
  ];
  return (
    <section
      ref={area}
      className={styles.detail}
      aria-label={purpose ?? nameOf(work)}
      tabIndex={-1}
      onKeyDown={(event) => {
        if (event.key === "Escape" && onBack && !event.defaultPrevented)
          onBack();
      }}
    >
      <header className={styles.about}>
        <div className={styles.name}>
          {onBack && (
            <IconButton
              label="Back to all background work"
              glyph={ArrowLeft}
              onClick={onBack}
            />
          )}
          <h3 data-code={(terminal && !purpose) || undefined}>{name}</h3>
          <span className={styles.tools}>
            {terminal && screen && (
              <>
                <IconButton
                  label="Find in output"
                  glyph={Search}
                  pressed={finding}
                  onClick={() => setFinding(!finding)}
                />
                <CopyButton text={() => screen.output()} what="output" />
              </>
            )}
            <Stop
              work={work}
              name={purpose ?? nameOf(work)}
              stops={stops}
              onLeave={() => area.current?.focus()}
            />
          </span>
        </div>
        {purpose && <pre className={styles.command}>{whole}</pre>}
        <p className={styles.facts}>{facts}</p>
        {read?.command.cwd && (
          <p className={styles.more} data-code title="Working directory">
            {read.command.cwd}
          </p>
        )}
        <Requested work={work} />
        {stops.may && !work.ended_at && !work.cancellable && (
          <p className={styles.more}>
            The agent’s harness cannot stop this separately.
          </p>
        )}
        <Refused work={work} stops={stops} />
      </header>
      {error ? (
        <p className={styles.note} role="alert">
          Could not load what it did
          <button type="button" onClick={retry}>
            Retry
          </button>
        </p>
      ) : !read ? (
        <p className={styles.note} role="status">
          Loading…
        </p>
      ) : terminal ? (
        <>
          <Output
            read={read}
            over={!!work.ended_at}
            truncated={!!work.output_truncated}
            finding={finding}
            onFindClose={() => {
              setFinding(false);
              area.current?.focus();
            }}
            onScreen={setScreen}
            onEarlier={more.earlier}
          />
          {work.output_truncated && (
            <p className={styles.note} role="status">
              Later output was not kept
            </p>
          )}
        </>
      ) : (
        <Tail
          first={read.first}
          onEarlier={read.earlier ? more.earlier : undefined}
        >
          <Transcript
            work={work}
            base={workOf(session, work.id)}
            stretches={read.stretches}
          />
          {read.events.length === 0 && approvals.length === 0 && (
            <p className={styles.note}>
              {work.ended_at ? "Nothing was reported" : "Nothing reported yet"}
            </p>
          )}
          {approvals.map((approval) => (
            <div key={approval.id} className={styles.asks}>
              <Asking
                session={session}
                approval={approval}
                onAnswer={onAnswer}
              />
            </div>
          ))}
        </Tail>
      )}
    </section>
  );
}

// Who asked to stop the work, which does not tell that it stopped for that.
function Requested({ work }: { work: Work }) {
  const me = useMe();
  if (!work.cancel) return null;
  const { at, by } = work.cancel;
  return (
    <p className={styles.more}>
      Stop requested
      {by && !isMe(me, by) && ` by ${by.name ?? by.subject}`} at {when(at)}
    </p>
  );
}

// How a command ended, if its harness tells.
function exitOf(
  status?: { exitCode?: number | null; signal?: string | null } | null,
) {
  if (status?.signal) return <span key="exit">Signal {status.signal}</span>;
  if (status?.exitCode == null) return null;
  return <span key="exit">Exit code {status.exitCode}</span>;
}
