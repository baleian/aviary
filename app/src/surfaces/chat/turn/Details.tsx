import { useEffect, useRef, useState } from "react";
import type { Excerpt, Item, Turn } from "../../../client/api.ts";
import { useApi } from "../../../shell/queries.ts";
import { save } from "../files/shown.ts";
import styles from "./TurnView.module.css";

const chunk = 64 * 1024;

export function Details({
  session,
  turn,
  after,
  show,
}: {
  session: string;
  turn: Turn;
  after: number;
  show: (next: Turn, offset: number) => void;
}) {
  const api = useApi();
  const active = useRef<AbortController | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>();
  const [reading, setReading] = useState<{
    ref: Excerpt;
    text: string;
    end: number;
  }>();
  useEffect(() => () => active.current?.abort(), []);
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
      setBusy(false);
    }
  }
  const refs = turn.excerpts ?? [];
  const go = (offset: number) =>
    run(async (signal) => {
      const page = await api.items(session, turn, offset, signal);
      setReading(undefined);
      show(
        {
          ...turn,
          ...page,
          next_item: page.next_item,
          sources: page.sources,
          surface_requests: page.surface_requests,
          excerpts: [...refs.filter((r) => !r.item), ...(page.excerpts ?? [])],
        },
        offset,
      );
    });
  const read = (ref: Excerpt, start: number) =>
    run(async (signal) => {
      const end = Math.min(start + chunk, ref.end);
      const data = await api.source(session, ref, start, end, signal);
      const text = new TextDecoder("utf-8", {
        fatal: true,
        ignoreBOM: true,
      }).decode(await data.arrayBuffer(), { stream: end < ref.end });
      setReading({
        ref,
        text,
        end: start + new TextEncoder().encode(text).length,
      });
    });
  // Only a complete request can enable an action. Never merge fields
  // from two snapshots or put a preview into a new user message.
  const open = (ref: Excerpt) =>
    run(async (signal) => {
      const data = await api.source(session, ref, 0, ref.end, signal);
      const text = await data.text();
      const next = { ...turn, excerpts: refs.filter((other) => other !== ref) };
      if (ref.item === 0) next.message = JSON.parse(text);
      else {
        const at = ref.item - after - 1;
        const item = turn.items![at];
        next.items = turn.items!.with(at, {
          ...item,
          ...(ref.field === "tool_call" && { tool_call_json: text }),
          [ref.field]: ref.format === "json" ? JSON.parse(text) : text,
        } as Item);
      }
      setReading(undefined);
      show(next, after);
    });
  const waiting = turn.waiting_item;
  const message = turn.last_message_item;
  const last = after + (turn.items?.length ?? 0);
  return (
    <>
      {(after > 0 || turn.next_item !== undefined) && (
        <div className={styles.state}>
          Items {after + 1}–{last}
          {after > 0 && (
            <button type="button" disabled={busy} onClick={() => go(0)}>
              First items
            </button>
          )}
          {turn.next_item !== undefined && (
            <button
              type="button"
              disabled={busy}
              onClick={() => go(turn.next_item!)}
            >
              Next items
            </button>
          )}
          {message !== undefined && (message <= after || message > last) && (
            <button
              type="button"
              disabled={busy}
              onClick={() => go(message - 1)}
            >
              Show last message
            </button>
          )}
          {waiting !== undefined && (waiting <= after || waiting > last) && (
            <button
              type="button"
              disabled={busy}
              onClick={() => go(waiting - 1)}
            >
              Show pending request
            </button>
          )}
        </div>
      )}
      {refs.map((ref) => {
        const item = turn.items?.[ref.item - after - 1];
        const interactive =
          item?.type === "surface" ||
          item?.type === "approval" ||
          (!ref.item && ref.field === "message");
        const view = reading?.ref === ref ? reading : undefined;
        return (
          <div key={ref.item + ":" + ref.field}>
            <div className={styles.state}>
              <span>
                Preview · {ref.item > 0 ? "Item " + ref.item + " · " : ""}
                {ref.field} · {ref.end.toLocaleString()} bytes
              </span>
              {interactive ? (
                <button type="button" disabled={busy} onClick={() => open(ref)}>
                  Load full {item?.type ?? "message"}
                </button>
              ) : (
                ref.format !== "binary" && (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => read(ref, 0)}
                  >
                    Read
                  </button>
                )
              )}
              <button
                type="button"
                disabled={busy}
                onClick={() =>
                  run(async (signal) =>
                    save(
                      "turn-" + turn.seq + "-" + ref.item + "-" + ref.field,
                      await api.source(session, ref, 0, ref.end, signal),
                    ),
                  )
                }
              >
                Download
              </button>
            </div>
            {view && (
              <>
                <pre className={styles.source}>{view.text}</pre>
                <div className={styles.state}>
                  {view.end < ref.end && (
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => read(ref, view.end)}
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
          </div>
        );
      })}
      {error && (
        <p role="alert" className={styles.refused}>
          {error}
        </p>
      )}
    </>
  );
}
