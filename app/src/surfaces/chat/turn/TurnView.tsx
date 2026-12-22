import { Check, Copy, CornerDownRight } from "lucide-react";
import { Fragment, memo, useMemo, useState } from "react";
import type { ActionPayload } from "@a2ui/web_core";
import type { ReactNode } from "react";
import type {
  AnswerItem,
  Approval,
  Block,
  Item,
  Plan as PlanItem,
  SurfaceItem,
  SurfaceRequest,
  Turn,
  Unsupported,
} from "../../../client/api.ts";
import { sendFailure } from "../../../client/a2a.ts";
import { blocked, unanswered } from "../../../client/turn.ts";
import { useApi } from "../../../shell/queries.ts";
import { useCopy } from "../../../ui/copy.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Fork as ForkGlyph } from "../../../ui/glyphs.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Prose } from "../../../ui/Prose.tsx";
import { Tooltip } from "../../../ui/Tooltip.tsx";
import { amount, dayAndTime, lasted } from "../../../ui/when.ts";
import { Carried } from "../files/Carried.tsx";
import { carried, given } from "../files/shown.ts";
import { detailNodes, useDetails } from "./useDetails.tsx";
import { Ask } from "./Ask.tsx";
import { Plan } from "./Plan.tsx";
import { Work } from "./Steps.tsx";
import { SurfaceCard } from "./SurfaceCard.tsx";
import styles from "./TurnView.module.css";

// Keep streamed text visible while the saved copy loads. The source
// response still replaces it, even if it differs from the stream.
function Reply({ text, loading }: { text: string; loading: boolean }) {
  const [shown, setShown] = useState(text);
  if (!loading && shown !== text) setShown(text);
  return <Prose text={loading && shown.startsWith(text) ? shown : text} />;
}

// A turn: the message that began it, and then what the agent said, with
// what it thought and did before each thing that it said folded into a
// line. mine tells whether the person who reads sent the message.
// readying tells how the session's sandbox is readied for the turn, while
// it is, and stoppedBy who stopped the turn, if it was someone else than
// the person who reads. onCancel takes the message of a turn back that
// still waits for its turn, and onAnswer answers a request of a turn with
// one of its options: both for those who may act in the session. So is
// onAgain, which sends the message of a turn that failed or waited too
// long again, and onAct and onReply, which answer on a surface that the
// agent drew, or press its button after the turn. Each is told the turn.
// onFork forks the session from the turn, its last. A turn that completed
// copies what the agent said last. agent is the agent's name, and left the
// data that people left on the turn's surfaces with buttons that they
// pressed after it, by surface. A turn that is given what it was given
// before is not drawn again: a conversation is drawn anew for every piece
// that one of its turns is told.
export const TurnView = memo(function TurnView({
  turn: original,
  retryItems,
  restoreInput,
  session,
  mine,
  agent,
  left,
  missingEdit,
  onShowEdit,
  onMessage,
  readying,
  stoppedBy,
  onCancel,
  onAnswer,
  onAct,
  onReply,
  onAgain,
  onFork,
}: {
  turn: Turn;
  restoreInput?: boolean;
  retryItems?: () => void;
  session: string;
  mine: boolean;
  agent: string;
  left?: ReadonlyMap<string, Record<string, unknown>[]>;
  missingEdit?: Turn;
  onShowEdit?: (id: string) => void;
  onMessage?: (turn: Turn) => void;
  readying?: "starting" | "waking";
  stoppedBy?: string;
  onCancel?: (turn: string) => void;
  onAnswer?: (turn: string, request: string, option: string) => Promise<void>;
  onAct?: (
    turn: Turn,
    surface: string,
    action: ActionPayload,
    data?: Record<string, unknown>,
  ) => Promise<boolean>;
  onReply?: (
    turn: string,
    surface: SurfaceRequest,
    text: string,
    data?: Record<string, unknown>,
  ) => Promise<void>;
  onAgain?: (turn: Turn) => Promise<void>;
  onFork?: () => void;
}) {
  const { turn, live, fields, previews, incomplete, input, failures } =
    useDetails(original, session, restoreInput, onMessage);
  const { parts } = turn.message;
  const text = parts.flatMap((part) => part.text ?? []).join("\n");
  const api = useApi();
  const files = useMemo(
    () =>
      parts.flatMap((part, index) =>
        part.url === undefined && part.raw === undefined
          ? []
          : carried(api, part, `${turn.id}:${index}`),
      ),
    [api, parts, turn.id],
  );
  const ended = turn.state !== "queued" && turn.state !== "running";
  const accepts = !!turn.waiting && !ended && !blocked(turn);
  const pending =
    ended &&
    missingEdit &&
    turn.items?.some((item) => item.type === "surface" && !item.asked);
  const items = turn.items ?? [];
  // File positions are absolute, even when work is folded.
  const fileKey = useMemo(() => {
    const positions = new Map<Block[], string>();
    const versions = new Map<number, string>();
    for (const ref of original.excerpts ?? []) {
      if (ref.field === "content" || ref.field === "content.data")
        versions.set(
          ref.item,
          (versions.get(ref.item) ?? "source") +
            ":" +
            ref.generation +
            ":" +
            ref.end,
        );
    }
    turn.items?.forEach((item, index) => {
      if (
        (item.type === "message" ||
          item.type === "thought" ||
          (item.type === "tool_call" && turn.revision !== undefined)) &&
        item.content?.length
      )
        positions.set(
          item.content,
          `${turn.id}:${versions.get(index + 1) ?? turn.revision ?? "live"}:${index + 1}`,
        );
    });
    return (pieces?: Block[]) => (pieces ? (positions.get(pieces) ?? "") : "");
  }, [turn.id, turn.revision, turn.items, original.excerpts]);
  const said = blocks(items, accepts, incomplete);
  const waiting = new Map<string, NonNullable<Approval["tool_call"]>>();
  if (accepts) {
    for (const item of items) {
      if (!incomplete.has(item) && unanswered(item) && item.tool_call)
        waiting.set(item.tool_call.id, item.tool_call);
    }
  }
  // A block of what the agent said and did, at its index among those that
  // it is drawn with.
  const draw = (block: Said, index: number, all: Said[]): ReactNode =>
    Array.isArray(block) ? (
      <Work
        key={index}
        of={turn.revision === undefined ? undefined : fileKey}
        items={block}
        fields={fields}
        waiting={waiting}
        // What a turn is doing now shows as it is done, and the
        // end of the turn's last block is what it tells now.
        open={!ended && index === all.findLastIndex(Array.isArray)}
        live={!ended && index === all.length - 1}
        over={ended}
      />
    ) : block.type === "detail" ? (
      <Fragment key={index}>{detailNodes(fields.get(block.item))}</Fragment>
    ) : block.type === "message" ? (
      <Fragment key={index}>
        {block.item.text &&
          (previews.has(block.item) && !live ? (
            <div className={styles.preview}>
              <Prose text={block.item.text} />
            </div>
          ) : (
            <Reply text={block.item.text} loading={previews.has(block.item)} />
          ))}
        {block.item.content?.length ? (
          <Given of={fileKey(block.item.content)} pieces={block.item.content} />
        ) : null}
        {detailNodes(fields.get(block.item))}
      </Fragment>
    ) : block.type === "mcp_unsupported" ? (
      <Fragment key={index}>
        {(block.servers ?? []).map((server) => (
          <p key={server.name} className={styles.state}>
            The harness cannot use the MCP server {server.name}
          </p>
        ))}
        {detailNodes(fields.get(block))}
      </Fragment>
    ) : block.type === "plan" ? (
      // The plan of a turn that goes on shows how far the turn is.
      <Fragment key={index}>
        <Plan
          entries={block.entries ?? []}
          waiting={turn.waiting}
          open={!ended}
          over={ended}
        />
        {detailNodes(fields.get(block))}
      </Fragment>
    ) : block.type === "surface" ? (
      <SurfaceCard
        key={`surface:${block.item.id}`}
        item={block.item}
        pending={!!pending && !block.item.asked}
        target={
          accepts
            ? turn.surface_requests?.find((q) => q.id === block.item.id)
            : undefined
        }
        over={ended}
        agent={agent}
        left={left?.get(block.item.id)}
        trail={
          block.trail && {
            answers: block.trail.filter((item) => item.type === "answer")
              .length,
            // While the turn goes on, the requests that wait for a person
            // show; once it has ended, all of it.
            shown: blocks(block.trail, accepts, incomplete, false)
              .filter(
                (inner) =>
                  ended ||
                  (typeof inner === "object" &&
                    !Array.isArray(inner) &&
                    (inner.type === "approval" || inner.type === "detail")),
              )
              .map((inner, at, trail) => draw(inner, at, trail)),
          }
        }
        onAct={
          onAct &&
          ((surface, action, data) => onAct(turn, surface, action, data))
        }
        onReply={
          onReply &&
          ((surface, text, data) => onReply(turn.id, surface, text, data))
        }
      />
    ) : block.type === "answer" ? (
      // What a person answered on a surface: the button that they pressed,
      // or what they wrote.
      <Fragment key={index}>
        <p className={styles.answered}>
          <Icon glyph={CornerDownRight} size={14} />
          <span data-pressed={block.action ? "" : undefined}>
            {block.text ?? block.action?.name}
          </span>
          {!mine && block.answered_by?.name && (
            <span className={styles.by}>{block.answered_by.name}</span>
          )}
        </p>
        {detailNodes(fields.get(block))}
      </Fragment>
    ) : (
      <Ask
        key={`approval:${turn.id}:${block.id}`}
        request={block}
        onAnswer={onAnswer && ((option) => onAnswer(turn.id, block.id, option))}
      />
    );
  return (
    <article className={styles.turn} data-turn={turn.id} tabIndex={-1}>
      <div className={styles.request}>
        {turn.seq > 0 && (
          <span
            className={styles.seq}
            title={turn.created_at ? dayAndTime(turn.created_at) : undefined}
          >
            #{turn.seq}
          </span>
        )}
        <div
          className={styles.sent}
          data-queued={turn.state === "queued" || undefined}
        >
          {!mine && turn.sender?.name && (
            <span className={styles.from}>{turn.sender.name}</span>
          )}
          {files.length > 0 && <Carried files={files} />}
          {text && (
            <div
              className={styles.bubble}
              data-preview={
                turn.excerpts?.some(
                  (ref) => ref.field === "message" && !ref.item,
                ) || undefined
              }
            >
              {text}
            </div>
          )}
          {input}
          {turn.state === "queued" && (
            <span className={styles.under}>
              <Dot
                state={readying ? "running" : "queued"}
                silent={!!readying}
              />
              {/* The server has not told the turn of the message yet, or its
                sandbox is readied for it, or it waits for its turn. */}
              {turn.seq === 0
                ? "Sending"
                : readying === "starting"
                  ? "Starting a sandbox"
                  : readying === "waking"
                    ? "Waking the sandbox"
                    : "Queued"}
              {turn.seq > 0 && onCancel && (
                <button type="button" onClick={() => onCancel(turn.id)}>
                  Cancel
                </button>
              )}
            </span>
          )}
        </div>
      </div>
      <div className={styles.answer}>
        {pending && (
          <div className={styles.state}>
            <button type="button" onClick={() => onShowEdit?.(missingEdit.id)}>
              Go to turn #{missingEdit.seq}
            </button>
            Restoring surface data…
          </div>
        )}
        {said.map(draw)}
        {turn.next_item !== undefined && (
          <div className={styles.state}>
            {retryItems ? (
              <button type="button" onClick={retryItems}>
                Retry loading the rest of the turn
              </button>
            ) : (
              "Loading more steps…"
            )}
          </div>
        )}
        {failures}
        <Outcome
          turn={turn}
          stoppedBy={stoppedBy}
          answers={onAnswer !== undefined}
          answer={turn.next_item ? undefined : lastSaid(said, previews)}
          onAgain={
            turn.excerpts?.some(
              (ref) => ref.item === 0 && ref.field === "message",
            )
              ? undefined
              : onAgain
          }
          onFork={onFork}
        />
      </div>
    </article>
  );
});

// How the turn is, under what the agent said: that it goes on, how it
// ended if not well, and what it took if it did, with what forks the
// session from it and what copies answer, what the agent said last. What
// a turn waits for is above, with the answers to give, for those who
// answer.
function Outcome({
  turn,
  stoppedBy,
  answers,
  answer,
  onAgain,
  onFork,
}: {
  turn: Turn;
  stoppedBy?: string;
  answers: boolean;
  answer?: string;
  onAgain?: (turn: Turn) => Promise<void>;
  onFork?: () => void;
}) {
  return (
    <>
      {turn.incomplete && (
        <p className={styles.state}>The saved history is incomplete.</p>
      )}
      {turn.execution && (
        <p className={styles.state}>
          {executionNotice[turn.execution]}
          {turn.state !== "failed" &&
            turn.failure &&
            " " + (turn.failure.message || turn.failure.reason)}
        </p>
      )}
      {turn.state === "running" &&
        !blocked(turn) &&
        !(turn.waiting && answers) && (
          <p className={styles.state}>
            <Dot state={turn.waiting ? "waiting" : "running"} />
            {turn.waiting ? "Waits for an answer" : "Working"}
          </p>
        )}
      {turn.state === "failed" && (
        <p className={`${styles.state} ${styles.failed}`}>
          <Dot state="failed" />
          <span>
            {turn.failure?.message ?? turn.failure?.reason ?? "Failed"}
          </span>
          {turn.execution !== "unknown" && (
            <Again turn={turn} onAgain={onAgain} />
          )}
        </p>
      )}
      {turn.state === "cancelled" && (
        <p className={styles.state}>Stopped{stoppedBy && ` by ${stoppedBy}`}</p>
      )}
      {turn.state === "expired" && (
        <p className={styles.state}>
          Waited in the queue for too long
          {turn.execution !== "unknown" && (
            <Again turn={turn} onAgain={onAgain} />
          )}
        </p>
      )}
      {/* The sandbox went back to where the turn asked a person. */}
      {turn.forgotten_at && turn.forgotten_after && (
        <p className={styles.state}>
          The agent remembers this turn only as far as what it asked
        </p>
      )}
      {turn.state === "completed" && turn.started_at && turn.ended_at && (
        <p className={styles.foot}>
          {[
            lasted(turn.started_at, turn.ended_at),
            turn.usage?.input_tokens !== undefined &&
              `${amount(turn.usage.input_tokens)} in`,
            turn.usage?.output_tokens !== undefined &&
              `${amount(turn.usage.output_tokens)} out`,
          ]
            .filter(Boolean)
            .join(" · ")}
          <Acts answer={answer} onFork={onFork} />
        </p>
      )}
    </>
  );
}

// What is done with a turn that completed, after what it took: forking
// the session from it, and copying what the agent said last.
function Acts({ answer, onFork }: { answer?: string; onFork?: () => void }) {
  const [copied, copy] = useCopy();
  return (
    <>
      {onFork && (
        <Tooltip label="Fork">
          <button type="button" className={styles.act} onClick={onFork}>
            <Icon glyph={ForkGlyph} size={12} />
          </button>
        </Tooltip>
      )}
      {answer && (
        <Tooltip label={copied ? "Copied" : "Copy"}>
          <button
            type="button"
            className={styles.act}
            onClick={() => copy(answer)}
          >
            <Icon glyph={copied ? Check : Copy} size={12} />
          </button>
        </Tooltip>
      )}
    </>
  );
}

const executionNotice = {
  not_granted: "The request ended before execution.",
  granted: "The request ended after execution was authorized.",
  unknown:
    "Outcome unknown. Check whether external actions took effect before sending another request.",
  stopping: "Waiting for confirmation that execution stopped.",
  quarantined: "Session quarantined. Execution may still be running.",
};

function Again({
  turn,
  onAgain,
}: {
  turn: Turn;
  onAgain?: (turn: Turn) => Promise<void>;
}) {
  const [sending, setSending] = useState(false);
  const [notice, setNotice] = useState<string>();
  // Keep the result while the provisional turn hides the button.
  if (!onAgain) return null;
  return (
    <>
      <button
        type="button"
        disabled={sending}
        onClick={() => {
          setSending(true);
          setNotice(undefined);
          onAgain(turn)
            .catch((error: unknown) => setNotice(sendFailure(error)))
            .finally(() => setSending(false));
        }}
      >
        Send again
      </button>
      {notice && <span className={styles.refused}>{notice}</span>}
    </>
  );
}

// What the agent gave that is not text: what it gave whole, as a picture,
// a card each, and what it only says the place of, by its name. of tells
// the pieces from those of other items.
function Given({ pieces, of }: { pieces: Block[]; of: string }) {
  const files = useMemo(
    () =>
      pieces.flatMap((piece, index) => given(piece, `${of}:${index}`) ?? []),
    [pieces, of],
  );
  const named = pieces.filter((piece) => !given(piece, ""));
  return (
    <>
      {files.length > 0 && <Carried files={files} side="start" />}
      {named.map((piece, index) => {
        const name = piece.title || piece.name || piece.uri || piece.type;
        return (
          <p key={index} className={styles.state}>
            {piece.uri && /^https?:/.test(piece.uri) ? (
              <a href={piece.uri} target="_blank" rel="noreferrer">
                {name}
              </a>
            ) : (
              name
            )}
          </p>
        );
      })}
    </>
  );
}

// The items of a turn as what the agent said, each a text or what it gave
// that is not text, its plan, the surfaces that it drew, what it asks a
// person and no one has answered, the MCP servers that its harness cannot
// use, and between them what it thought and did, each run of it a list. With
// fold, what follows the answers on a surface is the surface's trail, as
// trailsOf says; without, an answer is a block of its own.
type Said =
  | Item[]
  | { type: "detail"; item: Item }
  | { type: "message"; item: Extract<Item, { type: "message" | "thought" }> }
  | { type: "surface"; item: SurfaceItem; trail?: Item[] }
  | AnswerItem
  | PlanItem
  | Approval
  | Unsupported;

function blocks(
  items: Item[],
  accepts: boolean,
  incomplete: Set<Item>,
  fold = true,
): Said[] {
  const { shown, trails } = fold
    ? trailsOf(items, incomplete)
    : { shown: items, trails: new Map<string, Item[]>() };
  const all: Said[] = [];
  for (const item of shown) {
    const last = all.at(-1);
    if (incomplete.has(item)) all.push({ type: "detail", item });
    else if (item.type === "surface") {
      all.push({ type: "surface", item, trail: trails.get(item.id) });
    } else if (item.type === "answer") {
      all.push(item);
    } else if (
      item.type === "message" ||
      (item.type === "thought" && (!item.text || item.content))
    ) {
      all.push({ type: "message", item });
    } else if (item.type === "plan" || item.type === "mcp_unsupported") {
      all.push(item);
    } else if (accepts && unanswered(item)) {
      all.push(item);
    } else if (Array.isArray(last)) {
      last.push(item);
    } else {
      all.push([item]);
    }
  }
  return all;
}

// trailsOf splits the items of a turn into those shown on their own and the
// trails of the surfaces that the agent waited on and a person answered: what
// came after such a surface, until the agent drew another one, and what came
// after an answer on it. A trail begins at the surface, not at the answer, as
// a harness may tell what it did before the answer, such as what it thought,
// only after the surface.
function trailsOf(items: Item[], incomplete: Set<Item>) {
  const answered = new Set(
    items.flatMap((item) => (item.type === "answer" ? [item.surface] : [])),
  );
  const visible = new Set<string>();
  const shown: Item[] = [];
  const trails = new Map<string, Item[]>();
  let into: string | undefined;
  for (const item of items) {
    if (item.type === "answer") {
      // A preview or an earlier page may own this answer. Only fold
      // into a surface that can actually display the trail here.
      into = visible.has(item.surface) ? item.surface : undefined;
    } else if (item.type === "surface") {
      if (!incomplete.has(item)) visible.add(item.id);
      shown.push(item);
      into =
        visible.has(item.id) && item.asked && answered.has(item.id)
          ? item.id
          : undefined;
      continue;
    }
    if (into === undefined) {
      shown.push(item);
    } else {
      trails.set(into, [...(trails.get(into) ?? []), item]);
    }
  }
  return { shown, trails };
}

// What the agent said last in a turn, as it wrote it: its last text, with
// the texts right before it that nothing comes between.
function lastSaid(said: Said[], previews: Set<Item>): string | undefined {
  const texts = said.map((block) =>
    !Array.isArray(block) && block.type === "message"
      ? block.item.text
      : undefined,
  );
  const end = texts.findLastIndex(Boolean);
  if (end < 0) return undefined;
  let start = end;
  while (start > 0 && texts[start - 1]) start--;
  for (const block of said.slice(start, end + 1)) {
    if (
      !Array.isArray(block) &&
      block.type === "message" &&
      previews.has(block.item)
    )
      return undefined;
  }
  return texts.slice(start, end + 1).join("\n\n");
}
