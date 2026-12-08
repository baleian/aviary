import { PanelLeftClose, PanelLeftOpen } from "lucide-react";
import { IconButton } from "../ui/IconButton.tsx";
import { Back } from "./Back.tsx";
import { Nav } from "./Nav.tsx";
import { useInSettings, useSettings } from "./settings.ts";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { SessionList } from "../surfaces/chat/SessionList.tsx";
import { Who } from "./Who.tsx";

// The sidebar is on the desk itself, not on a sheet. Collapsed, it is a
// rail of its icons, without their names: the button that collapsed it is
// at the top of the rail to expand it, and the logo under the button. In
// the settings it leads back to the app where it names the space.
export function Sidebar() {
  const [settings, change] = useSettings();
  const collapsed = settings.sidebar === "collapsed";
  const inSettings = useInSettings();
  const Lead = inSettings ? Back : SpaceSwitcher;
  return (
    <aside className={styles.sidebar} data-collapsed={collapsed || undefined}>
      <div className={styles.top}>
        {!collapsed && <Lead />}
        <IconButton
          label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
          glyph={collapsed ? PanelLeftOpen : PanelLeftClose}
          side={collapsed ? "right" : "bottom"}
          onClick={() => change({ sidebar: collapsed ? "open" : "collapsed" })}
        />
      </div>
      {collapsed && <Lead collapsed />}
      <Nav collapsed={collapsed} />
      {!collapsed && !inSettings && <SessionList />}
      <Who collapsed={collapsed} />
    </aside>
  );
}
