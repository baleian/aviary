import { Outlet } from "@tanstack/react-router";
import { Sidebar } from "./Sidebar.tsx";
import styles from "./Window.module.css";

// The window: the sidebar and the panels are on the desk, side by side.
export function Window() {
  return (
    <div className={styles.window}>
      <Sidebar />
      <div className={styles.work}>
        <Outlet />
      </div>
    </div>
  );
}
