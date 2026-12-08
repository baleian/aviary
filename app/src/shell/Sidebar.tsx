import { Nav } from "./Nav.tsx";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { Who } from "./Who.tsx";

// The sidebar is on the desk itself, not on a sheet.
export function Sidebar() {
  return (
    <aside className={styles.sidebar}>
      <div className={styles.top}>
        <SpaceSwitcher />
      </div>
      <Nav />
      <Who />
    </aside>
  );
}
