import { Popover } from "@base-ui/react/popover";
import { ListOrdered, Search } from "lucide-react";
import { useRef, useState } from "react";
import type { Turn } from "../../client/api.ts";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import { useSeen } from "../../ui/seen.ts";
import { dayAndTime, lasted } from "../../ui/when.ts";
import menu from "../../ui/menu.module.css";
import styles from "./TurnIndex.module.css";

const states = {
  queued: "Queued",
  running: "Running",
  waiting: "Needs input",
  completed: "Completed",
  failed: "Failed",
  expired: "Expired",
  cancelled: "Stopped",
};

function request(turn: Turn) {
  return (
    turn.message.parts
      .map((part) => part.text || part.filename)
      .filter(Boolean)
      .join(" ")
      .trim() || "Attachment"
  );
}

// Use the thread's own pages, which are read on as the list is scrolled to
// its end. Searching never fetches an unbounded history and a request can
// be selected as soon as its page is available.
export function TurnIndex({
  turns,
  more,
  loading,
  failed,
  earlier,
  jump,
}: {
  turns: readonly Turn[];
  more: boolean;
  loading: boolean;
  failed: boolean;
  earlier: () => void;
  jump: (id: string) => void;
}) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const field = useRef<HTMLInputElement>(null);
  const selected = useRef(false);
  const list = useRef<HTMLDivElement>(null);
  const end = useSeen(() => {
    if (!loading) earlier();
  });
  if (turns.length === 0) return null;
  const needle = query.trim().toLowerCase();
  const byNumber = /^#\d+$/.test(needle);
  const previews =
    open &&
    turns.some((turn) =>
      turn.excerpts?.some((ref) => ref.item === 0 && ref.field === "message"),
    );
  const results = open
    ? turns.toReversed().flatMap((turn) => {
        const text = request(turn);
        const at = text.toLowerCase().indexOf(needle);
        if (byNumber ? "#" + turn.seq !== needle : at < 0) return [];
        // Keep the match in view even for a multi-paragraph request.
        const excerpt = at > 20 ? "…" + text.slice(at - 12) : text;
        const steps =
          turn.items?.filter((item) => item.type === "tool_call").length ?? 0;
        return [{ turn, text: excerpt, steps }];
      })
    : [];
  const choose = (id: string) => {
    selected.current = true;
    setOpen(false);
    jump(id);
  };

  return (
    <Popover.Root
      open={open}
      onOpenChange={(next) => {
        if (next) {
          selected.current = false;
          setQuery("");
        }
        setOpen(next);
      }}
    >
      <Popover.Trigger
        render={<IconButton label="Jump to turn" glyph={ListOrdered} />}
      />
      <Popover.Portal>
        <Popover.Positioner align="end" sideOffset={8} collisionPadding={10}>
          <Popover.Popup
            className={`${menu.popup} ${styles.popup}`}
            aria-label="Jump to turn"
            initialFocus={field}
            finalFocus={() => !selected.current}
          >
            <label className={styles.search}>
              <Icon glyph={Search} size={16} />
              <input
                ref={field}
                type="search"
                placeholder="Find a request or enter #12"
                aria-label="Find a request or turn number"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={(e) => {
                  if (e.nativeEvent.isComposing || !results[0]) return;
                  if (e.key === "Enter") choose(results[0].turn.id);
                  if (e.key === "ArrowDown") {
                    e.preventDefault();
                    list.current?.querySelector("button")?.focus();
                  }
                }}
              />
            </label>
            {previews && (
              <p className={styles.scope}>
                Search covers loaded requests and previews only.
              </p>
            )}
            <div
              ref={list}
              className={styles.list}
              key={needle}
              onKeyDown={(event) => {
                if (event.key !== "ArrowDown" && event.key !== "ArrowUp")
                  return;
                event.preventDefault();
                const row = event.target as HTMLButtonElement;
                const next =
                  event.key === "ArrowDown"
                    ? row.nextElementSibling
                    : (row.previousElementSibling ?? field.current);
                if (next instanceof HTMLElement) next.focus();
              }}
            >
              {results.map(({ turn, text, steps }) => {
                const state =
                  turn.waiting && turn.state === "running"
                    ? "waiting"
                    : turn.state;
                return (
                  <button
                    key={turn.id}
                    type="button"
                    className={styles.row}
                    onClick={() => choose(turn.id)}
                  >
                    <span className={styles.seq}>
                      {turn.seq ? "#" + turn.seq : "…"}
                    </span>
                    <span className={styles.prompt}>{text}</span>
                    <span className={styles.meta}>
                      <span data-state={state}>{states[state]}</span>
                      {steps > 0 && (
                        <span>
                          {steps === 1 ? "1 step" : steps + " steps"}
                          {turn.next_item ? " shown" : ""}
                        </span>
                      )}
                      {turn.started_at && turn.ended_at && (
                        <span>{lasted(turn.started_at, turn.ended_at)}</span>
                      )}
                      {turn.created_at && (
                        <time dateTime={turn.created_at}>
                          {dayAndTime(turn.created_at)}
                        </time>
                      )}
                    </span>
                  </button>
                );
              })}
              {!results.length && (
                <p className={styles.empty}>
                  {previews && !byNumber
                    ? "No matches in loaded requests and previews"
                    : more
                      ? "No matches in loaded turns"
                      : "No matching requests"}
                </p>
              )}
              {more && (
                <button
                  // Seen anew after each page, in case it is still in view.
                  key={turns.length}
                  ref={needle || failed ? undefined : end}
                  type="button"
                  className={styles.load}
                  disabled={loading}
                  onClick={() => {
                    field.current?.focus();
                    earlier();
                  }}
                >
                  {loading
                    ? "Loading earlier turns…"
                    : failed
                      ? "Couldn’t load earlier turns · Retry"
                      : "Load earlier turns"}
                </button>
              )}
            </div>
          </Popover.Popup>
        </Popover.Positioner>
      </Popover.Portal>
    </Popover.Root>
  );
}
