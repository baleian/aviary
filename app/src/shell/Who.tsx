import { Menu } from "@base-ui/react/menu";
import { useQueryClient } from "@tanstack/react-query";
import { useRouter } from "@tanstack/react-router";
import { LogOut } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import menu from "../ui/menu.module.css";
import { useMe, useSignIn, useSpace } from "./queries.ts";
import { roleName } from "./roles.ts";
import styles from "./Who.module.css";

// Who is signed in, and what they are in the space, with a menu to sign
// out. Where callers do not sign in there is no one to name. Collapsed, it
// shows their initials alone.
export function Who({ collapsed = false }: { collapsed?: boolean }) {
  const me = useMe();
  const space = useSpace();
  const signIn = useSignIn();
  const router = useRouter();
  const queryClient = useQueryClient();
  if (me.kind === "anyone") return null;
  const name = me.name ?? me.subject ?? "";
  const role = me.admin ? "Administrator" : space?.role && roleName(space.role);
  const row = collapsed ? `${styles.row} ${styles.collapsed}` : styles.row;
  const person = (
    <>
      <span className={styles.avatar} aria-hidden>
        {initials(name)}
      </span>
      {!collapsed && (
        <span className={styles.text}>
          <span className={styles.name}>{name}</span>
          {role && <span className={styles.role}>{role}</span>}
        </span>
      )}
    </>
  );
  // The server may know the person by other means than the app's sign-in,
  // which is then not the app's to end.
  if (!signIn.signedIn) {
    return (
      <div className={styles.who}>
        <div
          className={row}
          {...(collapsed && { role: "img", "aria-label": name })}
        >
          {person}
        </div>
      </div>
    );
  }
  // What was read as the person goes once the window has closed on them.
  const signOut = async () => {
    signIn.signOut();
    await router.invalidate();
    queryClient.clear();
  };
  return (
    <div className={styles.who}>
      <Menu.Root>
        <Menu.Trigger className={`${row} ${styles.trigger}`} aria-label={name}>
          {person}
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Positioner
            side={collapsed ? "right" : "top"}
            align={collapsed ? "end" : "start"}
            sideOffset={6}
          >
            <Menu.Popup className={menu.popup}>
              <Menu.Item className={menu.item} onClick={signOut}>
                <Icon glyph={LogOut} />
                Sign out
              </Menu.Item>
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
    </div>
  );
}

// The first letters of the first two words of a name.
function initials(name: string): string {
  return name
    .split(/\s+/)
    .slice(0, 2)
    .map((word) => [...word][0] ?? "")
    .join("")
    .toUpperCase();
}
