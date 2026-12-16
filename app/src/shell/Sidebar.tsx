import { Link } from "@tanstack/react-router";
import { PanelLeftClose, PanelLeftOpen, Settings, X } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import button from "../ui/IconButton.module.css";
import { Tooltip } from "../ui/Tooltip.tsx";
import { Logo } from "../ui/Logo.tsx";
import { Back } from "./Back.tsx";
import { Nav } from "./Nav.tsx";
import { useSpace } from "./queries.ts";
import { useArea, useSettings } from "./settings.ts";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { SessionFinder } from "../surfaces/chat/SessionFinder.tsx";
import { SessionList } from "../surfaces/chat/SessionList.tsx";
import { Who } from "./Who.tsx";

export function Sidebar({ close }: { close?: () => void }) {
  const [settings, change] = useSettings();
  const collapsed = !close && settings.sidebar === "collapsed";
  const inApp = useArea() === "app";
  const space = useSpace();
  const Lead = inApp ? SpaceSwitcher : Back;
  return (
    <aside className={styles.sidebar} data-collapsed={collapsed || undefined}>
      <div className={styles.top}>
        {!collapsed && (
          <span className={styles.brand}>
            <Logo size={30} />
            Aviary
          </span>
        )}
        {close ? (
          <IconButton glyph={X} label="Close navigation" onClick={close} />
        ) : (
          <IconButton
            label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            glyph={collapsed ? PanelLeftOpen : PanelLeftClose}
            side={collapsed ? "right" : "bottom"}
            onClick={() =>
              change({ sidebar: collapsed ? "open" : "collapsed" })
            }
          />
        )}
      </div>
      <div className={styles.space}>
        <Lead collapsed={collapsed} />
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
      </div>
      <Nav collapsed={collapsed} />
      {space && inApp && (
        <SessionFinder
          key={space.name}
          space={space.name}
          collapsed={collapsed}
        />
      )}
      {!collapsed && inApp && <SessionList />}
      <Who collapsed={collapsed} />
    </aside>
  );
}
