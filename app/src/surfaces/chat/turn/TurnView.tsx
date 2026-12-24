import { CornerDownRight } from "lucide-react";
import { Fragment, memo, useMemo, useState } from "react";
import type { ActionPayload } from "@a2ui/web_core";
import type { ReactNode } from "react";
import type {
  Approval,
  Block,
  Call,
  SurfaceRequest,
  Turn,
  Work as SubagentWork,
} from "../../../client/api.ts";
import { sendFailure } from "../../../client/a2a.ts";
import { blocked, unanswered } from "../../../client/turn.ts";
import { useApi } from "../../../shell/queries.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Prose } from "../../../ui/Prose.tsx";
import { amount, dayAndTime, lasted } from "../../../ui/when.ts";
import { Carried } from "../files/Carried.tsx";
import { carried } from "../files/shown.ts";
import { detailNodes, useDetails } from "./useDetails.tsx";
import { Ask } from "./Ask.tsx";
import { atWork, blocks, lastSaid, type Said } from "./blocks.ts";
import { Called } from "./Called.tsx";
import { Changed } from "./Changed.tsx";
import { CopyAnswer } from "./CopyAnswer.tsx";
import { Given } from "./Given.tsx";
import { Plan } from "./Plan.tsx";
import { Work } from "./Steps.tsx";
import { SurfaceCard } from "./SurfaceCard.tsx";
import { Working } from "./Working.tsx";
import styles from "./TurnView.module.css";

// Keep streamed text visible while the saved copy loads. The source
// response still replaces it, even if it differs from the stream.
function Reply({ text, loading }: { text: string; loading: boolean }) {
  const [shown, setShown] = useState(text);
  if (!loading && shown !== text) setShown(text);
  return <Prose text={loading && shown.startsWith(text) ? shown : text} />;
}

const none: never[] = [];

// Each streaming update redraws the conversation. Keep unchanged turns
// memoized and pass cancellation separately from the owner's input actions.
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
  reviewed = false,
  onReview,
  subagents = none,
  calls = none,
  onWork,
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
  reviewed?: boolean;
  onReview?: (turn: string) => void;
  subagents?: readonly SubagentWork[];
  calls?: readonly Call[];
  onWork?: (work: string) => void;
}) {
  const { turn, live, fields, media, previews, incomplete, input, failures } =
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
        media={media}
        waiting={waiting}
        active={!ended && index === atWork(all)}
        // The end of the turn's last block is what it tells now.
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
    <article className={styles.turn} data-turn={turn.id}>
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
            <Dot state={readying ? "running" : "queued"} silent={!!readying} />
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
        {turn.state !== "queued" && (
          <p className={styles.meta}>
            {turn.seq > 0 && <span>#{turn.seq}</span>}
            {turn.created_at && (
              <time dateTime={turn.created_at}>
                {dayAndTime(turn.created_at)}
              </time>
            )}
            {text && <CopyAnswer answer={text} what="request" />}
          </p>
        )}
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
        {onWork && (subagents.length > 0 || calls.length > 0) && (
          <Called subagents={subagents} calls={calls} onWork={onWork} />
        )}
        {ended && onReview && (
          <Changed
            session={session}
            turn={turn}
            reviewed={reviewed}
            onReview={onReview}
          />
        )}
        <Outcome
          turn={turn}
          agent={agent}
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
        />
      </div>
    </article>
  );
});

function Outcome({
  turn,
  agent,
  stoppedBy,
  answers,
  answer,
  onAgain,
}: {
  turn: Turn;
  agent: string;
  stoppedBy?: string;
  answers: boolean;
  answer?: string;
  onAgain?: (turn: Turn) => Promise<void>;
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
            {turn.waiting ? (
              <>
                <Dot state="waiting" silent />
                Waits for an answer
              </>
            ) : (
              <Working agent={agent} at={stepOf(turn)} from={turn.started_at} />
            )}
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
          {answer && <CopyAnswer answer={answer} />}
          <span title={spent(turn)}>
            {lasted(turn.started_at, turn.ended_at)}
            {turn.usage?.total_tokens !== undefined &&
              ` · ${amount(turn.usage.total_tokens)} tokens`}
          </span>
        </p>
      )}
    </>
  );
}

// The step of its plan that the turn is at.
const stepOf = (turn: Turn) =>
  turn.items
    ?.findLast((item) => item.type === "plan")
    ?.entries?.find(({ status }) => status === "in_progress")?.content;

// The tokens that a turn took, by what they were for.
function spent({ usage }: Turn): string | undefined {
  const told = [
    usage?.input_tokens !== undefined && `${amount(usage.input_tokens)} in`,
    usage?.output_tokens !== undefined && `${amount(usage.output_tokens)} out`,
  ].filter(Boolean);
  return told.length > 0 ? told.join(", ") : undefined;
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
