import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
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
        }}
      >
        {text}
      </Markdown>
    </div>
  );
}
