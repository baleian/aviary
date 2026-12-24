import { ChevronRight } from "lucide-react";
import { Fragment, memo, type MouseEvent, useMemo, useState } from "react";
import type { Approval, Block, Item, ToolCall } from "../../../client/api.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { Tick } from "../../../ui/Tick.tsx";
import { Carried } from "../files/Carried.tsx";
import { Pictures } from "../files/Pictures.tsx";
import { given, type Shown } from "../files/shown.ts";
import { Viewer } from "../files/Viewer.tsx";
import { changeOf, shownBy } from "./change.ts";
import { Expand } from "./Details.tsx";
import { Counts, Diff } from "./Diff.tsx";
import styles from "./Steps.module.css";
import {
  about,
  shortly,
  type Call,
  firstLine,
  inShort,
  textOf,
  verbOf,
} from "./tool.ts";
import { detailNodes, type FieldDetails } from "./useDetails.tsx";

// How many lines the work takes while the agent is at it.
const room = 4;

// What the agent thought and did between two things that it said, folded
// into a line that tells how much it was: under it, a line for each thing
// that it thought, called or asked. A thought alone is its own line. While
// the agent is at it, active, the latest lines show under that line, which
// is there once they are more than there is room for. The pictures that the calls showed are drawn whether anything is folded or
// not: each under the line of its call, or all under the line that the
// work is folded into. live tells that the last of the items is what the
// turn tells now, and over that the turn has ended. of tells the calls
// from those of other turns.
export function Work({
  items,
  fields,
  waiting,
  of,
  active,
  live,
  over,
}: {
  items: Item[];
  fields?: ReadonlyMap<Item, FieldDetails>;
  waiting: ReadonlyMap<string, Call>;
  of?: (pieces?: Block[]) => string;
  active: boolean;
  live: boolean;
  over: boolean;
}) {
  // Whether all of the work shows, which the person chooses. What they
  // opened while the agent was at it stays open.
  const [shown, setShown] = useState(false);
  const rolling = active && !shown;
  // The pictures of the calls, and the one that is open over the window,
  // by its key.
  const pictures = useMemo(
    () =>
      items.flatMap((item) =>
        item.type === "tool_call"
          ? filesOf(item, of?.(item.content)).pictures
          : [],
      ),
    [items, of],
  );
  const [viewed, setViewed] = useState<string>();
  const at = pictures.findIndex((file) => file.key === viewed);
  const [only] = items;
  if (items.length === 1 && only?.type === "thought") {
    return (
      <Thought
        text={only.text ?? ""}
        live={live}
        alone
        details={fields?.get(only)}
      />
    );
  }
  const calls = items.filter((item) => item.type === "tool_call");
  const steps = calls.length;
  const failed = calls.filter((call) => call.status === "failed").length;
  const pending = calls.filter((call) => waiting.has(call.id)).length;
  // A failure that the agent went on from is told, and no alarm.
  const broke = calls.at(-1)?.status === "failed";
  const now =
    !over &&
    calls.findLast(
      (call) => call.status === "in_progress" && !waiting.has(call.id),
    );
  // A single target or a failure is more useful than a count on its own.
  const focus =
    !shown &&
    !rolling &&
    (now || (broke && calls.at(-1)) || (steps === 1 && !pending && calls[0]));
  const detail = focus && about(focus) ? inShort(focus) : breakdown(calls);
  // What only the line tells: all but the latest, and what is there to see.
  const before = new Set(
    rolling && items.length > room
      ? items
          .slice(0, 1 - room)
          .filter(
            (item) =>
              item.type !== "tool_call" ||
              (!waiting.has(item.id) &&
                !filesOf(item, of?.(item.content)).pictures.length),
          )
      : [],
  );
  return (
    <>
      <details
        className={styles.work}
        data-rolling={rolling || undefined}
        open={shown || rolling}
        onToggle={({ currentTarget }) => {
          // Finding in the page opens it too.
          if (!rolling) setShown(currentTarget.open);
        }}
      >
        {/* The pictures move as the line opens or folds, not after. */}
        <summary
          hidden={rolling && before.size === 0}
          onClick={(event) => {
            event.preventDefault();
            setShown(!shown);
          }}
        >
          {/* They are counted by what they did, or beside the one told. */}
          {steps === 0 && <span>Thought</span>}
          {steps > 1 && focus && <span>{steps} steps</span>}
          {detail && (
            <span
              className={styles.detail}
              title={detail}
              data-live={(!!now && !shown && !rolling) || undefined}
            >
              {detail}
            </span>
          )}
          {pending > 0 && (
            <span className={styles.waiting}>{pending} pending</span>
          )}
          {failed > 0 && (
            <span className={styles.result} data-past={!broke || undefined}>
              {steps === 1 ? "Failed" : `${failed} failed`}
            </span>
          )}
          <Icon glyph={ChevronRight} size={14} />
        </summary>
        {items.map((item, index) =>
          before.has(item) ? null : item.type === "thought" ? (
            <Thought
              key={index}
              text={item.text ?? ""}
              details={fields?.get(item)}
              live={live && index === items.length - 1}
            />
          ) : item.type === "tool_call" ? (
            <Fragment key={index}>
              <Step
                call={item}
                details={fields?.get(item)}
                of={of?.(item.content)}
                over={over}
                waiting={waiting.get(item.id)}
              />
              {(shown || rolling) && (
                <Pictures
                  files={filesOf(item, of?.(item.content)).pictures}
                  className={styles.drawn}
                  onOpen={setViewed}
                />
              )}
            </Fragment>
          ) : item.type === "approval" ? (
            <Asked key={index} request={item} />
          ) : null,
        )}
      </details>
      {!shown && !rolling && <Pictures files={pictures} onOpen={setViewed} />}
      {at >= 0 && (
        <Viewer
          files={pictures}
          at={at}
          saves
          onMove={(to) => setViewed(pictures[to]!.key)}
          onClose={() => setViewed(undefined)}
        />
      )}
    </>
  );
}

const activities: Record<string, string> = {
  read: "read",
  edit: "edit",
  execute: "command",
  delete: "deletion",
  move: "move",
  fetch: "fetch",
  search: "search",
  think: "thought",
};

function breakdown(calls: ToolCall[]) {
  const counts = new Map<string, number>();
  for (const call of calls) {
    const name =
      activities[call.kind ?? ""] ?? (call.mcp ? "MCP call" : "tool call");
    counts.set(name, (counts.get(name) ?? 0) + 1);
  }
  return Array.from(counts, ([name, count]) => {
    const plural = name === "search" || name === "fetch" ? "es" : "s";
    return count + " " + name + (count === 1 ? "" : plural);
  }).join(" · ");
}

// A status update keeps the content array. A replacement gets a new
// file key even at the same position in a stream without a revision.
const read = new WeakMap<
  Block[],
  { of?: string; pictures: Shown[]; others: Shown[] }
>();
const empty = { pictures: [], others: [] };
let next = 0;

function filesOf({ content }: ToolCall, of?: string) {
  if (!content?.length) return empty;
  let files = read.get(content);
  if (!files || files.of !== of) {
    const key = of ?? `live:${++next}`;
    const all = content.flatMap(
      (piece, index) => given(piece, `${key}:${index}`, of === undefined) ?? [],
    );
    files = {
      of,
      pictures: all.filter((file) => file.kind.view === "image"),
      others: all.filter((file) => file.kind.view !== "image"),
    };
    read.set(content, files);
  }
  return files;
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
  details,
}: {
  text: string;
  live: boolean;
  alone?: boolean;
  details?: FieldDetails;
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
              <Tick state="running" silent />
            ) : (
              <i className={styles.thinks} aria-hidden />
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
            {detailNodes(details)}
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
// was called on. A line whose call shows something opens to show it, but
// for its pictures, which are drawn apart. over tells that the turn has
// ended, when a call that did not end is not going on, and of tells the
// call from those of other turns. A call that is as it was is not drawn
// again, which a turn that goes on is for every piece that it is told.
export const Step = memo(function Step({
  call,
  details,
  of,
  over,
  waiting,
}: {
  call: ToolCall;
  details?: FieldDetails;
  waiting?: Call;
  of?: string;
  over: boolean;
}) {
  const shown =
    textOf(call) ||
    (!details?.has("output") && typeof call.output === "string"
      ? call.output
      : "");
  // What the call shows that is not text, such as a file that a tool made.
  const files = filesOf(call, of).others;
  // The files that the call changed, each with its change.
  const changes = useMemo(
    () =>
      shownBy(call).map(({ content, line }) => ({
        path: content.path!,
        ...changeOf(content, line),
      })),
    [call],
  );
  const description = shortly(call);
  // The approval just below already shows the command. Keep a separate
  // line if it would show anything else, including output or a file.
  if (
    waiting &&
    !details &&
    !shown &&
    !call.content?.length &&
    description &&
    description === shortly(waiting)
  )
    return null;
  // A command of many lines is told by its first, and is whole inside.
  const command =
    call.kind === "execute" && description.trim().includes("\n")
      ? description
      : undefined;
  const verb = verbOf(call);
  const line = (
    <>
      {waiting ? (
        <span className={styles.paused}>
          <Dot state="waiting" />
        </span>
      ) : (
        <State status={call.status} over={over} />
      )}
      <b>{verb || description}</b>
      {verb && (
        <span className={styles.what} title={description}>
          {command ? firstLine(command) : description}
        </span>
      )}
      {changes.length > 0 && !changes.some((change) => change.incomplete) && (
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
  if (
    !details &&
    !shown &&
    !command &&
    changes.length === 0 &&
    files.length === 0
  ) {
    return <div className={styles.step}>{line}</div>;
  }
  return (
    <details className={styles.more}>
      <summary className={styles.step}>
        {line}
        <Icon glyph={ChevronRight} size={14} />
      </summary>
      <div className={styles.under}>
        {command && <pre className={styles.command}>{command}</pre>}
        {changes.map(({ path, ...change }, index) => (
          <div key={index}>
            {/* The line names the file of a call that changed one. */}
            {(changes.length > 1 || change.summary) && (
              <p className={styles.path}>{path}</p>
            )}
            <Diff {...change} />
          </div>
        ))}
        {shown && <ToolText text={shown} loaded={!!details?.has("content")} />}
        {files.length > 0 && <Carried files={files} side="start" />}
        {detailNodes(details)}
      </div>
    </details>
  );
});

// Live activity can carry the result directly, before a saved excerpt exists.
function ToolText({ text, loaded }: { text: string; loaded: boolean }) {
  const [full, setFull] = useState(false);
  const size = useMemo(
    () =>
      !loaded && text.length > 1024 ? new TextEncoder().encode(text).length : 0,
    [text, loaded],
  );
  const large = size > 4096;
  return (
    <>
      <pre
        className={styles.shown}
        data-preview={(large && !full) || undefined}
      >
        {large && !full
          ? text.slice(0, 1024).replace(/[\uD800-\uDBFF]$/, "")
          : text}
      </pre>
      {large && (
        <Expand
          label="Show full result"
          full={full}
          bytes={size}
          onClick={() => setFull(!full)}
          overlay
        />
      )}
    </>
  );
}

// How a call went, as a mark at the beginning of its line.
function State({ status, over }: { status?: string; over: boolean }) {
  return (
    <Tick
      state={
        status === "completed"
          ? "done"
          : status === "failed"
            ? "failed"
            : over
              ? "left"
              : "running"
      }
    />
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
      <Tick
        state={allowed ? "done" : "left"}
        label={allowed ? "Allowed" : "Not allowed"}
      />
      <b>Asked</b>
      <span className={styles.what}>
        {shortly(request.tool_call ?? { id: "" })}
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
