import { Menu } from "@base-ui/react/menu";
import {
  ArrowDownToLine,
  ArrowRightToLine,
  Ellipsis,
  GripVertical,
  X,
} from "lucide-react";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import { useArrangement } from "./arrangement.ts";
import { beside, shown, under, written } from "./layout.ts";
import styles from "./PanelTools.module.css";

// What drags a panel to another place, in its head.
export function Grip({ name }: { name: string }) {
  const { drag, focused } = useArrangement();
  if (focused) return null;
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
  const { layout, titles, arrange, close, focused } = useArrangement();
  if (focused)
    return <IconButton label="Close" glyph={X} onClick={() => close(name)} />;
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
