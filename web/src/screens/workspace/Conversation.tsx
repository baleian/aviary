import type { ActionPayload } from "@a2ui/web_core";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link } from "react-router";
import { ApiError } from "../../api/client.ts";
import {
  answerRequest,
  answerSurface,
  followTurn,
  joinTurn,
  noteTurn,
  olderTurns,
  sendMessage,
  stopTurn,
  suggestTitle,
  useSession,
  useTurns,
} from "../../api/conversation.ts";
import {
  controls,
  type ProjectContext,
  sessionAccess,
} from "../../api/project.ts";
import type { Tinted } from "../../api/queries.ts";
import type { Agent, Me, Session, Turn } from "../../api/types.ts";
import { sentence } from "../../lib/format.ts";
import { Blank, Empty, Loading } from "../../ui/Blank.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { oops, toast } from "../../ui/toast.ts";
import { person } from "../../ui/who.ts";
import { barred, type Compose } from "./compose.ts";
import { Composer, Gate } from "./Composer.tsx";
import { Details } from "./Details.tsx";
import { leftOn } from "./drawn.ts";
import { FilesPane } from "./files/Pane.tsx";
import { useShown } from "./files/state.ts";
import { mcpOf } from "./servers.ts";
import { SessionHead } from "./SessionHead.tsx";
import { type Beside, type Pane, PaneButtons, Split } from "./Split.tsx";
import { TurnView } from "./TurnView.tsx";

// Scrolling down to within this many pixels of the end sticks the view to
// the end as the conversation grows.
const NEAR = 96;

// Within this many pixels of the end, the view counts as at the end.
const AT = 2;

const NONE: Turn[] = [];

// Conversation shows a session: its header, the turns read so far, and the
// box for the next message, with the session's files or details beside them
// if they are shown. It opens at the newest turn, and follows the turn that
// has not ended.
export function Conversation({
  context,
  agent,
  me,
  id,
  compose,
  pane,
  onPane,
  lead,
}: {
  context: ProjectContext;
  agent: Tinted<Agent>;
  me: Me;
  id: string;
  compose: Compose;
  // The pane beside the conversation, and what changes it.
  pane: Pane;
  onPane: (pane: Pane) => void;
  // What the conversation's header begins with.
  lead?: ReactNode;
}) {
  const session = useSession(id);
  const turns = useTurns(agent.id, id);
  const files = useShown(id);
  const scroller = useRef<HTMLDivElement>(null);
  // The scroll height before older turns were added above.
  const before = useRef<number | null>(null);
  // Whether the view stays at the end of the conversation as it grows.
  const stick = useRef(true);
  // The scroll position when it was last checked.
  const top = useRef(0);
  const [away, setAway] = useState(false);
  const [loading, setLoading] = useState(false);
  const list = turns.data ?? NONE;
  const newest = list.at(-1);
  const left = useMemo(() => leftOn(list), [list]);
  const who = useCallback(
    (user?: string) => person(me, context.members, user),
    [me, context.members],
  );

  const unfinished = newest && !newest.ended_at ? newest.id : undefined;
  // A caller who may rename the session applies the title that its harness
  // suggests.
  const renames =
    !!session.data && sessionAccess(context, me, session.data).control;
  useEffect(() => {
    if (!unfinished) return;
    const retitle = (title: unknown) =>
      void suggestTitle(id, title).catch(() => {});
    return followTurn(
      agent.id,
      id,
      unfinished,
      oops,
      renames ? retitle : undefined,
    );
  }, [agent.id, id, unfinished, renames]);

  // Apply what the session says of its newest turn, and add a turn that
  // began elsewhere to the turns shown.
  const last = session.data?.last_turn;
  useEffect(() => {
    if (last) noteTurn(agent.id, id, last).catch(oops);
  }, [agent.id, id, last]);
  const joins =
    turns.data && last && last.seq > (newest?.seq ?? 0) ? last.id : undefined;
  useEffect(() => {
    if (joins) joinTurn(agent.id, id, joins).catch(oops);
  }, [agent.id, id, joins]);

  // Older turns added above keep the view in place. Otherwise a view at the
  // end stays there.
  useLayoutEffect(() => {
    const node = scroller.current;
    if (!node) return;
    if (before.current != null) {
      node.scrollTop += node.scrollHeight - before.current;
      before.current = null;
    } else {
      // A view scrolled up since the last check has left the end, even if
      // its scroll event has not come yet.
      const left = node.scrollHeight - node.scrollTop - node.clientHeight;
      if (node.scrollTop < top.current && left >= AT) stick.current = false;
      if (stick.current) node.scrollTop = node.scrollHeight;
    }
    top.current = node.scrollTop;
  }, [list]);

  const error = session.error ?? turns.error;
  const base = `/p/${context.project.slug}/agents/${agent.slug}`;
  const foreign = session.data && session.data.agent_id !== agent.id;
  const mcp = (of?: Session) =>
    of &&
    mcpOf({ context, agent, me, compose, session: of, running: !!unfinished });
  // The newest turn's finished tool calls, which may have changed the
  // session's files.
  const done = (newest?.items ?? []).filter(
    (item) =>
      item.type === "tool_call" &&
      (item.status === "completed" || item.status === "failed"),
  ).length;
  const pulse = newest ? `${newest.id}:${done}:${newest.ended_at ?? ""}` : "";
  // The files take more room once one of them is open.
  const beside: Beside | undefined =
    pane === "files"
      ? files.tabs.length
        ? "files"
        : "tree"
      : (pane ?? undefined);
  const close = () => onPane(null);
  const side = (of?: Session) =>
    pane === "details" ? (
      <Details
        context={context}
        agent={agent}
        me={me}
        session={of}
        turns={list}
        mcp={mcp(of)}
        empty={!of}
        onClose={close}
      />
    ) : pane === "files" && of ? (
      <FilesPane
        context={context}
        me={me}
        session={of}
        pulse={pulse}
        onClose={close}
      />
    ) : (
      pane && <aside className="pane files" />
    );
  if (error || foreign) {
    const missing =
      foreign || (error instanceof ApiError && error.status === 404);
    return (
      <Split beside={beside} side={side()}>
        <main className="conv">
          <Blank
            glyph={missing ? "search" : "warn"}
            title={missing ? "No such session" : "Could not open the session"}
            text={
              missing
                ? "It does not exist, or you do not have access to it."
                : sentence(error?.message ?? "")
            }
            actions={
              <Link className="btn sec" to={base}>
                Start a new session
              </Link>
            }
          />
        </main>
      </Split>
    );
  }
  if (!session.data || !turns.data) {
    return (
      <Split beside={beside} side={side()}>
        <main className="conv">
          <div className="welcome">
            <div style={{ width: "420px" }}>
              <Loading lines={4} />
            </div>
          </div>
        </main>
      </Split>
    );
  }

  const more = list.length > 0 && list[0].seq > 1;
  async function older() {
    setLoading(true);
    before.current = scroller.current?.scrollHeight ?? null;
    try {
      await olderTurns(agent.id, id);
    } catch (failure) {
      before.current = null;
      oops(failure);
    }
    setLoading(false);
  }

  // Scrolling up, however little, leaves the end, so that new output does
  // not pull the view back. Scrolling down sticks to the end once near it.
  function scrolled() {
    const node = scroller.current!;
    const left = node.scrollHeight - node.scrollTop - node.clientHeight;
    if (left < AT) stick.current = true;
    else if (node.scrollTop < top.current) stick.current = false;
    else if (node.scrollTop > top.current && left < NEAR) stick.current = true;
    top.current = node.scrollTop;
    setAway(!stick.current);
  }

  function toEnd() {
    const node = scroller.current!;
    stick.current = true;
    node.scrollTop = node.scrollHeight;
    setAway(false);
  }

  const live = unfinished ? newest : undefined;
  // Stopping the unfinished turn and answering its requests, for a caller
  // who may.
  const may = live && controls(context, me, live);
  const stop = may
    ? () => void stopTurn(agent.id, id, live.id).catch(oops)
    : undefined;
  const answer = may
    ? async (request: string, option: string) => {
        try {
          if (!(await answerRequest(agent.id, live.id, request, option))) {
            toast("Someone has already answered this request.");
          }
          return true;
        } catch (failure) {
          oops(failure);
          return false;
        }
      }
    : undefined;
  const why = barred(context, me, session.data);
  // An action on a surface goes to the agent that waits on it, or, once its
  // turn has ended, becomes the session's next message. The surface's data
  // goes along if the person changed it, so that the surface shows it as
  // they left it.
  const act = (turn: Turn) => {
    if (!turn.ended_at) {
      return turn === live && may
        ? async (
            surface: string,
            action: ActionPayload,
            data?: Record<string, unknown>,
          ) => {
            try {
              const taken = await answerSurface(agent.id, live.id, surface, {
                text: action.userMessage || action.name,
                action: {
                  name: action.name,
                  ...(action.context && { context: action.context }),
                },
                ...(data && { data }),
              });
              if (!taken) toast("Someone has already answered this.");
              return true;
            } catch (failure) {
              oops(failure);
              return false;
            }
          }
        : undefined;
    }
    if (why || unfinished) return undefined;
    return async (
      surface: string,
      action: ActionPayload,
      data?: Record<string, unknown>,
    ) => {
      try {
        toEnd();
        await sendMessage(agent.id, id, action.userMessage || action.name, [], {
          turn: turn.id,
          surface,
          name: action.name,
          ...(action.context && { context: action.context }),
          ...(data && { data }),
        });
      } catch (failure) {
        oops(failure);
      }
      return false;
    };
  };

  // Words written on a surface that the unfinished turn's agent waits on go
  // to the agent, with the surface's data if the person changed it.
  const say = (turn: Turn) =>
    turn === live && may
      ? async (
          surface: string,
          text: string,
          data?: Record<string, unknown>,
        ) => {
          try {
            const answer = { text, ...(data && { data }) };
            if (!(await answerSurface(agent.id, live.id, surface, answer))) {
              toast("Someone has already answered this.");
            }
            return true;
          } catch (failure) {
            oops(failure);
            return false;
          }
        }
      : undefined;

  return (
    <Split beside={beside} side={side(session.data)}>
      <main className="conv">
        <SessionHead
          context={context}
          me={me}
          session={session.data}
          newest={newest}
          lead={lead}
          actions={<PaneButtons pane={pane} files onPane={onPane} />}
        />
        <div className="conv-s" ref={scroller} onScroll={scrolled}>
          <div className="thread">
            <div className="more-turns">
              {more && (
                <button
                  className="btn sec sm"
                  type="button"
                  disabled={loading}
                  onClick={() => void older()}
                >
                  <Icon name="up" />
                  Earlier turns
                </button>
              )}
            </div>
            {list.map((turn) => (
              <TurnView
                key={turn.id}
                turn={turn}
                agent={agent}
                servers={context.mcpServers}
                person={who}
                kept={!session.data.ended_at}
                awaits={turn.id === compose.woken ? "wake" : undefined}
                left={left.get(turn.id)}
                onStop={turn.id === unfinished ? stop : undefined}
                onAnswer={turn.id === unfinished ? answer : undefined}
                onAct={act(turn)}
                onSay={say(turn)}
                onAgain={why ? undefined : compose.fill}
              />
            ))}
            {!list.length && (
              <div style={{ paddingTop: "48px" }}>
                <Empty glyph="chat" title="No messages yet" />
              </div>
            )}
          </div>
        </div>
        {away && unfinished && (
          <button className="btn sec sm jump" type="button" onClick={toEnd}>
            <Icon name="dn" />
            Latest
          </button>
        )}
        {why ? (
          <Gate
            why={why}
            context={context}
            agent={agent}
            me={me}
            session={session.data}
          />
        ) : (
          <Composer
            context={context}
            agent={agent}
            compose={compose}
            mcp={mcp(session.data)!}
            turn={live}
            // Sending a message scrolls to the end.
            onSend={() => {
              toEnd();
              void compose.send();
            }}
            onStop={stop}
          />
        )}
      </main>
    </Split>
  );
}
