import { Link } from "@tanstack/react-router";
import { PanelLeftClose, PanelLeftOpen, Settings } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import button from "../ui/IconButton.module.css";
import { Tooltip } from "../ui/Tooltip.tsx";
import { Back } from "./Back.tsx";
import { Nav } from "./Nav.tsx";
import { useSpace } from "./queries.ts";
import { useArea, useSettings } from "./settings.ts";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { SessionList } from "../surfaces/chat/SessionList.tsx";
import { Who } from "./Who.tsx";

// The sidebar is on the desk itself, not on a sheet. Collapsed, it is a
// rail of its icons, without their names: the button that collapsed it is
// at the top of the rail to expand it, and the logo under the button. In
// settings it leads back to the app where it names the space. Beside the
// space is what leads to the space's settings.
export function Sidebar() {
  const [settings, change] = useSettings();
  const collapsed = settings.sidebar === "collapsed";
  const inApp = useArea() === "app";
  const space = useSpace();
  const Lead = inApp ? SpaceSwitcher : Back;
  return (
    <aside className={styles.sidebar} data-collapsed={collapsed || undefined}>
      <div className={styles.top}>
        {!collapsed && <Lead />}
        <span className={styles.tools}>
          {!collapsed && inApp && space && (
            <Tooltip label="Space settings">
              <Link
                to="/s/$space/manage"
                params={{ space: space.name }}
                state={{ fromApp: true }}
                className={button.button}
                aria-label="Space settings"
              >
                <Icon glyph={Settings} />
              </Link>
            </Tooltip>
          )}
          <IconButton
            label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            glyph={collapsed ? PanelLeftOpen : PanelLeftClose}
            side={collapsed ? "right" : "bottom"}
            onClick={() =>
              change({ sidebar: collapsed ? "open" : "collapsed" })
            }
          />
        </span>
      </div>
      {collapsed && <Lead collapsed />}
      <Nav collapsed={collapsed} />
      {!collapsed && inApp && <SessionList />}
      <Who collapsed={collapsed} />
    </aside>
  );
}
