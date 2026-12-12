import { Menu } from "@base-ui/react/menu";
import {
  useInfiniteQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  ChevronRight,
  Copy,
  Download,
  Ellipsis,
  File,
  FileText,
  Folder,
  FolderOpen,
  Image,
  RotateCw,
} from "lucide-react";
import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { type Api, ApiError, type Entry } from "../../client/api.ts";
import { useApi } from "../../shell/queries.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import sheet from "../../ui/sheet.module.css";
import styles from "./FilesPanel.module.css";
import { kindOf } from "./files.ts";
import { sessionQuery } from "./queries.ts";
import { save, type Shown } from "./shown.ts";
import { useTurns } from "./turns.ts";
import { Viewer } from "./Viewer.tsx";

// How long after an agent's tool call has ended the files are read again,
// in milliseconds: calls end one after another.
const settles = 400;

// The path of what a directory holds under the name.
const under = (directory: string, name: string) =>
  directory === "" ? name : `${directory}/${name}`;

// The file of a workspace as the app shows a file: its version tells one
// that has changed from the one that was read.
function shownOf(api: Api, session: string, path: string, entry: Entry): Shown {
  return {
    key: `workspace:${session}:${path}:${entry.version ?? ""}`,
    name: entry.name,
    kind: kindOf(entry.name),
    size: entry.size,
    read: (first) => api.file(session, path, first),
  };
}

// What the tree of a session's files shares: the session, which of its
// directories are open, and what opens and saves a file.
interface Tree {
  session: string;
  open: ReadonlySet<string>;
  toggle: (path: string) => void;
  view: (path: string, entry: Entry) => void;
  download: (path: string, entry: Entry) => void;
  // What is being saved on the device, by its path.
  saving?: string;
}

const TreeContext = createContext<Tree | null>(null);

// The files of the session's sandbox: the directory where its agent works,
// as a tree whose directories open to what they hold. A file opens over
// the window, and a file or a directory is saved on the device, a
// directory as a ZIP file. The files are read again as the agent's tool
// calls end. Reading them wakes a sandbox that sleeps.
export function FilesPanel() {
  const { session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const queryClient = useQueryClient();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  // Why the session has no files to show, if it has none.
  const none = session.ended_at
    ? "The session has ended"
    : !session.sandbox || session.sandbox === "lost"
      ? "The session has no sandbox: its next message starts one"
      : undefined;

  // The directories that are open, of each session that the panel showed.
  const [opened, setOpened] = useState<Record<string, ReadonlySet<string>>>({});
  const open = opened[id] ?? none$;
  const [viewed, setViewed] = useState<Shown>();
  const [saving, setSaving] = useState<string>();
  const [failed, setFailed] = useState<string>();

  const refresh = () =>
    void queryClient.invalidateQueries({ queryKey: ["workspace", id] });
  // What the agent's tools have done so far: the files are read again a
  // moment after it changes.
  const { shown } = useTurns(id);
  const work = shown
    .map(
      (turn) =>
        `${turn.id}:${(turn.items ?? []).filter((item) => item.type === "tool_call" && item.status === "completed").length}:${turn.ended_at ?? ""}`,
    )
    .join(" ");
  const seen = useRef(work);
  useEffect(() => {
    if (seen.current === work) return;
    seen.current = work;
    const later = setTimeout(
      () => void queryClient.invalidateQueries({ queryKey: ["workspace", id] }),
      settles,
    );
    return () => clearTimeout(later);
  }, [queryClient, id, work]);

  const tree = useMemo<Tree>(
    () => ({
      session: id,
      open,
      saving,
      toggle: (path) =>
        setOpened((all) => {
          const next = new Set(all[id]);
          if (!next.delete(path)) next.add(path);
          return { ...all, [id]: next };
        }),
      view: (path, entry) => setViewed(shownOf(api, id, path, entry)),
      download: (path, entry) => {
        setSaving(path);
        setFailed(undefined);
        const directory = entry.type === "directory";
        (directory
          ? api.archive(id, path)
          : api.file(id, path).then((read) => read.bytes)
        )
          .then((bytes) =>
            save(
              directory ? `${entry.name || "workspace"}.zip` : entry.name,
              bytes,
            ),
          )
          .catch((error: unknown) =>
            setFailed(error instanceof Error ? error.message : String(error)),
          )
          .finally(() => setSaving(undefined));
      },
    }),
    [api, id, open, saving],
  );

  return (
    <section className={`${sheet.sheet} ${styles.files}`} aria-label="Files">
      <header className={styles.head}>
        <h2>Files</h2>
        <span className={styles.tools}>
          {!none && (
            <>
              <IconButton
                label="Download all"
                glyph={Download}
                disabled={saving !== undefined}
                onClick={() =>
                  tree.download("", {
                    name: "",
                    type: "directory",
                    modified_at: "",
                  })
                }
              />
              <IconButton label="Refresh" glyph={RotateCw} onClick={refresh} />
            </>
          )}
          <PanelTools name="files" />
        </span>
      </header>
      {none ? (
        <p className={styles.none}>{none}</p>
      ) : (
        <TreeContext.Provider value={tree}>
          {failed && (
            <p className={styles.failed} role="alert">
              Not saved: {failed}
            </p>
          )}
          <div className={styles.tree}>
            <Held path="" depth={0} waking={session.sandbox === "asleep"} />
          </div>
        </TreeContext.Provider>
      )}
      {viewed && (
        <Viewer
          files={[viewed]}
          at={0}
          saves
          onMove={() => {}}
          onClose={() => setViewed(undefined)}
        />
      )}
    </section>
  );
}

const none$: ReadonlySet<string> = new Set();

// What a directory holds, a line each, a page at a time: the directory at
// the path, or the workspace itself. waking tells that the sandbox sleeps,
// which reading wakes.
function Held({
  path,
  depth,
  waking = false,
}: {
  path: string;
  depth: number;
  waking?: boolean;
}) {
  const api = useApi();
  const { session } = useContext(TreeContext)!;
  const listed = useInfiniteQuery({
    queryKey: ["workspace", session, path],
    queryFn: ({ pageParam, signal }) =>
      api.entries(session, path, pageParam, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next,
    // The files are read again when the agent's tools have worked, and
    // when the person asks.
    staleTime: Infinity,
    retry: false,
  });
  const indent = { paddingLeft: 12 + depth * 16 };
  if (listed.isPending) {
    return (
      <p className={styles.state} style={indent}>
        <Dot state="running" silent />
        {waking ? "Waking the sandbox" : "Reading"}
      </p>
    );
  }
  if (listed.isError) {
    const { error } = listed;
    return (
      <p className={styles.state} style={indent} role="alert">
        {error instanceof ApiError && error.code === "no_room"
          ? "No worker has room for the sandbox"
          : `Not read: ${error.message}`}
        <button type="button" onClick={() => void listed.refetch()}>
          Try again
        </button>
      </p>
    );
  }
  const entries = listed.data.pages.flatMap((page) => page.entries);
  if (entries.length === 0) {
    return (
      <p className={styles.state} style={indent}>
        {depth === 0 ? "No files" : "Empty"}
      </p>
    );
  }
  return (
    <>
      {entries.map((entry) => (
        <Row
          key={entry.name}
          entry={entry}
          path={under(path, entry.name)}
          depth={depth}
        />
      ))}
      {listed.hasNextPage && (
        <p className={styles.state} style={indent}>
          <button
            type="button"
            disabled={listed.isFetchingNextPage}
            onClick={() => void listed.fetchNextPage()}
          >
            Show more
          </button>
        </p>
      )}
    </>
  );
}

// An entry in a line: a directory opens to what it holds, under it, and a
// file opens over the window. The line's menu saves it on the device, and
// copies where it is in the sandbox.
function Row({
  entry,
  path,
  depth,
}: {
  entry: Entry;
  path: string;
  depth: number;
}) {
  const { open, toggle, view, download, saving } = useContext(TreeContext)!;
  const directory = entry.type === "directory";
  const shown = directory && open.has(path);
  const kind = kindOf(entry.name);
  const glyph = directory
    ? shown
      ? FolderOpen
      : Folder
    : kind.view === "image"
      ? Image
      : kind.view === "text"
        ? FileText
        : File;
  // What neither is a file nor a directory, as a link that leads nowhere
  // in the workspace, does not open.
  const opens = directory || entry.type === "file";
  return (
    <>
      <div
        className={styles.row}
        data-hidden={entry.name.startsWith(".") || undefined}
      >
        <button
          type="button"
          className={styles.entry}
          style={{ paddingLeft: 8 + depth * 16 }}
          aria-expanded={directory ? shown : undefined}
          disabled={!opens}
          title={entry.target ? `${entry.name} → ${entry.target}` : entry.name}
          onClick={() => (directory ? toggle(path) : view(path, entry))}
        >
          <span className={styles.fold} data-open={shown || undefined}>
            {directory && <Icon glyph={ChevronRight} size={14} />}
          </span>
          <Icon glyph={glyph} />
          <span className={styles.name}>{entry.name}</span>
          {saving === path && <Dot state="running" silent />}
        </button>
        {opens && (
          <Menu.Root>
            <Menu.Trigger
              className={styles.more}
              aria-label={`More for ${entry.name}`}
            >
              <Icon glyph={Ellipsis} />
            </Menu.Trigger>
            <Menu.Portal>
              <Menu.Positioner align="end" sideOffset={4}>
                <Menu.Popup className={menu.popup}>
                  <Menu.Item
                    className={menu.item}
                    onClick={() => download(path, entry)}
                  >
                    <Icon glyph={Download} />
                    {directory ? "Download as ZIP" : "Download"}
                  </Menu.Item>
                  <Menu.Item
                    className={menu.item}
                    onClick={() =>
                      void navigator.clipboard.writeText(
                        `/home/workspace/${path}`,
                      )
                    }
                  >
                    <Icon glyph={Copy} />
                    Copy path
                  </Menu.Item>
                </Menu.Popup>
              </Menu.Positioner>
            </Menu.Portal>
          </Menu.Root>
        )}
      </div>
      {shown && <Held path={path} depth={depth + 1} />}
    </>
  );
}
