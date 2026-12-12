import { Menu } from "@base-ui/react/menu";
import {
  keepPreviousData,
  useInfiniteQuery,
  useQuery,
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
  FilePlus,
  FileText,
  FileUp,
  Folder,
  FolderOpen,
  FolderPlus,
  FolderUp,
  Image,
  PenLine,
  Plus,
  RotateCw,
  Search,
  SquarePen,
  Trash2,
} from "lucide-react";
import {
  createContext,
  type DragEvent,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { type Api, ApiError, type Entry } from "../../client/api.ts";
import { usePanel } from "../../shell/arrangement.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Confirm } from "../../ui/Confirm.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import sheet from "../../ui/sheet.module.css";
import styles from "./FilesPanel.module.css";
import { kindOf } from "./files.ts";
import { reread, useOpenFile } from "./openFile.ts";
import { sessionQuery } from "./queries.ts";
import { save, type Shown } from "./shown.ts";
import {
  chosen,
  dropped,
  type Picked,
  type Progress,
  taken,
  under,
  upload,
} from "./uploads.ts";
import { Viewer } from "./Viewer.tsx";

// How long the person has written nothing for when what they look for is
// read, in milliseconds.
const settles = 200;

// What an entry of the tree carries while it is dragged to another
// directory, in the place of the files that are dragged from the device.
const dragged = "application/x-aviary-entry";

// How long what is dragged stays over a directory that is closed before
// the directory opens, in milliseconds.
const lingers = 600;

// Where a line that is no entry begins, as the entries of the workspace
// do.
const aside = { paddingLeft: 12 };

// The directory that holds what is at the path.
const above = (path: string) =>
  path.slice(0, Math.max(path.lastIndexOf("/"), 0));

// What a message of an error says.
const said = (error: unknown) =>
  error instanceof Error ? error.message : String(error);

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

// What is given a name in the tree: an entry that gets another, or a new
// file or directory in the directory.
type Naming =
  | { rename: string }
  | { directory: string; makes: "file" | "folder" }
  | undefined;

// What the tree of a session's files shares: the session, which of its
// directories are open, what opens and saves an entry, and for those who
// may change the files what names, deletes and uploads.
interface Tree {
  session: string;
  open: ReadonlySet<string>;
  toggle: (path: string) => void;
  view: (path: string, entry: Entry, text?: boolean) => void;
  download: (path: string, entry: Entry) => void;
  // The file that is open beside the conversation, by its path.
  current?: string;
  // What is being saved on the device, by its path.
  saving?: string;
  changes: boolean;
  naming: Naming;
  name: (naming: Naming) => void;
  named: (name: string) => Promise<void>;
  remove: (path: string, entry: Entry) => void;
  pick: (directory: string, what: "files" | "folder") => void;
  // The directory that files are dragged over, to be dropped into.
  over?: string;
  // The entry that is dragged to another directory, by its path: drag
  // tells which, and that none is any longer.
  moving?: string;
  drag: (path?: string) => void;
  // The entry that was gone to from what was found, by its path, until
  // its line has come into view: arrived tells that it has.
  reached?: string;
  arrived: () => void;
}

const TreeContext = createContext<Tree | null>(null);

const closed: ReadonlySet<string> = new Set();

// The files of the session's sandbox: the directory where its agent works,
// as a tree whose directories open to what they hold. A file opens beside
// the conversation, where its text is read and written, and a picture or
// a PDF over the window. A file or a directory is saved on the device, a
// directory as a ZIP file. Those who may act in the session upload files
// and folders, which they choose or drop on a directory, make files and
// directories, and rename and delete what is there. Reading the files
// wakes a sandbox that sleeps.
export function FilesPanel() {
  const { session: id } = useParams({
    from: "/window/s/$space/chat/$session",
  });
  const api = useApi();
  const queryClient = useQueryClient();
  const session = useSuspenseQuery(sessionQuery(api, id)).data;
  const changes = actsIn(useMe(), session);
  // Why the session has no files to show, if it has none.
  const none = session.ended_at
    ? "The session has ended"
    : !session.sandbox || session.sandbox === "lost"
      ? "The session has no sandbox: its next message starts one"
      : undefined;

  // The directories that are open, of each session that the panel showed.
  const [opened, setOpened] = useState<Record<string, ReadonlySet<string>>>({});
  const open = opened[id] ?? closed;
  const show = useCallback(
    (path: string, shown: boolean) =>
      setOpened((all) => {
        const next = new Set(all[id]);
        if (shown) next.add(path);
        else next.delete(path);
        return { ...all, [id]: next };
      }),
    [id],
  );
  // What the person looks for by its name, in the session that they wrote
  // it for, and what the workspace has of it once they have stopped
  // writing.
  const [finding, setFinding] = useState({ session: id, words: "" });
  const words = finding.session === id ? finding.words : "";
  const find = (words: string) => setFinding({ session: id, words });
  const sought = useSettled(words.trim(), settles);
  const found = useQuery({
    queryKey: ["workspace-found", id, sought],
    queryFn: ({ signal }) => api.found(id, sought, signal),
    enabled: sought !== "" && !none,
    // What was found of the letters before shows until the next is.
    placeholderData: keepPreviousData,
    staleTime: Infinity,
    retry: false,
  });
  const [reached, setReached] = useState<string>();
  const [viewed, setViewed] = useState<Shown>();
  const [saving, setSaving] = useState<string>();
  const [failed, setFailed] = useState<string>();
  const [naming, setNaming] = useState<Naming>();
  const [removing, setRemoving] = useState<{ path: string; entry: Entry }>();
  const [removes, setRemoves] = useState(false);

  const refresh = () => reread(queryClient, id);
  // The file that is open beside the conversation, in a panel that opens
  // with it.
  const files = useOpenFile();
  const [filing, showFile] = usePanel("file");

  // The files that are uploaded, where to, and how far that is: until it
  // is over, and after it while some were not uploaded.
  const [sending, setSending] = useState<
    { directory: string; over: boolean } & Progress
  >();
  const stopping = useRef<AbortController>(null);
  // The files that would replace what the directory has, until the person
  // has said whether they may.
  const [replacing, setReplacing] = useState<{
    directory: string;
    files: Picked[];
    names: string[];
  }>();
  const [replaces, setReplaces] = useState(false);
  const send = async (directory: string, files: readonly Picked[]) => {
    const stop = new AbortController();
    stopping.current = stop;
    setFailed(undefined);
    setSending({
      directory,
      over: false,
      total: files.length,
      done: 0,
      failed: [],
    });
    // The directories above show what arrives in them.
    if (directory !== "") show(directory, true);
    const progress = await upload(
      api,
      id,
      directory,
      files,
      (now) => setSending({ directory, over: false, ...now }),
      stop.signal,
    );
    await refresh();
    setSending(
      progress.failed.length > 0 && !stop.signal.aborted
        ? { directory, over: true, ...progress }
        : undefined,
    );
  };
  // Uploads the files to the directory, once the person has allowed what
  // they would replace there.
  const bring = async (directory: string, files: Picked[]) => {
    if (files.length === 0) return;
    try {
      const names = [...new Set(files.map(({ path }) => path.split("/")[0]!))];
      const there = await taken(api, id, directory, names);
      if (there.length > 0) {
        setReplacing({ directory, files, names: there });
        setReplaces(true);
        return;
      }
    } catch (error) {
      setFailed(`Not uploaded: ${said(error)}`);
      return;
    }
    await send(directory, files);
  };

  // What the person chooses on the device goes to the directory that they
  // chose it for.
  const filesInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const into = useRef("");
  const picked = (input: HTMLInputElement) => {
    const files = chosen(input.files ?? []);
    input.value = "";
    void bring(into.current, files);
  };
  // The directory that the files that are dragged are over: the one of the
  // line that they are over, the one that holds it, or the workspace.
  const [over, setOver] = useState<string>();
  const target = (event: DragEvent) => {
    const line = (event.target as Element).closest<HTMLElement>("[data-path]");
    if (!line) return "";
    return line.dataset.directory !== undefined
      ? line.dataset.path!
      : above(line.dataset.path!);
  };
  const carries = (event: DragEvent) =>
    changes && event.dataTransfer.types.includes("Files");
  // The entry of the tree that is dragged, and whether the directory is
  // one that it can go to: not the one that it is in, and not itself or
  // one under it.
  const [moving, setMoving] = useState<string>();
  const moves = (event: DragEvent) =>
    changes &&
    moving !== undefined &&
    event.dataTransfer.types.includes(dragged);
  const lands = (from: string, directory: string) =>
    directory !== above(from) &&
    directory !== from &&
    !directory.startsWith(`${from}/`);
  // The directories that were open under a path are open where it went.
  const follow = useCallback(
    (from: string, to: string) =>
      setOpened((all) => {
        const next = new Set<string>();
        for (const path of all[id] ?? []) {
          next.add(
            path === from || path.startsWith(`${from}/`)
              ? to + path.slice(from.length)
              : path,
          );
        }
        return { ...all, [id]: next };
      }),
    [id],
  );
  const move = async (from: string, directory: string) => {
    const to = under(directory, from.slice(from.lastIndexOf("/") + 1));
    setFailed(undefined);
    try {
      await api.move(id, from, to);
      files.moved(from, to);
      follow(from, to);
      if (directory !== "") show(directory, true);
      await refresh();
    } catch (error) {
      setFailed(`Not moved: ${said(error)}`);
    }
  };
  // What is dragged is over a directory, which takes it if it can: files
  // of the device, or an entry of the tree where that can go. A browser
  // lets go only over what has taken what came over it last.
  const hovers = (event: DragEvent) => {
    if (carries(event)) {
      event.preventDefault();
      setOver(target(event));
    } else if (moves(event)) {
      const directory = target(event);
      if (lands(moving!, directory)) {
        event.preventDefault();
        event.dataTransfer.dropEffect = "move";
        setOver(directory);
      } else {
        setOver(undefined);
      }
    }
  };
  // A directory that is closed opens once what is dragged has stayed over
  // it for a while.
  useEffect(() => {
    if (over === undefined || over === "" || open.has(over)) return;
    const later = setTimeout(() => show(over, true), lingers);
    return () => clearTimeout(later);
  }, [over, open, show]);

  const tree = useMemo<Tree>(
    () => ({
      session: id,
      open,
      saving,
      changes,
      naming,
      over,
      name: setNaming,
      toggle: (path) =>
        setOpened((all) => {
          const next = new Set(all[id]);
          if (!next.delete(path)) next.add(path);
          return { ...all, [id]: next };
        }),
      current: files.at,
      view: (path, entry, text = false) => {
        const { view } = kindOf(entry.name);
        if (!text && (view === "image" || view === "pdf")) {
          setViewed(shownOf(api, id, path, entry));
          return;
        }
        files.open(path);
        if (!filing) showFile();
      },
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
            setFailed(`Not downloaded: ${said(error)}`),
          )
          .finally(() => setSaving(undefined));
      },
      named: async (name) => {
        if (!naming) return;
        setFailed(undefined);
        try {
          if ("rename" in naming) {
            const to = under(above(naming.rename), name);
            await api.move(id, naming.rename, to);
            files.moved(naming.rename, to);
            follow(naming.rename, to);
          } else if (naming.makes === "file") {
            const path = under(naming.directory, name);
            await api.write(id, path, new Blob([]), { absent: true });
            files.open(path);
            if (!filing) showFile();
          } else {
            await api.makeDirectory(id, under(naming.directory, name));
          }
          setNaming(undefined);
          await reread(queryClient, id);
        } catch (error) {
          setFailed(
            `${"rename" in naming ? "Not renamed" : "Not made"}: ${said(error)}`,
          );
        }
      },
      remove: (path, entry) => {
        setRemoving({ path, entry });
        setRemoves(true);
      },
      pick: (directory, what) => {
        into.current = directory;
        (what === "files" ? filesInput : folderInput).current?.click();
      },
      // A line comes into view only once the tree shows again.
      reached: words.trim() === "" ? reached : undefined,
      arrived: () => setReached(undefined),
      moving,
      drag: setMoving,
    }),
    [
      api,
      queryClient,
      id,
      open,
      saving,
      changes,
      naming,
      over,
      files,
      filing,
      showFile,
      words,
      reached,
      moving,
      follow,
    ],
  );

  // Goes to what was found: a file opens, and a directory shows in the
  // tree, where the directories above either are open then.
  const go = (entry: Entry) => {
    const path = entry.path!;
    const directory = entry.type === "directory";
    setOpened((all) => {
      const next = new Set(all[id]);
      const parts = path.split("/");
      for (let depth = 1; depth < parts.length; depth++) {
        next.add(parts.slice(0, depth).join("/"));
      }
      if (directory) next.add(path);
      return { ...all, [id]: next };
    });
    setReached(path);
    if (directory) find("");
    else tree.view(path, entry);
  };

  return (
    <section className={`${sheet.sheet} ${styles.files}`} aria-label="Files">
      <header className={styles.head}>
        <h2>Files</h2>
        <span className={styles.tools}>
          {!none && changes && (
            <Menu.Root>
              <Menu.Trigger render={<IconButton label="Add" glyph={Plus} />} />
              <Menu.Portal>
                <Menu.Positioner align="end" sideOffset={6}>
                  <Menu.Popup className={menu.popup}>
                    <Adding directory="" tree={tree} />
                  </Menu.Popup>
                </Menu.Positioner>
              </Menu.Portal>
            </Menu.Root>
          )}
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
              <IconButton
                label="Refresh"
                glyph={RotateCw}
                onClick={() => void refresh()}
              />
            </>
          )}
          <PanelTools name="files" />
        </span>
      </header>
      {none ? (
        <p className={styles.none}>{none}</p>
      ) : (
        <TreeContext.Provider value={tree}>
          <label className={styles.find}>
            <Icon glyph={Search} />
            <input
              aria-label="Find a file"
              placeholder="Find"
              autoComplete="off"
              spellCheck={false}
              value={words}
              onChange={({ currentTarget }) => find(currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === "Escape") find("");
                // Enter goes to the first that was found of what is
                // written.
                const first = found.data?.entries[0];
                if (
                  event.key === "Enter" &&
                  first &&
                  sought === words.trim() &&
                  !found.isPlaceholderData
                ) {
                  go(first);
                }
              }}
            />
          </label>
          {failed && (
            <p className={styles.failed} role="alert">
              {failed}
            </p>
          )}
          {words.trim() !== "" && (
            <div className={styles.tree}>
              {found.data ? (
                <Found
                  entries={found.data.entries}
                  truncated={found.data.truncated}
                  onGo={go}
                />
              ) : found.isError ? (
                <p className={styles.state} style={aside} role="alert">
                  {found.error instanceof ApiError &&
                  found.error.code === "no_room"
                    ? "No worker has room for the sandbox"
                    : `Not read: ${found.error.message}`}
                  <button type="button" onClick={() => void found.refetch()}>
                    Try again
                  </button>
                </p>
              ) : (
                <p className={styles.state} style={aside}>
                  <Dot state="running" silent />
                  Finding
                </p>
              )}
            </div>
          )}
          <div
            className={styles.tree}
            hidden={words.trim() !== ""}
            data-over={over === "" || undefined}
            onDragEnter={hovers}
            onDragOver={hovers}
            onDragLeave={(event) => {
              if (!event.currentTarget.contains(event.relatedTarget as Node)) {
                setOver(undefined);
              }
            }}
            onDrop={(event) => {
              const directory = target(event);
              if (carries(event)) {
                event.preventDefault();
                const read = dropped(event.dataTransfer);
                setOver(undefined);
                void read().then(
                  (files) => bring(directory, files),
                  (error: unknown) => setFailed(`Not uploaded: ${said(error)}`),
                );
              } else if (moves(event)) {
                event.preventDefault();
                setOver(undefined);
                setMoving(undefined);
                if (lands(moving!, directory)) void move(moving!, directory);
              }
            }}
          >
            <Held path="" depth={0} waking={session.sandbox === "asleep"} />
          </div>
          {sending && (
            <p className={styles.sending} role="status">
              {sending.over ? (
                <>
                  <span title={sending.failed[0]?.why}>
                    {sending.failed.length === 1
                      ? `${sending.failed[0]!.picked.path} was not uploaded`
                      : `${sending.failed.length} files were not uploaded`}
                    : {sending.failed[0]?.why}
                  </span>
                  <button
                    type="button"
                    onClick={() =>
                      void send(
                        sending.directory,
                        sending.failed.map(({ picked }) => picked),
                      )
                    }
                  >
                    Try again
                  </button>
                  <button type="button" onClick={() => setSending(undefined)}>
                    Dismiss
                  </button>
                </>
              ) : (
                <>
                  <Dot state="running" silent />
                  <span>
                    Uploading {Math.min(sending.done + 1, sending.total)} of{" "}
                    {sending.total}
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      stopping.current?.abort();
                      setSending(undefined);
                      void refresh();
                    }}
                  >
                    Cancel
                  </button>
                </>
              )}
            </p>
          )}
        </TreeContext.Provider>
      )}
      <input
        ref={filesInput}
        type="file"
        multiple
        hidden
        aria-label="Files to upload"
        onChange={({ currentTarget }) => picked(currentTarget)}
      />
      <input
        ref={folderInput}
        type="file"
        multiple
        hidden
        aria-label="Folder to upload"
        // A browser gives every file of the folder that the person chooses.
        {...{ webkitdirectory: "" }}
        onChange={({ currentTarget }) => picked(currentTarget)}
      />
      <Confirm
        open={removes}
        onClose={() => setRemoves(false)}
        title={`Delete “${removing?.entry.name}”?`}
        action="Delete"
        failed="Not deleted"
        onConfirm={async () => {
          if (!removing) return;
          await api.remove(id, removing.path);
          files.removed(removing.path);
          await refresh();
        }}
      >
        {removing?.entry.type === "directory"
          ? "The directory goes with everything in it, and is not brought back."
          : "It is not brought back."}
      </Confirm>
      <Confirm
        open={replaces}
        onClose={() => setReplaces(false)}
        title={
          replacing?.names.length === 1
            ? `Replace “${replacing.names[0]}”?`
            : `Replace ${replacing?.names.length} that are there?`
        }
        action="Replace"
        failed="Not uploaded"
        onConfirm={async () => {
          if (replacing) void send(replacing.directory, replacing.files);
        }}
      >
        {replacing?.names.length === 1
          ? "The upload has what the directory has already."
          : `The directory has ${replacing?.names.slice(0, 3).join(", ")}${(replacing?.names.length ?? 0) > 3 ? " and more" : ""} already.`}
      </Confirm>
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

// What the workspace has whose name has what the person looks for: a line
// each, with the directory that it is in.
function Found({
  entries,
  truncated,
  onGo,
}: {
  entries: Entry[];
  truncated: boolean;
  onGo: (entry: Entry) => void;
}) {
  if (entries.length === 0) {
    return (
      <p className={styles.state} style={aside}>
        None found
      </p>
    );
  }
  return (
    <>
      {entries.map((entry) => {
        const path = entry.path!;
        const directory = entry.type === "directory";
        const kind = kindOf(entry.name);
        return (
          <div key={path} className={styles.row}>
            <button
              type="button"
              className={`${styles.entry} ${styles.found}`}
              disabled={!directory && entry.type !== "file"}
              title={path}
              onClick={() => onGo(entry)}
            >
              <Icon
                glyph={
                  directory
                    ? Folder
                    : kind.view === "image"
                      ? Image
                      : kind.view === "text"
                        ? FileText
                        : File
                }
              />
              <span className={styles.name}>{entry.name}</span>
              <span className={styles.where}>{above(path)}</span>
            </button>
          </div>
        );
      })}
      {truncated && (
        <p className={styles.state} style={aside}>
          The first {entries.length} are shown
        </p>
      )}
    </>
  );
}

// The value once it has stayed the same for as long, in milliseconds.
function useSettled<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const later = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(later);
  }, [value, ms]);
  return settled;
}

// What adds to a directory, as the items of a menu: a new file or
// directory, and files or a folder from the device.
function Adding({ directory, tree }: { directory: string; tree: Tree }) {
  const make = (makes: "file" | "folder") => {
    if (directory !== "" && !tree.open.has(directory)) tree.toggle(directory);
    tree.name({ directory, makes });
  };
  return (
    <>
      <Menu.Item className={menu.item} onClick={() => make("file")}>
        <Icon glyph={FilePlus} />
        New file
      </Menu.Item>
      <Menu.Item className={menu.item} onClick={() => make("folder")}>
        <Icon glyph={FolderPlus} />
        New folder
      </Menu.Item>
      <div className={menu.line} />
      <Menu.Item
        className={menu.item}
        onClick={() => tree.pick(directory, "files")}
      >
        <Icon glyph={FileUp} />
        Upload files
      </Menu.Item>
      <Menu.Item
        className={menu.item}
        onClick={() => tree.pick(directory, "folder")}
      >
        <Icon glyph={FolderUp} />
        Upload a folder
      </Menu.Item>
    </>
  );
}

// Where a name is written: of an entry that gets another, or of a new
// file or directory. Enter takes it, and Escape or leaving the field
// leaves things as they were.
function Name({
  was = "",
  makes = "folder",
  depth,
}: {
  was?: string;
  makes?: "file" | "folder";
  depth: number;
}) {
  const { name, named } = useContext(TreeContext)!;
  const [taking, setTaking] = useState(false);
  return (
    <form
      className={styles.naming}
      style={{ paddingLeft: 8 + depth * 16 + 20 }}
      onSubmit={(event) => {
        event.preventDefault();
        const written = new FormData(event.currentTarget).get("name");
        const next = String(written ?? "").trim();
        if (next === "" || next === was || next.includes("/")) {
          name(undefined);
          return;
        }
        setTaking(true);
        void named(next).finally(() => setTaking(false));
      }}
    >
      <input
        name="name"
        aria-label={was ? `Name of ${was}` : `Name of the new ${makes}`}
        defaultValue={was}
        autoFocus
        autoComplete="off"
        spellCheck={false}
        disabled={taking}
        onFocus={({ currentTarget }) => {
          // The name without its extension is what is written over.
          const dot = was.lastIndexOf(".");
          currentTarget.setSelectionRange(0, dot > 0 ? dot : was.length);
        }}
        onKeyDown={(event) => {
          if (event.key === "Escape") name(undefined);
        }}
        onBlur={() => {
          if (!taking) name(undefined);
        }}
      />
    </form>
  );
}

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
  const { session, naming } = useContext(TreeContext)!;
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
  const making = naming && "directory" in naming && naming.directory === path;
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
  return (
    <>
      {making && <Name makes={naming.makes} depth={depth} />}
      {entries.length === 0 && !making && (
        <p className={styles.state} style={indent}>
          {depth === 0 ? "No files" : "Empty"}
        </p>
      )}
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
// file opens beside the conversation, or over the window if it is a
// picture or a PDF. The line's menu saves it on the device, and copies
// where it is in the sandbox. For those who may change the files it
// renames and deletes it too, and adds to a directory.
function Row({
  entry,
  path,
  depth,
}: {
  entry: Entry;
  path: string;
  depth: number;
}) {
  const tree = useContext(TreeContext)!;
  const { open, toggle, view, download, saving, changes, naming } = tree;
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
  const renamed = naming && "rename" in naming && naming.rename === path;
  // The line that was gone to comes into view.
  const line = useRef<HTMLDivElement>(null);
  const reached = tree.reached === path;
  const { arrived } = tree;
  useEffect(() => {
    if (!reached) return;
    line.current?.scrollIntoView?.({ block: "nearest" });
    arrived();
  }, [reached, arrived]);
  return (
    <>
      {renamed ? (
        <Name was={entry.name} depth={depth} />
      ) : (
        <div
          ref={line}
          className={styles.row}
          data-path={path}
          data-directory={directory ? "" : undefined}
          data-hidden={entry.name.startsWith(".") || undefined}
          data-over={(directory && tree.over === path) || undefined}
          data-moving={tree.moving === path || undefined}
        >
          <button
            type="button"
            className={styles.entry}
            draggable={changes}
            onDragStart={(event) => {
              event.dataTransfer.setData(dragged, path);
              event.dataTransfer.effectAllowed = "move";
              tree.drag(path);
            }}
            onDragEnd={() => tree.drag(undefined)}
            style={{ paddingLeft: 8 + depth * 16 }}
            aria-expanded={directory ? shown : undefined}
            aria-current={tree.current === path || undefined}
            disabled={!opens}
            title={
              entry.target ? `${entry.name} → ${entry.target}` : entry.name
            }
            onClick={() => (directory ? toggle(path) : view(path, entry))}
          >
            <span className={styles.fold} data-open={shown || undefined}>
              {directory && <Icon glyph={ChevronRight} size={14} />}
            </span>
            <Icon glyph={glyph} />
            <span className={styles.name}>{entry.name}</span>
            {saving === path && <Dot state="running" silent />}
          </button>
          {(opens || changes) && (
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
                    {changes && directory && (
                      <>
                        <Adding directory={path} tree={tree} />
                        <div className={menu.line} />
                      </>
                    )}
                    {entry.type === "file" && kind.ext === "svg" && (
                      <Menu.Item
                        className={menu.item}
                        onClick={() => view(path, entry, true)}
                      >
                        <Icon glyph={SquarePen} />
                        Open as text
                      </Menu.Item>
                    )}
                    {opens && (
                      <Menu.Item
                        className={menu.item}
                        onClick={() => download(path, entry)}
                      >
                        <Icon glyph={Download} />
                        {directory ? "Download as ZIP" : "Download"}
                      </Menu.Item>
                    )}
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
                    {changes && (
                      <>
                        <div className={menu.line} />
                        <Menu.Item
                          className={menu.item}
                          onClick={() => tree.name({ rename: path })}
                        >
                          <Icon glyph={PenLine} />
                          Rename
                        </Menu.Item>
                        <Menu.Item
                          className={menu.item}
                          onClick={() => tree.remove(path, entry)}
                        >
                          <Icon glyph={Trash2} />
                          Delete
                        </Menu.Item>
                      </>
                    )}
                  </Menu.Popup>
                </Menu.Positioner>
              </Menu.Portal>
            </Menu.Root>
          )}
        </div>
      )}
      {shown && <Held path={path} depth={depth + 1} />}
    </>
  );
}
