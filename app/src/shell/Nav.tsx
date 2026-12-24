import { Link, linkOptions, type LinkOptions } from "@tanstack/react-router";
import {
  Bird,
  ChartNoAxesColumn,
  CircleUser,
  Cpu,
  KeyRound,
  type LucideIcon,
  MessagesSquare,
  Palette,
  Plug,
  SlidersHorizontal,
} from "lucide-react";
import type { Me, Space } from "../client/api.ts";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import { among } from "./among.ts";
import styles from "./Nav.module.css";
import { useArea } from "./places.ts";
import { useMe, useSpace } from "./queries.ts";

// A place that the sidebar leads to: its name, its icon, and where it is.
interface Place {
  name: string;
  glyph: LucideIcon;
  to: LinkOptions;
}

// Places that belong together, under what they are where that is not
// plain.
interface Group {
  name?: string;
  places: Place[];
}

// The pages of the console of a space: what goes on in it, what its agents
// connect to, and what the space is. Not every space declares a secret
// store.
function inConsole(space: Space): Group[] {
  const params = { space: space.name };
  return [
    {
      places: [
        {
          name: "Overview",
          glyph: ChartNoAxesColumn,
          to: linkOptions({ to: "/s/$space/overview", params }),
        },
        {
          name: "Sessions",
          glyph: MessagesSquare,
          to: linkOptions({ to: "/s/$space/sessions", params }),
        },
        {
          name: "Agents",
          glyph: Bird,
          to: linkOptions({ to: "/s/$space/agents", params }),
        },
      ],
    },
    {
      name: "Connections",
      places: [
        {
          name: "Model providers",
          glyph: Cpu,
          to: linkOptions({ to: "/s/$space/manage/providers", params }),
        },
        {
          name: "MCP servers",
          glyph: Plug,
          to: linkOptions({ to: "/s/$space/manage/mcp-servers", params }),
        },
        ...(space.secret_provider
          ? [
              {
                name: "Secret store",
                glyph: KeyRound,
                to: linkOptions({
                  to: "/s/$space/manage/secret-store",
                  params,
                }),
              },
            ]
          : []),
      ],
    },
    {
      name: "Space",
      places: [
        {
          name: "Space settings",
          glyph: SlidersHorizontal,
          to: linkOptions({
            to: "/s/$space/manage",
            params,
            activeOptions: { exact: true },
          }),
        },
      ],
    },
  ];
}

// The kinds of the app's settings. Where callers do not sign in, there is
// no account.
function inSettings(me: Me): Group[] {
  return [
    {
      places: [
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
      ],
    },
  ];
}

// Leads to the pages of the console of the space of the address, or to the
// kinds of the app's settings. Collapsed, it shows the icons alone.
export function Nav({ collapsed = false }: { collapsed?: boolean }) {
  const space = useSpace();
  const me = useMe();
  const area = useArea();
  const groups =
    area === "settings"
      ? inSettings(me)
      : area === "console" && space
        ? inConsole(space)
        : [];
  if (groups.length === 0) return null;
  return (
    <nav
      className={styles.nav}
      data-collapsed={collapsed || undefined}
      aria-label={area === "settings" ? "Settings" : "Console"}
    >
      {groups.map((group) => (
        <div key={group.places[0]!.name}>
          {!collapsed && group.name && <span>{group.name}</span>}
          {group.places.map(({ name, glyph, to }) =>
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
        </div>
      ))}
    </nav>
  );
}
