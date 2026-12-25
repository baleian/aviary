import { Menu } from "@base-ui/react/menu";
import { Link, linkOptions } from "@tanstack/react-router";
import { LogOut, Settings } from "lucide-react";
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

// Who is signed in, by their initials, with a menu that names them and what
// they are in the space, and leads to the settings and signs them out.
// Where callers do not sign in there is no one to name, and it leads to the
// settings alone. below opens the menu under it, as in a head.
export function Who({ below = false }: { below?: boolean }) {
  const me = useMe();
  const space = useSpace();
  const signIn = useSignIn();
  const signOut = useSignOut();
  if (me.kind === "anyone") {
    return (
      <Tooltip label="Settings" side={below ? "bottom" : "right"}>
        <Link {...settings} className={`${styles.who} ${styles.settings}`}>
          <Icon glyph={Settings} size={19} />
        </Link>
      </Tooltip>
    );
  }
  const name = me.name ?? me.subject ?? "";
  const role = me.admin ? "Administrator" : space?.role && roleName(space.role);
  return (
    <Menu.Root>
      <Menu.Trigger className={styles.who} aria-label={name}>
        <Avatar large name={name} />
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner
          side={below ? "bottom" : "right"}
          align="end"
          sideOffset={8}
        >
          <Menu.Popup className={menu.popup}>
            <p className={styles.name}>
              <b>{name}</b>
              {role && (
                <span>
                  {role}
                  {!me.admin && space && ` of ${space.name}`}
                </span>
              )}
            </p>
            <Menu.Separator className={menu.line} />
            <Menu.Item className={menu.item} render={<Link {...settings} />}>
              <Icon glyph={Settings} />
              Settings
            </Menu.Item>
            {/* The server may know the person by other means than the app's
                sign-in, which is then not the app's to end. */}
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
  );
}
