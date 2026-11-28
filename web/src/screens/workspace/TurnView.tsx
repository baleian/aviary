import type { ActionPayload } from "@a2ui/web_core";
import { memo, type ReactNode, useRef } from "react";
import { Surface, type SurfaceHandle } from "../../a2ui/Surface.tsx";
import type { Tinted } from "../../api/queries.ts";
import type { Agent, Item, McpServer, Turn } from "../../api/types.ts";
import { cls } from "../../lib/cls.ts";
import { clock, duration, label, num, plural } from "../../lib/format.ts";
import { followed, type Status, STATUS_NAMES } from "../../lib/sessions.ts";
import { AgentTile, Avatar } from "../../ui/Avatar.tsx";
import { Chip } from "../../ui/Chip.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Time } from "../../ui/Time.tsx";
import type { Who } from "../../ui/who.ts";
import { type Block, blocksOf, type Left } from "./drawn.ts";
import { Carried } from "./Files.tsx";
import { Say } from "./Say.tsx";

type SurfaceItem = Extract<Item, { type: "surface" }>;

const NONE: McpServer[] = [];

// What each failure reason of the API means for the person who reads it.
const FAILURES: Record<string, string> = {
  attachment_failed: "The files did not fit into the sandbox",
  harness_error: "The agent ran into an error",
  resume_failed: "The agent could not pick up the conversation",
  startup_timed_out: "The agent did not start in time",
  timed_out: "The turn took too long and was stopped",
  sandbox_lost: "The sandbox was lost, with the files in it",
  session_expired: "The session was unused for too long and has ended",
  runner_error: "Something went wrong",
};

const STOPS: Record<string, string> = {
  max_tokens: "Stopped at the output limit of the model.",
  max_turn_requests: "Stopped at the limit of model requests.",
  refusal: "The model refused to continue.",
  cancelled: "Ended because an action was refused.",
};

// What the agent is doing while its turn has not ended.
const DOING: Partial<Record<Status, string>> = {
  queued: "is in the queue",
  starting: "is starting",
  running: "is working",
  waiting: "is waiting for an answer",
  asking: "is waiting for an answer",
  stopping: "is stopping",
};

// What sends what a person did on a surface to its agent: the surface, the
// action, as A2UI gives it, and the data of the surface if they changed it.
type OnAct = (
  surface: string,
  action: ActionPayload,
  data?: Record<string, unknown>,
) => Promise<boolean>;

// What sends what a person wrote on a surface that waits for them to its
// agent, with the data of the surface if they changed it. It reports whether
// the words were taken.
type OnSay = (
  surface: string,
  text: string,
  data?: Record<string, unknown>,
) => Promise<boolean>;

// What came of the answers on a surface: the blocks of what was answered and
// what the agent did with it, and how many answers there were.
interface Trail {
  blocks: Block[];
  answers: number;
}

// Drawn is a surface that the agent drew. While the agent waits for a person
// to answer on it, it stands out and takes their actions, and their words
// below it. What the agent then
// does with an answer stays within it: while the turn goes on, only that the
// agent works and the requests that wait for a person, and once the turn has
// ended, all of it, folded. Once the turn has ended, a surface that the agent
// never waited on takes actions too, which are then the next message, and
// shows what the person left on it with them: one that it waited on keeps
// what was sent. One that the agent deleted stays as it was, and takes
// nothing.
function Drawn({
  item,
  over,
  asker,
  agent,
  trail,
  left = [],
  render,
  onAct,
  onSay,
}: {
  item: SurfaceItem;
  over: boolean;
  asker: Who;
  // The agent's name.
  agent: string;
  trail?: Trail;
  // What people left on the surface when they pressed its buttons after
  // its turn ended.
  left?: Record<string, unknown>[];
  render: (block: Block) => ReactNode;
  onAct?: OnAct;
  onSay?: OnSay;
}) {
  const view = useRef<SurfaceHandle>(null);
  const waiting = !!item.waiting && !over;
  const deleted = "deleteSurface" in (item.messages.at(-1) ?? {});
  const locked = deleted || !onAct || (over ? !!item.asked : !waiting);
  const messages = [
    ...(deleted ? item.messages.slice(0, -1) : item.messages),
    ...left.map((value) => ({
      version: "1.0",
      updateDataModel: { surfaceId: item.id, path: "/", value },
    })),
  ];
  const surface = (
    <Surface
      ref={view}
      id={item.id}
      messages={messages}
      className="drawn"
      locked={locked}
      onAction={(action, data) =>
        onAct?.(item.id, action, data) ?? Promise.resolve(false)
      }
    />
  );
  if (!waiting && !trail) return surface;
  const working = !over && !waiting;
  return (
    <div className={cls("a2-form", waiting && "a2-ask")}>
      {surface}
      {waiting && onSay && (
        <Say
          to={agent}
          onSay={(text) => onSay(item.id, text, view.current?.edited())}
        />
      )}
      {waiting && !onAct && (
        <p className="appr-w">
          <Icon name="info" />
          Waiting for {asker.name} to answer
        </p>
      )}
      {working && (
        <p className="state">
          <span className="ring" />
          <span>Working…</span>
        </p>
      )}
      {!over &&
        trail?.blocks
          .filter((block) => "drawn" in block && block.waits)
          .map(render)}
      {over && trail && (
        <details className="a2-trail">
          <summary>
            {plural(trail.answers, "answer")}
            <Icon name="chev" className="chev" />
          </summary>
          <div className="a2-trail-b">{trail.blocks.map(render)}</div>
        </details>
      )}
    </div>
  );
}

// trailsOf splits the items of a turn into those that show by themselves and
// the trails of the surfaces that were answered: what came after a surface
// that the agent waited on and that a person answered, until the agent drew
// another surface. A harness may tell of what it did before the answer after
// the surface, as it tells of its thoughts.
function trailsOf(items: Item[]) {
  const answered = new Set(
    items.flatMap((item) => (item.type === "answer" ? [item.surface] : [])),
  );
  const shown: Item[] = [];
  const trails = new Map<string, Item[]>();
  let into: string | undefined;
  for (const item of items) {
    if (item.type === "answer" && item.surface !== into) {
      into = item.surface;
      if (!trails.has(into)) trails.set(into, []);
    } else if (item.type === "surface") {
      into = undefined;
      shown.push(item);
      if (item.asked && answered.has(item.id)) {
        into = item.id;
        if (!trails.has(into)) trails.set(into, []);
      }
      continue;
    }
    (into === undefined ? shown : trails.get(into)!).push(item);
  }
  return { shown, trails };
}

// Blocks is what the agent said and did, in order, each part a surface.
function Blocks({
  items,
  servers,
  agent,
  harness,
  over,
  writing,
  asker,
  person,
  left,
  onAnswer,
  onStop,
  onAct,
  onSay,
}: {
  items: Item[];
  servers: McpServer[];
  // The agent's name.
  agent: string;
  harness: string;
  over: boolean;
  // Whether the agent may be writing the last item.
  writing: boolean;
  // Who is to answer the requests of the turn.
  asker: Who;
  person: (id?: string) => Who;
  left?: Left;
  onAnswer?: (request: string, option: string) => Promise<boolean>;
  onStop?: () => void;
  onAct?: OnAct;
  onSay?: OnSay;
}) {
  const setting = {
    servers,
    harness,
    over,
    writing,
    asker,
    person,
    answers: !!onAnswer,
    stops: !!onStop,
  };
  const { shown, trails } = trailsOf(items);
  const blocks = blocksOf(shown, setting);
  // The requests of the turn are answered through their surfaces.
  const answer = async (action: ActionPayload) => {
    if (action.name === "stop") {
      onStop?.();
      return false;
    }
    if (action.name !== "answer" || !onAnswer) return false;
    const { request, option } = action.context as {
      request: string;
      option: string;
    };
    return onAnswer(request, option);
  };
  const trailOf = (id: string): Trail | undefined => {
    const trail = trails.get(id);
    return (
      trail && {
        blocks: blocksOf(trail, { ...setting, writing: false }),
        answers: trail.filter((item) => item.type === "answer").length,
      }
    );
  };
  const render = (block: Block): ReactNode =>
    "surface" in block ? (
      <Drawn
        key={block.key}
        item={block.surface}
        over={over}
        asker={asker}
        agent={agent}
        trail={trailOf(block.surface.id)}
        left={left?.get(block.surface.id)}
        render={render}
        onAct={onAct}
        onSay={onSay}
      />
    ) : (
      <Surface
        key={block.key}
        id={block.key}
        drawn={block.drawn}
        onAction={answer}
      />
    );
  return <>{blocks.map(render)}</>;
}

// Footer says how the turn stands, below what the agent wrote.
function Footer({
  turn,
  stands,
  quiet,
  awaits,
  onStop,
  onAgain,
}: {
  turn: Turn;
  stands: Status;
  quiet: boolean;
  awaits?: "wake";
  onStop?: () => void;
  onAgain?: (text: string) => void;
}) {
  if (stands === "queued") {
    return (
      <p className="state">
        <span className="c-dusk">
          <Icon name="clock" className="lg" />
        </span>
        <span>
          In the queue,{" "}
          <b>
            {turn.position === 1
              ? "next to run"
              : `${(turn.position ?? 0) - 1} ahead`}
          </b>
        </span>
        {onStop && (
          <button className="btn grey sm" type="button" onClick={onStop}>
            Cancel
          </button>
        )}
      </p>
    );
  }
  if (stands === "starting") {
    return (
      <p className="state">
        <span className="ring" />
        <span>{awaits === "wake" ? "Waking up…" : "Starting…"}</span>
      </p>
    );
  }
  if (stands === "stopping") {
    return (
      <p className="state">
        <span className="ring" />
        <span>Stopping…</span>
      </p>
    );
  }
  if (stands === "running") {
    return quiet ? (
      <p className="state">
        <span className="ring" />
        <span>Working…</span>
      </p>
    ) : null;
  }
  if (stands === "waiting" || stands === "asking") return null;
  if (stands === "completed") {
    const usage = turn.usage;
    const stopped = turn.stop_reason && STOPS[turn.stop_reason];
    const more =
      usage &&
      (
        [
          ["thought_tokens", "thought"],
          ["cached_read_tokens", "read from cache"],
          ["cached_write_tokens", "written to cache"],
        ] as const
      )
        .filter(([field]) => usage[field])
        .map(([field, text]) => `${num(usage[field]!)} ${text}`)
        .join(", ");
    return (
      <p className="done-l">
        {stopped && (
          <>
            <span className="c-wait">{stopped}</span>
            {usage && <span className="sep">·</span>}
          </>
        )}
        {usage && (
          <span title={more || undefined}>
            {num(usage.input_tokens)} tokens in · {num(usage.output_tokens)} out
          </span>
        )}
      </p>
    );
  }
  const again = onAgain && (
    <div className="acts">
      <button
        className="btn sec sm"
        type="button"
        onClick={() => onAgain(turn.text ?? "")}
      >
        <Icon name="refresh" />
        Send again
      </button>
    </div>
  );
  if (stands === "failed") {
    return (
      <div className="fail">
        <Icon name="warn" className="lg" />
        <b>{FAILURES[turn.failure?.reason ?? ""] ?? "The turn failed"}</b>
        {turn.failure?.message && (
          <pre className="code wrapped">{turn.failure.message}</pre>
        )}
        {again}
      </div>
    );
  }
  if (stands === "expired") {
    return (
      <div className="fail soft">
        <Icon name="hour" className="lg" />
        <b>This turn waited too long in the queue</b>
        {again}
      </div>
    );
  }
  return (
    <div className="fail soft">
      <Icon name="cancel" className="lg" />
      <b>{turn.started_at ? "Stopped" : "Cancelled before it started"}</b>
    </div>
  );
}

// TurnView is one turn of a conversation: the message that was sent, with
// the files that it carries, and what the agent said and did, or has said
// and done so far.
export const TurnView = memo(function TurnView({
  turn,
  agent,
  servers = NONE,
  person,
  kept = true,
  awaits,
  left,
  onStop,
  onAgain,
  onAnswer,
  onAct,
  onSay,
}: {
  turn: Turn;
  agent: Tinted<Agent>;
  // The MCP servers of the project, which name the servers of tool calls.
  servers?: McpServer[];
  // How to show the user with an ID.
  person: (id?: string) => Who;
  // Whether the API still has the files of the message: it keeps them
  // until the session ends.
  kept?: boolean;
  // What people left on the surfaces of the turn when they pressed their
  // buttons after it ended.
  left?: Left;
  // What the turn waits for before it starts: for the sandbox of its
  // session to wake, if it was asleep.
  awaits?: "wake";
  // Stops the turn, for a caller who may while it has not ended.
  onStop?: () => void;
  // Takes the message of a turn that did not run to its end, to send it
  // again.
  onAgain?: (text: string) => void;
  // Answers a request of the turn for approval with one of its options,
  // for a caller who may. It reports whether the request has its answer.
  onAnswer?: (request: string, option: string) => Promise<boolean>;
  // Sends what a person did on a surface of the turn to its agent, for a
  // caller who may. It reports whether the surface waits for it to tell.
  onAct?: OnAct;
  // Sends what a person wrote on a surface that the agent of the turn
  // waits on, for a caller who may.
  onSay?: OnSay;
}) {
  const stands = followed(turn);
  // The record of a turn that has not ended has no items, and lists the
  // requests that wait: they show before the events of the turn have come.
  const items = turn.items?.length
    ? turn.items
    : (turn.approvals ?? []).map((request): Item => ({
        type: "approval",
        ...request,
      }));
  const over = !!turn.ended_at;
  const headline =
    turn.ended_at && turn.started_at ? (
      <>
        <Time value={turn.created_at} /> ·{" "}
        {duration(Date.parse(turn.ended_at) - Date.parse(turn.started_at))}
      </>
    ) : turn.started_at && !over && stands !== "starting" ? (
      <>
        started <time title={turn.started_at}>{clock(turn.started_at)}</time>
      </>
    ) : (
      <Time value={turn.created_at} />
    );
  return (
    <div className="turn" id={"turn-" + turn.seq}>
      <div className="turn-h">
        <b>Turn {turn.seq}</b>
        <Chip tone={stands}>
          {stands === "queued"
            ? `Queued · ${turn.position}`
            : STATUS_NAMES[stands]}
        </Chip>
        {headline}
      </div>
      <div className="msg-u">
        <div className="said-u">
          {!!turn.attachments?.length && (
            <Carried files={turn.attachments} kept={kept} />
          )}
          {turn.text && (
            <div className={cls("bub-u", turn.action && "act")}>
              {turn.action && <Icon name="spark" />}
              {turn.text}
            </div>
          )}
        </div>
        <Avatar who={person(turn.created_by)} />
      </div>
      <div className="ag">
        <div className="ag-av">
          <AgentTile agent={agent} size="md" />
        </div>
        <div className="ag-c">
          <div className="ag-n">
            {label(agent)}
            {DOING[stands] && <small>{DOING[stands]}</small>}
          </div>
          <Blocks
            items={items}
            servers={servers}
            agent={label(agent)}
            harness={agent.harness}
            over={over}
            writing={stands === "running"}
            asker={person(turn.created_by)}
            person={person}
            left={left}
            onAnswer={onAnswer}
            onStop={onStop}
            onAct={onAct}
            onSay={onSay}
          />
          <Footer
            turn={turn}
            stands={stands}
            quiet={!items.length}
            awaits={awaits}
            onStop={onStop}
            onAgain={onAgain}
          />
        </div>
      </div>
    </div>
  );
});
