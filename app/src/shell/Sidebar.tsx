import { Dialog } from "@base-ui/react/dialog";
import { Link } from "@tanstack/react-router";
import { PanelLeftClose, PanelLeftOpen, SquarePen, X } from "lucide-react";
import { useState } from "react";
import {
  SessionFinder,
  type SessionSearch,
} from "../surfaces/chat/SessionFinder.tsx";
import { SessionList } from "../surfaces/chat/SessionList.tsx";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import { Logo, Wordmark } from "../ui/Logo.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import { Back } from "./Back.tsx";
import { Nav } from "./Nav.tsx";
import nav from "./Nav.module.css";
import { Parts } from "./Parts.tsx";
import { useArea } from "./places.ts";
import { useSpace } from "./queries.ts";
import { useSettings } from "./settings.ts";
import styles from "./Sidebar.module.css";
import { SpaceSwitcher } from "./SpaceSwitcher.tsx";
import { Who } from "./Who.tsx";

// The sidebar: the space, its two parts, and what the part of the address
// has, the sessions of the chat or the pages of the console. The settings
// of the app take the place of both. Collapsed, it is a rail of icons.
export function Sidebar({ close }: { close?: () => void }) {
  const [settings, change] = useSettings();
  const collapsed = !close && settings.sidebar === "collapsed";
  const area = useArea();
  const space = useSpace();
  const [finder] = useState(() => Dialog.createHandle<SessionSearch>());
  return (
    <aside
      className={styles.sidebar}
      data-collapsed={collapsed || undefined}
      // The night is dark in a light theme too.
      data-theme={settings.air === "night" ? "dark" : undefined}
    >
      <div className={styles.top}>
        <span className={styles.brand}>
          {collapsed ? <Logo /> : <Wordmark />}
        </span>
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
        {area === "settings" ? (
          <Back collapsed={collapsed} />
        ) : (
          <SpaceSwitcher collapsed={collapsed} />
        )}
        {area !== "settings" && space && (
          <Parts space={space.name} collapsed={collapsed} />
        )}
      </div>
      {area !== "settings" && space && (
        <div className={styles.first}>
          {area === "chat" && (
            <Compose space={space.name} collapsed={collapsed} />
          )}
          <SessionFinder
            handle={finder}
            space={space.name}
            collapsed={collapsed}
          />
        </div>
      )}
      <Nav collapsed={collapsed} />
      {area === "chat" && space && !collapsed && (
        <SessionList key={space.name} space={space.name} finder={finder} />
      )}
      <Who collapsed={collapsed} />
    </aside>
  );
}

// Begins a new chat with an agent of the space.
function Compose({ space, collapsed }: { space: string; collapsed: boolean }) {
  const link = (
    <Link
      to="/s/$space/chat/new"
      params={{ space }}
      className={nav.line}
      // A session is not a new chat, though its address is beside it.
      activeOptions={{ exact: true }}
    >
      <Icon glyph={SquarePen} />
      {!collapsed && "New chat"}
    </Link>
  );
  return collapsed ? (
    <Tooltip label="New chat" side="right">
      {link}
    </Tooltip>
  ) : (
    link
  );
}
