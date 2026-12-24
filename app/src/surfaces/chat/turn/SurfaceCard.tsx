import type { ActionPayload } from "@a2ui/web_core";
import { ArrowUp, ChevronRight } from "lucide-react";
import { lazy, type ReactNode, Suspense, useRef, useState } from "react";
import type { SurfaceItem, SurfaceRequest } from "../../../client/api.ts";
import type { SurfaceHandle } from "../../../a2ui/Surface.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import { Icon } from "../../../ui/Icon.tsx";
import styles from "./SurfaceCard.module.css";

// The renderer of A2UI, which the app reads with the first surface.
const Surface = lazy(() =>
  import("../../../a2ui/Surface.tsx").then(({ Surface }) => ({
    default: Surface,
  })),
);

// What a person did on a surface: a button that they pressed, with the
// surface's data if they changed it. It resolves to true if the surface
// waits for it to take effect.
export type OnAct = (
  surface: string,
  action: ActionPayload,
  data?: Record<string, unknown>,
) => Promise<boolean>;

// What a person wrote on a surface on which the agent waits, with the
// surface's data if they changed it.
export type OnReply = (
  surface: SurfaceRequest,
  text: string,
  data?: Record<string, unknown>,
) => Promise<void>;

// A native modal can keep the rest of the page inert after its card hides.
function closeDialogs(card: HTMLElement | null) {
  card
    ?.querySelectorAll<HTMLDialogElement>("dialog[open]")
    .forEach((dialog) => dialog.close());
}

// A surface that the agent drew, on a card in what the agent said. While
// the agent waits for an answer on it, it says so, and a person who may
// answer presses one of its buttons or writes in the box at its foot. What
// the agent then does with an answer stays with the surface: while the turn
// goes on, that the agent works; once it has ended, the answers and what
// came of them, folded. A surface that the agent never waited on keeps its
// buttons after its turn, each of which sends the next message; one that it
// waited on keeps what was sent. A surface that the agent closed stays as it
// was, and takes nothing.
export function SurfaceCard({
  item,
  pending = false,
  target,
  over,
  agent,
  left = [],
  trail,
  onAct,
  onReply,
}: {
  item: SurfaceItem;
  pending?: boolean;
  target?: SurfaceRequest;
  // Whether the surface's turn has ended.
  over: boolean;
  // The agent's name.
  agent: string;
  // The data that people left on the surface with buttons that they pressed
  // after its turn.
  left?: Record<string, unknown>[];
  // What came after the answers on the surface, and how many answers there
  // were.
  trail?: { answers: number; shown: ReactNode };
  onAct?: OnAct;
  onReply?: OnReply;
}) {
  const view = useRef<SurfaceHandle>(null);
  // History may show a preview before the stream supplies the full input.
  // Keep an existing editor alive, but defer its first draw until ready.
  const [seen, setSeen] = useState(!pending);
  if (!seen) {
    if (pending) return null;
    setSeen(true);
  }
  const waiting = !over && !!target;
  const closed = "deleteSurface" in (item.messages.at(-1) ?? {});
  const locked =
    pending || closed || !onAct || (over ? !!item.asked : !waiting);
  const working = !over && !waiting && !!trail;
  return (
    <section
      ref={pending ? closeDialogs : undefined}
      className={styles.card}
      style={pending ? { display: "none" } : undefined}
      inert={pending}
      data-waiting={waiting || undefined}
      data-asks={(waiting && onReply && true) || undefined}
      aria-label={waiting ? "Waits for your answer" : undefined}
    >
      <Suspense fallback={<div className={styles.reading} />}>
        <Surface
          ref={view}
          id={item.id}
          request={target?.request}
          messages={closed ? item.messages.slice(0, -1) : item.messages}
          edits={left}
          locked={locked}
          onAction={(action, data) =>
            onAct?.(item.id, action, data) ?? Promise.resolve(false)
          }
        />
      </Suspense>
      {waiting && onReply && (
        <Reply
          key={target.request}
          agent={agent}
          onReply={(text) => onReply(target, text, view.current?.edited())}
        />
      )}
      {waiting && !onReply && (
        <p className={styles.state}>
          <Dot state="waiting" silent />
          Waits for an answer
        </p>
      )}
      {working && (
        <p className={styles.state}>
          <Dot state="running" silent />
          Working
        </p>
      )}
      {!over && trail?.shown}
      {over && trail && trail.answers > 0 && (
        <details className={styles.trail}>
          <summary>
            <Icon glyph={ChevronRight} size={14} />
            {trail.answers === 1 ? "1 answer" : `${trail.answers} answers`}
          </summary>
          <div className={styles.trailBody}>{trail.shown}</div>
        </details>
      )}
    </section>
  );
}

// The box at the foot of a surface that waits, in which a person writes
// their answer to the agent.
function Reply({
  agent,
  onReply,
}: {
  agent: string;
  onReply: (text: string) => Promise<void>;
}) {
  const [text, setText] = useState("");
  const [sending, setSending] = useState(false);
  const [refused, setRefused] = useState<string>();
  const send = async () => {
    const said = text.trim();
    if (!said || sending) return;
    setSending(true);
    setRefused(undefined);
    try {
      await onReply(said);
      setText("");
    } catch (error) {
      setRefused(error instanceof Error ? error.message : String(error));
    } finally {
      setSending(false);
    }
  };
  return (
    <form
      className={styles.reply}
      onSubmit={(event) => {
        event.preventDefault();
        void send();
      }}
    >
      <Dot state="waiting" silent />
      <input
        value={text}
        placeholder={`Reply to ${agent}`}
        aria-label={`Reply to ${agent}`}
        disabled={sending}
        onChange={(event) => setText(event.target.value)}
      />
      <button
        type="submit"
        aria-label="Send the reply"
        disabled={!text.trim() || sending}
      >
        <Icon glyph={ArrowUp} size={14} />
      </button>
      {refused && (
        <span className={styles.refused} role="alert">
          {refused}
        </span>
      )}
    </form>
  );
}
