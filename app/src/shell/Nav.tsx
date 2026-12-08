import { Link } from "@tanstack/react-router";
import { Bird } from "lucide-react";
import { Icon } from "../ui/Icon.tsx";
import styles from "./Nav.module.css";
import { useSpace } from "./queries.ts";

// Leads to what the space of the address has.
export function Nav() {
  const space = useSpace();
  if (!space) return null;
  return (
    <nav className={styles.nav} aria-label="Main">
      <Link to="/s/$space/agents" params={{ space: space.name }}>
        <Icon glyph={Bird} />
        Agents
      </Link>
    </nav>
  );
}
