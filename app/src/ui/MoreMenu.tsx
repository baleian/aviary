import { Menu } from "@base-ui/react/menu";
import { Ellipsis, type LucideIcon } from "lucide-react";
import { Fragment, type KeyboardEvent, type Ref, useState } from "react";
import { Icon } from "./Icon.tsx";
import styles from "./menu.module.css";

// What an item of a menu does: its name, its icon, and the key that chooses
// it while the menu is open, a letter or ⌫. One that cannot be undone is in
// the tone of danger.
export interface Action {
  name: string;
  glyph: LucideIcon;
  key?: string;
  danger?: boolean;
  disabled?: boolean;
  run: () => void;
}

// A menu that a button with three dots opens, of the actions in groups that
// a line divides. It is not there without an action.
export function MoreMenu({
  label,
  groups,
  className,
  align = "start",
  triggerRef,
}: {
  label: string;
  groups: Action[][];
  className?: string;
  align?: "start" | "end";
  triggerRef?: Ref<HTMLButtonElement>;
}) {
  const [open, setOpen] = useState(false);
  const shown = groups.filter((group) => group.length > 0);
  if (shown.length === 0) return null;
  const chosen = (event: KeyboardEvent) => {
    if (event.metaKey || event.ctrlKey || event.altKey) return;
    const action = shown
      .flat()
      .find(
        (action) =>
          !action.disabled &&
          (action.key === "⌫"
            ? event.key === "Backspace" || event.key === "Delete"
            : action.key?.toLowerCase() === event.key.toLowerCase()),
      );
    if (!action) return;
    event.preventDefault();
    setOpen(false);
    action.run();
  };
  return (
    <Menu.Root open={open} onOpenChange={setOpen}>
      <Menu.Trigger ref={triggerRef} className={className} aria-label={label}>
        <Icon glyph={Ellipsis} size={16} />
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner align={align} sideOffset={4}>
          <Menu.Popup className={styles.popup} onKeyDown={chosen}>
            {shown.map((group, index) => (
              <Fragment key={group[0]!.name}>
                {index > 0 && <Menu.Separator className={styles.line} />}
                {group.map((action) => (
                  <Menu.Item
                    key={action.name}
                    className={styles.item}
                    data-danger={action.danger || undefined}
                    disabled={action.disabled}
                    aria-keyshortcuts={
                      action.key === "⌫" ? "Backspace" : action.key
                    }
                    onClick={action.run}
                  >
                    <Icon glyph={action.glyph} />
                    {action.name}
                    {action.key && (
                      <span className={styles.aside} aria-hidden>
                        {action.key}
                      </span>
                    )}
                  </Menu.Item>
                ))}
              </Fragment>
            ))}
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}
