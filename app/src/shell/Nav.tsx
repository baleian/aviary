import { Link, linkOptions, type LinkOptions } from "@tanstack/react-router";
import { Bird, CircleUser, type LucideIcon, Palette } from "lucide-react";
import type { Me } from "../client/api.ts";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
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
      name: "Agents",
      glyph: Bird,
      to: linkOptions({ to: "/s/$space/agents", params: { space } }),
    },
  ];
}

// One kind of settings takes the place of another, so that the address
// before them stays the one that the person came from.
const among = {
  replace: true,
  state: (state: { fromApp?: boolean }) => state,
};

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
// of them. Collapsed, it shows the icons alone.
export function Nav({ collapsed = false }: { collapsed?: boolean }) {
  const space = useSpace();
  const me = useMe();
  const area = useArea();
  const places =
    area === "settings" ? inSettings(me) : space ? inSpace(space.name) : [];
  if (places.length === 0) return null;
  return (
    <nav
      className={styles.nav}
      data-collapsed={collapsed || undefined}
      aria-label={area === "app" ? "Main" : "Settings"}
    >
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
    </nav>
  );
}
