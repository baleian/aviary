import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { ContextMenu } from "@base-ui/react/context-menu";
import { Code, Download, Save, X } from "lucide-react";
import { useEffect, useEffectEvent, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ApiError } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import sheet from "../../ui/sheet.module.css";
import { Doc } from "./Doc.tsx";
import type { Editor } from "./editor.ts";
import styles from "./FilePanel.module.css";
import { kindOf } from "./files.ts";
import {
  bytesQuery,
  type FileRead,
  fileQuery,
  largest,
  most,
  type OpenFile,
  useOpenFile,
} from "./openFile.ts";
import { sessionQuery } from "./queries.ts";
import { save } from "./shown.ts";
import { Document, Picture } from "./Viewer.tsx";
import { bytes } from "./when.ts";

const said = (error: unknown) =>
  error instanceof Error ? error.message : String(error);

// The files of the session's sandbox that are open, beside the
// conversation, each in a tab: the text of the one that shows, to read, and
// for those who may act in the session to write and save. A picture and a
// PDF are drawn, and so is a Markdown file with a text in it, until the
// person asks for it as it is written. A file that has changed, as when
// the agent wrote it, shows as it is now: unless the person has written in
// it, who then chooses which of the two stays. A file that is neither a
// text nor drawn is not shown here.
export function FilePanel() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const { files, at } = useOpenFile();
  // Where the file that shows has what saves it, in the head.
  const [tools, setTools] = useState<HTMLElement | null>(null);
  return (
    <section className={`${sheet.sheet} ${styles.file}`} aria-label="File">
      <header className={styles.head}>
        {files.length === 0 ? <h2>File</h2> : <Tabs />}
        <span className={styles.tools}>
          <span ref={setTools} className={styles.own} />
          <PanelTools name="file" />
        </span>
      </header>
      {files.length === 0 && <p className={styles.none}>No file is open</p>}
      {/* A file that does not show stays as the person left it. */}
      {files.map((file) => (
        <Opened
          key={`${session}:${file.path}`}
          session={session}
          file={file}
          shows={file.path === at}
          tools={tools}
        />
      ))}
    </section>
  );
}

const nameOf = (path: string) => path.slice(path.lastIndexOf("/") + 1);

// The open files, a tab each: the one that shows, and what closes one. A
// file whose name another has too is told from it by its directory. The
// menu of a tab closes the others too, or all.
function Tabs() {
  const { files, at, open, close } = useOpenFile();
  const names = files.map((file) => nameOf(file.path));
  // The tab of the file that shows stays in view: as another file shows,
  // and as the room for the tabs changes.
  const tabs = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const list = tabs.current!;
    const show = () =>
      list
        .querySelector("[data-shows]")
        ?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    show();
    if (typeof ResizeObserver === "undefined") return;
    const watch = new ResizeObserver(show);
    watch.observe(list);
    return () => watch.disconnect();
  }, [at, files.length]);
  return (
    <div
      ref={tabs}
      className={styles.tabs}
      role="tablist"
      aria-label="Open files"
    >
      {files.map((file, index) => {
        const name = names[index]!;
        const shows = file.path === at;
        const others = files
          .filter((other) => other !== file)
          .map((other) => other.path);
        return (
          <ContextMenu.Root key={file.path}>
            <ContextMenu.Trigger
              role="none"
              className={styles.tab}
              data-shows={shows || undefined}
              onAuxClick={(event) => {
                // The middle button closes a tab.
                if (event.button === 1) close([file.path]);
              }}
            >
              <button
                type="button"
                role="tab"
                aria-selected={shows}
                title={`/home/workspace/${file.path}`}
                onClick={() => open(file.path)}
              >
                {names.indexOf(name) !== names.lastIndexOf(name) && (
                  <span className={styles.where}>
                    {file.path.slice(0, -name.length)}
                  </span>
                )}
                <span>{name}</span>
                {file.unsaved && (
                  <span
                    className={styles.edited}
                    role="img"
                    aria-label="Edited"
                  />
                )}
              </button>
              <button
                type="button"
                className={styles.close}
                aria-label={`Close ${name}`}
                onClick={() => close([file.path])}
              >
                <Icon glyph={X} size={14} />
              </button>
            </ContextMenu.Trigger>
            <ContextMenu.Portal>
              <ContextMenu.Positioner>
                <ContextMenu.Popup className={menu.popup}>
                  <ContextMenu.Item
                    className={menu.item}
                    onClick={() => close([file.path])}
                  >
                    Close
                  </ContextMenu.Item>
                  <ContextMenu.Item
                    className={menu.item}
                    disabled={others.length === 0}
                    onClick={() => close(others)}
                  >
                    Close others
                  </ContextMenu.Item>
                  <ContextMenu.Item
                    className={menu.item}
                    onClick={() => close(files.map((other) => other.path))}
                  >
                    Close all
                  </ContextMenu.Item>
                </ContextMenu.Popup>
              </ContextMenu.Positioner>
            </ContextMenu.Portal>
          </ContextMenu.Root>
        );
      })}
    </div>
  );
}

// An open file: what it is read as, under the head, and in the head what
// saves it, while it shows. One that does not show is not read again
// until it does.
function Opened({
  session,
  file,
  shows,
  tools,
}: {
  session: string;
  file: OpenFile;
  shows: boolean;
  tools: HTMLElement | null;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const files = useOpenFile();
  const acts = actsIn(
    useMe(),
    useSuspenseQuery(sessionQuery(api, session)).data,
  );
  const { path, unsaved } = file;
  const name = nameOf(path);
  const kind = kindOf(name);
  // A picture and a PDF are drawn, from their bytes. A picture that is a
  // text, as an SVG is, shows as it is written too, if the person asks.
  const svg = kind.ext === "svg";
  const drawn =
    kind.view === "pdf"
      ? "pdf"
      : kind.view === "image" && !(svg && file.source)
        ? "image"
        : undefined;
  const query = fileQuery(api, session, path);
  const read = useQuery({ ...query, enabled: shows && drawn === undefined });
  const seen = useQuery({
    ...bytesQuery(api, session, path),
    enabled: shows && drawn !== undefined,
  });
  const got = read.data;
  const [saving, setSaving] = useState(false);
  const [refused, setRefused] = useState<string>();
  // The bytes that could not be drawn.
  const [broken, setBroken] = useState<Blob>();
  // What the person wrote in a picture and did not save is drawn too.
  const sketch = svg ? files.text(path) : undefined;
  const sketched = useMemo(
    () => (sketch === undefined ? undefined : new Blob([sketch])),
    [sketch],
  );
  // The file is at another version than the one that the person wrote in.
  const stale =
    got !== undefined && unsaved !== undefined && got.version !== unsaved.from;
  const writes = acts && got?.text !== undefined && got.whole;
  // A Markdown file shows as it is written if the person asked for that,
  // or if it has no text to draw.
  const markdown = ["md", "markdown"].includes(kind.ext);
  const source = svg
    ? file.source === true
    : !markdown || (file.source ?? (got?.text ?? "").trim() === "");

  // Saves what the person wrote: unless the file is not at the version
  // that they wrote in, or with over, the one that they were shown since.
  const store = async (over: boolean) => {
    const text = files.text(path);
    if (!got || !unsaved || text === undefined || saving) return;
    const version = over ? got.version : unsaved.from;
    setSaving(true);
    setRefused(undefined);
    try {
      const written = await api.write(session, path, new Blob([text]), {
        version,
      });
      queryClient.setQueryData<FileRead>(query.queryKey, {
        text,
        version: written.version,
        size: written.size ?? new Blob([text]).size,
        whole: true,
      });
      // The person may have written more while it was saved.
      const now = files.text(path);
      if (now === text) files.write(path);
      else files.write(path, now, written.version);
      void queryClient.invalidateQueries({
        queryKey: ["workspace", session, path.slice(0, -name.length - 1)],
        exact: true,
      });
      void queryClient.invalidateQueries({
        queryKey: ["workspace-bytes", session, path],
      });
    } catch (error) {
      if (error instanceof ApiError && error.code === "file_changed") {
        // The file as it is now tells that it has changed.
        const now = await read.refetch();
        if (now.data && now.data.version !== version) return;
      }
      setRefused(`Not saved: ${said(error)}`);
    } finally {
      setSaving(false);
    }
  };
  const wrote = (text: string) => {
    if (!got) return;
    // What is written in stays as it is written, also once it has a text.
    if (markdown && file.source === undefined) files.show(path, true);
    if (text === got.text) files.write(path);
    else files.write(path, text, unsaved ? unsaved.from : got.version);
  };

  return (
    <>
      {shows &&
        tools &&
        createPortal(
          <>
            {saving && (
              <span className={styles.state}>
                <Dot state="running" silent />
                Saving
              </span>
            )}
            {(svg || (markdown && got?.text !== undefined)) && (
              <IconButton
                label="Source"
                glyph={Code}
                pressed={source}
                onClick={() => files.show(path, !source)}
              />
            )}
            {writes && (
              <IconButton
                label="Save"
                glyph={Save}
                disabled={!unsaved || saving}
                onClick={() => void store(false)}
              />
            )}
            <IconButton
              label="Download"
              glyph={Download}
              onClick={() => {
                setRefused(undefined);
                api
                  .file(session, path)
                  .then((whole) => save(name, whole.bytes))
                  .catch((error: unknown) =>
                    setRefused(`Not downloaded: ${said(error)}`),
                  );
              }}
            />
          </>,
          tools,
        )}
      <div className={styles.body} hidden={!shows}>
        {stale && (
          <p className={styles.notice} role="alert">
            <span>The file changed while you were editing</span>
            <button
              type="button"
              disabled={saving}
              onClick={() => void store(true)}
            >
              Overwrite
            </button>
            <button
              type="button"
              disabled={saving}
              onClick={() => files.write(path)}
            >
              Reload
            </button>
          </p>
        )}
        {refused && (
          <p className={styles.notice} role="alert">
            <span>{refused}</span>
          </p>
        )}
        {got !== undefined && read.isError && (
          <p className={styles.notice} role="alert">
            <span>Not read again: {read.error.message}</span>
          </p>
        )}
        {drawn !== undefined ? (
          seen.data === undefined ? (
            seen.isError ? (
              <p className={styles.none} role="alert">
                Not read: {seen.error.message}
                <button type="button" onClick={() => void seen.refetch()}>
                  Try again
                </button>
              </p>
            ) : (
              <p className={styles.none}>
                <Dot state="running" silent />
                Reading
              </p>
            )
          ) : seen.data.bytes === undefined ? (
            <p className={styles.none}>
              Not shown: the file is larger than {bytes(largest)}
            </p>
          ) : broken === (sketched ?? seen.data.bytes) ? (
            <p className={styles.none}>Not shown: the file cannot be drawn</p>
          ) : (
            <div
              className={styles.shown}
              data-pages={drawn === "pdf" || undefined}
            >
              {drawn === "pdf" ? (
                <Document
                  bytes={seen.data.bytes}
                  onBroken={() => setBroken(seen.data.bytes)}
                />
              ) : (
                <Picture
                  file={{ name, kind }}
                  bytes={sketched ?? seen.data.bytes}
                  onBroken={() => setBroken(sketched ?? seen.data.bytes)}
                />
              )}
            </div>
          )
        ) : got === undefined ? (
          read.isError ? (
            <p className={styles.none} role="alert">
              Not read: {read.error.message}
              <button type="button" onClick={() => void read.refetch()}>
                Try again
              </button>
            </p>
          ) : (
            <p className={styles.none}>
              <Dot state="running" silent />
              Reading
            </p>
          )
        ) : got.text === undefined ? (
          <p className={styles.none}>Not shown: the file is not text</p>
        ) : (
          <>
            {source ? (
              <Written
                name={name}
                text={got.text}
                written={() => files.text(path)}
                unsaved={unsaved !== undefined}
                locked={!writes}
                onWrite={wrote}
                onSave={() => void store(false)}
              />
            ) : (
              <Doc
                session={session}
                path={path}
                text={files.text(path) ?? got.text}
                onOpen={files.open}
              />
            )}
            {!got.whole && (
              <p className={styles.foot}>
                The first {bytes(most)} of {bytes(got.size)}
              </p>
            )}
          </>
        )}
      </div>
    </>
  );
}

// The text of the open file in an editor, which is read when the first
// file needs it. The editor has the file's text, and follows it as the
// file is read again, until the person writes in it: then it has what
// they wrote, also after it was put away and shown again.
function Written({
  name,
  text,
  written,
  unsaved,
  locked,
  onWrite,
  onSave,
}: {
  name: string;
  text: string;
  // What the person wrote in the file and did not save, if anything.
  written: () => string | undefined;
  unsaved: boolean;
  locked: boolean;
  onWrite: (text: string) => void;
  onSave: () => void;
}) {
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<Editor>(null);
  const [made, setMade] = useState(false);
  const [broken, setBroken] = useState<string>();
  const wrote = useEffectEvent(onWrite);
  const saved = useEffectEvent(onSave);
  const first = useEffectEvent(() => ({ text: written() ?? text, locked }));
  useEffect(() => {
    let gone = false;
    import("./editor.ts").then(
      ({ Editor }) => {
        if (gone) return;
        const { text, locked } = first();
        editor.current = new Editor(host.current!, name, text, locked, {
          changed: (written) => wrote(written),
          saved: () => saved(),
        });
        setMade(true);
      },
      (error: unknown) => gone || setBroken(said(error)),
    );
    return () => {
      gone = true;
      editor.current?.dispose();
      editor.current = null;
    };
  }, [name]);
  useEffect(() => {
    if (made && !unsaved) editor.current?.put(text);
  }, [made, unsaved, text]);
  useEffect(() => {
    if (made) editor.current?.lock(locked);
  }, [made, locked]);
  if (broken) {
    return (
      <p className={styles.none} role="alert">
        Not shown: {broken}
      </p>
    );
  }
  return <div ref={host} className={styles.text} />;
}
