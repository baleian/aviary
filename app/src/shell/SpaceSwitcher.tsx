import { Combobox } from "@base-ui/react/combobox";
import { Link, useRouter } from "@tanstack/react-router";
import { Check, ChevronDown, Search, SlidersHorizontal } from "lucide-react";
import { useState } from "react";
import type { Space } from "../client/api.ts";
import { Icon } from "../ui/Icon.tsx";
import menu from "../ui/menu.module.css";
import { sectionOf } from "./places.ts";
import { useSpace, useSpaces } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./SpaceSwitcher.module.css";

// Names the space that the window shows, and goes to another: to its chat,
// or from a page of the space to the same page of the other's. It leads to
// what the space is, too. Without a space it names the app. A large one is
// the title of what is under it.
export function SpaceSwitcher({ large = false }: { large?: boolean }) {
  const spaces = useSpaces();
  const space = useSpace();
  const router = useRouter();
  const [open, setOpen] = useState(false);
  const name = space?.name ?? "Aviary";
  const looks = `${styles.space} ${large ? styles.large : ""}`;
  if (spaces.length === 0) return <span className={looks}>{name}</span>;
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
      open={open}
      onOpenChange={setOpen}
      items={spaces}
      value={space ?? null}
      onValueChange={go}
      itemToStringLabel={(item: Space) => item.name}
      isItemEqualToValue={(item: Space, value: Space) =>
        item.name === value.name
      }
    >
      <Combobox.Trigger
        className={`${looks} ${styles.trigger}`}
        aria-label={`Space ${name}`}
      >
        <span className={styles.name}>{name}</span>
        <Icon glyph={ChevronDown} size={large ? 15 : 13} bold />
      </Combobox.Trigger>
      <Combobox.Portal>
        <Combobox.Positioner sideOffset={6} align="start">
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
                    <Icon glyph={Check} size={14} bold />
                  </Combobox.ItemIndicator>
                  {item.role && (
                    <span className={menu.aside}>{roleName(item.role)}</span>
                  )}
                </Combobox.Item>
              )}
            </Combobox.List>
            {space && (
              <div className={menu.foot}>
                <Link
                  to="/s/$space/manage"
                  params={{ space: space.name }}
                  className={`${menu.item} ${styles.about}`}
                  onClick={() => setOpen(false)}
                >
                  <Icon glyph={SlidersHorizontal} />
                  Space settings
                </Link>
              </div>
            )}
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}
