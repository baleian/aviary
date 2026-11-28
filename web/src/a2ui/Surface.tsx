import { A2uiSurface, type ReactCatalogComponent } from "@a2ui/react";
import {
  type ActionPayload,
  MessageProcessor,
  type ProcessableMessage,
} from "@a2ui/web_core";
import {
  type Ref,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";
import { cls } from "../lib/cls.ts";
import { sentence } from "../lib/format.ts";
import { Icon } from "../ui/Icon.tsx";
import { AGENT_CATALOGS, CONSOLE, CONSOLE_CATALOGS } from "./catalogs.ts";
import { StandingContext } from "./standing.ts";

// A message of an agent to the surfaces that it draws, as A2UI defines it:
// { version: "1.0", createSurface: {...} } and the like.
export type A2uiMessage = Record<string, unknown>;

// A component of a surface: its ID, its type and its properties.
export interface Part {
  id: string;
  component: string;
  [property: string]: unknown;
}

// What the console draws as a surface of its own: the components, with one
// of them "root", and the data that they show.
export interface Drawn {
  components: Part[];
  data?: Record<string, unknown>;
}

// What happens to an action, which comes with the data of the surface if a
// person changed it: true if the surface waits for it to have an effect, such
// as a request that stays until its answer is heard.
export type OnAction = (
  action: ActionPayload,
  data?: Record<string, unknown>,
) => Promise<boolean>;

const VERSION = "1.0";

// Feed is the processor of a surface, with what it has been given: a store
// outside React, which the surface reads. It tells when the surface is
// created and when a message fails.
class Feed {
  readonly processor: MessageProcessor<ReactCatalogComponent>;
  error?: string;
  // How many of the messages were processed, and the data that they left,
  // or what was drawn last.
  private seen = 0;
  private left = "";
  private last?: string;
  private version = 0;
  private readonly listeners = new Set<() => void>();

  // An agent's surface is drawn with the catalogs of agents, and the console's
  // with its own.
  constructor(agent: boolean) {
    this.processor = new MessageProcessor<ReactCatalogComponent>(
      agent ? AGENT_CATALOGS : CONSOLE_CATALOGS,
    );
    this.processor.model.onSurfaceCreated.subscribe(() => this.changed());
  }

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  snapshot = () => this.version;

  // take gives the processor what it has not had yet: the messages that
  // came since, one at a time, or what is drawn now, which now writes as
  // JSON. A message that fails leaves the surface as the others made it.
  take(id: string, messages?: A2uiMessage[], drawn?: Drawn, now?: string) {
    if (messages && messages.length > this.seen) {
      for (const message of messages.slice(this.seen)) {
        try {
          this.processor.processMessages([message as ProcessableMessage]);
        } catch (failure) {
          if (this.error === undefined) {
            this.error = failure instanceof Error ? failure.message : "";
            this.changed();
          }
        }
      }
      this.seen = messages.length;
      this.left = JSON.stringify(this.data(id) ?? null);
    }
    if (drawn && now) {
      if (now !== this.last) {
        this.processor.processMessages(
          redraw(id, drawn, this.last) as ProcessableMessage[],
        );
        this.last = now;
      }
    }
  }

  // label returns what the button of the surface says, if it says it in
  // text.
  label(id: string, button: string): string | undefined {
    const surface = this.processor.model.surfacesMap.get(id);
    const child = surface?.componentsModel.get(button)?.properties.child;
    const text =
      typeof child === "string"
        ? surface?.componentsModel.get(child)?.properties.text
        : undefined;
    const said =
      typeof text === "object" && typeof text?.["@path"] === "string"
        ? surface?.dataModel.get(text["@path"])
        : text;
    return typeof said === "string" && said.trim() ? said.trim() : undefined;
  }

  // edited returns the data of the surface if a person has changed it since
  // the messages left it.
  edited(id: string): Record<string, unknown> | undefined {
    const data = this.data(id);
    return JSON.stringify(data ?? null) === this.left ? undefined : data;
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

// What a surface tells of itself: its data, if a person has changed it since
// its messages left it.
export interface SurfaceHandle {
  edited(): Record<string, unknown> | undefined;
}

// Surface shows a surface: one that an agent draws with its messages, or one
// that the console draws. Its actions go to onAction. locked shows its
// inputs as they are, without letting them change.
export function Surface({
  id,
  messages,
  drawn,
  locked = false,
  className,
  onAction,
  ref,
}: {
  id: string;
  messages?: A2uiMessage[];
  drawn?: Drawn;
  locked?: boolean;
  className?: string;
  onAction?: OnAction;
  ref?: Ref<SurfaceHandle>;
}) {
  // What the surface has when it first shows is given at once. What comes
  // later is given before the page is painted again: the components that
  // show it follow what they show, and change then.
  const now = drawn && JSON.stringify(drawn);
  const [feed] = useState(() => {
    const feed = new Feed(!drawn);
    feed.take(id, messages, drawn, now);
    return feed;
  });
  useSyncExternalStore(feed.subscribe, feed.snapshot);
  useLayoutEffect(() => {
    feed.take(id, messages, drawn, now);
  });
  useImperativeHandle(ref, () => ({ edited: () => feed.edited(id) }), [
    feed,
    id,
  ]);

  const [busy, setBusy] = useState<string>();
  useEffect(() => {
    const subscription = feed.processor.model.onAction.subscribe(
      async (action) => {
        setBusy(action.sourceComponentId);
        // What a button says is what the person says with it, unless the
        // agent said otherwise.
        const said = action.userMessage
          ? action
          : {
              ...action,
              userMessage: feed.label(id, action.sourceComponentId),
            };
        const waits = await (onAction?.(said, feed.edited(id)) ??
          Promise.resolve(false));
        if (!waits) setBusy(undefined);
      },
    );
    return () => subscription.unsubscribe();
  }, [feed, id, onAction]);
  // What was on its way has had its effect once the surface changes, or
  // takes actions again.
  const shown = `${messages ? messages.length : now}:${locked}`;
  const [was, setWas] = useState(shown);
  if (was !== shown) {
    setWas(shown);
    setBusy(undefined);
  }

  const surface = feed.processor.model.surfacesMap.get(id);
  if (!surface) {
    return feed.error === undefined ? null : <Broken reason={feed.error} />;
  }
  return (
    <StandingContext.Provider value={{ busy, locked }}>
      <div className={cls("a2", className)} data-surface={id}>
        <A2uiSurface surface={surface} />
        {feed.error !== undefined && <Broken reason={feed.error} />}
      </div>
    </StandingContext.Provider>
  );
}

// redraw returns the messages that change a surface of the console from
// what was drawn before, if anything was, to what is drawn now.
function redraw(id: string, drawn: Drawn, before?: string): A2uiMessage[] {
  const dataModel = drawn.data ?? {};
  if (!before) {
    return [
      {
        version: VERSION,
        createSurface: {
          surfaceId: id,
          catalogId: CONSOLE,
          components: drawn.components,
          dataModel,
        },
      },
    ];
  }
  const was = JSON.parse(before) as Drawn;
  const messages: A2uiMessage[] = [];
  if (JSON.stringify(was.components) !== JSON.stringify(drawn.components)) {
    messages.push({
      version: VERSION,
      updateComponents: { surfaceId: id, components: drawn.components },
    });
  }
  if (JSON.stringify(was.data ?? {}) !== JSON.stringify(dataModel)) {
    messages.push({
      version: VERSION,
      updateDataModel: { surfaceId: id, path: "/", value: dataModel },
    });
  }
  return messages;
}

// Broken says that a surface could not be shown as its agent drew it.
function Broken({ reason }: { reason: string }) {
  return (
    <details className="a2-broken">
      <summary>
        <Icon name="warn" />
        Part of this could not be shown
        <Icon name="chev" className="chev" />
      </summary>
      <pre className="code wrapped">{sentence(reason)}</pre>
    </details>
  );
}
