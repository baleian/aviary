import { Link, linkOptions, type LinkOptions } from "@tanstack/react-router";
import {
  Bird,
  CircleUser,
  Cpu,
  Info,
  LayoutDashboard,
  type LucideIcon,
  MessageSquare,
  Palette,
  Plug,
  Plus,
} from "lucide-react";
import type { Me } from "../client/api.ts";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import { among } from "./among.ts";
import styles from "./Nav.module.css";
import { useMe, useSpace } from "./queries.ts";
import { useArea } from "./settings.ts";

// A place that the sidebar leads to: its name, its icon, and where it is.
interface Place {
  name: string;
  glyph: LucideIcon;
  to: LinkOptions;
}

// What the space of the address has.
function inSpace(space: string): Place[] {
  return [
    {
      name: "Overview",
      glyph: LayoutDashboard,
      to: linkOptions({ to: "/s/$space/overview", params: { space } }),
    },
    {
      name: "Agents",
      glyph: Bird,
      to: linkOptions({ to: "/s/$space/agents", params: { space } }),
    },
    {
      name: "Chat",
      glyph: MessageSquare,
      to: linkOptions({ to: "/s/$space/chat", params: { space } }),
    },
    ...connections(space, { state: { fromApp: true } }),
  ];
}

// The kinds of the settings of the space.
function inManage(space: string): Place[] {
  return [
    {
      name: "Overview",
      glyph: Info,
      to: linkOptions({
        to: "/s/$space/manage",
        params: { space },
        activeOptions: { exact: true },
        ...among,
      }),
    },
    ...connections(space, among),
  ];
}

function connections(
  space: string,
  options: Pick<LinkOptions, "state" | "replace">,
): Place[] {
  return [
    {
      name: "Model providers",
      glyph: Cpu,
      to: linkOptions({
        to: "/s/$space/manage/providers",
        params: { space },
        ...options,
      }),
    },
    {
      name: "MCP servers",
      glyph: Plug,
      to: linkOptions({
        to: "/s/$space/manage/mcp-servers",
        params: { space },
        ...options,
      }),
    },
  ];
}

// The kinds of the app's settings. Where callers do not sign in, there is
// no account.
function inSettings(me: Me): Place[] {
  return [
    {
      name: "Appearance",
      glyph: Palette,
      to: linkOptions({ to: "/settings/appearance", ...among }),
    },
    ...(me.kind === "person"
      ? [
          {
            name: "Account",
            glyph: CircleUser,
            to: linkOptions({ to: "/settings/account", ...among }),
          },
        ]
      : []),
  ];
}

// Leads to what the space of the address has, or in settings to each kind
// of them: the app's, or the space's. Collapsed, it shows the icons alone.
export function Nav({ collapsed = false }: { collapsed?: boolean }) {
  const space = useSpace();
  const me = useMe();
  const area = useArea();
  const places =
    area === "settings"
      ? inSettings(me)
      : !space
        ? []
        : area === "space"
          ? inManage(space.name)
          : inSpace(space.name);
  if (places.length === 0) return null;
  return (
    <nav
      className={styles.nav}
      data-collapsed={collapsed || undefined}
      aria-label={area === "app" ? "Main" : "Settings"}
    >
      {!collapsed && (
        <span className={styles.label}>
          {area === "app"
            ? "Workspace"
            : area === "space"
              ? "Space settings"
              : "Preferences"}
        </span>
      )}
      {places.map(({ name, glyph, to }) =>
        collapsed ? (
          <Tooltip key={name} label={name} side="right">
            <Link {...to}>
              <Icon glyph={glyph} />
            </Link>
          </Tooltip>
        ) : (
          <Link key={name} {...to}>
            <Icon glyph={glyph} />
            {name}
          </Link>
        ),
      )}
      {space && area === "app" && (
        <Compose space={space.name} collapsed={collapsed} />
      )}
    </nav>
  );
}

// Begins a new chat with an agent of the space.
function Compose({ space, collapsed }: { space: string; collapsed: boolean }) {
  const link = (
    <Link
      to="/s/$space/chat/new"
      params={{ space }}
      className={styles.compose}
      // A session is not a new chat, though its address is beside it.
      activeOptions={{ exact: true }}
    >
      <Icon glyph={Plus} />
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
