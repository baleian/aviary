import { Check, ChevronRight, X } from "lucide-react";
import { memo, useMemo } from "react";
import type { Approval, ToolCall } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { changeOf, shownBy } from "./change.ts";
import { Counts, Diff } from "./Diff.tsx";
import { Carried } from "./Files.tsx";
import { given } from "./shown.ts";
import styles from "./Steps.module.css";
import { about, textOf, verbOf } from "./tool.ts";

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
