import { Check, Copy } from "lucide-react";
import { memo, useMemo, useState } from "react";
import type {
  Approval,
  Block,
  Item,
  Plan as PlanItem,
  Turn,
  Unsupported,
} from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { useCopy } from "../../../ui/copy.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Fork as ForkGlyph } from "../../../ui/glyphs.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Prose } from "../../../ui/Prose.tsx";
import { Tooltip } from "../../../ui/Tooltip.tsx";
import { amount, lasted } from "../../../ui/when.ts";
import { Carried } from "../files/Carried.tsx";
import { carried, given } from "../files/shown.ts";
import { Ask } from "./Ask.tsx";
import { Plan } from "./Plan.tsx";
import { Work } from "./Steps.tsx";
import styles from "./TurnView.module.css";

// A turn: the message that began it, and then what the agent said, with
// what it thought and did before each thing that it said folded into a
// line. mine tells whether the person who reads sent the message.
// readying tells how the session's sandbox is readied for the turn, while
// it is, and stoppedBy who stopped the turn, if it was someone else than
// the person who reads. onCancel takes the message of a turn back that
// still waits for its turn, and onAnswer answers a request of a turn with
// one of its options: both for those who may act in the session. So is
// onAgain, which sends the message of a turn that failed or waited too
// long again. Each is told the turn. onFork forks the session from the turn,
// its last. A turn that completed copies what the agent said last. A turn that is given what it was given before is not drawn
// again: a conversation is drawn anew for every piece that one of its turns
// is told.
export const TurnView = memo(function TurnView({
  turn,
  mine,
  readying,
  stoppedBy,
  onCancel,
  onAnswer,
  onAgain,
  onFork,
}: {
  turn: Turn;
  mine: boolean;
  readying?: "starting" | "waking";
  stoppedBy?: string;
  onCancel?: (turn: string) => void;
  onAnswer?: (turn: string, request: string, option: string) => Promise<void>;
  onAgain?: (turn: Turn) => Promise<void>;
  onFork?: () => Promise<unknown>;
}) {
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
  const said = blocks(turn.items ?? []);
  return (
    <article className={styles.turn}>
      <div
        className={styles.sent}
        data-queued={turn.state === "queued" || undefined}
      >
        {!mine && turn.sender?.name && (
          <span className={styles.from}>{turn.sender.name}</span>
        )}
        {files.length > 0 && <Carried files={files} />}
        {text && <div className={styles.bubble}>{text}</div>}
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
      </div>
      <div className={styles.answer}>
        {said.map((block, index, all) =>
          typeof block === "string" ? (
            <Prose key={index} text={block} />
          ) : Array.isArray(block) ? (
            <Work
              key={index}
              of={`${turn.id}:${index}`}
              items={block}
              // What a turn is doing now shows as it is done, and the
              // end of the turn's last block is what it tells now.
              open={!ended && index === all.findLastIndex(Array.isArray)}
              live={!ended && index === all.length - 1}
              over={ended}
            />
          ) : block.type === "message" ? (
            <Given
              key={index}
              of={`${turn.id}:${index}`}
              pieces={block.content}
            />
          ) : block.type === "mcp_unsupported" ? (
            // The turn runs without them.
            (block.servers ?? []).map((server) => (
              <p key={`${index}:${server.name}`} className={styles.state}>
                The harness cannot use the MCP server {server.name}
              </p>
            ))
          ) : block.type === "plan" ? (
            // The plan of a turn that goes on shows how far the turn is.
            <Plan
              key={index}
              entries={block.entries ?? []}
              open={!ended}
              over={ended}
            />
          ) : (
            <Ask
              key={index}
              request={block}
              onAnswer={
                onAnswer && ((option) => onAnswer(turn.id, block.id, option))
              }
            />
          ),
        )}
        <Outcome
          turn={turn}
          stoppedBy={stoppedBy}
          answers={onAnswer !== undefined}
          answer={lastSaid(said)}
          onAgain={onAgain}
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
  onFork?: () => Promise<unknown>;
}) {
  return (
    <>
      {turn.incomplete && (
        <p className={styles.state}>The record of this turn was lost.</p>
      )}
      {turn.state === "running" && !(turn.waiting && answers) && (
        <p className={styles.state}>
          <Dot state={turn.waiting ? "waiting" : "running"} />
          {turn.waiting ? "Waits for an answer" : "Working"}
        </p>
      )}
      {turn.state === "failed" && (
        <p className={styles.state}>
          <Dot state="failed" />
          {turn.failure?.message ?? turn.failure?.reason ?? "Failed"}
          {onAgain && <Again onAgain={() => onAgain(turn)} />}
        </p>
      )}
      {turn.state === "cancelled" && (
        <p className={styles.state}>Stopped{stoppedBy && ` by ${stoppedBy}`}</p>
      )}
      {turn.state === "expired" && (
        <p className={styles.state}>
          Waited in the queue for too long
          {onAgain && <Again onAgain={() => onAgain(turn)} />}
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
// the session from it, which says why if the server did not, and copying
// what the agent said last.
function Acts({
  answer,
  onFork,
}: {
  answer?: string;
  onFork?: () => Promise<unknown>;
}) {
  const [forking, setForking] = useState(false);
  const [refused, setRefused] = useState<string>();
  const [copied, copy] = useCopy();
  return (
    <>
      {onFork && (
        <Tooltip label="Fork">
          <button
            type="button"
            className={styles.act}
            disabled={forking}
            onClick={() => {
              setForking(true);
              setRefused(undefined);
              onFork()
                .catch((error: unknown) =>
                  setRefused(
                    error instanceof Error ? error.message : String(error),
                  ),
                )
                .finally(() => setForking(false));
            }}
          >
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
      {onFork && refused && (
        <span className={styles.refused}>Not forked: {refused}</span>
      )}
    </>
  );
}

// Sends the message of a turn again, and says why if the server did not
// take it.
function Again({ onAgain }: { onAgain: () => Promise<void> }) {
  const [sending, setSending] = useState(false);
  const [refused, setRefused] = useState<string>();
  return (
    <>
      <button
        type="button"
        disabled={sending}
        onClick={() => {
          setSending(true);
          setRefused(undefined);
          onAgain()
            .catch((error: unknown) =>
              setRefused(
                error instanceof Error ? error.message : String(error),
              ),
            )
            .finally(() => setSending(false));
        }}
      >
        Send again
      </button>
      {refused && <span className={styles.refused}>Not sent: {refused}</span>}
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
// that is not text, its plan, what it asks a person and no one has
// answered, the MCP servers that its harness cannot use, and between them
// what it thought and did, each run of it a list.
type Said =
  | string
  | Item[]
  | { type: "message"; content: Block[] }
  | PlanItem
  | Approval
  | Unsupported;

function blocks(items: Item[]): Said[] {
  const all: Said[] = [];
  for (const item of items) {
    const last = all.at(-1);
    if (item.type === "message") {
      if (item.text) all.push(item.text);
      else if (item.content?.length) {
        all.push({ type: "message", content: item.content });
      }
    } else if (item.type === "plan" || item.type === "mcp_unsupported") {
      all.push(item);
    } else if (item.type === "approval" && !item.outcome && !item.answered_by) {
      all.push(item);
    } else if (Array.isArray(last)) {
      last.push(item);
    } else {
      all.push([item]);
    }
  }
  return all;
}

// What the agent said last in a turn, as it wrote it: its last text, with
// the texts right before it that nothing comes between.
function lastSaid(said: Said[]): string | undefined {
  const end = said.findLastIndex((block) => typeof block === "string");
  if (end < 0) return undefined;
  let start = end;
  while (start > 0 && typeof said[start - 1] === "string") start--;
  return said.slice(start, end + 1).join("\n\n");
}
