import type { LucideIcon } from "lucide-react";
import {
  Fragment,
  type PointerEvent,
  type ReactNode,
  type RefObject,
  useLayoutEffect,
  useEffectEvent,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import {
  Group,
  type LayoutChangedMeta,
  Panel as Pane,
  Separator,
} from "react-resizable-panels";
import { type Settings, useSettings } from "../settings.ts";
import { ArrangementContext } from "./arrangement.ts";
import type { Target } from "./drop.ts";
import {
  gap,
  type Minimum,
  members,
  minimum,
  panes,
  proportions,
  responsive,
  selected,
} from "./responsive.ts";
import { PanelTabs } from "./PanelTabs.tsx";
import { Dropping } from "./Dropping.tsx";
import {
  around,
  arranged,
  beside,
  type Box,
  closed,
  fitted,
  type Layout,
  partAt,
  pathOf,
  placed,
  putBack,
  shown,
  sizeOf,
  whereIs,
  written,
} from "./layout.ts";
import styles from "./Workspace.module.css";

// A panel's preferred size in a split, before anyone sizes it.
export interface Shown extends Minimum {
  icon: LucideIcon;
  title: string;
  panel: ReactNode;
  width?: number;
  flexible?: boolean;
  heightShare?: number;
}

// The shadow of a sheet falls into the gaps around it.
const visible = { overflow: "visible" };

// Where the panels are on the screen, and how large the workspace that they
// are in is.
interface Seen {
  width: number;
  height: number;
  boxes: Record<string, Box>;
}

// The panels of a surface, as the person arranged them: side by side in a
// row, and one under another in a column, any of them panels arranged the
// other way. The main panel is always there, and takes the room that the
// others leave. The gaps between panels resize them, and a panel is dragged
// by its head to the side of another, which it shares the room of, or
// between panels or to an edge of the window, where it pushes the others
// aside. The device keeps the arrangement and the sizes.
export function Workspace({
  main,
  panels,
  automatic,
}: {
  main: string;
  panels: Record<string, Shown>;
  automatic: (width: number, open?: string[]) => Layout;
}) {
  const [settings, change] = useSettings();
  const [{ width, height }, resize] = useState({ width: 0, height: 0 });
  const saved = settings.panels
    ? arranged(settings.panels, Object.keys(panels), main)
    : undefined;
  const layout = !saved
    ? automatic(width)
    : settings.autoPanels
      ? automatic(width, shown(saved))
      : saved;
  const titles = Object.fromEntries(
    Object.entries(panels).map(([name, { title }]) => [name, title]),
  );

  const icons = Object.fromEntries(
    Object.entries(panels).map(([name, panel]) => [name, panel.icon]),
  );
  const smallest = minimum(main, panels);
  const opens = (part: Layout, row: boolean) => {
    if (!row) return 320;
    const wanted = Math.max(
      ...panes(part).map((name) => panels[name]?.width ?? 280),
    );
    return typeof part === "string" && members(part).length > 1
      ? Math.min(wanted, Math.round(width * 0.45))
      : wanted;
  };

  const area = useRef<HTMLDivElement>(null);
  const [recent, visit] = useState([main]);
  const [zoom, setZoom] = useState<string>();
  const names = shown(layout);
  const project = (next: Layout) =>
    responsive(next, main, width, height, smallest);
  const view = project(layout);
  const compact = typeof view === "string" && names.length > 1;
  const maximized =
    zoom && names.includes(zoom) && names.length > 1 ? zoom : undefined;
  const display = maximized ?? view;
  const visibleNames = shown(display).map((pane) => selected(pane, recent));
  const pending = useRef<string>(undefined);
  const fields = useRef(new Map<string, HTMLElement>());
  const remember = (name: string) =>
    visit((previous) => [name, ...previous.filter((other) => other !== name)]);
  const focusPanel = (name: string) => {
    pending.current = name;
    remember(name);
    if (maximized) setZoom(name);
  };
  const maximize = (name: string) => {
    if (names.length === 1 || (compact && !maximized)) return;
    pending.current = name;
    remember(name);
    setZoom(maximized ? undefined : name);
  };
  const cycle = (name: string, step: number) =>
    focusPanel(
      names[(names.indexOf(name) + names.length + step) % names.length]!,
    );
  useLayoutEffect(() => {
    const observer = new ResizeObserver(([entry]) => {
      if (!entry) return;
      const { width, height } = entry.contentRect;
      resize({ width, height });
    });
    observer.observe(area.current!);
    return () => observer.disconnect();
  }, []);
  // Where the panels are, and how large the workspace is. Nothing where the
  // window does not lay them out.
  const measure = (): Seen | undefined => {
    const workspace = area.current;
    const { width = 0, height = 0 } = workspace?.getBoundingClientRect() ?? {};
    if (!workspace || !width || !height || maximized || compact)
      return undefined;
    const boxes: Record<string, Box> = {};
    for (const name of shown(view)) {
      const slot = workspace.querySelector(`[data-pane="${name}"]`);
      if (!slot) continue;
      const { left, top, width, height } = slot.getBoundingClientRect();
      boxes[name] = { left, top, width, height };
    }
    return { width, height, boxes };
  };

  // Each arrangement is laid out as its sizes say, not as the one before it
  // was: the panes of each are new to the panel library.
  const [arrangement, setArrangement] = useState(0);
  // Use the same projection and sizes for a preview and a drop. When
  // stacks change, take dimensions from the old pane of each survivor.
  const plan = (
    next: Layout,
    moved: string,
    shares?: string,
    seen = measure(),
  ): Partial<Settings> => {
    const manual = { panels: written(next), autoPanels: false };
    const projected = project(next);
    if (!seen || typeof projected === "string") return manual;
    const destinations = shown(projected);
    const paneOf = (name: string) =>
      destinations.find((pane) => members(pane).includes(name))!;
    const moving = paneOf(moved);
    const was: Record<string, Box> = {};
    for (const pane of destinations) {
      const source = Object.keys(seen.boxes).find((key) =>
        members(pane).some(
          (name) => name !== moved && members(key).includes(name),
        ),
      );
      if (source) was[pane] = seen.boxes[source]!;
    }
    return {
      ...manual,
      sizes: {
        ...settings.sizes,
        ...fitted(projected, seen.width, seen.height, {
          was,
          moved: {
            name: moving,
            wants: (row) =>
              settings.sizes[sizeOf(moving, row)] ?? opens(moving, row),
            shares: shares && paneOf(shares),
          },
          least: smallest,
          main,
          gap,
        }),
      },
    };
  };
  const apply = (next: Partial<Settings>) => {
    sizes.current = {};
    setArrangement((count) => count + 1);
    change(next);
  };
  const arrange = (next: Layout, moved: string) => {
    remember(moved);
    apply(plan(next, moved));
  };
  const reset = () => {
    setZoom(undefined);
    pending.current = main;
    visit([main]);
    apply({ panels: "", autoPanels: true, closed: {}, sizes: {} });
  };
  const close = (name: string) => {
    if (name === main) return;
    fields.current.delete(name);
    const next = settings.autoPanels
      ? automatic(
          width,
          names.filter((other) => other !== name),
        )
      : closed(layout, name);
    const stack = shown(view).find((pane) => members(pane).includes(name));
    const other = stack ? members(stack).filter((panel) => panel !== name) : [];
    const back =
      recent.find((panel) => other.includes(panel)) ?? other[0] ?? main;
    setZoom(undefined);
    pending.current = back;
    remember(back);
    apply({
      panels: written(next),
      closed: settings.autoPanels
        ? settings.closed
        : { ...settings.closed, [name]: whereIs(layout, name) },
    });
  };
  const open = (name: string) => {
    const standard = automatic(width, [...names, name]);
    const was = settings.closed[name] ?? whereIs(standard, name);
    const next = settings.autoPanels
      ? standard
      : (putBack(layout, name, was) ?? beside(layout, name));
    remember(name);
    if (maximized) setZoom(name);
    // Opening and closing tools should not freeze automatic proportions.
    apply({ panels: written(next) });
  };

  // The panel that is dragged, with where the panels were and where the
  // pointer was as it began.
  const [dragged, setDragged] = useState<
    | { name: string; seen: Seen; x: number; y: number; pointerId: number }
    | undefined
  >();
  // A panel is dragged once the pointer that pressed its head has gone a
  // little way.
  const drag = (name: string, press: PointerEvent<HTMLElement>) => {
    if (press.button !== 0 || compact || maximized || names.length < 2) return;
    const head = press.currentTarget;
    head.setPointerCapture(press.pointerId);
    const moved = ({ clientX: x, clientY: y }: globalThis.PointerEvent) => {
      if (Math.hypot(x - press.clientX, y - press.clientY) < 4) return;
      done();
      const seen = measure();
      if (seen) setDragged({ name, seen, x, y, pointerId: press.pointerId });
    };
    const done = () => {
      head.removeEventListener("pointermove", moved);
      head.removeEventListener("pointerup", done);
      head.removeEventListener("pointercancel", done);
    };
    head.addEventListener("pointermove", moved);
    head.addEventListener("pointerup", done);
    head.addEventListener("pointercancel", done);
  };
  const forecast = ({ at, side, shares }: Target) => {
    if (!dragged) return;
    const { name, seen } = dragged;
    // A drop on a stack goes beside its visible member. Edges of the
    // whole workspace stay edges even when the projection has changed.
    const anchor = partAt(view, at);
    const neighbor = anchor && selected(shown(anchor).at(-1)!, recent);
    if (shares && neighbor === name) return;
    const path =
      at.length && view !== layout && neighbor ? pathOf(layout, neighbor)! : at;
    const next = placed(layout, name, path, side);
    if (written(next) === written(layout)) return;
    const settings = plan(next, name, shares && selected(shares, recent), seen);
    const projected = project(next);
    const pane = shown(projected).find((pane) => members(pane).includes(name))!;
    const box = destination(projected, pane, seen.boxes, settings.sizes ?? {});
    return {
      box,
      stacked: members(pane).length > 1,
      apply: () => {
        remember(name);
        apply(settings);
        setDragged(undefined);
      },
    };
  };

  // The sizes of the panes as they are. They are kept once the person
  // has let go of a gap, not as the window changes them.
  const sizes = useRef<Record<string, number>>({});
  const keep = (
    parts: Layout[],
    row: boolean,
    { isUserInteraction }: LayoutChangedMeta,
  ) => {
    if (!isUserInteraction) return;
    const next = { ...settings.sizes };
    for (const part of parts) {
      const key = sizeOf(part, row);
      const size = sizes.current[key];
      if (size !== undefined) next[key] = size;
    }
    change({ sizes: next });
  };

  // Where what each panel shows is drawn, which goes with the panel to
  // wherever it is in the arrangement, and waits in the park between.
  const [homes] = useState(() => new Map<string, HTMLDivElement>());
  const home = (name: string) => {
    let element = homes.get(name);
    if (!element) {
      element = document.createElement("div");
      homes.set(name, element);
    }
    // These portal hosts survive a development reload of the CSS module.
    if (element.className !== styles.home) element.className = styles.home!;
    return element;
  };
  const park = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const name = pending.current;
    if (!name) return;
    pending.current = undefined;
    const slot = area.current?.querySelector<HTMLElement>(
      `[data-slot="${name}"]`,
    );
    const field = fields.current.get(name);
    if (field && slot?.contains(field) && !field.closest("[hidden], [inert]")) {
      field.focus({ preventScroll: true });
      if (document.activeElement === field) return;
    }
    slot?.focus({ preventScroll: true });
  });
  const shortcut = useEffectEvent((event: KeyboardEvent) => {
    if (
      event.defaultPrevented ||
      dragged ||
      event.isComposing ||
      event.ctrlKey ||
      event.metaKey ||
      !event.altKey ||
      !event.shiftKey
    )
      return;
    const element = event.target;
    if (!(element instanceof Element) || !area.current?.contains(element))
      return;
    const name =
      element.closest<HTMLElement>("[data-slot]")?.dataset.slot ??
      visibleNames.find((panel) => recent[0] === panel) ??
      visibleNames[0]!;
    if (names.length < 2) return;
    if (event.key === "ArrowRight" || event.key === "ArrowLeft")
      cycle(name, event.key === "ArrowRight" ? 1 : -1);
    else if (event.key === "Enter" && (!compact || maximized)) {
      if (!event.repeat) maximize(name);
    } else if (
      (event.code === "KeyW" || event.key.toLowerCase() === "w") &&
      name !== main
    ) {
      if (!event.repeat) close(name);
    } else return;
    event.preventDefault();
    event.stopPropagation();
  });
  useLayoutEffect(() => {
    const root = area.current!;
    // Capture inside this workspace so the terminal cannot receive a
    // handled shortcut and menus and dialogs outside it keep their keys.
    const key = (event: KeyboardEvent) => shortcut(event);
    // Remember the last editing surface rather than a transient menu
    // button. Moving a portal may otherwise return focus to the page.
    const focus = (event: FocusEvent) => {
      const el = event.target;
      if (
        !(el instanceof HTMLElement) ||
        !el.matches("textarea, input, [contenteditable=true], [role=textbox]")
      )
        return;
      const name = el.closest<HTMLElement>("[data-slot]")?.dataset.slot;
      if (name) {
        fields.current.set(name, el);
        remember(name);
      }
    };
    root.addEventListener("keydown", key, true);
    root.addEventListener("focusin", focus);
    return () => {
      root.removeEventListener("keydown", key, true);
      root.removeEventListener("focusin", focus);
    };
  }, []);

  // A part of the arrangement: a panel, or parts in panes side by side or
  // one under another. The main panel takes the remaining space. Only
  // explicit sizes and reference columns stay fixed as the window changes.
  const part = (node: Layout): ReactNode => {
    if (typeof node === "string") {
      const tabs = members(node);
      const active = selected(node, recent);
      return (
        <div className={styles.group} data-pane={node}>
          {tabs.length > 1 && (
            <PanelTabs names={tabs} active={active} onSelect={remember} />
          )}
          <Slot
            name={active}
            home={home(active)}
            park={park}
            moving={dragged?.name === active}
          />
        </div>
      );
    }
    const { row, parts } = node;
    const initial = proportions(node, main, panels);
    const fills = Math.max(
      0,
      parts.findIndex((one) => shown(one).includes(main)),
    );
    return (
      <Group
        key={`${arrangement}:${written(node)}`}
        orientation={row ? "horizontal" : "vertical"}
        onLayoutChanged={(_, meta) => keep(parts, row, meta)}
      >
        {parts.map((one, at) => {
          const size = sizeOf(one, row);
          const preferred = settings.sizes[size] ?? initial[at]!;
          return (
            <Fragment key={shown(one)[0]}>
              {at > 0 && <Separator className={styles.gap} />}
              <Pane
                id={`${arrangement}-${size.replace(/\W+/g, "-")}`}
                className={styles.pane}
                style={visible}
                minSize={smallest(one, row)}
                {...(at !== fills && {
                  defaultSize: preferred,
                  groupResizeBehavior:
                    typeof preferred === "number"
                      ? "preserve-pixel-size"
                      : "preserve-relative-size",
                  onResize: ({ inPixels }: { inPixels: number }) => {
                    sizes.current[size] = Math.round(inPixels);
                  },
                })}
              >
                {part(one)}
              </Pane>
            </Fragment>
          );
        })}
      </Group>
    );
  };

  return (
    <ArrangementContext
      value={{
        layout,
        titles,
        arrange,
        close,
        open,
        drag,
        main,
        icons,
        visible: visibleNames,
        compact,
        narrow: width > 0 && width < 480,
        maximized,
        maximize,
        focusPanel,
        cycle,
        reset,
      }}
    >
      <div
        ref={area}
        className={styles.workspace}
        data-compact={compact || undefined}
        data-maximized={maximized}
      >
        {/* Before the panels, so that it is there when their slots are. */}
        <div ref={park} inert aria-hidden className={styles.park} />
        {part(display)}
      </div>
      {names.map((name) => createPortal(panels[name]!.panel, home(name), name))}
      {dragged && (
        <Dropping
          layout={view}
          name={dragged.name}
          pointerId={dragged.pointerId}
          boxes={dragged.seen.boxes}
          x={dragged.x}
          y={dragged.y}
          title={titles[dragged.name]!}
          forecast={forecast}
          onEnd={() => setDragged(undefined)}
        />
      )}
    </ArrangementContext>
  );
}

// Where a panel is in the arrangement. What the panel shows is drawn in its
// home, which the slot takes from where it was, and leaves in the park as
// it goes.
function Slot({
  name,
  home,
  park,
  moving,
}: {
  name: string;
  home: HTMLElement;
  park: RefObject<HTMLElement | null>;
  moving: boolean;
}) {
  const slot = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const parked = park.current;
    move(home, slot.current!);
    return () => {
      if (parked) move(home, parked);
    };
  }, [home, park]);
  return (
    <div
      ref={slot}
      className={styles.slot}
      data-slot={name}
      tabIndex={-1}
      data-moving={moving || undefined}
    />
  );
}

// Puts the element in another: where the browser can, without taking it
// from the page on the way, so that it keeps its focus, where it is
// scrolled to, and what plays in it.
function move(element: Element, into: Element) {
  if (element.parentNode === into) return;
  if (element.isConnected && into.isConnected && "moveBefore" in into) {
    into.moveBefore(element, null);
  } else {
    into.append(element);
  }
}

// The rectangle in the proposed split, including the sash widths.
function destination(
  layout: Layout,
  pane: string,
  boxes: Record<string, Box>,
  sizes: Record<string, number>,
) {
  const box = around(Object.values(boxes));
  let node = layout;
  while (typeof node !== "string") {
    const { row, parts } = node;
    const dimension = row ? "width" : "height";
    const start = row ? "left" : "top";
    const index = parts.findIndex((child) => shown(child).includes(pane));
    for (const part of parts.slice(0, index))
      box[start] += sizes[sizeOf(part, row)]! + gap;
    node = parts[index]!;
    box[dimension] = sizes[sizeOf(node, row)]!;
  }
  return box;
}
