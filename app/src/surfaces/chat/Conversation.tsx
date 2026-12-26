import { Menu } from "@base-ui/react/menu";
import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  type ErrorComponentProps,
  Link,
  useParams,
} from "@tanstack/react-router";
import {
  ArrowDown,
  CircleStop,
  FileDiff,
  FolderTree,
  Activity,
  Check,
  PanelRight,
  SquareTerminal,
  type LucideIcon,
  UnfoldHorizontal,
} from "lucide-react";
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { ActionPayload } from "@a2ui/web_core";
import type { Sent } from "../../client/a2a.ts";
import { ended } from "../../client/turn.ts";
import {
  pageSize,
  type SurfaceRequest,
  type Turn,
  waitingTurn,
} from "../../client/api.ts";
import { cutsInput } from "../../client/bodies.ts";
import { Notice } from "../../shell/Notice.tsx";
import { Failure } from "../../shell/notices.tsx";
import {
  useApi,
  useDraft,
  useMe,
  useTalk,
  useTerminals,
} from "../../shell/queries.ts";
import { actsIn, isMe, manages } from "../../shell/roles.ts";
import { useSettings } from "../../shell/settings.ts";
import {
  useArrangement,
  useHead,
  usePanel,
} from "../../shell/workspace/arrangement.ts";
import { PanelTools } from "../../shell/workspace/PanelTools.tsx";
import { ToSessions } from "../../shell/Window.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { looks } from "../../ui/looks.ts";
import menu from "../../ui/menu.module.css";
import { Mark } from "../../ui/Mark.tsx";
import { useSeen } from "../../ui/seen.ts";
import sheet from "../../ui/sheet.module.css";
import { Tooltip } from "../../ui/Tooltip.tsx";
import { dayAndTime } from "../../ui/when.ts";
import { agentsQuery } from "../agents/queries.ts";
import { Afoot } from "./Afoot.tsx";
import { useBackground, useWorkActions } from "./background.ts";
import { useCalled, useCaller } from "./called.ts";
import { CalledBy, CallerMark } from "./Caller.tsx";
import { Composer } from "./Composer.tsx";
import styles from "./Conversation.module.css";
import { useReadying, useSessionEvents } from "./events.ts";
import { Pictured, Unread } from "./files/Pictured.tsx";
import {
  farTurnQuery,
  requestQuery,
  sessionQuery,
  turnsQuery,
} from "./queries.ts";
import { usePointed } from "./pointed.ts";
import { usePurposes } from "./purposes.ts";
import { Servers } from "./Servers.tsx";
import { SessionTitle } from "./SessionTitle.tsx";
import { seekTurn, useSoughtTurn, useTurns } from "./turns.ts";
import { TurnIndex } from "./TurnIndex.tsx";
import { Asking } from "./turn/Asking.tsx";
import { FollowUps } from "./turn/FollowUps.tsx";
import { useLastChanged } from "./turn/sum.ts";
import { inShort, tenseOf } from "./turn/tool.ts";
import { TurnView } from "./turn/TurnView.tsx";

// How many turns are read to get to one that another panel named. All that
// are read are read again whenever a turn ends, so one that is farther is
// read alone.
const reach = 5 * pageSize.turns;

// A session: its agent and its title, over what was said in it, the oldest
// turn first, and under that where the person writes to the agent. It opens
// at its newest turn, and reads earlier ones a page at a time.
export function Conversation() {
  const { space, session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const me = useMe();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const agents = useSuspenseQuery(agentsQuery(api, space)).data;
  const agent = agents.find((other) => other.id === session.agent_id);
  const talk = useTalk();
  const { turns, read, shown, followed, retries } = useTurns(id);
  const waiting = waitingTurn(session);
  // A long queue can push the request off the first page of history.
  // Show it above the gap until the history reaches it.
  const missing = !!waiting && !shown.some((turn) => turn.id === waiting);
  const request = useQuery({
    ...requestQuery(api, session),
    enabled: missing,
  });
  const pinned = (missing && request.data) || undefined;
  const sought = useSoughtTurn(id);
  const unread =
    !!sought && ![pinned, ...shown].some((turn) => turn?.id === sought.id);
  const far =
    unread && (sought.there || (read[0]?.seq ?? 0) - sought.seq > reach);
  const alone = useQuery(farTurnQuery(api, id, far ? sought.id : undefined));
  const named = (far && alone.data) || undefined;
  // What the history does not reach yet is shown above the gap.
  const above = [named, pinned]
    .filter((turn) => turn !== undefined)
    .sort((a, b) => a.seq - b.seq);
  useSessionEvents(space, session);
  const readying = useReadying(id);
  const { work, approvals, followUps } = useBackground(id);
  // Has them kept for the panels too, for as long as the turns show.
  const purposeOf = usePurposes(id);
  const beside = work.filter((one) => !one.ended_at);
  const responding = shown
    .flatMap((turn) => followUps[turn.id]?.works ?? [])
    .findLast((one) => !one.ended_at);
  const { stop: stopWork, answer: answerWork } = useWorkActions(id);

  // The turns that go on are followed, those of other clients too.
  const agentId = session.agent_id;
  const going = read
    .filter((turn) => !ended(turn) && !turn.waiting)
    .map((turn) => turn.id)
    .join(" ");
  useEffect(() => {
    for (const turn of going ? going.split(" ") : []) {
      void talk.follow(agentId, id, turn);
    }
  }, [talk, agentId, id, going]);

  // The session's newest turn, as the server tells it, may not be as the
  // turns were read: another client sent it or answered what it waited
  // for, or it ended while no stream told it. The turns are read again
  // then, unless a stream tells the turn, or a message is on its way.
  const queryClient = useQueryClient();
  const newest = session.last_turn;
  const told = newest
    ? `${newest.id} ${newest.state} ${Boolean(newest.waiting)}`
    : "";
  useEffect(() => {
    const [turn, state, waiting] = told.split(" ");
    const sent = (other: Turn) =>
      other.id === turn || other.id.startsWith("sending:");
    if (!turn || talk.turns(id).some(sent)) return;
    const had = queryClient
      .getQueryData(turnsQuery(api, id).queryKey)
      ?.pages.flat()
      .find((other) => other.id === turn);
    if (had?.state !== state || String(Boolean(had?.waiting)) !== waiting) {
      void queryClient.invalidateQueries({ queryKey: ["turns", id] });
    }
  }, [api, queryClient, talk, id, told]);

  // The thread stays at its end while the person is there, as more is
  // said, and where they are once they have gone up. Reading earlier turns
  // keeps what they were reading where it was: as far from the end.
  const thread = useRef<HTMLDivElement>(null);
  const atEnd = useRef(true);
  // Where the thread was last at its end. Only the person takes it above
  // that.
  const endedAt = useRef(0);
  const holdEnd = (scrolled: HTMLDivElement) => {
    scrolled.scrollTop = scrolled.scrollHeight;
    endedAt.current = scrolled.scrollTop;
  };
  // What is out of view that the person may want to get to, and in which
  // session: what asks them, or else the end.
  const [away, setAway] = useState<string>();
  const track = useCallback(
    (scrolled: HTMLDivElement) => {
      // What grew takes the end away from the person, not they from it.
      const left = scrolled.scrollTop < endedAt.current;
      atEnd.current =
        (atEnd.current && !left) ||
        scrolled.scrollHeight - scrolled.scrollTop - scrolled.clientHeight < 40;
      if (atEnd.current) endedAt.current = scrolled.scrollTop;
      const asks = scrolled.querySelector("[data-asks]");
      setAway(
        asks && unseen(asks, scrolled)
          ? `asks ${id}`
          : atEnd.current
            ? undefined
            : `end ${id}`,
      );
    },
    [id],
  );
  const jump = (turn: string, end = false) => {
    const scrolled = thread.current!;
    const article = Array.from(
      scrolled.querySelectorAll<HTMLElement>("[data-turn]"),
    ).find((node) => node.dataset.turn === turn);
    if (!article) return;
    // Only the thread moves. The surrounding panels keep their scroll positions.
    const box = article.getBoundingClientRect();
    const frame = scrolled.getBoundingClientRect();
    scrolled.scrollTop += end
      ? box.bottom - frame.bottom + 20
      : box.top - frame.top - 16;
    track(scrolled);
    // It takes the focus, which marks it, only as it is jumped to: a press
    // in a turn marks nothing.
    article.tabIndex = -1;
    article.addEventListener(
      "blur",
      () => article.removeAttribute("tabindex"),
      { once: true },
    );
    article.focus({ preventScroll: true });
  };
  const toAsk = () => {
    const scrolled = thread.current!;
    const asks = scrolled.querySelector<HTMLElement>("[data-asks]");
    if (!asks) return;
    const frame = scrolled.getBoundingClientRect();
    scrolled.scrollTop +=
      asks.getBoundingClientRect().bottom - frame.bottom + 40;
    track(scrolled);
    asks.querySelector<HTMLElement>("button, input")?.focus({
      preventScroll: true,
    });
  };
  const toEnd = () => {
    seekTurn(queryClient, id);
    const scrolled = thread.current!;
    scrolled.scrollTop = scrolled.scrollHeight;
    track(scrolled);
    scrolled.focus({ preventScroll: true });
  };
  // How far from the end the person was when they asked for earlier turns,
  // and how many pages of turns there were then.
  const asked = useRef<{ fromEnd: number; pages: number } | null>(null);
  const pages = turns.data.pages.length;
  const readEarlier = () => {
    const scrolled = thread.current!;
    asked.current = {
      fromEnd: scrolled.scrollHeight - scrolled.scrollTop,
      pages,
    };
    return turns.fetchNextPage();
  };
  const earlier = () => void readEarlier();
  // The thread reads on when its beginning comes into view, but not while a
  // turn is shown above the gap: what is read would push it out of view.
  const gap = missing || far;
  const reached = useSeen(() => {
    if (!gap && !turns.isFetchingNextPage) earlier();
  });
  useLayoutEffect(() => {
    atEnd.current = true;
    asked.current = null;
  }, [id]);
  // It stays at its end too as its size changes, as when a panel opens
  // under it, and as what it shows grows by itself, as a response that no
  // turn waits for does. height is how tall it was when that was last seen
  // to.
  const height = useRef(0);
  useEffect(() => {
    const scrolled = thread.current!;
    const sized = new ResizeObserver(() => {
      height.current = scrolled.clientHeight;
      if (atEnd.current) holdEnd(scrolled);
      if (scrolled.clientHeight) track(scrolled);
    });
    sized.observe(scrolled);
    sized.observe(scrolled.firstElementChild!);
    return () => sized.disconnect();
  }, [track]);
  useLayoutEffect(() => {
    const scrolled = thread.current!;
    if (asked.current && pages > asked.current.pages) {
      // The earlier turns are there.
      if (atEnd.current) holdEnd(scrolled);
      else scrolled.scrollTop = scrolled.scrollHeight - asked.current.fromEnd;
      asked.current = null;
    } else if (atEnd.current) {
      holdEnd(scrolled);
    }
  });

  // Another panel may name a turn that has not been read yet.
  useLayoutEffect(() => {
    if (!sought || sought.there) return;
    if (named || !unread) jump(sought.id);
    else if (far) {
      if (alone.isPending || alone.isLoadingError) return;
    } else if (turns.hasNextPage && !turns.isFetchNextPageError) {
      if (!turns.isFetchingNextPage) earlier();
      return;
    }
    seekTurn(queryClient, id, named && { ...sought, there: true });
  });

  const mine = actsIn(me, session);
  const canStop = manages(me, session);
  // On entry, land on the request instead of the queue behind it. Later
  // events leave the reader's scroll position alone.
  const opened = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (opened.current === id || (missing && request.isPending)) return;
    opened.current = id;
    if (mine && waiting && waiting !== newest?.id && atEnd.current)
      jump(waiting, true);
  });
  const running = pinned ?? shown.find((turn) => turn.state === "running");
  const next = shown.find((turn) => !ended(turn))?.id;
  const changed = useLastChanged(id, shown);
  const quarantined = shown.some((turn) => turn.execution === "quarantined");
  const busy =
    !!waiting ||
    shown.some((turn) => !ended(turn) && turn.execution !== "quarantined");
  const [info, toggleInfo] = usePanel("session");
  const [changes, toggleChanges, showChanges] = usePanel("changes");
  const [background, toggleBackground, showBackground] = usePanel("background");
  const [reviewed, pointChanges] = usePointed(id, "changes");
  const [, pointBackground] = usePointed(id, "background");
  const [terminal, toggleTerminal] = usePanel("terminal");
  const [files, toggleFiles] = usePanel("files");
  const [{ width }, change] = useSettings();
  const head = useHead("chat");
  const { narrow } = useArrangement();
  const terminals = useTerminals();
  // Whether a terminal opens in the session's sandbox.
  const shell =
    mine &&
    !session.ended_at &&
    session.sandbox !== undefined &&
    session.sandbox !== "lost";
  const draft = useDraft(id);
  // What a turn is given to act with stays the same from one drawing of
  // the conversation to the next, so that a turn that did not change is
  // not drawn again.
  const [refused, setRefused] = useState<{ id: string; why: string }>();
  const stopped = useCallback((one: string, asked: Promise<void>) => {
    setRefused(undefined);
    asked.catch((error: unknown) =>
      setRefused({
        id: one,
        why: error instanceof Error ? error.message : String(error),
      }),
    );
  }, []);
  const stop = useCallback(
    (turn: string) => stopped(turn, talk.stop(agentId, id, turn)),
    [stopped, talk, agentId, id],
  );
  // A turn that runs is what the person stops, before a response that the
  // agent began by itself.
  const stopping = running
    ? () => stop(running.id)
    : responding?.cancellable
      ? () => stopped(responding.id, stopWork(responding))
      : undefined;
  // One that has ended meanwhile, as it may just before it is asked to stop,
  // leaves nothing to tell.
  const goesOn =
    refused &&
    [running, responding, ...shown.filter((turn) => !ended(turn))].some(
      (one) => one?.id === refused.id,
    );
  const answer = useCallback(
    (turn: string, request: string, option: string) =>
      talk.answer(agentId, id, turn, request, option),
    [talk, agentId, id],
  );
  const again = useCallback(
    async (turn: Turn) => {
      atEnd.current = true;
      await talk.send(agentId, id, sent(turn));
    },
    [talk, agentId, id],
  );
  // A stream can outlive the screen that sent its message. Keep inputs
  // seen here before the server replaces them with previews.
  const [edits, setEdits] = useState(() => noEdits(id));
  const known = followed.reduce(
    keepEdit,
    edits.session === id ? edits : noEdits(id),
  );
  if (known !== edits) setEdits(known);
  const restore = useCallback(
    (turn: Turn) =>
      setEdits((saved) =>
        saved.session === id ? keepEdit(saved, turn) : saved,
      ),
    [id],
  );
  // A button that a person pressed on a surface answers the agent that waits
  // on it, or, once the surface's turn has ended, sends the next message:
  // the button's text, and its action. Either takes the surface's data, if
  // the person changed it.
  const act = useCallback(
    async (
      turn: Turn,
      surface: string,
      action: ActionPayload,
      data?: Record<string, unknown>,
    ) => {
      const text = action.userMessage ?? action.name;
      const pressed = {
        name: action.name,
        sourceComponentId: action.sourceComponentId,
        context: action.context,
      };
      if (!ended(turn)) {
        const target = turn.surface_requests?.find((q) => q.id === surface);
        if (!target) return false;
        await talk.reply(agentId, id, turn.id, {
          surface: target,
          text,
          action: pressed,
          data,
        });
        return true;
      }
      atEnd.current = true;
      const accepted = await talk.send(agentId, id, {
        text,
        act: { task: turn.id, surface, action: pressed, data },
      });
      restore(accepted);
      return false;
    },
    [talk, agentId, id, restore],
  );
  const reply = useCallback(
    (
      turn: string,
      surface: SurfaceRequest,
      text: string,
      data?: Record<string, unknown>,
    ) => talk.reply(agentId, id, turn, { surface, text, data }),
    [talk, agentId, id],
  );
  const shows = useRef({ showChanges, showBackground });
  useLayoutEffect(() => {
    shows.current = { showChanges, showBackground };
  });
  const review = useCallback(
    (turn: string) => {
      pointChanges(turn);
      shows.current.showChanges();
    },
    [pointChanges],
  );
  const openWork = useCallback(
    (one: string) => {
      pointBackground(one);
      shows.current.showBackground();
    },
    [pointBackground],
  );
  const called = useCalled(space, id, shown);
  const caller = useCaller(session.parent_session);
  const { left, missingEdits } = leftOn(shown, known.models);
  // The stream of a turn does not tell who called, as what was read does.
  const callers = new Map(
    [...above, ...read]
      .filter((turn) => turn.parent_turn)
      .map((turn) => [turn.id, turn.parent_session]),
  );
  const given = (turn: Turn) => ({
    session: id,
    turn,
    mine: !turn.sender || isMe(me, turn.sender),
    agent: agent?.name ?? "the agent",
    left: left.get(turn.id),
    stoppedBy:
      turn.cancelled_by && !isMe(me, turn.cancelled_by)
        ? (turn.cancelled_by.name ?? turn.cancelled_by.subject)
        : undefined,
    onCancel: canStop ? stop : undefined,
    onAnswer: mine ? answer : undefined,
    onAct: mine && !session.ended_at ? act : undefined,
    onReply: mine ? reply : undefined,
    reviewed: changes && reviewed === turn.id,
    onReview: review,
    subagents: called.subagents.get(turn.id),
    calls: called.calls.get(turn.id),
    onWork: openWork,
    followUps: followUps[turn.id],
  });
  const after = (turn: Turn) =>
    followUps[turn.id] && (
      <FollowUps session={id} turn={turn} all={followUps[turn.id]!} />
    );

  const panels: Toggle[] = [
    {
      label: "Changes",
      glyph: FileDiff,
      on: changes,
      count: changed,
      onClick: () => {
        // It is opened here for what it shows by itself.
        pointChanges();
        toggleChanges();
      },
    },
    {
      label: "Background",
      glyph: Activity,
      on: background,
      count: beside.length,
      onClick: () => {
        pointBackground();
        toggleBackground();
      },
    },
    ...(shell || terminal
      ? [
          {
            label: "Terminal",
            glyph: SquareTerminal,
            on: terminal,
            onClick: () => {
              // Opening the panel opens the session's terminal too, if one
              // opens there.
              if (!terminal && shell) terminals.open(id);
              toggleTerminal();
            },
          },
        ]
      : []),
    { label: "Files", glyph: FolderTree, on: files, onClick: toggleFiles },
    { label: "Session", glyph: PanelRight, on: info, onClick: toggleInfo },
  ];

  return (
    <section
      className={`${sheet.sheet} ${styles.conversation}`}
      aria-label={session.title}
      data-width={width}
    >
      <header className={styles.head} {...head}>
        <ToSessions />
        {caller && <CallerMark caller={caller} />}
        {agent && <Mark size={22} name={agent.name} />}
        <div className={styles.title}>
          <div>
            <SessionTitle
              session={session}
              space={space}
              mine={mine}
              busy={busy}
            />
          </div>
          {agent && (
            <Link
              className={styles.agent}
              to="/s/$space/agents/$agent"
              params={{ space, agent: agent.id }}
              title={`${agent.name} · ${agent.harness} · ${agent.model}`}
            >
              <span>{agent.name}</span>
              <small>
                {agent.harness} · {agent.model}
              </small>
            </Link>
          )}
        </div>
        <span className={styles.tools}>
          {canStop && !mine && stopping && (
            <IconButton label="Stop" glyph={CircleStop} onClick={stopping} />
          )}
          <TurnIndex
            key={id}
            turns={shown}
            more={turns.hasNextPage}
            loading={turns.isFetchingNextPage}
            failed={turns.isFetchNextPageError}
            earlier={earlier}
            jump={jump}
          />
          {!narrow &&
            panels.map((panel) => <PanelToggle key={panel.label} {...panel} />)}
          <PanelTools name="chat">
            {narrow ? (
              panels.map(({ label, glyph, on, count, onClick }) => (
                <Menu.CheckboxItem
                  key={label}
                  className={menu.item}
                  closeOnClick
                  checked={on}
                  onCheckedChange={onClick}
                >
                  <Icon glyph={glyph} />
                  {label}
                  <span className={menu.aside}>
                    {on ? <Icon glyph={Check} /> : count || null}
                  </span>
                </Menu.CheckboxItem>
              ))
            ) : (
              <Menu.CheckboxItem
                className={menu.item}
                checked={width === "full"}
                onCheckedChange={(full) =>
                  change({ width: full ? "full" : "column" })
                }
              >
                <Icon glyph={UnfoldHorizontal} />
                Full width
                <Menu.CheckboxItemIndicator className={menu.aside}>
                  <Icon glyph={Check} />
                </Menu.CheckboxItemIndicator>
              </Menu.CheckboxItem>
            )}
          </PanelTools>
        </span>
      </header>
      <div className={styles.history}>
        <div
          className={styles.thread}
          tabIndex={-1}
          ref={thread}
          onClickCapture={({ target, currentTarget: scrolled }) => {
            // Opening a long group is a choice to read from its first step.
            // Pause the live tail before the scrollbar or the content resizes.
            const summary =
              target instanceof Element && target.closest("summary");
            if (!summary) return;
            const top = summary.getBoundingClientRect().top;
            atEnd.current = false;
            requestAnimationFrame(() => {
              if (!scrolled.contains(summary)) return;
              scrolled.scrollTop += summary.getBoundingClientRect().top - top;
              track(scrolled);
            });
          }}
          onScroll={({ currentTarget: scrolled }) => {
            // Not the person's doing if the size changed: the thread is put
            // where it belongs once that is seen.
            if (scrolled.clientHeight !== height.current) return;
            track(scrolled);
          }}
        >
          <Pictured key={id} className={styles.column}>
            {above.map((turn) => (
              <Fragment key={turn.id}>
                {callers.has(turn.id) && (
                  <CalledBy parent={callers.get(turn.id)} />
                )}
                <TurnView {...given(turn)} />
                {after(turn)}
              </Fragment>
            ))}
            {missing && request.isError && (
              <button
                type="button"
                className={styles.earlier}
                onClick={() => request.refetch()}
              >
                Retry loading request
              </button>
            )}
            {turns.hasNextPage && (
              // Seen anew after each page, in case it is still in view.
              <Fragment key={pages}>
                {!gap && (
                  <Unread
                    read={async () => {
                      const { data } = await readEarlier();
                      // It failed, or gave way to another read of the turns.
                      if (data?.pages.length === pages)
                        throw new Error("no earlier turns were read");
                    }}
                  />
                )}
                <button
                  ref={reached}
                  type="button"
                  className={styles.earlier}
                  disabled={turns.isFetchingNextPage}
                  onClick={earlier}
                >
                  Earlier turns
                </button>
              </Fragment>
            )}
            {shown.map((turn, index) => (
              <Fragment key={turn.id}>
                {callers.has(turn.id) && (
                  <CalledBy parent={callers.get(turn.id)} />
                )}
                <TurnView
                  {...given(turn)}
                  retryItems={retries.get(turn.id)}
                  restoreInput={
                    ended(turn) &&
                    !!turn.message.referenceTaskIds?.some((id) =>
                      missingEdits.has(id),
                    ) &&
                    !known.models.has(turn.id)
                  }
                  missingEdit={missingEdits.get(turn.id)}
                  onShowEdit={missingEdits.has(turn.id) ? jump : undefined}
                  onMessage={restore}
                  next={turn.id === next}
                  readying={
                    readying?.turn === turn.id ? readying.state : undefined
                  }
                  onAgain={
                    // The newest turn, if it failed or waited too long.
                    mine &&
                    !session.ended_at &&
                    index === shown.length - 1 &&
                    (turn.state === "failed" || turn.state === "expired")
                      ? again
                      : undefined
                  }
                />
                {after(turn)}
                {forgotten(shown, index) > 0 && (
                  <p className={styles.forgotten}>
                    The agent no longer remembers{" "}
                    {forgotten(shown, index) === 1
                      ? "this turn"
                      : `these ${forgotten(shown, index)} turns`}
                  </p>
                )}
              </Fragment>
            ))}
            {approvals.length > 0 && (
              <div className={styles.asks}>
                {approvals.map((approval) => (
                  <Asking
                    key={approval.id}
                    session={id}
                    approval={approval}
                    work={work.find((one) => one.id === approval.work_id)}
                    onAnswer={mine ? answerWork : undefined}
                  />
                ))}
              </div>
            )}
          </Pictured>
        </div>
        {away === `asks ${id}` ? (
          <button type="button" className={styles.latest} onClick={toAsk}>
            <Dot state="waiting" silent />
            Needs your answer
          </button>
        ) : (
          away === `end ${id}` && (
            <button
              type="button"
              className={styles.latest}
              aria-label="Back to latest"
              onClick={toEnd}
            >
              {running && !running.waiting ? (
                <>
                  <Dot state="running" silent />
                  <span>{activity(running) ?? "Working"}</span>
                </>
              ) : (
                "Back to latest"
              )}
              <Icon glyph={ArrowDown} size={14} />
            </button>
          )
        )}
      </div>
      {far && alone.isLoadingError && (
        <p role="alert" className={styles.refused}>
          Could not load turn #{sought.seq}
          <button type="button" onClick={() => alone.refetch()}>
            Retry
          </button>
        </p>
      )}
      {goesOn && (
        <p role="alert" className={styles.refused}>
          Not stopped: {refused.why}
        </p>
      )}
      {quarantined && canStop && !session.ended_at && (
        <p className={styles.closed}>
          New messages wait until Aviary confirms that the turn stopped. You can
          end the session instead, which deletes its files.
        </p>
      )}
      {!session.ended_at && (
        <Afoot session={id} work={beside} purposeOf={purposeOf} />
      )}
      {session.ended_at ? (
        <p className={styles.closed}>
          Ended {dayAndTime(session.ended_at)}
          {agent && (
            <Link
              to="/s/$space/chat/new"
              params={{ space }}
              state={{ agent: agent.id }}
            >
              New chat with {agent.name}
            </Link>
          )}
        </p>
      ) : !mine ? (
        <p className={styles.closed}>
          Only {session.owner?.name ?? "the owner"} can write in this session
        </p>
      ) : (
        <Composer
          // What is written to a session stays with the session.
          key={id}
          draft={draft}
          agent={agent?.name ?? "the agent"}
          onSend={async (message) => {
            atEnd.current = true;
            await talk.send(session.agent_id, id, message);
          }}
          onAttach={(file, signal) =>
            api.upload(session.agent_id, file, signal)
          }
          onStop={stopping}
          lead={<Servers space={space} session={session} agent={agent} />}
        />
      )}
    </section>
  );
}

// Whether something in the thread is above or below what shows of it.
function unseen(element: Element, thread: Element) {
  const box = element.getBoundingClientRect();
  const frame = thread.getBoundingClientRect();
  return (
    frame.height > 0 &&
    (box.bottom < frame.top + 40 || box.top > frame.bottom - 40)
  );
}

// What opens a panel beside the conversation and closes it, and how many of
// what the panel shows there are.
interface Toggle {
  label: string;
  glyph: LucideIcon;
  on: boolean;
  count?: number;
  onClick: () => void;
}

// A panel that has something to show says so by its name, where the head has
// room.
function PanelToggle({ label, glyph, on, count = 0, onClick }: Toggle) {
  return (
    <Tooltip label={label}>
      <button
        type="button"
        className={styles.toggle}
        aria-label={count > 0 ? `${label} ${count}` : label}
        aria-pressed={on}
        data-counts={count > 0 || undefined}
        onClick={onClick}
      >
        <Icon glyph={glyph} />
        {count > 0 && (
          <>
            <span>{label}</span>
            <b>{count}</b>
          </>
        )}
      </button>
    </Tooltip>
  );
}

// Keep the current plan entry in view while the person reads earlier work.
// Some harnesses only report a tool call or a thought.
function activity(turn: Turn) {
  const plan = turn.items?.findLast((item) => item.type === "plan");
  const current = plan?.entries?.find(
    (entry) => entry.status === "in_progress",
  );
  if (current) return current.content;
  if (turn.waiting) return;
  const last = turn.items?.at(-1);
  if (last?.type === "thought") return "Thinking";
  if (last?.type === "tool_call" && tenseOf(last) === "going")
    return inShort(last, "going");
}

// What the turn's message said, to send it again: its text, and the files
// that it names.
function sent({ message }: Turn): Sent {
  return {
    text: message.parts.flatMap((part) => part.text ?? []).join("\n"),
    files: message.parts.flatMap((part) =>
      part.url === undefined
        ? []
        : {
            url: part.url,
            name: part.filename ?? "",
            media_type: part.mediaType,
          },
    ),
  };
}

function noEdits(session: string) {
  return { session, models: new Map<string, unknown>() };
}

// Inputs are immutable once accepted. The provisional turn has no number.
function keepEdit(saved: ReturnType<typeof noEdits>, turn: Turn) {
  if (
    !turn.seq ||
    !turn.message.referenceTaskIds?.length ||
    saved.models.has(turn.id)
  )
    return saved;
  const model = turn.message.metadata?.a2uiRendererDataModel;
  if (!model) return saved;
  return { ...saved, models: new Map(saved.models).set(turn.id, model) };
}

// What people left on the surfaces of each turn with the buttons that they
// pressed after it, by turn and by surface, in the order in which they
// pressed them: the surface's data that the message of each press carried.
function leftOn(turns: readonly Turn[], opened: ReadonlyMap<string, unknown>) {
  const missingEdits = new Map<string, Turn>();
  const left = new Map<string, Map<string, Record<string, unknown>[]>>();
  for (const turn of turns) {
    const on = turn.message.referenceTaskIds?.[0];
    if (!on || turn.seq === 0) continue;
    if (!opened.has(turn.id) && cutsInput(turn)) {
      if (!missingEdits.has(on)) missingEdits.set(on, turn);
      continue;
    }
    const model = (opened.get(turn.id) ??
      turn.message.metadata?.a2uiRendererDataModel) as
      { surfaces?: Record<string, unknown> } | undefined;
    if (!model?.surfaces) continue;
    for (const [surface, data] of Object.entries(model.surfaces)) {
      if (typeof data !== "object" || data === null) continue;
      const surfaces = left.get(on) ?? new Map();
      left.set(on, surfaces);
      const edits = surfaces.get(surface) ?? [];
      edits.push(data as Record<string, unknown>);
      surfaces.set(surface, edits);
    }
  }
  return { left, missingEdits };
}

// How many turns in a row, the last of them the one at the index, the
// agent remembers no longer: none unless the run ends there. A turn of
// which it remembers a part says so itself.
function forgotten(turns: readonly Turn[], index: number): number {
  const gone = (turn?: Turn) =>
    turn?.forgotten_at !== undefined && turn.forgotten_after === undefined;
  if (!gone(turns[index]) || gone(turns[index + 1])) return 0;
  let run = 1;
  while (gone(turns[index - run])) run++;
  return run;
}

export function NoSuchSession() {
  const { space } = useParams({ from: "/window/s/$space/chat/$session" });
  return (
    <Notice title="No such session" empty>
      <p>It does not exist, or it is in another space.</p>
      <Link to="/s/$space/chat/new" params={{ space }} {...looks()}>
        New chat
      </Link>
    </Notice>
  );
}

export function ConversationFailed({ error }: ErrorComponentProps) {
  return <Failure title="Could not load the session" error={error} />;
}
