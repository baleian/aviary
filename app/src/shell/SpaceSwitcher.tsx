import { Menu } from "@base-ui/react/menu";
import { Link, useNavigate } from "@tanstack/react-router";
import { Check, ChevronsUpDown, Settings, Layers3 } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";

import menu from "../ui/menu.module.css";
import { Tooltip } from "../ui/Tooltip.tsx";
import { useSpace, useSpaces } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./SpaceSwitcher.module.css";

// Names the space that the window shows, and goes to another, or to the
// settings of the one that it shows. Without a space to go to, it names
// the app. Collapsed, it shows the logo alone.
export function SpaceSwitcher({ collapsed = false }: { collapsed?: boolean }) {
  const spaces = useSpaces();
  const space = useSpace();
  const navigate = useNavigate();
  const name = space?.name ?? "Aviary";
  const brand = collapsed ? styles.collapsed : styles.brand;
  if (spaces.length === 0) {
    return (
      <div className={brand}>
        <Icon glyph={Layers3} size={17} />
        {!collapsed && <span className={styles.name}>{name}</span>}
      </div>
    );
  }
  return (
    <Menu.Root>
      {collapsed ? (
        <Tooltip label={name} side="right">
          <Menu.Trigger className={`${brand} ${styles.trigger}`}>
            <Icon glyph={Layers3} size={17} />
          </Menu.Trigger>
        </Tooltip>
      ) : (
        <Menu.Trigger className={`${brand} ${styles.trigger}`}>
          <Icon glyph={Layers3} size={17} />
          <span className={styles.name}>{name}</span>
          <span className={styles.caret}>
            <Icon glyph={ChevronsUpDown} size={14} />
          </span>
        </Menu.Trigger>
      )}
      <Menu.Portal>
        <Menu.Positioner
          side={collapsed ? "right" : "bottom"}
          sideOffset={6}
          align="start"
        >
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
            {space && (
              <>
                <Menu.Separator className={menu.line} />
                <Menu.Item
                  className={menu.item}
                  render={
                    <Link
                      to="/s/$space/manage"
                      params={{ space: space.name }}
                      state={{ fromApp: true }}
                    />
                  }
                >
                  <span className={menu.check}>
                    <Icon glyph={Settings} />
                  </span>
                  Space settings
                </Menu.Item>
              </>
            )}
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}
