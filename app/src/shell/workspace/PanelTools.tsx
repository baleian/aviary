import { Menu } from "@base-ui/react/menu";
import {
  ArrowDownToLine,
  ArrowLeft,
  ArrowRight,
  ArrowRightToLine,
  Ellipsis,
  Maximize2,
  Minimize2,
  RotateCcw,
  X,
} from "lucide-react";
import type { ReactNode } from "react";
import { Icon } from "../../ui/Icon.tsx";
import { IconButton } from "../../ui/IconButton.tsx";
import menu from "../../ui/menu.module.css";
import { useArrangement } from "./arrangement.ts";
import { beside, shown, stepFrom, under, written } from "./layout.ts";
import styles from "./PanelTools.module.css";

// What is done with a panel, in a menu at the end of its head: where it is
// among the others and how large, after what the panel has of its own,
// children. A panel other than the main one closes there too.
export function PanelTools({
  name,
  children,
}: {
  name: string;
  children?: ReactNode;
}) {
  const {
    main,
    layout,
    titles,
    visible,
    arrange,
    close,
    maximized,
    maximize,
    focusPanel,
    compact,
    reset,
  } = useArrangement();
  const primary = main === name;
  const multiple = shown(layout).length > 1;
  const canMove = multiple && !compact && !maximized;
  const zoom = maximized ? "Restore layout" : "Maximize panel";
  const Zoom = maximized ? Minimize2 : Maximize2;
  const places =
    canMove && !primary
      ? [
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
        ].filter(({ next }) => written(next) !== written(layout))
      : [];
  // Going to a panel that shows already would look like nothing.
  const steps = [
    { label: "Previous panel", glyph: ArrowLeft, keys: "←", step: -1 },
    { label: "Next panel", glyph: ArrowRight, keys: "→", step: 1 },
  ]
    .map((item) => ({ ...item, to: stepFrom(layout, name, item.step) }))
    .filter(({ to }) => !visible.includes(to));
  return (
    <span className={styles.controls}>
      {maximized && (
        <IconButton
          label={zoom}
          glyph={Zoom}
          aria-keyshortcuts="Alt+Shift+Enter"
          onClick={() => maximize(name)}
        />
      )}
      <Menu.Root>
        <Menu.Trigger
          render={
            <IconButton
              label={primary ? "View options" : "Panel options"}
              glyph={Ellipsis}
            />
          }
        />
        <Menu.Portal>
          <Menu.Positioner align="end" sideOffset={6}>
            <Menu.Popup className={menu.popup}>
              {children && (
                <>
                  {children}
                  <div className={menu.line} />
                </>
              )}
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
              {places.length > 0 && <div className={menu.line} />}
              {(canMove || maximized) && (
                <Menu.Item className={menu.item} onClick={() => maximize(name)}>
                  <Icon glyph={Zoom} />
                  {zoom}
                  <kbd aria-hidden className={menu.aside}>
                    Alt Shift ↵
                  </kbd>
                </Menu.Item>
              )}
              {steps.map(({ label, glyph, keys, to }) => (
                <Menu.Item
                  key={label}
                  className={menu.item}
                  onClick={() => focusPanel(to)}
                >
                  <Icon glyph={glyph} />
                  {label}
                  <kbd aria-hidden className={menu.aside}>
                    Alt Shift {keys}
                  </kbd>
                </Menu.Item>
              ))}
              {!primary && (
                <Menu.Item className={menu.item} onClick={() => close(name)}>
                  <Icon glyph={X} />
                  Close panel
                  <kbd aria-hidden className={menu.aside}>
                    Alt Shift W
                  </kbd>
                </Menu.Item>
              )}
              {multiple && <div className={menu.line} />}
              <Menu.Item className={menu.item} onClick={reset}>
                <Icon glyph={RotateCcw} />
                Reset layout
              </Menu.Item>
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
      {!primary && (
        <IconButton
          label="Close"
          glyph={X}
          aria-keyshortcuts="Alt+Shift+W"
          onClick={() => close(name)}
        />
      )}
    </span>
  );
}
