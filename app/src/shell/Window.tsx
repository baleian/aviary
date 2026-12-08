import { Outlet } from "@tanstack/react-router";
import { useSpaceEvents } from "./events.ts";
import { Sidebar } from "./Sidebar.tsx";
import styles from "./Window.module.css";

// The window: the sidebar and the panels are on the desk, side by side.
// It follows what changes in the space that it has open.
export function Window() {
  useSpaceEvents();
  return (
    <div className={styles.window}>
      <Sidebar />
      <div className={styles.work}>
        <Outlet />
      </div>
    </div>
  );
}
