import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import { Code, Download, Save, Search, WrapText } from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { ApiError } from "../../../client/api.ts";
import { useApi, useMe } from "../../../shell/queries.ts";
import { actsIn } from "../../../shell/roles.ts";
import { CopyButton } from "../../../ui/CopyButton.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import { IconButton } from "../../../ui/IconButton.tsx";
import { said } from "../../../ui/said.ts";
import { bytes } from "../../../ui/when.ts";
import { kindOf } from "../files/kind.ts";
import { save } from "../files/shown.ts";
import { Document, Picture } from "../files/Viewer.tsx";
import { sessionQuery } from "../queries.ts";
import { Doc } from "./Doc.tsx";
import styles from "./FilePanel.module.css";
import { type OpenFile, useOpenFile } from "./openFiles.ts";
import { above, nameOf } from "./paths.ts";
import {
  bytesQuery,
  type FileRead,
  fileQuery,
  largest,
  most,
} from "./queries.ts";
import { Written } from "./Written.tsx";

// Only the active tab reads its file again. Keep the editor mounted when
// switching tabs so that the selection, undo history and scroll survive.
export function Opened({
  session,
  file,
  shows,
}: {
  session: string;
  file: OpenFile;
  shows: boolean;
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
  const editor = useRef<{ find: () => void }>(null);
  const [wrap, setWrap] = useState(false);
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

  const readOnly = !drawn && got?.text !== undefined && !writes;
  const size = drawn ? seen.data?.bytes?.size : got?.size;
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
        queryKey: ["workspace", session, above(path)],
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
    <div className={styles.body} hidden={!shows}>
      <div className={styles.bar}>
        <div className={styles.location} title={`/home/workspace/${path}`}>
          <span className={styles.parent}>
            <bdi>{above(path) || "workspace"}</bdi>
          </span>
          <span aria-hidden>/</span>
          <bdi className={styles.filename}>{name}</bdi>
        </div>
        <CopyButton text={`/home/workspace/${path}`} what="file path" />
        <span
          className={styles.meta}
          role="status"
          data-size={(!saving && !unsaved && !readOnly) || undefined}
          data-unsaved={!!unsaved || undefined}
        >
          {saving ? (
            <>
              <Dot state="running" silent />
              Saving
            </>
          ) : unsaved ? (
            "Unsaved"
          ) : readOnly ? (
            "Read-only"
          ) : size !== undefined ? (
            bytes(size)
          ) : null}
        </span>
        <div className={styles.actions}>
          {source && got?.text !== undefined && (
            <>
              <IconButton
                label="Find in file"
                glyph={Search}
                onClick={() => editor.current?.find()}
              />
              <IconButton
                label="Wrap lines"
                glyph={WrapText}
                pressed={wrap}
                onClick={() => setWrap(!wrap)}
              />
            </>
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
              disabled={!unsaved || saving || stale}
              data-save=""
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
        </div>
      </div>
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
              onSave={() => {
                if (!stale) void store(false);
              }}
              ref={editor}
              wrap={wrap}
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
  );
}
