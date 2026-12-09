import { isValidElement, type ReactNode, useRef } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { CopyButton } from "./CopyButton.tsx";
import styles from "./Prose.module.css";

// What an agent said, which is Markdown. Its links open apart from the app.
export function Prose({ text }: { text: string }) {
  return (
    <div className={styles.prose}>
      <Markdown
        remarkPlugins={[remarkGfm]}
        components={{
          a: ({ href, title, children }) => (
            <a href={href} title={title} target="_blank" rel="noreferrer">
              {children}
            </a>
          ),
          pre: ({ children }) => <Code>{children}</Code>,
        }}
      >
        {text}
      </Markdown>
    </div>
  );
}

// A block of code, under the language that it is in, if the agent named
// it, and what copies it.
function Code({ children }: { children?: ReactNode }) {
  const code = useRef<HTMLPreElement>(null);
  const language = isValidElement<{ className?: string }>(children)
    ? /language-(\S+)/.exec(children.props.className ?? "")?.[1]
    : undefined;
  return (
    <div className={styles.code}>
      <div className={styles.named}>
        <span>{language}</span>
        <CopyButton
          text={() => code.current?.textContent?.replace(/\n$/, "") ?? ""}
          what="code"
        />
      </div>
      <pre ref={code}>{children}</pre>
    </div>
  );
}
