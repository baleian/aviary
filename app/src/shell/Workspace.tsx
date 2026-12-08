import { Menu } from "@base-ui/react/menu";
import { ArrowDownToLine, ArrowRightToLine, Ellipsis, X } from "lucide-react";
import { Fragment, type ReactNode, useRef, useSyncExternalStore } from "react";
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
import {
  after,
  arranged,
  beside,
  closed,
  type Layout,
  under,
  written,
} from "./layout.ts";
import { useSettings } from "./settings.ts";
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

// The shadow of a sheet falls into the gaps around it.
const visible = { overflow: "visible" };

// The panels of a surface on the desk, as the person arranged them: in
// columns side by side, and in a column one under another. The main panel
// is always there, and takes the room that the others leave. The gaps
// between panels resize them. The device keeps the arrangement and the
// sizes. Until the person arranges the panels they are as usual says, or
// as wide says in a window with room for more.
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
  const arrange = (next: Layout) => change({ panels: written(next) });
  // A panel that is closed opens again where it was: under the panel that
  // it was under, if that one is there, and else in a column of its own.
  const close = (name: string) => {
    const column = layout.find((other) => other.includes(name)) ?? [];
    const above = column[column.indexOf(name) - 1] ?? "";
    change({
      panels: written(closed(layout, name)),
      closed: { ...settings.closed, [name]: above },
    });
  };
  const open = (name: string) => {
    const shows = (other?: string) =>
      other !== undefined && layout.flat().includes(other);
    const was = settings.closed[name];
    // Until the person has put it somewhere, the panel opens where it
    // says. One that had a column of its own gets one again.
    const usually = panels[name]?.under?.[roomy ? "wide" : "usual"];
    const above = shows(was || undefined)
      ? was
      : was !== "" && shows(usually)
        ? usually
        : undefined;
    arrange(
      above
        ? under(layout, name, above)
        : panels[name]?.beside
          ? after(layout, name, main)
          : beside(layout, name),
    );
  };
  // The sizes of the panels as they are. They are kept once the person
  // has let go of a gap, not as the window changes them.
  const sizes = useRef<Record<string, number>>({});
  const keep = (_: unknown, { isUserInteraction }: LayoutChangedMeta) => {
    if (isUserInteraction) {
      change({ sizes: { ...settings.sizes, ...sizes.current } });
    }
  };
  // A panel that keeps a size of its own, by the name of the size.
  const sized = (size: string, opens: number) => ({
    defaultSize: settings.sizes[size] ?? opens,
    groupResizeBehavior: "preserve-pixel-size" as const,
    onResize: ({ inPixels }: { inPixels: number }) => {
      sizes.current[size] = Math.round(inPixels);
    },
  });
  return (
    <ArrangementContext value={{ layout, titles, arrange, close, open }}>
      <Group className={styles.workspace} onLayoutChanged={keep}>
        {layout.map((column, at) => {
          const [first] = column as [string];
          const fills = column.includes(main);
          const width = Math.max(
            ...column.map((name) => panels[name]!.width ?? 0),
          );
          return (
            <Fragment key={first}>
              {at > 0 && <Separator className={styles.gap} />}
              <Pane
                id={`${first}-column`}
                className={styles.pane}
                style={visible}
                minSize={fills ? least.main : least.width}
                {...(!fills && sized(`w:${first}`, width))}
              >
                <Group orientation="vertical" onLayoutChanged={keep}>
                  {column.map((name, below) => (
                    <Fragment key={name}>
                      {below > 0 && <Separator className={styles.gap} />}
                      <Pane
                        id={name}
                        className={styles.pane}
                        style={visible}
                        minSize={least.height}
                        {...(below > 0 && sized(`h:${name}`, tall))}
                      >
                        {panels[name]!.panel}
                      </Pane>
                    </Fragment>
                  ))}
                </Group>
              </Pane>
            </Fragment>
          );
        })}
      </Group>
    </ArrangementContext>
  );
}

// What a panel that is not the main one has in its head: a menu that
// moves it to a column of its own or under another panel, and what
// closes it.
export function PanelTools({ name }: { name: string }) {
  const { layout, titles, arrange, close } = useArrangement();
  const column = layout.find((other) => other.includes(name)) ?? [];
  // Not to where it is already: the last column if it is alone there,
  // and under the panel that it is under.
  const last = column.length === 1 && layout.at(-1) === column;
  const above = column[column.indexOf(name) - 1];
  const others = layout
    .flat()
    .filter((other) => other !== name && other !== above);
  return (
    <>
      <Menu.Root>
        <Menu.Trigger render={<IconButton label="Move" glyph={Ellipsis} />} />
        <Menu.Portal>
          <Menu.Positioner align="end" sideOffset={6}>
            <Menu.Popup className={menu.popup}>
              {!last && (
                <Menu.Item
                  className={menu.item}
                  onClick={() => arrange(beside(layout, name))}
                >
                  <Icon glyph={ArrowRightToLine} />
                  Move to a new column
                </Menu.Item>
              )}
              {others.map((other) => (
                <Menu.Item
                  key={other}
                  className={menu.item}
                  onClick={() => arrange(under(layout, name, other))}
                >
                  <Icon glyph={ArrowDownToLine} />
                  Move under {titles[other]}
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
