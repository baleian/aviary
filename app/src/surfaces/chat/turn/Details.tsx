import { ChevronDown, ChevronUp } from "lucide-react";
import { useEffect, useEffectEvent, useRef, useState } from "react";
import type {
  Api,
  Block,
  Excerpt,
  Item,
  Message,
} from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { Icon } from "../../../ui/Icon.tsx";
import { Unread } from "../files/Pictured.tsx";
import styles from "./TurnView.module.css";

const chunk = 64 * 1024;

// Media bytes are stored separately in the same order as the blocks.
// Keep slices of the original blob instead of round-tripping through base64.
async function content(
  api: Api,
  session: string,
  ref: Excerpt,
  bytes: Excerpt | undefined,
  signal: AbortSignal,
) {
  const lines = await api.source(session, ref, 0, ref.end, signal);
  signal.throwIfAborted();
  const data =
    bytes && (await api.source(session, bytes, 0, bytes.end, signal));
  let at = 0;
  const blocks: Block[] = (await lines.text())
    .trimEnd()
    .split("\n")
    .map((line) => {
      const block = JSON.parse(line);
      if (
        (block.type === "image" || block.type === "audio") &&
        typeof block.data === "number"
      ) {
        const size = block.data;
        if (
          !data ||
          !Number.isSafeInteger(size) ||
          size <= 0 ||
          at + size > data.size
        )
          throw new Error("Invalid media size.");
        block.bytes = data.slice(at, at + size, block.mimeType);
        delete block.data;
        at += size;
      }
      return block;
    });
  if (at !== (data?.size ?? 0)) throw new Error("Incomplete media.");
  return blocks;
}

export function Details({
  session,
  source,
  bytes,
  item,
  expanded,
  show,
  automatic = false,
  onFailed,
  prefix,
}: {
  session: string;
  source: Excerpt;
  bytes?: Excerpt;
  item?: Item;
  expanded: boolean;
  show: (body?: Partial<Item> | Message) => void;
  automatic?: boolean;
  onFailed?: () => void;
  prefix?: { text: string; end: number };
}) {
  const api = useApi();
  const active = useRef<AbortController | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [reading, setReading] = useState<{ text: string; end: number }>();
  async function run(read: (signal: AbortSignal) => Promise<void>) {
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError(undefined);
    try {
      await read(controller.signal);
    } catch (e) {
      if (!controller.signal.aborted)
        setError(e instanceof Error ? e.message : String(e));
    } finally {
      if (!controller.signal.aborted) setBusy(false);
    }
  }
  const read = (start: number) =>
    run(async (signal) => {
      const end = Math.min(start + chunk, source.end);
      const data = await api.source(session, source, start, end, signal);
      const text = new TextDecoder("utf-8", {
        fatal: true,
        ignoreBOM: true,
      }).decode(await data.arrayBuffer(), { stream: end < source.end });
      setReading({ text, end: start + new TextEncoder().encode(text).length });
    });
  const field = source.field;
  const load = async (signal: AbortSignal) => {
    if (source.format === "blocks") {
      const blocks = await content(api, session, source, bytes, signal);
      if (!signal.aborted) show({ content: blocks });
      return;
    }
    const start = prefix?.end ?? 0;
    const data = await api.source(session, source, start, source.end, signal);
    const text =
      (prefix?.text ?? "") +
      new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(
        await data.arrayBuffer(),
      );
    if (signal.aborted) return;
    if (!item) show(JSON.parse(text));
    else
      show({
        [field]: source.format === "json" ? JSON.parse(text) : text,
        ...(field === "tool_call" && { tool_call_json: text }),
      });
  };
  const open = () => run(load);
  const start = useEffectEvent((signal: AbortSignal) => {
    void load(signal).catch((e: unknown) => {
      if (signal.aborted) return;
      setError(e instanceof Error ? e.message : String(e));
      onFailed?.();
    });
  });
  useEffect(() => {
    if (automatic && !expanded) {
      active.current = new AbortController();
      start(active.current.signal);
    }
    return () => active.current?.abort();
  }, [automatic, expanded]);
  if (automatic && expanded) return null;
  const input = !item && field === "message";
  const approval = item?.type === "approval";
  const output = item?.type === "tool_call" && field === "output";
  const expandable =
    automatic ||
    output ||
    input ||
    approval ||
    field === "text" ||
    source.format === "blocks";
  const tool = item?.type === "tool_call";
  const sample =
    output && typeof item.output === "string" ? item.output : source.preview;
  const overlay = !!sample || input || (field === "text" && !approval);
  return (
    <>
      {!automatic && !expanded && sample && (
        <pre className={styles.sample}>{sample}</pre>
      )}
      {output && expanded && (
        <pre className={styles.source}>
          {typeof item.output === "string"
            ? item.output
            : JSON.stringify(item.output, null, 2)}
        </pre>
      )}
      {automatic ? (
        <div className={styles.state}>
          {error ? (
            <button type="button" onClick={open} disabled={busy}>
              Retry
            </button>
          ) : (
            <>
              Loading…
              {source.format === "blocks" && <Unread />}
            </>
          )}
        </div>
      ) : expandable ? (
        <Expand
          full={expanded}
          busy={busy}
          overlay={overlay}
          bytes={tool ? source.end : undefined}
          onClick={() => (expanded ? show() : open())}
          label={
            approval
              ? "Load full approval"
              : input
                ? "Load full message"
                : tool
                  ? "Show full " + (field === "content" ? "result" : field)
                  : "Show more"
          }
        />
      ) : (
        source.format !== "binary" && (
          <div className={styles.state}>
            <button type="button" disabled={busy} onClick={() => read(0)}>
              Read {field}
            </button>
          </div>
        )
      )}
      {reading && (
        <>
          <pre className={styles.source}>{reading.text}</pre>
          <div className={styles.state}>
            {reading.end < source.end && (
              <button
                type="button"
                disabled={busy}
                onClick={() => read(reading.end)}
              >
                Continue reading
              </button>
            )}
            <button type="button" onClick={() => setReading(undefined)}>
              Close
            </button>
          </div>
        </>
      )}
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
