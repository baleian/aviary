import { useQuery } from "@tanstack/react-query";
import { memo, useCallback, useMemo } from "react";
import type { Components } from "react-markdown";
import { useApi } from "../../shell/queries.ts";
import { Prose } from "../../ui/Prose.tsx";
import { beside } from "./beside.ts";
import styles from "./Doc.module.css";
import { kindOf } from "./files.ts";

// The largest picture of a workspace that is read to be drawn in a text,
// in bytes.
const largest = 16 * 1024 * 1024;

// A Markdown file of a session's workspace, drawn. A picture that it names
// in the workspace is read from there, and a link to another file of the
// workspace opens that file. What is elsewhere is as in what an agent
// says: a link opens apart from the app. An address that is neither is no
// link.
export const Doc = memo(function Doc({
  session,
  path,
  text,
  onOpen,
}: {
  session: string;
  // Where the file is, from which its addresses lead.
  path: string;
  text: string;
  onOpen: (path: string) => void;
}) {
  const parts = useMemo(
    (): Components => ({
      a: ({ href = "", title, children }) => {
        const file = beside(path, href);
        if (file) {
          return (
            <a
              href={`#${file}`}
              title={title ?? file}
              onClick={(event) => {
                event.preventDefault();
                onOpen(file);
              }}
            >
              {children}
            </a>
          );
        }
        return /^(https?:|mailto:)/i.test(href) ? (
          <a href={href} title={title} target="_blank" rel="noreferrer">
            {children}
          </a>
        ) : (
          <>{children}</>
        );
      },
      img: ({ src, alt = "", title }) => {
        const file = typeof src === "string" ? beside(path, src) : undefined;
        return file ? (
          <Picture session={session} path={file} alt={alt} title={title} />
        ) : (
          <img src={src} alt={alt} title={title} />
        );
      },
    }),
    [session, path, onOpen],
  );
  return (
    <div className={styles.doc}>
      <Prose text={text} parts={parts} />
    </div>
  );
});

// A picture of the workspace in a text: what the text says in its place,
// until it is read, and if it is no picture or too large a one.
function Picture({
  session,
  path,
  alt,
  title,
}: {
  session: string;
  path: string;
  alt: string;
  title?: string;
}) {
  const api = useApi();
  const { view, type } = kindOf(path.slice(path.lastIndexOf("/") + 1));
  const { data: bytes } = useQuery({
    queryKey: ["workspace-picture", session, path],
    queryFn: async ({ signal }) => {
      const read = await api.file(session, path, largest + 1, signal);
      if ((read.size ?? read.bytes.size) > largest) {
        throw new Error("the picture is too large");
      }
      return read.bytes;
    },
    enabled: view === "image",
    staleTime: Infinity,
    retry: false,
  });
  // The page has an address for the bytes for as long as the picture is
  // on it.
  const show = useCallback(
    (image: HTMLImageElement) => {
      const address = URL.createObjectURL(bytes!.slice(0, bytes!.size, type));
      image.src = address;
      return () => URL.revokeObjectURL(address);
    },
    [bytes, type],
  );
  return bytes ? (
    <img ref={show} alt={alt} title={title} />
  ) : (
    <span>{alt}</span>
  );
}
