import { PanelLeftClose, PanelLeftOpen } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import { Nav } from "./Nav.tsx";
import { useSettings } from "./settings.ts";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { Who } from "./Who.tsx";

// The sidebar is on the desk itself, not on a sheet. Collapsed, it is a
// rail of its icons, without their names: the button that collapsed it is
// at the top of the rail to expand it, and the logo under the button.
export function Sidebar() {
  const [settings, change] = useSettings();
  const collapsed = settings.sidebar === "collapsed";
  return (
    <aside className={styles.sidebar} data-collapsed={collapsed || undefined}>
      <div className={styles.top}>
        {!collapsed && <SpaceSwitcher />}
        <Tooltip
          label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
          side={collapsed ? "right" : "bottom"}
        >
          <button
            type="button"
            className={styles.toggle}
            onClick={() =>
              change({ sidebar: collapsed ? "open" : "collapsed" })
            }
          >
            <Icon glyph={collapsed ? PanelLeftOpen : PanelLeftClose} />
          </button>
        </Tooltip>
      </div>
      {collapsed && <SpaceSwitcher collapsed />}
      <Nav collapsed={collapsed} />
      <Who collapsed={collapsed} />
    </aside>
  );
}
