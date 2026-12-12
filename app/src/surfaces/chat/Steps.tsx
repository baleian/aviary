import { Check, ChevronRight, X } from "lucide-react";
import { memo, type MouseEvent, useMemo, useState } from "react";
import type { Approval, Item, ToolCall } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { changeOf, shownBy } from "./change.ts";
import { Counts, Diff } from "./Diff.tsx";
import { Carried } from "./Files.tsx";
import { given } from "./shown.ts";
import styles from "./Steps.module.css";
import { about, textOf, verbOf } from "./tool.ts";

// What the agent thought and did between two things that it said, folded
// into a line that tells how much it was: under it, a line for each thing
// that it thought, called or asked. A thought alone is its own line. live
// tells that the last of the items is what the turn tells now, over that
// the turn has ended, and of tells the calls from those of other turns.
export function Work({
  items,
  of,
  open,
  live,
  over,
}: {
  items: Item[];
  of: string;
  open: boolean;
  live: boolean;
  over: boolean;
}) {
  const [only] = items;
  if (items.length === 1 && only?.type === "thought") {
    return <Thought text={only.text ?? ""} live={live} alone />;
  }
  const steps = items.filter((item) => item.type === "tool_call").length;
  return (
    <details className={styles.work} open={open}>
      <summary>
        {steps === 0 ? "Thought" : steps === 1 ? "1 step" : `${steps} steps`}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      {items.map((item, index) =>
        item.type === "thought" ? (
          <Thought
            key={index}
            text={item.text ?? ""}
            live={live && index === items.length - 1}
          />
        ) : item.type === "tool_call" ? (
          <Step key={index} call={item} of={`${of}:${index}`} over={over} />
        ) : item.type === "approval" ? (
          <Asked key={index} request={item} />
        ) : null,
      )}
    </details>
  );
}

// How many lines of a thought show while it is told.
const told = 3;

// What the agent thought, folded into a line that opens to all of it, a
// line of it a block: one that grows changes only its last. While the
// thought is told, live, its line says so, and under the line are its last
// lines, which are all that is drawn of it then, however long it is. A
// thought that has been told names how it begins on its line, until it is
// open. alone tells that it is all that the agent did between two things
// that it said: its line is then as the one that such work folds into.
const Thought = memo(function Thought({
  text,
  live,
  alone = false,
}: {
  text: string;
  live: boolean;
  alone?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const lines = text.split("\n");
  // The line opens with what it holds drawn already.
  const toggle = (event: MouseEvent) => {
    event.preventDefault();
    setOpen((was) => !was);
  };
  const from = Math.max(lines.length - told, 0);
  return (
    <div>
      <details className={alone ? styles.work : styles.more} open={open}>
        {alone ? (
          <summary onClick={toggle}>
            {live && <Dot state="running" silent />}
            {live ? "Thinking" : "Thought"}
            <Icon glyph={ChevronRight} size={14} />
          </summary>
        ) : (
          <summary className={styles.step} onClick={toggle}>
            {live ? (
              <span className={styles.mark}>
                <Dot state="running" silent />
              </span>
            ) : (
              <i className={styles.thinks} aria-hidden>
                ∴
              </i>
            )}
            <b>{live ? "Thinking" : "Thought"}</b>
            {!live && !open && (
              <span className={styles.said}>
                {lines.find((line) => line.trim() !== "")}
              </span>
            )}
            <Icon glyph={ChevronRight} size={14} />
          </summary>
        )}
        {open && (
          <div className={styles.thought} data-alone={alone || undefined}>
            {lines.map((line, index) => (
              // An empty line is as tall as one that has text.
              <div key={index}>{line || <br />}</div>
            ))}
          </div>
        )}
      </details>
      {live && !open && (
        <div className={styles.tail} data-alone={alone || undefined}>
          {lines.slice(from).map((line, index) => (
            <div key={from + index}>{line || <br />}</div>
          ))}
        </div>
      )}
    </div>
  );
});

// A call of a tool in a line: how it went, what the tool does, and what it
// was called on. A line whose call shows something opens to show it. over
// tells that the turn has ended, when a call that did not end is not going
// on, and of tells the call from those of other turns. A call that is as
// it was is not drawn again, which a turn that goes on is for every piece
// that it is told.
export const Step = memo(function Step({
  call,
  of,
  over,
}: {
  call: ToolCall;
  of: string;
  over: boolean;
}) {
  const shown = textOf(call);
  // What the call shows that is not text, as a picture that a tool took.
  const files = useMemo(
    () =>
      (call.content ?? []).flatMap(
        (piece, index) => given(piece, `${of}:${index}`) ?? [],
      ),
    [call.content, of],
  );
  // The files that the call changed, each with its change.
  const changes = useMemo(
    () =>
      shownBy(call).map(({ content, line }) => ({
        path: content.path!,
        ...changeOf(content, line),
      })),
    [call],
  );
  const line = (
    <>
      <State status={call.status} over={over} />
      <b>{verbOf(call)}</b>
      <span className={styles.what}>{about(call)}</span>
      {changes.length > 0 && (
        <Counts
          added={changes.reduce((sum, change) => sum + change.added, 0)}
          removed={changes.reduce((sum, change) => sum + change.removed, 0)}
        />
      )}
      {call.status === "failed" && (
        <span className={styles.result}>Failed</span>
      )}
    </>
  );
  if (!shown && changes.length === 0 && files.length === 0) {
    return <div className={styles.step}>{line}</div>;
  }
  return (
    <details className={styles.more}>
      <summary className={styles.step}>
        {line}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <div className={styles.under}>
        {changes.map(({ path, parts }, index) => (
          <div key={index}>
            {/* The line names the file of a call that changed one. */}
            {changes.length > 1 && <p className={styles.path}>{path}</p>}
            <Diff parts={parts} />
          </div>
        ))}
        {shown && <pre className={styles.shown}>{shown}</pre>}
        {files.length > 0 && <Carried files={files} side="start" />}
      </div>
    </details>
  );
});

// How a call went, as a mark at the beginning of its line.
function State({ status, over }: { status?: string; over: boolean }) {
  if (status === "completed") {
    return (
      <i className={styles.done} role="img" aria-label="Done">
        <Icon glyph={Check} size={10} />
      </i>
    );
  }
  if (status === "failed") {
    return (
      <i className={styles.failed} role="img" aria-label="Failed">
        <Icon glyph={X} size={10} />
      </i>
    );
  }
  return over ? (
    <i className={styles.left} role="img" aria-label="Not done" />
  ) : (
    <span className={styles.mark}>
      <Dot state="running" />
    </span>
  );
}

// A request for a person's leave that has its outcome, in a line: what
// was asked, and what was answered, by whom if the server tells.
export function Asked({ request }: { request: Approval }) {
  const chosen = request.options?.find(
    (option) => option.id === request.option_id,
  );
  const allowed = chosen?.kind?.startsWith("allow");
  const by = request.answered_by?.name;
  return (
    <div className={styles.step}>
      {allowed ? (
        <i className={styles.done} role="img" aria-label="Allowed">
          <Icon glyph={Check} size={10} />
        </i>
      ) : (
        <i className={styles.left} role="img" aria-label="Not allowed" />
      )}
      <b>Asked</b>
      <span className={styles.what}>
        {about(request.tool_call ?? { id: "" })}
      </span>
      <span className={styles.answered}>
        {request.outcome === "cancelled"
          ? "Not answered"
          : (chosen?.name ?? request.option_id)}
        {by && ` · ${by}`}
      </span>
    </div>
  );
}
