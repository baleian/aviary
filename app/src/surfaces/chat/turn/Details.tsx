import { ChevronDown, ChevronUp } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import type { Excerpt, Item } from "../../../client/api.ts";
import { spliced } from "../../../client/bodies.ts";
import { useApi } from "../../../shell/queries.ts";
import { Icon } from "../../../ui/Icon.tsx";
import styles from "./TurnView.module.css";

// What a person calls a field.
const called = (name: string) =>
  name === "content" ? "result" : name === "failure" ? "error" : name;

const textIn = (value: unknown) => (typeof value === "string" ? value : "");
const asText = (value: unknown) =>
  typeof value === "string" ? value : JSON.stringify(value, null, 2);

export function Lost({ name }: { name: string }) {
  return (
    <p className={styles.state}>There was no room to keep the {called(name)}</p>
  );
}

// The long values of a field, of which value has the beginnings until they are
// read: at once with automatic, or when the person asks. show takes the field
// with all of them, or nothing to go back to the beginnings. read is how many
// bytes of a text that goes on the value has already.
export function Details({
  base,
  name,
  refs,
  item,
  value,
  read = 0,
  automatic = false,
  expanded,
  show,
}: {
  base: string;
  name: string;
  refs: Excerpt[];
  item?: Item;
  value?: unknown;
  read?: number;
  automatic?: boolean;
  expanded: boolean;
  show: (value?: unknown) => void;
}) {
  const api = useApi();
  const active = useRef<AbortController | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const load = async () => {
    const { signal } = (active.current = new AbortController());
    try {
      const texts = await Promise.all(
        refs.map((ref) => api.body(base, ref, read, signal)),
      );
      signal.throwIfAborted();
      show(read > 0 ? textIn(value) + texts[0]! : spliced(value, refs, texts));
    } catch (e) {
      if (!signal.aborted) setError(e instanceof Error ? e.message : String(e));
    }
    if (!signal.aborted) setBusy(false);
  };
  const open = () => {
    setBusy(true);
    setError(undefined);
    void load();
  };
  const start = useEffectEvent(() => void load());
  useEffect(() => {
    if (automatic && !expanded) start();
    return () => active.current?.abort();
  }, [automatic, expanded]);
  if (automatic) {
    return expanded ? null : (
      <div className={styles.state}>
        {error ? (
          <>
            <button type="button" onClick={open} disabled={busy}>
              Retry
            </button>
            <span role="alert" className={styles.refused}>
              {error}
            </span>
          </>
        ) : (
          "Loading…"
        )}
      </div>
    );
  }
  const tool = item?.type === "tool_call";
  const input = !item && name === "message";
  const approval = item?.type === "approval" && name === "tool_call";
  // The others have a place of their own on the page.
  const here = !input && !approval && name !== "text" && name !== "content";
  // What a call showed stands for what it gave.
  const sample =
    tool && name === "output" && !item.content?.length && textIn(value);
  return (
    <>
      {here && expanded && <pre className={styles.source}>{asText(value)}</pre>}
      {!expanded && sample && <pre className={styles.sample}>{sample}</pre>}
      <Expand
        full={expanded}
        busy={busy}
        overlay={!!sample || input || name === "text"}
        bytes={
          tool || approval
            ? refs.reduce((sum, { end }) => sum + end, 0)
            : undefined
        }
        onClick={() => (expanded ? show() : open())}
        label={
          approval
            ? "Load full approval"
            : input
              ? "Load full message"
              : name === "text" && !tool
                ? "Show more"
                : `Show full ${called(name)}`
        }
      />
      {error && (
        <p role="alert" className={styles.refused}>
          {error}
        </p>
      )}
    </>
  );
}

export function Expand({
  full,
  busy,
  label,
  overlay,
  bytes,
  onClick,
}: {
  full: boolean;
  busy?: boolean;
  label: string;
  overlay: boolean;
  bytes?: number;
  onClick: () => void;
}) {
  return (
    <div
      className={styles.expand}
      data-overlay={(overlay && !full) || undefined}
    >
      <button
        type="button"
        disabled={busy}
        aria-expanded={full}
        onClick={onClick}
      >
        {busy ? "Loading…" : full ? "Show less" : label}
        <Icon glyph={full ? ChevronUp : ChevronDown} size={14} />
      </button>
      {!full && bytes !== undefined && (
        <span>(truncated · {bytes.toLocaleString()} bytes total)</span>
      )}
    </div>
  );
}
