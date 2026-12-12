import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { useParams } from "@tanstack/react-router";
import { Code, Download, Save } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import { ApiError } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { actsIn } from "../../shell/roles.ts";
import { PanelTools } from "../../shell/Workspace.tsx";
import { Dot } from "../../ui/Dot.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import sheet from "../../ui/sheet.module.css";
import { Doc } from "./Doc.tsx";
import type { Editor } from "./editor.ts";
import styles from "./FilePanel.module.css";
import { kindOf } from "./files.ts";
import {
  type FileRead,
  fileQuery,
  most,
  type OpenFile,
  useOpenFile,
} from "./openFile.ts";
import { sessionQuery } from "./queries.ts";
import { save } from "./shown.ts";
import { bytes } from "./when.ts";

const said = (error: unknown) =>
  error instanceof Error ? error.message : String(error);

// The file of the session's sandbox that is open, beside the conversation:
// its text, to read, and for those who may act in the session to write
// and save. A Markdown file with a text in it is drawn, until the person
// asks for it as it is written. A file that has changed, as when the agent
// wrote it, shows as it is now: unless the person has written in it, who
// then chooses which of the two stays. A file that is no text is not
// shown here.
export function FilePanel() {
  const { session } = useParams({ from: "/window/s/$space/chat/$session" });
  const { file } = useOpenFile();
  if (file) {
    return (
      <Opened key={`${session}:${file.path}`} session={session} file={file} />
    );
  }
  return (
    <section className={`${sheet.sheet} ${styles.file}`} aria-label="File">
      <header className={styles.head}>
        <h2>File</h2>
        <span className={styles.tools}>
          <PanelTools name="file" />
        </span>
      </header>
      <p className={styles.none}>No file is open</p>
    </section>
  );
}

function Opened({ session, file }: { session: string; file: OpenFile }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const files = useOpenFile();
  const acts = actsIn(
    useMe(),
    useSuspenseQuery(sessionQuery(api, session)).data,
  );
  const { path, unsaved } = file;
  const name = path.slice(path.lastIndexOf("/") + 1);
  const query = fileQuery(api, session, path);
  const read = useQuery(query);
  const got = read.data;
  const [saving, setSaving] = useState(false);
  const [refused, setRefused] = useState<string>();
  // The file is at another version than the one that the person wrote in.
  const stale =
    got !== undefined && unsaved !== undefined && got.version !== unsaved.from;
  const writes = acts && got?.text !== undefined && got.whole;
  // A Markdown file shows as it is written if the person asked for that,
  // or if it has no text to draw.
  const markdown = ["md", "markdown"].includes(kindOf(name).ext);
  const source = !markdown || (file.source ?? (got?.text ?? "").trim() === "");

  // Saves what the person wrote: unless the file is not at the version
  // that they wrote in, or with over, the one that they were shown since.
  const store = async (over: boolean) => {
    const text = files.text();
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
      const now = files.text();
      if (now === text) files.write();
      else files.write(now, written.version);
      void queryClient.invalidateQueries({
        queryKey: ["workspace", session, path.slice(0, -name.length - 1)],
        exact: true,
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
    if (markdown && file.source === undefined) files.show(true);
    if (text === got.text) files.write();
    else files.write(text, unsaved ? unsaved.from : got.version);
  };

  return (
    <section className={`${sheet.sheet} ${styles.file}`} aria-label="File">
      <header className={styles.head}>
        <h2 title={`/home/workspace/${path}`}>
          {path !== name && (
            <span className={styles.where}>{path.slice(0, -name.length)}</span>
          )}
          <span>{name}</span>
        </h2>
        {saving ? (
          <span className={styles.state}>
            <Dot state="running" silent />
            Saving
          </span>
        ) : (
          unsaved && <span className={styles.state}>Edited</span>
        )}
        <span className={styles.tools}>
          {markdown && got?.text !== undefined && (
            <IconButton
              label="Source"
              glyph={Code}
              pressed={source}
              onClick={() => files.show(!source)}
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
          <PanelTools name="file" />
        </span>
      </header>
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
          <button type="button" disabled={saving} onClick={() => files.write()}>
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
      {got === undefined ? (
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
              unsaved={unsaved !== undefined}
              locked={!writes}
              onWrite={wrote}
              onSave={() => void store(false)}
            />
          ) : (
            <Doc
              session={session}
              path={path}
              text={files.text() ?? got.text}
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
    </section>
  );
}

// The text of the open file in an editor, which is read when the first
// file needs it. The editor has the file's text, and follows it as the
// file is read again, until the person writes in it: then it has what
// they wrote, also after it was put away and shown again.
function Written({
  name,
  text,
  unsaved,
  locked,
  onWrite,
  onSave,
}: {
  name: string;
  text: string;
  unsaved: boolean;
  locked: boolean;
  onWrite: (text: string) => void;
  onSave: () => void;
}) {
  const files = useOpenFile();
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<Editor>(null);
  const [made, setMade] = useState(false);
  const [broken, setBroken] = useState<string>();
  const wrote = useEffectEvent(onWrite);
  const saved = useEffectEvent(onSave);
  const first = useEffectEvent(() => ({
    text: files.text() ?? text,
    locked,
  }));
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
