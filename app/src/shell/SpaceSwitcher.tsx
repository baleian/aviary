import { Menu } from "@base-ui/react/menu";
import { useNavigate } from "@tanstack/react-router";
import { Check, ChevronsUpDown } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Logo } from "../ui/Logo.tsx";
import menu from "../ui/menu.module.css";
import { useSpace, useSpaces } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./SpaceSwitcher.module.css";

// Names the space that the window shows, and goes to another. Without a
// space to go to, it names the app.
export function SpaceSwitcher() {
  const spaces = useSpaces();
  const space = useSpace();
  const navigate = useNavigate();
  if (spaces.length === 0) {
    return (
      <div className={styles.brand}>
        <Logo />
        <span className={styles.name}>Aviary</span>
      </div>
    );
  }
  return (
    <Menu.Root>
      <Menu.Trigger className={`${styles.brand} ${styles.trigger}`}>
        <Logo />
        <span className={styles.name}>{space?.name ?? "Aviary"}</span>
        <span className={styles.caret}>
          <Icon glyph={ChevronsUpDown} size={14} />
        </span>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner sideOffset={6} align="start">
          <Menu.Popup className={menu.popup}>
            <Menu.RadioGroup
              value={space?.name ?? ""}
              onValueChange={(name: string) =>
                navigate({ to: "/s/$space", params: { space: name } })
              }
            >
              <Menu.GroupLabel className={menu.label}>Spaces</Menu.GroupLabel>
              {spaces.map((other) => (
                <Menu.RadioItem
                  key={other.name}
                  value={other.name}
                  className={menu.item}
                  closeOnClick
                >
                  <span className={menu.check}>
                    <Menu.RadioItemIndicator>
                      <Icon glyph={Check} />
                    </Menu.RadioItemIndicator>
                  </span>
                  {other.name}
                  {other.role && (
                    <span className={menu.aside}>{roleName(other.role)}</span>
                  )}
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}
