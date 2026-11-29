import { memo, type ReactElement, type ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

// CodeBlock shows a block of code, coloring the lines of a diff.
export function CodeBlock({
  text,
  language,
  bare,
}: {
  text: string;
  language?: string;
  // Whether to hide a diff's file header lines, and the bare "@@" that
  // starts a diff the web UI made.
  bare?: boolean;
}) {
  const diff = language === "diff" || /^(@@ |\+\+\+ |--- )/m.test(text);
  if (!diff) return <pre className="code">{text}</pre>;
  const lines = text.split("\n");
  // Lines before the first hunk name the files. After it, a line starting
  // with "-" or "+" is a removal or an addition, even "---" or "+++".
  const first = lines.findIndex((line) => line.startsWith("@@"));
  return (
    <pre className="code diff">
      <code>
        {lines.map((line, index) => {
          const names =
            index < first || (first < 0 && /^(\+\+\+|---)/.test(line));
          // A bare "@@" is the hunk header of a diff the web UI made.
          if (bare && (names || line === "@@")) return null;
          const kind =
            names || line.startsWith("@@")
              ? "hk"
              : line.startsWith("+")
                ? "ad"
                : line.startsWith("-")
                  ? "dl"
                  : "";
          return kind ? (
            <span key={index} className={kind}>
              {line}
            </span>
          ) : (
            line + "\n"
          );
        })}
      </code>
    </pre>
  );
}

// Markdown renders an agent's Markdown. Agent text is untrusted: its HTML is
// not rendered, its images are not loaded, and only web and mail addresses
// become links.
export const Markdown = memo(function Markdown({ text }: { text: string }) {
  return (
    <div className="md">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        disallowedElements={["img"]}
        urlTransform={(url) => (/^(https?:|mailto:)/i.test(url) ? url : "")}
        components={{
          a: ({ href, children }) =>
            href ? (
              <a href={href} target="_blank" rel="noopener noreferrer">
                {children}
              </a>
            ) : (
              <>{children}</>
            ),
          pre: ({ children }) => {
            const code = children as ReactElement<{
              className?: string;
              children?: ReactNode;
            }>;
            const language = /language-(\S+)/.exec(
              code.props?.className ?? "",
            )?.[1];
            const text = String(code.props?.children ?? "").replace(/\n$/, "");
            return <CodeBlock text={text} language={language} />;
          },
          h4: ({ children }) => <h3>{children}</h3>,
          h5: ({ children }) => <h3>{children}</h3>,
          h6: ({ children }) => <h3>{children}</h3>,
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
});
