import { memo, useState } from "react";
import type { Item, Turn, Unsupported } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Prose } from "../../ui/Prose.tsx";
import { amount, lasted } from "../../ui/when.ts";
import styles from "./TurnView.module.css";

// A turn: the message that began it, and then what the agent said. mine
// tells whether the person who reads sent the message. readying tells how
// the session's sandbox is readied for the turn, while it is, and
// stoppedBy who stopped the turn, if it was someone else than the person
// who reads. onCancel takes the message of a turn back that still waits
// for its turn, for those who may act in the session. So is onAgain, which
// sends the message of a turn that failed or waited too long again. Each
// is told the turn, and a turn that is given what it was given before is
// not drawn again: a conversation is drawn anew for every piece that one
// of its turns is told.
export const TurnView = memo(function TurnView({
  turn,
  mine,
  readying,
  stoppedBy,
  onCancel,
  onAgain,
}: {
  turn: Turn;
  mine: boolean;
  readying?: "starting" | "waking";
  stoppedBy?: string;
  onCancel?: (turn: string) => void;
  onAgain?: (turn: Turn) => Promise<void>;
}) {
  const text = turn.message.parts.flatMap((part) => part.text ?? []).join("\n");
  return (
    <article className={styles.turn}>
      <div
        className={styles.sent}
        data-queued={turn.state === "queued" || undefined}
      >
        {!mine && turn.sender?.name && (
          <span className={styles.from}>{turn.sender.name}</span>
        )}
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
        {blocks(turn.items ?? []).map((block, index) =>
          typeof block === "string" ? (
            <Prose key={index} text={block} />
          ) : (
            // The turn runs without them.
            (block.servers ?? []).map((server) => (
              <p key={`${index}:${server.name}`} className={styles.state}>
                The harness cannot use the MCP server {server.name}
              </p>
            ))
          ),
        )}
        <Outcome turn={turn} stoppedBy={stoppedBy} onAgain={onAgain} />
      </div>
    </article>
  );
});

// How the turn is, under what the agent said: that it goes on, how it
// ended if not well, and what it took if it did.
function Outcome({
  turn,
  stoppedBy,
  onAgain,
}: {
  turn: Turn;
  stoppedBy?: string;
  onAgain?: (turn: Turn) => Promise<void>;
}) {
  return (
    <>
      {turn.incomplete && (
        <p className={styles.state}>The record of this turn was lost.</p>
      )}
      {turn.state === "running" && (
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
        </p>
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

// The items of a turn as what the agent said: each text that it said, and
// the MCP servers that its harness cannot use.
type Said = string | Unsupported;

function blocks(items: Item[]): Said[] {
  return items.flatMap((item): Said[] =>
    item.type === "message" && item.text
      ? [item.text]
      : item.type === "mcp_unsupported" && "servers" in item
        ? [item]
        : [],
  );
}
