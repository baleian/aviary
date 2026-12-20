import { A2uiSurface, type ReactCatalogComponent } from "@a2ui/react";
import {
  type ActionPayload,
  MessageProcessor,
  type ProcessableMessage,
} from "@a2ui/web_core";
import { TriangleExclamationPoint } from "lucide-react";
import {
  type Ref,
  useEffect,
  useEffectEvent,
  useImperativeHandle,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";
import { Icon } from "../ui/Icon.tsx";
import { CATALOGS } from "./catalog.ts";
import { StandingContext } from "./standing.tsx";
import styles from "./surface.module.css";

// An A2UI message from an agent to its surfaces, such as
// { version: "1.0", createSurface: {...} }.
export type A2uiMessage = Record<string, unknown>;

// What a person did with a button of a surface: the action, and the
// surface's data if they changed it. It resolves to true if the surface waits
// for the action to take effect, such as an answer that the agent has yet to
// take.
export type OnAction = (
  action: ActionPayload,
  data?: Record<string, unknown>,
) => Promise<boolean>;

// Feed holds a surface's message processor and what it has been given: a
// store outside React, which the surface reads. It tells when the surface is
// created and when a message fails.
class Feed {
  readonly processor = new MessageProcessor<ReactCatalogComponent>(CATALOGS);
  error?: string;
  // How many messages were processed, and the data that they left.
  private seen = 0;
  private left = "";
  private readonly submitted = new WeakSet<object>();
  private version = 0;
  private readonly listeners = new Set<() => void>();

  constructor() {
    this.processor.model.onSurfaceCreated.subscribe(() => this.changed());
  }

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  snapshot = () => this.version;

  // take passes the processor the messages that it has not processed, one at
  // a time. A message that fails leaves the surface as the others made it.
  take(id: string, messages: A2uiMessage[], edits: Record<string, unknown>[]) {
    const count = messages.length + edits.length;
    if (count <= this.seen) return;
    const updates = messages.slice(this.seen);
    // A confirmation can arrive after this surface was reopened and
    // edited again. Advance the baseline without replacing those edits.
    const value = edits.at(-1);
    if (
      value &&
      (this.submitted.has(value) ||
        (this.seen > 0 &&
          updates.length === 0 &&
          JSON.stringify(this.data(id) ?? null) !== this.left))
    ) {
      this.seen = count;
      this.left = JSON.stringify(value);
      return;
    }
    if (value)
      updates.push({
        version: "1.0",
        updateDataModel: { surfaceId: id, path: "/", value },
      });
    for (const message of updates) {
      try {
        this.processor.processMessages([message as ProcessableMessage]);
      } catch (failure) {
        if (this.error === undefined) {
          this.error = failure instanceof Error ? failure.message : "";
          this.changed();
        }
      }
    }
    this.seen = count;
    this.left = JSON.stringify(this.data(id) ?? null);
  }

  // label returns the text of a button of the surface, if it has text.
  label(id: string, button: string): string | undefined {
    const surface = this.processor.model.surfacesMap.get(id);
    const child = surface?.componentsModel.get(button)?.properties.child;
    const text =
      typeof child === "string"
        ? surface?.componentsModel.get(child)?.properties.text
        : undefined;
    // A bound text is read where its binding points.
    const bound =
      typeof text === "object" && text !== null
        ? ((text as Record<string, unknown>)["@path"] ??
          (text as Record<string, unknown>).path)
        : undefined;
    const said =
      typeof bound === "string" ? surface?.dataModel.get(bound) : text;
    return typeof said === "string" && said.trim() ? said.trim() : undefined;
  }

  // edited returns the surface's data if a person has changed it since the
  // messages set it.
  edited(id: string): Record<string, unknown> | undefined {
    const data = this.data(id);
    if (!data || typeof data !== "object") return;
    const current = JSON.stringify(data);
    if (current === this.left) return;
    // The renderer mutates its model in place.
    const snapshot = JSON.parse(current) as Record<string, unknown>;
    this.submitted.add(snapshot);
    return snapshot;
  }

  private data(id: string) {
    return this.processor.model.surfacesMap.get(id)?.dataModel.get("/") as
      Record<string, unknown> | undefined;
  }

  private changed() {
    this.version++;
    for (const listener of this.listeners) listener();
  }
}

// SurfaceHandle tells a surface's data, if a person has changed it since its
// messages set it.
export interface SurfaceHandle {
  edited(): Record<string, unknown> | undefined;
}

// Surface draws what an agent drew on a surface with its messages. Its
// buttons' actions go to onAction, each with the text of its button as what
// the person says. locked keeps its inputs and buttons as they are.
export function Surface({
  id,
  request,
  messages,
  edits = [],
  locked = false,
  onAction,
  ref,
}: {
  id: string;
  request?: string;
  messages: A2uiMessage[];
  // Complete models from accepted button presses after the turn ended.
  edits?: Record<string, unknown>[];
  locked?: boolean;
  onAction?: OnAction;
  ref?: Ref<SurfaceHandle>;
}) {
  // What the surface has when it is first drawn is processed at once, and
  // what comes later before the next paint.
  const [feed] = useState(() => {
    const feed = new Feed();
    feed.take(id, messages, edits);
    return feed;
  });
  useSyncExternalStore(feed.subscribe, feed.snapshot);
  useLayoutEffect(() => {
    feed.take(id, messages, edits);
  });
  useImperativeHandle(ref, () => ({ edited: () => feed.edited(id) }), [
    feed,
    id,
  ]);

  const [button, setButton] = useState<{ busy?: string; refused?: string }>({});
  // A button's action goes to whoever the surface tells now. The surface
  // listens once: A2UI tells a listener that is added while it tells an
  // action that action as well.
  const acted = useEffectEvent(async (action: ActionPayload) => {
    const sending = { busy: action.sourceComponentId };
    setButton(sending);
    const said = action.userMessage
      ? action
      : { ...action, userMessage: feed.label(id, action.sourceComponentId) };
    let refused: string | undefined;
    try {
      if (await onAction?.(said, feed.edited(id))) return;
    } catch (error) {
      refused = error instanceof Error ? error.message : String(error);
    }
    // A newer request may already have its own pending action.
    setButton((current) => (current === sending ? { refused } : current));
  });
  useEffect(() => {
    const subscription = feed.processor.model.onAction.subscribe((action) =>
      acted(action),
    );
    return () => subscription.unsubscribe();
  }, [feed]);
  // The same drawing can ask again without any new A2UI messages.
  const shown = `${messages.length + edits.length}:${locked}:${request ?? ""}`;
  const [was, setWas] = useState(shown);
  if (was !== shown) {
    setWas(shown);
    setButton({});
  }

  const { busy, refused } = button;
  const surface = feed.processor.model.surfacesMap.get(id);
  if (!surface) {
    return feed.error === undefined ? null : <Broken reason={feed.error} />;
  }
  return (
    <StandingContext.Provider value={{ busy, locked }}>
      <div className={styles.surface} data-surface={id}>
        <A2uiSurface surface={surface} />
        {refused && (
          <span className={styles.wrong} role="alert">
            {refused}
          </span>
        )}
        {feed.error !== undefined && <Broken reason={feed.error} />}
      </div>
    </StandingContext.Provider>
  );
}

// Broken tells that part of a surface could not be drawn as its agent drew
// it.
function Broken({ reason }: { reason: string }) {
  return (
    <details className={styles.broken}>
      <summary>
        <Icon glyph={TriangleExclamationPoint} size={14} />
        Part of this could not be shown
      </summary>
      <pre>{reason}</pre>
    </details>
  );
}
