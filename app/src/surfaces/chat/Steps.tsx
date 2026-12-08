import { Check, ChevronRight, X } from "lucide-react";
import type { ToolCall } from "../../client/api.ts";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { changeOf } from "./change.ts";
import { Counts, Diff } from "./Diff.tsx";
import styles from "./Steps.module.css";

// What a call of a tool is called, by the kind of the tool.
const verbs: Record<string, string> = {
  execute: "Run",
  read: "Read",
  edit: "Edit",
  delete: "Delete",
  move: "Move",
  search: "Search",
  fetch: "Fetch",
  think: "Think",
};

// A call of a tool in a line: how it went, what the tool does, and what it
// was called on. A line whose call shows something opens to show it. over
// tells that the turn has ended, when a call that did not end is not going
// on.
export function Step({ call, over }: { call: ToolCall; over: boolean }) {
  const verb = verbs[call.kind ?? ""] ?? (call.mcp ? "Call" : "Use");
  const shown = textOf(call);
  // The files that the call changed, each with its change.
  const changes = (call.content ?? [])
    .filter((piece) => piece.type === "diff" && piece.path)
    .map((piece) => ({ path: piece.path!, ...changeOf(piece) }));
  const line = (
    <>
      <State status={call.status} over={over} />
      <b>{verb}</b>
      <span className={styles.what}>{about(call, verb)}</span>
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
  if (!shown && changes.length === 0) {
    return <div className={styles.step}>{line}</div>;
  }
  return (
    <details className={styles.more}>
      <summary className={styles.step}>
        {line}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <div className={styles.under}>
        {changes.map(({ path, parts }) => (
          <div key={path}>
            {/* The line names the file of a call that changed one. */}
            {changes.length > 1 && <p className={styles.path}>{path}</p>}
            <Diff parts={parts} />
          </div>
        ))}
        {shown && <pre className={styles.shown}>{shown}</pre>}
      </div>
    </details>
  );
}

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
    <Dot state="running" />
  );
}

// The text under one of the names in what a tool was given, if it has one.
function given(input: unknown, ...names: string[]): string | undefined {
  if (typeof input !== "object" || input === null) return undefined;
  for (const name of names) {
    const value = (input as Record<string, unknown>)[name];
    if (typeof value === "string" && value) return value;
    if (Array.isArray(value) && value.every((one) => typeof one === "string")) {
      return value.join(" ");
    }
  }
  return undefined;
}

// What the call is about, in a line: the command that it runs, the file
// that it reads or changes, the address that it fetches, what it searches
// for. Else its title, without the verb that the line has already.
function about(call: ToolCall, verb: string): string {
  const path =
    call.locations?.[0]?.path ??
    call.content?.find((piece) => piece.type === "diff")?.path;
  const found =
    call.kind === "execute"
      ? given(call.input, "command", "cmd")
      : call.kind === "fetch"
        ? given(call.input, "url")
        : call.kind === "search"
          ? given(call.input, "query", "pattern")
          : call.kind === "read" ||
              call.kind === "edit" ||
              call.kind === "delete" ||
              call.kind === "move"
            ? path
            : call.mcp?.tool;
  const title = call.title ?? "";
  return (
    found ??
    (title.toLowerCase().startsWith(`${verb.toLowerCase()} `)
      ? title.slice(verb.length + 1)
      : title)
  );
}

// The texts that the call shows, such as what a command printed.
function textOf(call: ToolCall): string {
  return (call.content ?? [])
    .flatMap((piece) => (piece.type === "text" && piece.text ? piece.text : []))
    .join("\n")
    .trimEnd();
}
