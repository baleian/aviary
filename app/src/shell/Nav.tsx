import { Link, linkOptions } from "@tanstack/react-router";
import {
  Bird,
  CircleUser,
  Cpu,
  Info,
  LayoutDashboard,
  MessageSquare,
  Palette,
  Plug,
  Plus,
} from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import styles from "./Nav.module.css";
import { useMe, useSpace } from "./queries.ts";
import { editsIn } from "./roles.ts";
import { useArea } from "./settings.ts";

// Leads to what the space of the address has, or in settings to each kind
// of them: the app's, or the space's. Collapsed, it shows the icons alone.
export function Nav({ collapsed = false }: { collapsed?: boolean }) {
  const space = useSpace();
  const me = useMe();
  const area = useArea();
  // One kind of settings takes the place of another, so that the address
  // before them stays the one that the person came from.
  const among = {
    replace: true,
    state: (state: { fromApp?: boolean }) => state,
  };
  const links =
    area === "space" && space
      ? [
          {
            name: "Overview",
            glyph: Info,
            to: linkOptions({
              to: "/s/$space/manage",
              params: { space: space.name },
              activeOptions: { exact: true },
              ...among,
            }),
          },
          // What only the space's editors read.
          ...(editsIn(me, space)
            ? [
                {
                  name: "Model providers",
                  glyph: Cpu,
                  to: linkOptions({
                    to: "/s/$space/manage/providers",
                    params: { space: space.name },
                    ...among,
                  }),
                },
                {
                  name: "MCP servers",
                  glyph: Plug,
                  to: linkOptions({
                    to: "/s/$space/manage/mcp-servers",
                    params: { space: space.name },
                    ...among,
                  }),
                },
              ]
            : []),
        ]
      : area === "settings"
        ? [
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
          ]
        : space
          ? [
              {
                name: "Chat",
                glyph: MessageSquare,
                to: linkOptions({
                  to: "/s/$space/chat",
                  params: { space: space.name },
                }),
              },
              {
                name: "Overview",
                glyph: LayoutDashboard,
                to: linkOptions({
                  to: "/s/$space/overview",
                  params: { space: space.name },
                }),
              },
              {
                name: "Agents",
                glyph: Bird,
                to: linkOptions({
                  to: "/s/$space/agents",
                  params: { space: space.name },
                }),
              },
            ]
          : [];
  if (links.length === 0) return null;
  return (
    <nav
      className={styles.nav}
      data-collapsed={collapsed || undefined}
      aria-label={area === "app" ? "Main" : "Settings"}
    >
      {space && area === "app" && (
        <Compose space={space.name} collapsed={collapsed} />
      )}
      {links.map(({ name, glyph, to }) =>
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
