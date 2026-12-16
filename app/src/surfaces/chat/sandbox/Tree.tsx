import { Menu } from "@base-ui/react/menu";
import { useInfiniteQuery } from "@tanstack/react-query";
import {
  ChevronRight,
  Copy,
  Download,
  Ellipsis,
  FilePlus,
  FileUp,
  FolderPlus,
  FolderUp,
  PenLine,
  Trash2,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import type { Entry } from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import menu from "../../../ui/menu.module.css";
import { bytes } from "../../../ui/when.ts";
import { FileMark } from "./FileMark.tsx";
import { under, within } from "./paths.ts";
import { entriesQuery } from "./queries.ts";
import styles from "./Tree.module.css";
import { dragged, notRead, useTree } from "./tree.ts";

// What adds to a directory, as the items of a menu: a new file or
// directory, and files or a folder from the device.
export function Adding({ directory }: { directory: string }) {
  const tree = useTree();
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
  const { name, named } = useTree();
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
export function Held({
  path,
  depth,
  waking = false,
}: {
  path: string;
  depth: number;
  waking?: boolean;
}) {
  const api = useApi();
  const { session, naming, reached } = useTree();
  const listed = useInfiniteQuery(entriesQuery(api, session, path));
  // A search result may be beyond the first page of a large folder.
  const child =
    reached && (!path || within(reached, path))
      ? reached.slice(path ? path.length + 1 : 0).split("/")[0]
      : undefined;
  const { data, hasNextPage, isFetching, isError, fetchNextPage } = listed;
  useEffect(() => {
    if (
      child &&
      hasNextPage &&
      !isFetching &&
      !isError &&
      !data?.pages.some((page) =>
        page.entries.some((entry) => entry.name === child),
      )
    )
      void fetchNextPage();
  }, [child, data, hasNextPage, isFetching, isError, fetchNextPage]);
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
        {notRead(error)}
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
// file opens beside the conversation. The line's menu saves it on the
// device, and copies where it is in the sandbox. For those who may change
// the files it renames and deletes it too, and adds to a directory.
function Row({
  entry,
  path,
  depth,
}: {
  entry: Entry;
  path: string;
  depth: number;
}) {
  const tree = useTree();
  const { open, toggle, view, download, saving, changes, naming } = tree;
  const directory = entry.type === "directory";
  const shown = directory && open.has(path);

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
            style={{ paddingLeft: 5 + depth * 16 }}
            aria-expanded={directory ? shown : undefined}
            aria-current={tree.current === path || undefined}
            aria-description={
              tree.edited.has(path) ? "Unsaved changes" : undefined
            }
            disabled={!opens}
            title={
              entry.target ? `${entry.name} → ${entry.target}` : entry.name
            }
            onClick={() => (directory ? toggle(path) : view(path))}
          >
            <span className={styles.fold} data-open={shown || undefined}>
              {directory && <Icon glyph={ChevronRight} size={14} />}
            </span>
            <FileMark name={entry.name} type={entry.type} open={shown} />
            <span className={styles.name}>{entry.name}</span>
            {tree.edited.has(path) && (
              <span aria-hidden className={styles.edited} />
            )}
            {saving === path && <Dot state="running" silent />}
          </button>
          {entry.type === "file" && entry.size !== undefined && (
            <span className={styles.size}>{bytes(entry.size)}</span>
          )}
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
                        <Adding directory={path} />
                        <div className={menu.line} />
                      </>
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
      {shown && (
        <div
          className={styles.branch}
          style={{ "--indent": 12 + depth * 16 + "px" } as React.CSSProperties}
        >
          <Held path={path} depth={depth + 1} />
        </div>
      )}
    </>
  );
}
