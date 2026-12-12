import { useRouter, useRouterState } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import styles from "./Back.module.css";
import { useSpace } from "./queries.ts";

// Names the settings that the window shows, the app's or those of the
// space of the address, by the space's name, and leaves them for where the
// person was in the app: the address before, if they came from the app, or
// else the space's own, or the app's.
export function Back({ collapsed = false }: { collapsed?: boolean }) {
  const router = useRouter();
  const fromApp = useRouterState({
    select: (state) => state.location.state.fromApp,
  });
  const space = useSpace();
  const button = (
    <button
      type="button"
      className={collapsed ? `${styles.back} ${styles.collapsed}` : styles.back}
      aria-label="Back to the app"
      onClick={() =>
        fromApp
          ? router.history.back()
          : router.navigate(
              space
                ? { to: "/s/$space", params: { space: space.name } }
                : { to: "/" },
            )
      }
    >
      <Icon glyph={ArrowLeft} />
      {!collapsed && <span>{space?.name ?? "Settings"}</span>}
    </button>
  );
  return collapsed ? (
    <Tooltip label="Back to the app" side="right">
      {button}
    </Tooltip>
  ) : (
    button
  );
}
