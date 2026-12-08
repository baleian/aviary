import { useRouter, useRouterState } from "@tanstack/react-router";
import { ArrowLeft } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import styles from "./Back.module.css";

// Names the settings, and leaves them for where the person was in the app:
// the address before, if they came from the app, or else the app's own.
export function Back({ collapsed = false }: { collapsed?: boolean }) {
  const router = useRouter();
  const fromApp = useRouterState({
    select: (state) => state.location.state.fromApp,
  });
  const button = (
    <button
      type="button"
      className={collapsed ? `${styles.back} ${styles.collapsed}` : styles.back}
      aria-label="Back to the app"
      onClick={() =>
        fromApp ? router.history.back() : router.navigate({ to: "/" })
      }
    >
      <Icon glyph={ArrowLeft} />
      {!collapsed && "Settings"}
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
