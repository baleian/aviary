import { Menu } from "@base-ui/react/menu";
import { Link, linkOptions } from "@tanstack/react-router";
import { LogOut, Settings, ChevronsUpDown } from "lucide-react";
import { Avatar } from "../ui/Avatar.tsx";
import { Icon } from "../ui/Icon.tsx";
import menu from "../ui/menu.module.css";
import { Tooltip } from "../ui/Tooltip.tsx";
import { useMe, useSignIn, useSignOut, useSpace } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./Who.module.css";

// To the settings, from where the person is in the app.
const settings = linkOptions({
  to: "/settings/appearance",
  state: { fromApp: true },
});

// Who is signed in, and what they are in the space, with a menu to the
// settings and to sign out. Where callers do not sign in there is no one to
// name, and it leads to the settings alone. Collapsed, it shows the
// person's initials alone.
export function Who({ collapsed = false }: { collapsed?: boolean }) {
  const me = useMe();
  const space = useSpace();
  const signIn = useSignIn();
  const signOut = useSignOut();
  const row = collapsed ? `${styles.row} ${styles.collapsed}` : styles.row;
  if (me.kind === "anyone") {
    const link = (
      <Link {...settings} className={`${row} ${styles.settings}`}>
        <Icon glyph={Settings} />
        {!collapsed && "Settings"}
      </Link>
    );
    return (
      <div className={styles.who}>
        {collapsed ? (
          <Tooltip label="Settings" side="right">
            {link}
          </Tooltip>
        ) : (
          link
        )}
      </div>
    );
  }
  const name = me.name ?? me.subject ?? "";
  const role = me.admin ? "Administrator" : space?.role && roleName(space.role);
  return (
    <div className={styles.who}>
      <Menu.Root>
        <Menu.Trigger className={`${row} ${styles.person}`} aria-label={name}>
          <Avatar name={name} />
          {!collapsed && (
            <span className={styles.text}>
              <span className={styles.name}>{name}</span>
              {role && <span className={styles.role}>{role}</span>}
            </span>
          )}
          {!collapsed && <Icon glyph={ChevronsUpDown} size={15} />}
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Positioner
            side={collapsed ? "right" : "top"}
            align={collapsed ? "end" : "start"}
            sideOffset={6}
          >
            <Menu.Popup className={menu.popup}>
              <Menu.Item className={menu.item} render={<Link {...settings} />}>
                <Icon glyph={Settings} />
                Settings
              </Menu.Item>
              {/* The server may know the person by other means than the
                  app's sign-in, which is then not the app's to end. */}
              {signIn.signedIn && (
                <Menu.Item className={menu.item} onClick={signOut}>
                  <Icon glyph={LogOut} />
                  Sign out
                </Menu.Item>
              )}
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
    </div>
  );
}
