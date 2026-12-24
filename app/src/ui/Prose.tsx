import { isValidElement, memo, type ReactNode, useMemo, useRef } from "react";
import Markdown, { type Components } from "react-markdown";
import rehypeHighlight from "rehype-highlight";
import remarkGfm from "remark-gfm";
import { CopyButton } from "./CopyButton.tsx";
import styles from "./Prose.module.css";

const remarkPlugins = [remarkGfm];
// The code of a language that the agent named is told apart by its parts,
// which the styles color.
const rehypePlugins = [rehypeHighlight];
const components: Components = {
  a: ({ href, title, children }) => (
    <a href={href} title={title} target="_blank" rel="noreferrer">
      {children}
    </a>
  ),
  pre: ({ children }) => <Code>{children}</Code>,
  table: ({ children }) => <Wide>{children}</Wide>,
};

// What an agent said, which is Markdown. Its links open apart from the app.
// A text is read as Markdown once: what holds it may be drawn many times
// while the text stays the same. A text of another place draws its links
// and its pictures with parts of its own, which stay the same too.
export const Prose = memo(function Prose({
  text,
  parts,
}: {
  text: string;
  parts?: Components;
}) {
  const all = useMemo(
    () => (parts ? { ...components, ...parts } : components),
    [parts],
  );
  return (
    <div className={styles.prose}>
      <Markdown
        remarkPlugins={remarkPlugins}
        rehypePlugins={rehypePlugins}
        components={all}
      >
        {text}
      </Markdown>
    </div>
  );
});

// A block of code, under the language that it is in, if the agent named
// it, and what copies it.
function Code({ children }: { children?: ReactNode }) {
  const code = useRef<HTMLPreElement>(null);
  const language = isValidElement<{ className?: string }>(children)
    ? /language-(\S+)/.exec(children.props.className ?? "")?.[1]
    : undefined;
  return (
    <div className={styles.code} data-named={language ? true : undefined}>
      <div className={styles.named}>
        {language && <span>{language}</span>}
        <CopyButton
          text={() => code.current?.textContent?.replace(/\n$/, "") ?? ""}
          what="code"
        />
      </div>
      <pre ref={code}>{children}</pre>
    </div>
  );
}

// A table that is wider than what it is said in moves on its own.
function Wide({ children }: { children?: ReactNode }) {
  return (
    <div className={styles.wide}>
      <table>{children}</table>
    </div>
  );
}
