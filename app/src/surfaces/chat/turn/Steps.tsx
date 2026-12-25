import {
  ChevronRight,
  FilePen,
  FileText,
  FolderInput,
  Globe,
  type LucideIcon,
  Plug,
  Search,
  ShieldCheck,
  ShieldX,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import { memo, type MouseEvent, useMemo, useState } from "react";
import type {
  Api,
  Approval,
  Block,
  Item,
  ToolCall,
} from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { useNow } from "../../../ui/now.ts";
import { duration } from "../../../ui/when.ts";
import { Carried } from "../files/Carried.tsx";
import { NotKept } from "../files/NotKept.tsx";
import { Unread } from "../files/Pictured.tsx";
import { Pictures } from "../files/Pictures.tsx";
import {
  given,
  type Lost,
  lostIn,
  type Place,
  type Shown,
} from "../files/shown.ts";
import { useDistinct } from "../files/useDistinct.ts";
import { changeOf, shownBy } from "./change.ts";
import { Expand } from "./Details.tsx";
import { Counts, Diff } from "./Diff.tsx";
import styles from "./Steps.module.css";
import {
  about,
  shortly,
  type Call,
  firstLine,
  givenIn,
  goesByName,
  inShort,
  pictureOf,
  startsIn,
  summed,
  tenseOf,
  textOf,
  verbOf,
  worked,
} from "./tool.ts";
import { detailNodes, type FieldDetails } from "./useDetails.tsx";

// How many lines the work takes while the agent is at it.
const room = 4;

// What the agent thought and did between two things that it said, folded
// into a line that tells what it was: under it, a line for each thing that
// it thought, called or asked, strung on a wire. A thought alone is its own
// line, without its words. While the agent is at it, active, the latest lines
// show under that line, which is there once they are more than there is room
// for. The pictures that the calls showed are drawn whether anything is folded
// or not: each under the line of its call, or all, each once, under the line
// that the work is folded into. media tells the files of the calls apart, of
// which some are still read. live tells that the last of the items is what the
// turn tells now, and over that the turn has ended. of tells the calls from
// those of other turns.
export function Work({
  items,
  fields,
  media,
  waiting,
  of,
  active,
  live,
  over,
}: {
  items: Item[];
  fields?: ReadonlyMap<Item, FieldDetails>;
  media?: ReadonlyMap<Item, string>;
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
  const api = useApi();
  const pictures = useMemo(
    () =>
      items.flatMap((item) =>
        item.type === "tool_call"
          ? filesOf(api, item, of?.(item.content)).pictures
          : [],
      ),
    [api, items, of],
  );
  // One that is still read has its place among them, but for one that another
  // call got too.
  const got = new Set(
    items.flatMap((item) =>
      item.type === "tool_call" && item.content ? (media?.get(item) ?? []) : [],
    ),
  );
  const places = items.some(
    (item) => item.type === "tool_call" && !item.content && media?.has(item),
  )
    ? items.flatMap((item): Place[] => {
        if (item.type !== "tool_call") return [];
        const file = media?.get(item);
        if (item.content || !file || got.has(file)) {
          return filesOf(api, item, of?.(item.content)).pictures;
        }
        got.add(file);
        return [{ key: `coming ${file}`, coming: true }];
      })
    : pictures;
  const { distinct, unsure } = useDistinct(places);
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
  // A harness tells a call that the person did not allow as one that failed.
  const refused = refusedIn(items);
  const failed = calls.filter(
    (call) => call.status === "failed" && !refused.has(call.id),
  ).length;
  const pending = calls.filter((call) => waiting.has(call.id)).length;
  // A failure that the agent went on from is told, and no alarm.
  const last = calls.at(-1);
  const broke = last?.status === "failed" && !refused.has(last.id);
  const now = calls.findLast(
    (call) => tenseOf(call, over) === "going" && !waiting.has(call.id),
  );
  // A single target or a failure is more useful than a count on its own.
  const focus =
    !shown &&
    !rolling &&
    (now || (broke && last) || (steps === 1 && !pending && last));
  const detail =
    focus && about(focus)
      ? inShort(focus, refused.has(focus.id) ? "asked" : tenseOf(focus, over))
      : summed(calls.filter((call) => !refused.has(call.id)));
  const start = startsIn(items);
  // What only the line tells: all but the latest, and what is there to see.
  const before = new Set(
    rolling && items.length > room
      ? items
          .slice(0, 1 - room)
          .filter(
            (item) =>
              item.type !== "tool_call" ||
              (!waiting.has(item.id) &&
                !filesOf(api, item, of?.(item.content)).pictures.length),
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
          {/* How long what the line tells took. */}
          {focus && focus === now ? (
            <Takes from={start(now)} />
          ) : (
            <Took ms={worked(focus ? [focus] : calls, start)} />
          )}
          {pending > 0 && (
            <span className={styles.waiting}>{pending} pending</span>
          )}
          {failed > 0 && (
            <span className={styles.result} data-past={!broke || undefined}>
              {steps === 1 ? "Failed" : `${failed} failed`}
            </span>
          )}
          {refused.size > 0 && (
            <span className={styles.result} data-past>
              {steps === 1 ? "Not allowed" : `${refused.size} not allowed`}
            </span>
          )}
          <Icon glyph={ChevronRight} size={14} />
        </summary>
        <div className={styles.wire}>
          {items.map((item, index) =>
            before.has(item) ? null : item.type === "thought" ? (
              <div key={index}>
                <Thought
                  text={item.text ?? ""}
                  details={fields?.get(item)}
                  live={live && index === items.length - 1}
                />
              </div>
            ) : item.type === "tool_call" ? (
              <div key={index}>
                <Step
                  call={item}
                  details={fields?.get(item)}
                  of={of?.(item.content)}
                  from={start(item)}
                  over={over}
                  waiting={waiting.get(item.id)}
                  refused={refused.has(item.id)}
                />
                {(shown || rolling) && (
                  <>
                    <Pictures
                      files={filesOf(api, item, of?.(item.content)).pictures}
                      distinct={distinct}
                      className={styles.drawn}
                    />
                    <NotKept
                      files={filesOf(api, item, of?.(item.content)).lost}
                      className={styles.drawn}
                    />
                  </>
                )}
              </div>
            ) : item.type === "approval" ? (
              <div key={index}>
                <Asked request={item} />
              </div>
            ) : null,
          )}
        </div>
      </details>
      {!shown && !rolling && (
        <>
          <Pictures files={distinct} />
          <NotKept
            files={calls.flatMap(
              (call) => filesOf(api, call, of?.(call.content)).lost,
            )}
            shown={pictures}
          />
        </>
      )}
      {unsure && <Unread />}
    </>
  );
}

// From how long on a line tells it. Few calls take longer.
const long = 5000;

function Took({ ms }: { ms: number }) {
  return ms < long ? null : <span className={styles.took}>{duration(ms)}</span>;
}

// How long a call has taken so far, if it is known since when.
function Takes({ from }: { from?: string }) {
  const now = Date.parse(useNow());
  return from && <Took ms={now - Date.parse(from)} />;
}

// The calls that a person did not allow, by their IDs.
function refusedIn(items: readonly Item[]): ReadonlySet<string> {
  return new Set(
    items.flatMap((item) => {
      if (item.type !== "approval" || !item.tool_call) return [];
      const chosen = item.options?.find(({ id }) => id === item.option_id);
      return chosen?.kind?.startsWith("reject") ? item.tool_call.id : [];
    }),
  );
}

// A status update keeps the content array. A replacement gets a new
// file key even at the same position in a stream without a revision.
const read = new WeakMap<
  Block[],
  { of?: string; pictures: Shown[]; others: Shown[]; lost: Lost[] }
>();
const empty = { pictures: [], others: [], lost: [] };
let next = 0;

function filesOf(api: Api, call: ToolCall, of?: string) {
  const { content } = call;
  if (!content?.length) return empty;
  let files = read.get(content);
  if (!files || files.of !== of) {
    const key = of ?? `live:${++next}`;
    const named = pictureOf(call);
    const how = { live: of === undefined, named };
    const all = content.flatMap(
      (piece, index) => given(api, piece, `${key}:${index}`, how) ?? [],
    );
    files = {
      of,
      pictures: all.filter((file) => file.kind.view === "image"),
      others: all.filter((file) => file.kind.view !== "image"),
      lost: lostIn(content, named),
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
// that it said: its line is then as the one that such work folds into, which
// tells no more than that it thought.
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
        <summary className={alone ? undefined : styles.step} onClick={toggle}>
          {live ? (
            <span className={styles.mark}>
              <Dot state="running" silent />
            </span>
          ) : (
            !alone && <i className={styles.thinks} aria-hidden />
          )}
          <span className={styles.thinking}>
            {live ? "Thinking" : "Thought"}
          </span>
          {!live && !open && !alone && (
            <span className={styles.said}>
              {lines.find((line) => line.trim() !== "")}
            </span>
          )}
          <Icon glyph={ChevronRight} size={14} />
        </summary>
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
// was called on, or for a tool that goes by its name, that and what it was
// given. A line whose call shows something opens to show it, but for its
// pictures, which are drawn apart. from is since when the call is at work, over
// tells that the turn has ended, when a call that did not end is not going on,
// refused that a person did not allow the call, and of tells the call from those
// of other turns. A call that is as it was is not drawn again, which a turn that
// goes on is for every piece that it is told.
export const Step = memo(function Step({
  call,
  details,
  of,
  from,
  over,
  waiting,
  refused = false,
}: {
  call: ToolCall;
  details?: FieldDetails;
  waiting?: Call;
  of?: string;
  from?: string;
  over: boolean;
  refused?: boolean;
}) {
  const shown =
    textOf(call) ||
    (!details?.has("output") && typeof call.output === "string"
      ? call.output
      : "");
  // What the call shows that is not text, such as a file that a tool made.
  const files = filesOf(useApi(), call, of).others;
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
  const named = goesByName(call);
  const what = named
    ? givenIn(call)
    : command
      ? firstLine(command)
      : description;
  const state = waiting
    ? "waiting"
    : refused
      ? "left"
      : call.status === "completed"
        ? "done"
        : call.status === "failed"
          ? "failed"
          : over
            ? "left"
            : "running";
  const line = (
    <>
      <StepMark call={call} state={state} />
      <b>
        {named
          ? description
          : verbOf(call, waiting || refused ? "asked" : tenseOf(call, over))}
      </b>
      {what && (
        <span className={styles.what} title={command ?? what}>
          {what}
        </span>
      )}
      {changes.length > 0 && !changes.some((change) => change.incomplete) && (
        <Counts
          added={changes.reduce((sum, change) => sum + change.added, 0)}
          removed={changes.reduce((sum, change) => sum + change.removed, 0)}
        />
      )}
      {state === "failed" && <span className={styles.result}>Failed</span>}
      {state === "running" ? (
        <Takes from={from} />
      ) : (
        <Took ms={worked([call], () => from)} />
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

const glyphs: Record<string, LucideIcon> = {
  execute: Terminal,
  read: FileText,
  edit: FilePen,
  delete: Trash2,
  move: FolderInput,
  search: Search,
  fetch: Globe,
};

const states = {
  done: "Done",
  failed: "Failed",
  left: "Not done",
};

// A call on the wire: what kind of thing it is, and how it went, which is
// told in words to those who do not see it. While it goes on, or waits for a
// person, that is what shows.
function StepMark({
  call,
  state,
}: {
  call: Call;
  state: keyof typeof states | "running" | "waiting";
}) {
  if (state === "running" || state === "waiting") {
    return (
      <span className={styles.mark}>
        <Dot state={state} />
      </span>
    );
  }
  return (
    <span
      className={styles.mark}
      data-state={state}
      role="img"
      aria-label={states[state]}
    >
      <Icon
        glyph={
          (!goesByName(call) && glyphs[call.kind!]) ||
          (call.mcp ? Plug : Wrench)
        }
        size={15}
      />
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
      <span
        className={styles.mark}
        role="img"
        aria-label={allowed ? "Allowed" : "Not allowed"}
      >
        <Icon glyph={allowed ? ShieldCheck : ShieldX} size={15} />
      </span>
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
