import { Link, linkOptions, useRouter } from "@tanstack/react-router";
import { MessageCircle, SquareTerminal } from "lucide-react";
import type { MouseEvent } from "react";
import { useResponseCount } from "../surfaces/chat/queries.ts";
import { Icon } from "../ui/Icon.tsx";
import { Tooltip } from "../ui/Tooltip.tsx";
import styles from "./Parts.module.css";
import { type Area, placeIn, useArea, usePlaces } from "./places.ts";
import { useApi } from "./queries.ts";

// Goes between the two parts of a space, to where the person was last in
// each: its conversations, and the console that manages it. In the console
// the chat says how many sessions wait for the person.
export function Parts({
  space,
  collapsed,
}: {
  space: string;
  collapsed: boolean;
}) {
  const area = useArea();
  const places = usePlaces();
  const router = useRouter();
  const waiting = useResponseCount(
    useApi(),
    space,
    false,
    [],
    0,
    area === "console",
  );
  const back = (to: Area) => (event: MouseEvent) => {
    const place = places.get(placeIn(space, to));
    if (area === to || !place) return;
    if (event.button || event.metaKey || event.ctrlKey || event.shiftKey)
      return;
    event.preventDefault();
    router.history.push(place);
  };
  const parts = [
    {
      name: "Chat",
      area: "chat",
      glyph: MessageCircle,
      to: linkOptions({ to: "/s/$space/chat", params: { space } }),
      count: waiting,
    },
    {
      name: "Console",
      area: "console",
      glyph: SquareTerminal,
      to: linkOptions({ to: "/s/$space/overview", params: { space } }),
      count: undefined,
    },
  ] as const;
  return (
    <nav
      className={styles.parts}
      data-collapsed={collapsed || undefined}
      aria-label="Parts of the space"
    >
      {parts.map(({ name, area: part, glyph, to, count }) => {
        const says = count ? `${name}, ${count} need you` : name;
        const link = (
          <Link
            {...to}
            key={name}
            aria-label={says}
            aria-current={area === part ? "true" : undefined}
            data-on={area === part || undefined}
            onClick={back(part)}
          >
            {collapsed ? <Icon glyph={glyph} /> : name}
            {!!count && <b>{count > 99 ? "99+" : count}</b>}
          </Link>
        );
        return collapsed ? (
          <Tooltip key={name} label={says} side="right">
            {link}
          </Tooltip>
        ) : (
          link
        );
      })}
    </nav>
  );
}
