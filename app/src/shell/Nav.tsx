import { Link } from "@tanstack/react-router";
import { Bird } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import styles from "./Nav.module.css";
import { useSpace } from "./queries.ts";

// What a space has, each at its address.
const surfaces = [
  { name: "Agents", to: "/s/$space/agents", glyph: Bird },
] as const;

// Leads to what the space of the address has. Collapsed, it shows the
// icons alone.
export function Nav({ collapsed = false }: { collapsed?: boolean }) {
  const space = useSpace();
  if (!space) return null;
  const params = { space: space.name };
  return (
    <nav
      className={styles.nav}
      data-collapsed={collapsed || undefined}
      aria-label="Main"
    >
      {surfaces.map(({ name, to, glyph }) =>
        collapsed ? (
          <Tooltip key={to} label={name} side="right">
            <Link to={to} params={params}>
              <Icon glyph={glyph} />
            </Link>
          </Tooltip>
        ) : (
          <Link key={to} to={to} params={params}>
            <Icon glyph={glyph} />
            {name}
          </Link>
        ),
      )}
    </nav>
  );
}
