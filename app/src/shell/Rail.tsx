import type { Dialog } from "@base-ui/react/dialog";
import {
  Link,
  linkOptions,
  type LinkOptions,
  useRouter,
} from "@tanstack/react-router";
import {
  Bird,
  ChartNoAxesColumn,
  History,
  type LucideIcon,
  MessageCircle,
  PanelLeftOpen,
  Plug,
} from "lucide-react";
import type { ComponentProps, MouseEvent } from "react";
import { useResponseCount } from "../surfaces/chat/queries.ts";
import {
  SessionFinder,
  type SessionSearch,
} from "../surfaces/chat/SessionFinder.tsx";
import { Icon } from "../ui/Icon.tsx";
import { IconButton } from "../ui/IconButton.tsx";
import { Tile } from "../ui/Logo.tsx";
import { type Place, useNearSpace, usePlace, useVisited } from "./places.ts";
import { useApi, useSpace } from "./queries.ts";
import styles from "./Rail.module.css";
import { useSettings } from "./settings.ts";
import { Who } from "./Who.tsx";

// The places of a space, each under its icon: at the side of the window, or
// along its foot where it is narrow. The chat leads to where the person left
// it, and elsewhere it says how many sessions wait for them. onChat is for
// the chat in place of that.
export function Places({
  space,
  onChat,
}: {
  space: string;
  onChat?: () => void;
}) {
  const at = usePlace();
  const { chats } = useVisited();
  const router = useRouter();
  const waiting = useResponseCount(
    useApi(),
    space,
    false,
    [],
    0,
    at !== "chat",
  );
  const toChat = (event: MouseEvent) => {
    if (event.button || event.metaKey || event.ctrlKey || event.shiftKey)
      return;
    const { left, session } = chats.get(space) ?? {};
    // In the chat it stays with the session, or goes back to it from a new
    // chat. Before there was one, the address leads to the newest.
    const to = at === "chat" ? session : left;
    if (!onChat && !to) return;
    event.preventDefault();
    if (onChat) onChat();
    else if (to !== router.state.location.href) router.history.push(to!);
  };
  const params = { space };
  const places: [Place, string, LucideIcon, LinkOptions][] = [
    [
      "chat",
      "Chat",
      MessageCircle,
      linkOptions({ to: "/s/$space/chat", params }),
    ],
    [
      "overview",
      "Overview",
      ChartNoAxesColumn,
      linkOptions({ to: "/s/$space/overview", params }),
    ],
    ["agents", "Agents", Bird, linkOptions({ to: "/s/$space/agents", params })],
    [
      "sessions",
      "Sessions",
      History,
      linkOptions({ to: "/s/$space/sessions", params }),
    ],
    [
      "connections",
      "Connections",
      Plug,
      linkOptions({ to: "/s/$space/manage/providers", params }),
    ],
  ];
  return (
    <nav className={styles.places} aria-label="Main">
      {places.map(([place, name, glyph, to]) => {
        const count = place === "chat" && waiting ? waiting : 0;
        return (
          <Link
            key={name}
            {...to}
            aria-label={count ? `${name}, ${count} need you` : name}
            aria-current={at === place ? "page" : undefined}
            data-on={at === place || undefined}
            onClick={place === "chat" ? toChat : undefined}
          >
            <Icon glyph={glyph} size={20} />
            <span>{name}</span>
            {count > 0 && <b>{count > 99 ? "99+" : count}</b>}
          </Link>
        );
      })}
    </nav>
  );
}

// The rail at the side of the window, which is there wherever the person
// is: the app, what finds a session, the places of the space, and the
// person. With expand, it brings back the sessions that were put away.
export function Rail({
  finder,
  expand,
}: {
  finder: Dialog.Handle<SessionSearch>;
  expand?: Pick<ComponentProps<"button">, "ref" | "onClick">;
}) {
  const space = useNearSpace();
  const here = useSpace();
  const [settings] = useSettings();
  return (
    <div
      className={styles.rail}
      // The rail is navy at night, whatever the theme.
      data-theme={settings.air === "night" ? "dark" : undefined}
    >
      <Link to="/" className={styles.app} aria-label="Aviary">
        <Tile />
      </Link>
      {expand && (
        <IconButton
          label="Expand sidebar"
          glyph={PanelLeftOpen}
          side="right"
          {...expand}
        />
      )}
      {here && <SessionFinder handle={finder} space={here.name} side="right" />}
      {space && <Places space={space.name} />}
      <Who />
    </div>
  );
}
