import { Popover } from "@base-ui/react/popover";
import {
  keepPreviousData,
  useQuery,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  Check,
  ChevronDown,
  ChevronRight,
  ChevronsDownUp,
  ChevronsUpDown,
  FileCode,
  FileDiff,
  List,
  Pin,
  Search,
  SquareArrowOutUpRight,
  SquareSplitHorizontal,
  WrapText,
} from "lucide-react";
import {
  type ReactNode,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { Turn } from "../../../client/api.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi } from "../../../shell/queries.ts";
import { useSettings } from "../../../shell/settings.ts";
import { usePanel } from "../../../shell/workspace/arrangement.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import { useRoom } from "../../../ui/room.ts";
import menu from "../../../ui/menu.module.css";
import { dayAndTime } from "../../../ui/when.ts";
import { usePointed } from "../pointed.ts";
import { farTurnQuery, sessionQuery } from "../queries.ts";
import { useOpenFile } from "../sandbox/openFiles.ts";
import { above, inWorkspace, nameOf } from "../sandbox/paths.ts";
import {
  type Changed,
  changedIn,
  changedTurns,
  needsReview,
  reviewChanges,
  reviewKey,
  ReviewSources,
} from "../turn/change.ts";
import { Counts, Diff } from "../turn/Diff.tsx";
import { useTurns } from "../turns.ts";
import styles from "./Changes.module.css";

const away = "changes.files";

export function Changes() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  return <Review key={session} id={session} />;
}

// Follow the latest turn with file edits until a specific turn is chosen.
// A tool's diff belongs to that turn, even if a later one changed the file again.
function Review({ id }: { id: string }) {
  const { turns, shown } = useTurns(id);
  const edits = changedTurns(shown);
  const [pinned, pin] = usePointed(id, "changes");
  const api = useApi();
  // One that the person was shown can be far before those that were read.
  const listed = edits.find((turn) => turn.id === pinned);
  const alone = useQuery(farTurnQuery(api, id, listed ? undefined : pinned));
  const selected = listed ?? alone.data ?? undefined;
  // Stop at the first confirmed edit. Older turns are read only if chosen.
  const candidates = selected ? [selected] : edits;
  const known = candidates.findIndex((turn) => !needsReview(turn));
  const pending = known < 0 ? candidates : candidates.slice(0, known);
  const following = pending[0]?.id;
  const [sources] = useState(() => new ReviewSources());
  useEffect(() => () => sources.clear(), [sources, following]);
  const review = useQuery({
    queryKey: ["changes", id, pending.map(reviewKey)],
    enabled: pending.length > 0,
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
    placeholderData: keepPreviousData,
    queryFn: async ({ signal }) => {
      for (const candidate of pending) {
        const files = await reviewChanges(
          api,
          id,
          candidate,
          signal,
          candidate.id === following ? sources : undefined,
        );
        if (files.length) return { id: candidate.id, files };
      }
      return null;
    },
  });
  const checking =
    pending.length > 0 &&
    (review.data === undefined || review.isPlaceholderData);
  // While a later edit is read, the last review stays in place, marked as
  // such.
  const reviewed = pending.find((turn) => turn.id === review.data?.id);
  const turn = reviewed ?? (checking ? undefined : candidates[known]);
  const files = reviewed ? review.data!.files : turn ? changedIn(turn) : [];
  const reviewing =
    turn?.id ?? (checking && !review.isError ? following : undefined);
  const [settings, change] = useSettings();
  const filed = !settings.folded.includes(away);
  const [wrap, setWrap] = useState(true);
  const earlier = turns.hasNextPage && (
    <button
      className={styles.earlier}
      type="button"
      disabled={turns.isFetchingNextPage}
      onClick={() => void turns.fetchNextPage()}
    >
      {turns.isFetchingNextPage
        ? "Loading earlier turns…"
        : turns.isFetchNextPageError
          ? "Couldn’t load earlier turns · Retry"
          : "Load earlier turns"}
    </button>
  );

  const current = turn ?? selected ?? edits[0];
  const history = current && (
    <History
      turns={edits}
      current={current}
      pinned={selected?.id}
      choose={pin}
      earlier={earlier}
    />
  );

  return (
    <Panel
      name="changes"
      title="Changes"
      count={files.length || undefined}
      tools={
        turn && (
          <IconButton
            label="Files"
            glyph={List}
            pressed={filed}
            onClick={() =>
              change({
                folded: filed
                  ? [...settings.folded, away]
                  : settings.folded.filter((name) => name !== away),
              })
            }
          />
        )
      }
      flat
    >
      <div className={styles.changes}>
        {!reviewing ? (
          <div className={styles.none}>
            <Icon glyph={FileDiff} size={24} />
            {checking && review.isError ? (
              <>
                <strong role="alert">Couldn’t load all changes</strong>
                <button
                  type="button"
                  className={styles.earlier}
                  onClick={() => void review.refetch()}
                >
                  Retry
                </button>
              </>
            ) : selected ? (
              <strong>No changes in turn #{selected.seq}</strong>
            ) : (
              <>
                <strong>No changes</strong>
                <p>
                  {turns.hasNextPage
                    ? "No file edits in the loaded turns."
                    : "File edits reported by the agent’s tools will appear here."}
                </p>
              </>
            )}
            {selected || checking ? history : earlier}
          </div>
        ) : (
          <Files
            key={reviewing}
            session={id}
            files={files}
            checking={checking}
            listed={filed}
            wrap={wrap}
            toggleWrap={() => setWrap(!wrap)}
            history={history}
          />
        )}
      </div>
    </Panel>
  );
}

function History({
  turns,
  current,
  pinned,
  choose,
  earlier,
}: {
  turns: Turn[];
  current: Turn;
  pinned?: string;
  choose: (id?: string) => void;
  earlier: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const pick = (id?: string) => {
    setOpen(false);
    choose(id);
  };
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger
        className={styles.scope}
        aria-label="Choose a turn to review"
        title={
          pinned
            ? "Reviewing this turn"
            : "Following the latest turn with changes"
        }
      >
        {pinned && <Icon glyph={Pin} size={13} />}
        Turn #{current.seq}
        <Icon glyph={ChevronDown} size={14} />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Positioner align="start" sideOffset={6} collisionPadding={10}>
          <Popover.Popup
            className={`${menu.popup} ${styles.history}`}
            aria-label="Changes by turn"
          >
            <button
              className={styles.choice}
              type="button"
              aria-pressed={!pinned}
              onClick={() => pick()}
            >
              <strong>Follow latest changes</strong>
              {!pinned && <Icon glyph={Check} size={15} />}
            </button>
            <div className={styles.options}>
              {turns.map((turn) => {
                const request = turn.message.parts
                  .map((part) => part.text || part.filename)
                  .filter(Boolean)
                  .join(" ");
                return (
                  <button
                    key={turn.id}
                    type="button"
                    className={styles.choice}
                    aria-pressed={turn.id === pinned}
                    onClick={() => pick(turn.id)}
                  >
                    <span>
                      Turn #{turn.seq} · {dayAndTime(turn.created_at)}
                    </span>
                    {turn.id === pinned && <Icon glyph={Check} size={15} />}
                    <strong title={request}>{request || "Attachment"}</strong>
                  </button>
                );
              })}
            </div>
            {earlier}
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}

function Files({
  session,
  files,
  checking,
  listed,
  wrap,
  toggleWrap,
  history,
}: {
  session: string;
  files: Changed[];
  checking: boolean;
  listed: boolean;
  wrap: boolean;
  toggleWrap: () => void;
  history: ReactNode;
}) {
  const api = useApi();
  const { sandbox, ended_at } = useSuspenseQuery(
    sessionQuery(api, session),
  ).data;
  const editor = useOpenFile();
  const [showing, show] = usePanel("file");
  const [settings, change] = useSettings();
  // Two columns need room, whatever the person chose.
  const [area, roomy] = useRoom(640);
  const split = roomy && settings.diff === "split";
  const [query, setQuery] = useState("");
  const searchable = listed && files.length >= 6;
  const needle = searchable ? query.trim().toLowerCase() : "";
  const visible = needle
    ? files.filter((file) => file.path.toLowerCase().includes(needle))
    : files;
  const [folded, setFolded] = useState<ReadonlySet<string>>(new Set());
  const fold = (paths: string[], close: boolean) =>
    setFolded((now) => {
      if (paths.every((path) => now.has(path) === close)) return now;
      const next = new Set(now);
      for (const path of paths) {
        if (close) next.add(path);
        else next.delete(path);
      }
      return next;
    });
  const expanded = visible.some((file) => !folded.has(file.path));
  const changes = useRef<HTMLDivElement>(null);
  const changed = useCallback(
    (element: HTMLDivElement | null) => {
      changes.current = element;
      return area(element);
    },
    [area],
  );
  const [reached, setReached] = useState<string>();
  const top = visible.some((file) => file.path === reached)
    ? reached
    : visible[0]?.path;
  const list = useRef<HTMLElement>(null);
  useEffect(() => {
    list.current
      ?.querySelector("[aria-current]")
      ?.scrollIntoView?.({ block: "nearest" });
  }, [top, listed]);

  // Wait until a folded file's lines have been drawn before scrolling to it.
  // An explicit selection stays selected even if it is too short to reach the top.
  const [target, setTarget] = useState<{ index: number }>();
  const went = useRef<number | undefined>(undefined);
  useLayoutEffect(() => {
    const area = changes.current;
    if (!target || !area) return;
    const file = area.children[target.index] as HTMLElement | undefined;
    if (file) {
      area.scrollTop = file.offsetTop;
      went.current = area.scrollTop;
    }
  }, [target]);
  if (!files.length) {
    return (
      <div className={styles.none}>
        Checking for changes…
        {history}
      </div>
    );
  }
  return (
    <>
      <div className={styles.bar}>
        {history}
        {checking ? (
          <span className={styles.checking}>Checking for changes…</span>
        ) : (
          !visible.some((file) => file.incomplete) && (
            <Counts
              added={visible.reduce((sum, file) => sum + file.added, 0)}
              removed={visible.reduce((sum, file) => sum + file.removed, 0)}
            />
          )
        )}
        <div className={styles.controls}>
          {roomy && (
            <IconButton
              label="Side by side"
              glyph={SquareSplitHorizontal}
              pressed={split}
              onClick={() => change({ diff: split ? "unified" : "split" })}
            />
          )}
          {/* The lines beside others always wrap. */}
          {!split && (
            <IconButton
              label="Wrap lines"
              glyph={WrapText}
              pressed={wrap}
              onClick={toggleWrap}
            />
          )}
          <IconButton
            label={expanded ? "Collapse all" : "Expand all"}
            glyph={expanded ? ChevronsDownUp : ChevronsUpDown}
            disabled={!visible.length}
            onClick={() =>
              fold(
                visible.map((file) => file.path),
                expanded,
              )
            }
          />
        </div>
      </div>
      <div className={styles.body} aria-busy={checking || undefined}>
        {listed && (
          <div className={styles.index}>
            {searchable && (
              <label className={styles.search}>
                <Icon glyph={Search} size={14} />
                <input
                  type="search"
                  aria-label="Filter files"
                  placeholder="Filter files by path"
                  value={query}
                  onChange={(e) => {
                    setReached(undefined);
                    setQuery(e.currentTarget.value);
                  }}
                />
                <span>
                  {visible.length} / {files.length}
                </span>
              </label>
            )}
            <nav ref={list} className={styles.files} aria-label="Files">
              {visible.map((file, index) => (
                <button
                  key={file.path}
                  type="button"
                  title={file.path}
                  aria-current={file.path === top || undefined}
                  onClick={() => {
                    fold([file.path], false);
                    setReached(file.path);
                    setTarget({ index });
                  }}
                >
                  <Icon glyph={FileCode} size={15} />
                  <Named file={file} />
                </button>
              ))}
            </nav>
          </div>
        )}
        <div
          ref={changed}
          className={styles.changed}
          key={needle}
          onScroll={({ currentTarget: area }) => {
            if (went.current === area.scrollTop) return;
            went.current = undefined;
            const at = [...area.children].findLastIndex(
              (file) => (file as HTMLElement).offsetTop <= area.scrollTop + 1,
            );
            setReached(visible[Math.max(at, 0)]?.path);
          }}
        >
          {visible.length === 0 && (
            <div className={styles.none}>
              No matching files
              <button
                type="button"
                className={styles.earlier}
                onClick={() => setQuery("")}
              >
                Clear filter
              </button>
            </div>
          )}
          {visible.map((file) => {
            const path = file.path;
            const relative = inWorkspace(path);
            const canOpen =
              !ended_at &&
              sandbox &&
              sandbox !== "lost" &&
              relative
                .split("/")
                .every((part) => part && part !== ".." && part !== ".");
            return (
              <div
                key={path}
                className={styles.file}
                data-action={canOpen || undefined}
              >
                <details
                  open={!folded.has(path)}
                  onToggle={({ currentTarget }) =>
                    fold([path], !currentTarget.open)
                  }
                >
                  <summary title={path}>
                    <Icon glyph={ChevronRight} size={14} />
                    <Named file={file} />
                  </summary>
                  {!folded.has(path) && (
                    <div className={styles.lines}>
                      {file.parts.length || file.summary ? (
                        <Diff {...file} flat wrap={wrap} split={split} />
                      ) : (
                        <p>No net line changes</p>
                      )}
                    </div>
                  )}
                </details>
                {canOpen && (
                  <IconButton
                    label={
                      "Open " +
                      path +
                      " in workspace" +
                      (sandbox === "asleep" ? " · Wakes sandbox" : "")
                    }
                    glyph={SquareArrowOutUpRight}
                    onClick={() => {
                      editor.open(relative);
                      if (!showing) show();
                    }}
                  />
                )}
              </div>
            );
          })}
        </div>
      </div>
    </>
  );
}

function Named({
  file: { path, added, removed, incomplete },
}: {
  file: Changed;
}) {
  return (
    <>
      <span className={styles.name}>{nameOf(path)}</span>
      <span className={styles.folder} dir="rtl">
        <bdi>{above(inWorkspace(path))}</bdi>
      </span>
      {!incomplete && <Counts added={added} removed={removed} />}
    </>
  );
}
