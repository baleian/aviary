import { Fragment, memo, type ReactNode, useMemo, useState } from "react";
import type { Item, Work as Beside } from "../../../client/api.ts";
import { unanswered } from "../../../client/turn.ts";
import type { Stretch } from "../../../client/work.ts";
import { Prose } from "../../../ui/Prose.tsx";
import { atWork, blocks, type Said } from "./blocks.ts";
import { Expand } from "./Details.tsx";
import { Given } from "./Given.tsx";
import { Plan } from "./Plan.tsx";
import { Work } from "./Steps.tsx";
import type { Call } from "./tool.ts";
import styles from "./TurnView.module.css";

// What an agent said and did beside the turns, as those of a turn are
// shown. A message that it got from another agent stands where a person's
// does. onWhole reads what was left out of an event.
export function Transcript({
  work,
  stretches,
  onWhole,
}: {
  work: Beside;
  stretches: readonly Stretch[];
  onWhole: (seq: number) => Promise<void>;
}) {
  return stretches.map((stretch, at) => (
    <Piece
      key={stretch.message?.id ?? at}
      of={`${work.id}:${at}`}
      stretch={stretch}
      // The agent's own response begins with what another agent told it,
      // which that agent's own record shows.
      bare={work.kind === "response"}
      over={work.ended_at !== undefined}
      last={at === stretches.length - 1}
      onWhole={onWhole}
    />
  ));
}

const complete = new Set<Item>();

const Piece = memo(function Piece({
  of,
  stretch: { message, turn, began },
  bare,
  over,
  last,
  onWhole,
}: {
  of: string;
  stretch: Stretch;
  bare: boolean;
  over: boolean;
  last: boolean;
  onWhole: (seq: number) => Promise<void>;
}) {
  const { said, keys, fields, waiting } = useMemo(() => {
    const fields = new Map<Item, Map<string, ReactNode>>();
    for (const { item, field, generation, end, dropped } of turn.excerpts ??
      []) {
      const call = turn.items?.[item - 1];
      if (call?.type !== "tool_call" || field === "meta") continue;
      const parts = fields.get(call) ?? new Map<string, ReactNode>();
      // The output is what the call shows, which is told of before it.
      if (
        dropped &&
        field === "output" &&
        (call.content?.length || parts.has("content"))
      )
        continue;
      parts.set(
        field,
        dropped ? (
          <p key={field} className={styles.state}>
            There was no room to keep the {named(field)}
          </p>
        ) : end > 0 ? (
          <LeftOut
            key={field}
            field={field}
            bytes={end}
            onRead={() => onWhole(generation)}
          />
        ) : field === "content" ? null : (
          <pre key={field} className={styles.source}>
            {textOf(call[field as "input" | "output"])}
          </pre>
        ),
      );
      fields.set(call, parts);
    }
    // What still waits for an answer is asked apart from the record.
    const waiting = new Map<string, Call>();
    const items = (turn.items ?? []).flatMap((item): Item[] => {
      if (!unanswered(item)) return [item];
      if (over) return [{ ...item, outcome: "cancelled" }];
      if (item.tool_call) waiting.set(item.tool_call.id, item.tool_call);
      return [];
    });
    const said = blocks(items, false, complete);
    const from = new Map(turn.items?.map((item, at) => [item, began[at]]));
    return { said, keys: keysOf(said, from), fields, waiting };
  }, [turn, began, over, onWhole]);
  const going = last && !over;
  return (
    <>
      {message && !bare && (
        <div className={styles.sent} data-out={message.sent || undefined}>
          {message.sent && (
            <span className={styles.from}>To another agent</span>
          )}
          <div className={styles.bubble}>{message.text}</div>
        </div>
      )}
      {said.length > 0 && (
        <div className={styles.answer}>
          {said.map((block, index) =>
            Array.isArray(block) ? (
              <Work
                key={keys[index]}
                items={block}
                fields={fields}
                waiting={waiting}
                active={going && index === atWork(said)}
                live={going && index === said.length - 1}
                over={over}
              />
            ) : block.type === "message" ? (
              <Fragment key={keys[index]}>
                {block.item.text && <Prose text={block.item.text} />}
                {block.item.content?.length ? (
                  <Given
                    of={`${of}:${keys[index]}`}
                    pieces={block.item.content}
                  />
                ) : null}
              </Fragment>
            ) : block.type === "plan" ? (
              <Plan
                key={keys[index]}
                entries={block.entries ?? []}
                waiting={waiting.size > 0}
                open={going}
                over={over}
              />
            ) : null,
          )}
        </div>
      )}
    </>
  );
});

// What tells each block from the others, also as what is before them all is
// read: the event that it began with, and for what the agent did between two
// blocks, the one before that.
function keysOf(
  said: Said[],
  from: ReadonlyMap<Item, number | undefined>,
): string[] {
  let last = "";
  return said.map((block) => {
    if (Array.isArray(block)) return `after ${last}`;
    const began =
      block.type === "subagents"
        ? block.items[0]!
        : "item" in block
          ? block.item
          : block;
    return (last = String(from.get(began)));
  });
}

// What a person calls a field of a call.
const named = (field: string) => (field === "content" ? "result" : field);

function textOf(value: unknown): string {
  return typeof value === "string" ? value : JSON.stringify(value, null, 2);
}

// Reads a field of a call that the list of events left out.
function LeftOut({
  field,
  bytes,
  onRead,
}: {
  field: string;
  bytes: number;
  onRead: () => Promise<void>;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  return (
    <>
      <Expand
        full={false}
        busy={busy}
        label={`Show full ${named(field)}`}
        overlay={false}
        bytes={bytes}
        onClick={() => {
          setBusy(true);
          setError(undefined);
          onRead().catch((failed: unknown) => {
            setBusy(false);
            setError(failed instanceof Error ? failed.message : String(failed));
          });
        }}
      />
      {error && (
        <p role="alert" className={styles.refused}>
          {error}
        </p>
      )}
    </>
  );
}
