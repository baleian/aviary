import { Combobox } from "@base-ui/react/combobox";
import { useRouter } from "@tanstack/react-router";
import { Check, ChevronsUpDown, Layers3, Search } from "lucide-react";
import type { Space } from "../client/api.ts";
import { Icon } from "../ui/Icon.tsx";
import menu from "../ui/menu.module.css";
import { Tooltip } from "../ui/Tooltip.tsx";
import { sectionOf } from "./places.ts";
import { useSpace, useSpaces } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./SpaceSwitcher.module.css";

// Names the space that the window shows, and goes to another: to its chat,
// or from the console to the same page of the other's. Without a space to
// go to, it names the app. Collapsed, it shows its icon alone.
export function SpaceSwitcher({ collapsed = false }: { collapsed?: boolean }) {
  const spaces = useSpaces();
  const space = useSpace();
  const router = useRouter();
  const name = space?.name ?? "Aviary";
  const brand = collapsed ? styles.collapsed : styles.brand;
  if (spaces.length === 0) {
    return (
      <div className={brand}>
        <Icon glyph={Layers3} size={16} />
        {!collapsed && <span className={styles.name}>{name}</span>}
      </div>
    );
  }
  const go = (to: Space | null) => {
    if (!to) return;
    const section = sectionOf(router.state.location.pathname);
    router.history.push(
      `/s/${encodeURIComponent(to.name)}${section ? `/${section}` : ""}`,
    );
  };
  return (
    <Combobox.Root
      autoHighlight
      items={spaces}
      value={space ?? null}
      onValueChange={go}
      itemToStringLabel={(item: Space) => item.name}
      isItemEqualToValue={(item: Space, value: Space) =>
        item.name === value.name
      }
    >
      {collapsed ? (
        <Tooltip label={name} side="right">
          <Combobox.Trigger className={`${brand} ${styles.trigger}`}>
            <Icon glyph={Layers3} size={16} />
          </Combobox.Trigger>
        </Tooltip>
      ) : (
        <Combobox.Trigger
          className={`${brand} ${styles.trigger}`}
          aria-label={`Space ${name}`}
        >
          <Icon glyph={Layers3} size={16} />
          <span className={styles.name}>{name}</span>
          <span className={styles.caret}>
            <Icon glyph={ChevronsUpDown} size={14} />
          </span>
        </Combobox.Trigger>
      )}
      <Combobox.Portal>
        <Combobox.Positioner
          side={collapsed ? "right" : "bottom"}
          sideOffset={6}
          align="start"
        >
          <Combobox.Popup className={`${menu.popup} ${menu.finding}`}>
            <div className={menu.find}>
              <Icon glyph={Search} />
              <Combobox.Input placeholder="Find a space" />
            </div>
            <Combobox.Empty className={menu.none}>No such space</Combobox.Empty>
            <Combobox.List className={menu.list}>
              {(item: Space) => (
                <Combobox.Item
                  key={item.name}
                  value={item}
                  className={menu.item}
                >
                  <span className={styles.name}>{item.name}</span>
                  <Combobox.ItemIndicator className={styles.here}>
                    <Icon glyph={Check} size={14} />
                  </Combobox.ItemIndicator>
                  {item.role && (
                    <span className={menu.aside}>{roleName(item.role)}</span>
                  )}
                </Combobox.Item>
              )}
            </Combobox.List>
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}
