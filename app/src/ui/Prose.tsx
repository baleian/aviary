import { isValidElement, memo, type ReactNode, useMemo, useRef } from "react";
import Markdown, {
  type Components,
  type ExtraProps,
  type Options,
} from "react-markdown";
import rehypeHighlight from "rehype-highlight";
import remarkCjkFriendly from "remark-cjk-friendly";
import remarkGfm from "remark-gfm";
import { CopyButton } from "./CopyButton.tsx";
import styles from "./Prose.module.css";

// A single tilde is for ranges, such as 01~04. What is in bold can end with a
// bracket or a quote right before a letter of Korean, Chinese or Japanese,
// which Markdown would not take for its end.
const remarkPlugins: Options["remarkPlugins"] = [
  [remarkGfm, { singleTilde: false }],
  remarkCjkFriendly,
];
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
  th: ({ node, ...props }) => <th lang={languageOf(node)} {...props} />,
  td: ({ node, ...props }) => <td lang={languageOf(node)} {...props} />,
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

type Node = NonNullable<ExtraProps["node"]>;

const korean = (node: Node | Node["children"][number]): boolean =>
  node.type === "text"
    ? /\p{Script=Hangul}/u.test(node.value)
    : "children" in node && node.children.some(korean);

// The language of a cell of a table, if the styles break its lines in a way
// of their own.
function languageOf(cell?: Node): string | undefined {
  return cell && korean(cell) ? "ko" : undefined;
}

// A table that is wider than what it is said in moves on its own.
function Wide({ children }: { children?: ReactNode }) {
  return (
    <div className={styles.wide}>
      <table>{children}</table>
    </div>
  );
}
