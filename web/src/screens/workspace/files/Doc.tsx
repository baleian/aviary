import { useQuery } from "@tanstack/react-query";
import {
  memo,
  type ReactElement,
  type ReactNode,
  useLayoutEffect,
  useMemo,
  useRef,
} from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { readFile } from "../../../api/workspace.ts";
import { kindOf } from "../../../lib/files.ts";
import { CodeBlock } from "../Markdown.tsx";
import { beside, nameOf } from "./state.ts";

// Shot is a workspace image in a document.
function Shot({
  session,
  path,
  alt,
}: {
  session: string;
  path: string;
  alt: string;
}) {
  const { data } = useQuery({
    queryKey: ["file-shown", session, path],
    queryFn: () => readFile(session, path),
    staleTime: 60000,
    retry: false,
  });
  const picture = useRef<HTMLImageElement>(null);
  // Set the object URL before the first paint, and revoke it with the image.
  useLayoutEffect(() => {
    if (!data || !picture.current) return;
    const type = kindOf(nameOf(path)).type;
    const made = URL.createObjectURL(data.slice(0, data.size, type));
    picture.current.src = made;
    return () => URL.revokeObjectURL(made);
  }, [data, path]);
  return data ? <img ref={picture} alt={alt} /> : <span>{alt}</span>;
}

// Doc renders a workspace Markdown file. Its images come from the workspace,
// a link to another workspace file opens that file, and nothing is loaded
// from elsewhere. HTML is not rendered.
export const Doc = memo(function Doc({
  session,
  path,
  text,
  onOpen,
}: {
  session: string;
  // The file's path, which relative links resolve against.
  path: string;
  text: string;
  onOpen: (path: string) => void;
}) {
  // Keep the components stable for the file: a link re-created mid-click
  // would lose the click.
  const components = useMemo(
    (): Components => ({
      a: ({ href = "", children }) => {
        const file = beside(path, href);
        if (file) {
          return (
            <a
              href={"#" + file}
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
          <a href={href} target="_blank" rel="noopener noreferrer">
            {children}
          </a>
        ) : (
          <>{children}</>
        );
      },
      img: ({ src, alt = "" }) => {
        const file = typeof src === "string" && beside(path, src);
        return file ? (
          <Shot session={session} path={file} alt={alt} />
        ) : (
          <span>{alt}</span>
        );
      },
      pre: ({ children }) => {
        const code = children as ReactElement<{
          className?: string;
          children?: ReactNode;
        }>;
        const language = /language-(\S+)/.exec(
          code.props?.className ?? "",
        )?.[1];
        const said = String(code.props?.children ?? "").replace(/\n$/, "");
        return <CodeBlock text={said} language={language} />;
      },
    }),
    [session, path, onOpen],
  );
  return (
    <div className="md fv-doc">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components}>
        {text}
      </ReactMarkdown>
    </div>
  );
});
