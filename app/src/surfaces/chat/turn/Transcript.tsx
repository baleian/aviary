import { useQueries } from "@tanstack/react-query";
import { Fragment, memo, useMemo } from "react";
import type { Item, Work as Beside } from "../../../client/api.ts";
import { spliced } from "../../../client/bodies.ts";
import { unanswered } from "../../../client/turn.ts";
import { type Between, type Stretch, wordsIn } from "../../../client/work.ts";
import { useApi } from "../../../shell/queries.ts";
import { Prose } from "../../../ui/Prose.tsx";
import { atWork, blocks, type Said } from "./blocks.ts";
import { Given } from "./Given.tsx";
import { Plan } from "./Plan.tsx";
import { Work } from "./Steps.tsx";
import type { Call } from "./tool.ts";
import styles from "./TurnView.module.css";
import { detailNodes, useDetails } from "./useDetails.tsx";

// What an agent said and did beside the turns, as those of a turn are
// shown. A message that it got from another agent stands where a person's
// does. base is where the long values of the work are.
export function Transcript({
  work,
  base,
  stretches,
}: {
  work: Beside;
  base: string;
  stretches: readonly Stretch[];
}) {
  return stretches.map((stretch, at) => (
    <Piece
      key={stretch.message?.id ?? at}
      base={base}
      stretch={stretch}
      // The agent's own response begins with what another agent told it,
      // which that agent's own record shows.
      bare={work.kind === "response"}
      over={work.ended_at !== undefined}
      last={at === stretches.length - 1}
    />
  ));
}

const complete = new Set<Item>();

const Piece = memo(function Piece({
  base,
  stretch: { message, turn: told, began },
  bare,
  over,
  last,
}: {
  base: string;
  stretch: Stretch;
  bare: boolean;
  over: boolean;
  last: boolean;
}) {
  const { turn, fields } = useDetails(told, base);
  const { said, keys, waiting } = useMemo(() => {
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
    return { said, keys: keysOf(said, from), waiting };
  }, [turn, began, over]);
  const going = last && !over;
  return (
    <>
      {message && !bare && (
        <div className={styles.sent} data-out={message.sent || undefined}>
          {message.sent && (
            <span className={styles.from}>To another agent</span>
          )}
          <Words base={base} message={message} />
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
                  <Given pieces={block.item.content} />
                ) : null}
                {detailNodes(fields.get(block.item))}
              </Fragment>
            ) : block.type === "plan" ? (
              <Fragment key={keys[index]}>
                <Plan
                  entries={block.entries ?? []}
                  waiting={waiting.size > 0}
                  open={going}
                  over={over}
                />
                {detailNodes(fields.get(block))}
              </Fragment>
            ) : null,
          )}
        </div>
      )}
    </>
  );
});

// What a message between two agents says. A long one is read as it shows.
function Words({ base, message }: { base: string; message: Between }) {
  const api = useApi();
  const { pieces } = message;
  const read = useQueries({
    queries: pieces.map(({ bodies = [] }) => ({
      queryKey: ["words", base, bodies],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        Promise.all(bodies.map((ref) => api.body(base, ref, 0, signal))),
      enabled: bodies.length > 0,
      staleTime: Infinity,
      retry: false,
    })),
  });
  const words = pieces.map(({ content, bodies = [] }, at) => {
    const texts = read[at]?.data;
    return wordsIn(texts ? spliced(content, bodies, texts) : content);
  });
  return <div className={styles.bubble}>{words.join("")}</div>;
}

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
