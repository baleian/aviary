import { Menu } from "@base-ui/react/menu";
import {
  ArrowDownToLine,
  ArrowRightToLine,
  Ellipsis,
  GripVertical,
  X,
} from "lucide-react";
import {
  Fragment,
  type PointerEvent,
  type ReactNode,
  type RefObject,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { createPortal } from "react-dom";
import {
  Group,
  type LayoutChangedMeta,
  Panel as Pane,
  Separator,
} from "react-resizable-panels";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import menu from "../ui/menu.module.css";
import { ArrangementContext, useArrangement } from "./arrangement.ts";
import { type Target, targetAt } from "./drop.ts";
import {
  after,
  arranged,
  beside,
  type Box,
  closed,
  fitted,
  type Layout,
  pathOf,
  placed,
  putBack,
  shown,
  sizeOf,
  under,
  whereIs,
  written,
} from "./layout.ts";
import { type Settings, useSettings } from "./settings.ts";
import styles from "./Workspace.module.css";

// A panel that a surface can show: the title that names it to the person,
// and what it is. One that is not the main panel is as wide as width, in
// pixels, when it opens in a column of its own: next after the main panel
// if it is beside it, and else after every other. One that names a panel
// to open under opens there instead while that panel shows: usual names
// the panel in most windows, and wide the one in a window with room for
// more.
export interface Shown {
  title: string;
  panel: ReactNode;
  width?: number;
  beside?: boolean;
  under?: { usual?: string; wide?: string };
}

// A window with room for a panel more than usual.
const room = matchMedia("(min-width: 2200px)");

function watchRoom(changed: () => void) {
  room.addEventListener("change", changed);
  return () => room.removeEventListener("change", changed);
}

// How small a panel gets, in pixels: the main one stays wide enough to
// read, and the others give way to it.
const least = { main: 520, width: 280, height: 120 };

// How tall a panel is under another when it gets there, in pixels.
const tall = 320;

// How far apart panels are, in pixels.
const gap = 8;

// The shadow of a sheet falls into the gaps around it.
const visible = { overflow: "visible" };

// Where the panels are on the screen, and how large the workspace that they
// are in is.
interface Seen {
  width: number;
  height: number;
  boxes: Record<string, Box>;
}

// The panels of a surface on the desk, as the person arranged them: side by
// side in a row, and one under another in a column, any of them panels
// arranged the other way. The main panel is always there, and takes the
// room that the others leave. The gaps between panels resize them, and a
// panel is dragged by its grip to the side of another, which it shares the
// room of, or between panels or to an edge of the desk, where it pushes
// the others aside. The device keeps the arrangement and the sizes. Until
// the person arranges the panels they are as usual says, or as wide says
// in a window with room for more.
export function Workspace({
  main,
  panels,
  usual,
  wide,
}: {
  main: string;
  panels: Record<string, Shown>;
  usual: string;
  wide: string;
}) {
  const [settings, change] = useSettings();
  const roomy = useSyncExternalStore(watchRoom, () => room.matches);
  const layout = arranged(
    settings.panels || (roomy ? wide : usual),
    Object.keys(panels),
    main,
  );
  const titles = Object.fromEntries(
    Object.entries(panels).map(([name, { title }]) => [name, title]),
  );

  // How small a part gets across a row or down a column, by the panels in
  // it.
  const smallest = (part: Layout, row: boolean): number =>
    typeof part === "string"
      ? row
        ? part === main
          ? least.main
          : least.width
        : least.height
      : part.row === row
        ? part.parts.reduce((sum, one) => sum + smallest(one, row), 0) +
          gap * (part.parts.length - 1)
        : Math.max(...part.parts.map((one) => smallest(one, row)));
  // How large a part opens, across a row or down a column, until it has a
  // size of its own.
  const opens = (part: Layout, row: boolean) =>
    row
      ? Math.max(
          ...shown(part).map((name) => panels[name]?.width ?? least.width),
        )
      : tall;

  const area = useRef<HTMLDivElement>(null);
  // Where the panels are, and how large the workspace is. Nothing where the
  // window does not lay them out.
  const measure = (): Seen | undefined => {
    const workspace = area.current;
    const { width = 0, height = 0 } = workspace?.getBoundingClientRect() ?? {};
    if (!workspace || width === 0 || height === 0) return undefined;
    const boxes: Record<string, Box> = {};
    for (const name of shown(layout)) {
      const slot = workspace.querySelector(`[data-slot="${name}"]`);
      if (!slot) continue;
      const { left, top, width, height } = slot.getBoundingClientRect();
      boxes[name] = { left, top, width, height };
    }
    return { width, height, boxes };
  };

  // Each arrangement is laid out as its sizes say, not as the one before it
  // was: the panes of each are new to the panel library.
  const [arrangement, setArrangement] = useState(0);
  // The settings that arrange the panels so, as the panel moved there or
  // opened, with the sizes that the parts take then.
  const arranging = (
    next: Layout,
    moved?: string,
    shares?: string,
    seen = measure(),
  ): Partial<Settings> => {
    setArrangement((count) => count + 1);
    if (!seen) return { panels: written(next) };
    return {
      panels: written(next),
      sizes: {
        ...settings.sizes,
        ...fitted(next, seen.width, seen.height, {
          was: seen.boxes,
          moved: moved
            ? {
                name: moved,
                wants: (row) =>
                  settings.sizes[sizeOf(moved, row)] ?? opens(moved, row),
                shares,
              }
            : undefined,
          least: smallest,
          main,
          gap,
        }),
      },
    };
  };
  const arrange = (next: Layout, moved?: string) =>
    change(arranging(next, moved));
  // A panel that is closed opens again where it was, beside what it was
  // beside if that is there.
  const close = (name: string) =>
    change({
      ...arranging(closed(layout, name)),
      closed: { ...settings.closed, [name]: whereIs(layout, name) },
    });
  const open = (name: string) => {
    const was = settings.closed[name];
    // Until the person has put it somewhere, the panel opens where it
    // says. One that had a column of its own gets one again.
    const usually = panels[name]?.under?.[roomy ? "wide" : "usual"];
    arrange(
      (was ? putBack(layout, name, was) : undefined) ??
        (was !== "" && usually && pathOf(layout, usually)
          ? under(layout, name, usually)
          : panels[name]?.beside
            ? after(layout, name, main)
            : beside(layout, name)),
      name,
    );
  };

  // The panel that is dragged, with where the panels were and where the
  // pointer was as it began.
  const [dragged, setDragged] = useState<
    { name: string; seen: Seen; x: number; y: number } | undefined
  >();
  // A panel is dragged once the pointer that pressed its grip has gone a
  // little way.
  const drag = (name: string, press: PointerEvent<HTMLElement>) => {
    if (press.button !== 0) return;
    press.preventDefault();
    const grip = press.currentTarget;
    grip.setPointerCapture(press.pointerId);
    const moved = ({ clientX: x, clientY: y }: globalThis.PointerEvent) => {
      if (Math.hypot(x - press.clientX, y - press.clientY) < 4) return;
      done();
      const seen = measure();
      if (seen) setDragged({ name, seen, x, y });
    };
    const done = () => {
      grip.removeEventListener("pointermove", moved);
      grip.removeEventListener("pointerup", done);
      grip.removeEventListener("pointercancel", done);
    };
    grip.addEventListener("pointermove", moved);
    grip.addEventListener("pointerup", done);
    grip.addEventListener("pointercancel", done);
  };
  const drop = ({ at, side, shares }: Target) => {
    if (!dragged) return;
    const { name, seen } = dragged;
    change(arranging(placed(layout, name, at, side), name, shares, seen));
    setDragged(undefined);
  };

  // The sizes of the panes as they are. They are kept once the person
  // has let go of a gap, not as the window changes them.
  const sizes = useRef<Record<string, number>>({});
  const keep = (_: unknown, { isUserInteraction }: LayoutChangedMeta) => {
    if (isUserInteraction) {
      change({ sizes: { ...settings.sizes, ...sizes.current } });
    }
  };

  // Where what each panel shows is drawn, which goes with the panel to
  // wherever it is in the arrangement, and waits in the park between.
  const [homes] = useState(() => new Map<string, HTMLDivElement>());
  const home = (name: string) => {
    let element = homes.get(name);
    if (!element) {
      element = document.createElement("div");
      element.className = styles.home!;
      homes.set(name, element);
    }
    return element;
  };
  const park = useRef<HTMLDivElement>(null);

  // A part of the arrangement: a panel, or parts in panes side by side or
  // one under another. In each split the part with the main panel, or else
  // the first, takes the room that the others leave, which keep their
  // sizes in pixels as the window changes.
  const part = (node: Layout): ReactNode => {
    if (typeof node === "string") {
      return (
        <Slot
          name={node}
          home={home(node)}
          park={park}
          moving={dragged?.name === node}
        />
      );
    }
    const { row, parts } = node;
    const fills = Math.max(
      0,
      parts.findIndex((one) => shown(one).includes(main)),
    );
    return (
      <Group
        key={row ? "row" : "column"}
        orientation={row ? "horizontal" : "vertical"}
        onLayoutChanged={keep}
      >
        {parts.map((one, at) => {
          const size = sizeOf(one, row);
          return (
            <Fragment key={shown(one)[0]}>
              {at > 0 && <Separator className={styles.gap} />}
              <Pane
                id={`${arrangement}-${size.replace(/\W+/g, "-")}`}
                className={styles.pane}
                style={visible}
                minSize={smallest(one, row)}
                {...(at !== fills && {
                  defaultSize: settings.sizes[size] ?? opens(one, row),
                  groupResizeBehavior: "preserve-pixel-size",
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
    <ArrangementContext value={{ layout, titles, arrange, close, open, drag }}>
      <div ref={area} className={styles.workspace}>
        {/* Before the panels, so that it is there when their slots are. */}
        <div ref={park} className={styles.park} />
        {part(layout)}
      </div>
      {shown(layout).map((name) =>
        createPortal(panels[name]!.panel, home(name), name),
      )}
      {dragged && (
        <Dropping
          layout={layout}
          {...dragged}
          title={titles[dragged.name]!}
          onDrop={drop}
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

// What shows while a panel is dragged: where it would go, and its title at
// the pointer. It goes there as the pointer lets go, and stays where it was
// if it would go nowhere, or Escape is pressed.
function Dropping({
  layout,
  name,
  seen,
  x,
  y,
  title,
  onDrop,
  onEnd,
}: {
  layout: Layout;
  name: string;
  seen: Seen;
  x: number;
  y: number;
  title: string;
  onDrop: (target: Target) => void;
  onEnd: () => void;
}) {
  const [at, setAt] = useState({ x, y });
  const found = targetAt(layout, seen.boxes, name, at.x, at.y);
  useLayoutEffect(() => {
    const moved = (event: globalThis.PointerEvent) =>
      setAt({ x: event.clientX, y: event.clientY });
    const up = (event: globalThis.PointerEvent) => {
      const found = targetAt(
        layout,
        seen.boxes,
        name,
        event.clientX,
        event.clientY,
      );
      if (found) onDrop(found.target);
      else onEnd();
    };
    const pressed = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onEnd();
    };
    addEventListener("pointermove", moved);
    addEventListener("pointerup", up);
    addEventListener("pointercancel", onEnd);
    addEventListener("blur", onEnd);
    addEventListener("keydown", pressed, true);
    return () => {
      removeEventListener("pointermove", moved);
      removeEventListener("pointerup", up);
      removeEventListener("pointercancel", onEnd);
      removeEventListener("blur", onEnd);
      removeEventListener("keydown", pressed, true);
    };
  }, [layout, name, seen, onDrop, onEnd]);
  return createPortal(
    <div className={styles.dropping} aria-hidden>
      {found && (
        <div
          // Each place shows anew.
          key={`${found.target.at.join(".")} ${found.target.side}`}
          className={styles.place}
          data-line={found.line || undefined}
          style={{
            left: found.box.left,
            top: found.box.top,
            width: found.box.width,
            height: found.box.height,
          }}
        />
      )}
      <div
        className={styles.dragged}
        // Beside the pointer, and in the window at its edges.
        style={{
          translate: `min(${at.x + 12}px, 100vw - 100% - 8px) min(${at.y + 12}px, 100vh - 100% - 8px)`,
        }}
      >
        <Icon glyph={GripVertical} />
        {title}
      </div>
    </div>,
    document.body,
  );
}

// What drags a panel to another place, in its head.
export function Grip({ name }: { name: string }) {
  const { drag } = useArrangement();
  return (
    <span
      className={styles.grip}
      aria-hidden
      onPointerDown={(event) => drag(name, event)}
    >
      <Icon glyph={GripVertical} />
    </span>
  );
}

// What a panel that is not the main one has in its head: its grip, a menu
// that moves it to a column of its own or under another panel, and what
// closes it.
export function PanelTools({ name }: { name: string }) {
  const { layout, titles, arrange, close } = useArrangement();
  // Not to where it is already.
  const places = [
    {
      label: "Move to a new column",
      glyph: ArrowRightToLine,
      next: beside(layout, name),
    },
    ...shown(layout)
      .filter((other) => other !== name)
      .map((other) => ({
        label: `Move under ${titles[other]}`,
        glyph: ArrowDownToLine,
        next: under(layout, name, other),
      })),
  ].filter(({ next }) => written(next) !== written(layout));
  return (
    <>
      <Grip name={name} />
      <Menu.Root>
        <Menu.Trigger render={<IconButton label="Move" glyph={Ellipsis} />} />
        <Menu.Portal>
          <Menu.Positioner align="end" sideOffset={6}>
            <Menu.Popup className={menu.popup}>
              {places.map(({ label, glyph, next }) => (
                <Menu.Item
                  key={label}
                  className={menu.item}
                  onClick={() => arrange(next, name)}
                >
                  <Icon glyph={glyph} />
                  {label}
                </Menu.Item>
              ))}
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
      <IconButton label="Close" glyph={X} onClick={() => close(name)} />
    </>
  );
}
