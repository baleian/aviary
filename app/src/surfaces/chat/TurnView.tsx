import { Check, ChevronRight } from "lucide-react";
import type { Item, Turn } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { Prose } from "../../ui/Prose.tsx";
import styles from "./TurnView.module.css";
import { amount, lasted } from "./when.ts";

// A turn: the message that began it, and then what the agent said, with
// what it thought and did before each thing that it said folded into a
// line. mine tells whether the person who reads sent the message, and
// onCancel takes a message back that still waits for its turn.
export function TurnView({
  turn,
  mine,
  onCancel,
}: {
  turn: Turn;
  mine: boolean;
  onCancel?: () => void;
}) {
  const text = turn.message.parts.flatMap((part) => part.text ?? []).join("\n");
  const files = turn.message.parts.flatMap((part) => part.filename ?? []);
  const ended = turn.state !== "queued" && turn.state !== "running";
  return (
    <article className={styles.turn}>
      <div
        className={styles.sent}
        data-queued={turn.state === "queued" || undefined}
      >
        {!mine && turn.sender?.name && (
          <span className={styles.from}>{turn.sender.name}</span>
        )}
        {files.length > 0 && (
          <div className={styles.files}>
            {files.map((name, index) => (
              <span key={index}>{name}</span>
            ))}
          </div>
        )}
        {text && <div className={styles.bubble}>{text}</div>}
        {turn.state === "queued" && (
          <span className={styles.under}>
            <Dot state="queued" />
            {/* The server has not told the turn of the message yet. */}
            {turn.seq === 0 ? "Sending" : "Queued"}
            {turn.seq > 0 && onCancel && (
              <button type="button" onClick={onCancel}>
                Cancel
              </button>
            )}
          </span>
        )}
      </div>
      <div className={styles.answer}>
        {blocks(turn.items ?? []).map((block, index, all) =>
          typeof block === "string" ? (
            <Prose key={index} text={block} />
          ) : (
            <Work
              key={index}
              items={block}
              // What a turn is doing now shows as it is done.
              open={!ended && index === all.length - 1}
            />
          ),
        )}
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
          </p>
        )}
        {turn.state === "cancelled" && <p className={styles.state}>Stopped</p>}
        {turn.state === "expired" && (
          <p className={styles.state}>Waited in the queue for too long</p>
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
      </div>
    </article>
  );
}

// What the agent thought and did between two things that it said, folded
// into a line that tells how much it was.
function Work({ items, open }: { items: Item[]; open: boolean }) {
  const steps = items.filter((item) => item.type === "tool_call").length;
  return (
    <details className={styles.work} open={open}>
      <summary>
        {steps === 0 ? "Thought" : steps === 1 ? "1 step" : `${steps} steps`}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      {items.map((item, index) =>
        item.type === "thought" ? (
          <p key={index} className={styles.thought}>
            {item.text}
          </p>
        ) : item.type === "tool_call" ? (
          <p key={index} className={styles.step}>
            {item.status === "completed" ? (
              <i className={styles.done}>
                <Icon glyph={Check} size={10} />
              </i>
            ) : item.status === "failed" ? (
              <Dot state="failed" />
            ) : (
              <Dot state="running" />
            )}
            <span>{item.title}</span>
          </p>
        ) : null,
      )}
    </details>
  );
}

// The items of a turn as what the agent said, each a text, and between
// them what it thought and did, each run of it a list.
function blocks(items: Item[]): (string | Item[])[] {
  const all: (string | Item[])[] = [];
  for (const item of items) {
    const last = all.at(-1);
    if (item.type === "message") {
      if (item.text) all.push(item.text);
    } else if (Array.isArray(last)) {
      last.push(item);
    } else {
      all.push([item]);
    }
  }
  return all;
}
