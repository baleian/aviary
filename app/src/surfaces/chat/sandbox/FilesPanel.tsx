import { Menu } from "@base-ui/react/menu";
import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import {
  Download,
  FolderTree,
  FoldVertical,
  LocateFixed,
  Plus,
  RotateCw,
  Search,
  X,
} from "lucide-react";
import {
  type DragEvent,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { Entry } from "../../../client/api.ts";
import { Panel } from "../../../shell/Panel.tsx";
import { useApi, useMe } from "../../../shell/queries.ts";
import { actsIn } from "../../../shell/roles.ts";
import { usePanel } from "../../../shell/workspace/arrangement.ts";
import { Confirm } from "../../../ui/Confirm.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import menu from "../../../ui/menu.module.css";
import { said } from "../../../ui/said.ts";
import { useSettled } from "../../../ui/settled.ts";
import { save } from "../files/shown.ts";
import { sessionQuery } from "../queries.ts";
import styles from "./FilesPanel.module.css";
import { Found } from "./Found.tsx";
import { useOpenFile } from "./openFiles.ts";
import { above, under } from "./paths.ts";
import { foundQuery, reread } from "./queries.ts";
import { dragged, type Naming, type Tree, TreeContext } from "./tree.ts";
import { Adding, Held } from "./Tree.tsx";
import { chosen, dropped, useUploads } from "./uploads.ts";
import { Uploading } from "./Uploads.tsx";

// How long the person has written nothing for when what they look for is
// read, in milliseconds.
const settles = 200;

// How long what is dragged stays over a directory that is closed before
// the directory opens, in milliseconds.
const lingers = 600;

const closed: ReadonlySet<string> = new Set();

// The files of the session's sandbox: the directory where its agent works,
// as a tree whose directories open to what they hold. A file opens beside
// the conversation, where its text is read and written, or it is drawn if
// it is a picture or a PDF. A file or a directory is saved on the device, a
// directory as a ZIP file. Those who may act in the session upload files
// and folders, which they choose or drop on a directory, make files and
// directories, rename and delete what is there, and drag it to another
// directory. Reading the files wakes a sandbox that sleeps.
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

  // What the person looks for by its name, in the session that they wrote
  // it for, and what the workspace has of it once they have stopped
  // writing.
  const [finding, setFinding] = useState({ session: id, words: "" });
  const words = finding.session === id ? finding.words : "";
  const find = (words: string) => setFinding({ session: id, words });
  const search = useRef<HTMLInputElement>(null);
  const results = useRef<HTMLDivElement>(null);
  const settled = useSettled(finding, settles);
  const sought = settled.session === id ? settled.words.trim() : "";
  const found = useQuery({
    ...foundQuery(api, id, sought),
    enabled: sought !== "" && sought === words.trim() && !none,
  });
  const matches = sought === words.trim() ? found.data : undefined;
  const [reached, setReached] = useState<{ session: string; path: string }>();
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
  const uploads = useUploads(id, {
    shown: (directory) => show(directory, true),
    refresh,
    failed: setFailed,
  });

  // What the person chooses on the device goes to the directory that they
  // chose it for.
  const filesInput = useRef<HTMLInputElement>(null);
  const folderInput = useRef<HTMLInputElement>(null);
  const into = useRef("");
  const picked = (input: HTMLInputElement) => {
    const files = chosen(input.files ?? []);
    input.value = "";
    void uploads.bring(into.current, files);
  };

  // The directory that what is dragged is over: the one of the line that
  // it is over, the one that holds it, or the workspace.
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
      name: (next) => {
        if (next && "directory" in next) setFinding({ session: id, words: "" });
        setNaming(next);
      },
      toggle: (path) =>
        setOpened((all) => {
          const next = new Set(all[id]);
          if (!next.delete(path)) next.add(path);
          return { ...all, [id]: next };
        }),
      current: files.at,
      edited: new Set(
        files.files.filter((file) => file.unsaved).map((file) => file.path),
      ),
      view: (path) => {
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
      reached:
        words.trim() === "" && reached?.session === id
          ? reached.path
          : undefined,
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

  // Reveal a search result or the current tab, including its ancestors.
  const reveal = (path: string, directory = false) => {
    setOpened((all) => {
      const next = new Set(all[id]);
      const parts = path.split("/");
      for (let depth = 1; depth < parts.length; depth++) {
        next.add(parts.slice(0, depth).join("/"));
      }
      if (directory) next.add(path);
      return { ...all, [id]: next };
    });
    setReached({ session: id, path });
  };
  const go = (entry: Entry) => {
    const path = entry.path!;
    const directory = entry.type === "directory";
    reveal(path, directory);
    if (directory) find("");
    else tree.view(path);
  };

  return (
    <TreeContext value={tree}>
      <Panel
        name="files"
        title="Files"
        glyph={FolderTree}
        tools={
          !none && (
            <span className={styles.tools}>
              {changes && (
                <Menu.Root>
                  <Menu.Trigger
                    render={<IconButton label="Add" glyph={Plus} />}
                  />
                  <Menu.Portal>
                    <Menu.Positioner align="end" sideOffset={6}>
                      <Menu.Popup className={menu.popup}>
                        <Adding directory="" />
                      </Menu.Popup>
                    </Menu.Positioner>
                  </Menu.Portal>
                </Menu.Root>
              )}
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
            </span>
          )
        }
        flat
      >
        {none ? (
          <p className={styles.none}>{none}</p>
        ) : (
          <>
            <div className={styles.bar}>
              <div className={styles.find}>
                <Icon glyph={Search} />
                <input
                  aria-label="Find a file"
                  placeholder="Find a file"
                  ref={search}
                  autoComplete="off"
                  spellCheck={false}
                  value={words}
                  onChange={({ currentTarget }) => find(currentTarget.value)}
                  onKeyDown={(event) => {
                    if (event.nativeEvent.isComposing) return;
                    if (event.key === "Escape") find("");
                    if (event.key === "ArrowDown" && matches) {
                      event.preventDefault();
                      results.current
                        ?.querySelector<HTMLButtonElement>(
                          "button:not([disabled])",
                        )
                        ?.focus();
                    }
                    const first = matches?.entries.find(
                      (entry) =>
                        entry.type === "directory" || entry.type === "file",
                    );
                    if (event.key === "Enter" && first) go(first);
                  }}
                />
                {words && (
                  <>
                    {matches && (
                      <span role="status" aria-label="Matches">
                        {matches.entries.length}
                        {matches.truncated && "+"}
                      </span>
                    )}
                    <IconButton
                      label="Clear search"
                      glyph={X}
                      onClick={() => {
                        find("");
                        search.current?.focus();
                      }}
                    />
                  </>
                )}
              </div>
              {files.at && (
                <IconButton
                  label="Reveal active file"
                  glyph={LocateFixed}
                  onClick={() => {
                    find("");
                    reveal(files.at!);
                  }}
                />
              )}
              <IconButton
                label="Collapse all folders"
                glyph={FoldVertical}
                disabled={open.size === 0 || !!words.trim()}
                onClick={() => {
                  setReached(undefined);
                  setOpened((all) => ({ ...all, [id]: closed }));
                }}
              />
            </div>
            {failed && (
              <p className={styles.failed} role="alert">
                {failed}
              </p>
            )}
            {words.trim() !== "" && (
              <div
                className={styles.tree}
                ref={results}
                aria-busy={found.isFetching || sought !== words.trim()}
                onKeyDown={(event) => {
                  if (event.key === "Escape") {
                    find("");
                    search.current?.focus();
                    return;
                  }
                  if (event.key !== "ArrowDown" && event.key !== "ArrowUp")
                    return;
                  event.preventDefault();
                  const buttons = Array.from(
                    event.currentTarget.querySelectorAll<HTMLButtonElement>(
                      "button:not([disabled])",
                    ),
                  );
                  const next =
                    buttons.indexOf(event.target as HTMLButtonElement) +
                    (event.key === "ArrowUp" ? -1 : 1);
                  if (next < 0) search.current?.focus();
                  else buttons[next]?.focus();
                }}
              >
                <Found
                  found={found}
                  query={sought}
                  pending={sought !== words.trim()}
                  onGo={go}
                />
              </div>
            )}
            <div
              className={styles.tree}
              hidden={words.trim() !== ""}
              data-over={over === "" || undefined}
              onDragEnter={hovers}
              onDragOver={hovers}
              onDragLeave={(event) => {
                if (
                  !event.currentTarget.contains(event.relatedTarget as Node)
                ) {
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
                    (files) => uploads.bring(directory, files),
                    (error: unknown) =>
                      setFailed(`Not uploaded: ${said(error)}`),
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
            <Uploading uploads={uploads} />
          </>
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
      </Panel>
    </TreeContext>
  );
}
