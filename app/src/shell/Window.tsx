import { useQuery } from "@tanstack/react-query";
import { Outlet, useRouter, useRouterState } from "@tanstack/react-router";
import { ChevronLeft } from "lucide-react";
import { useMemo } from "react";
import { agentsQuery } from "../surfaces/agents/queries.ts";
import { IconButton } from "../ui/IconButton.tsx";
import { PlumageContext, plumages } from "../ui/plumage.ts";
import { useSpaceEvents } from "./events.ts";
import { useNarrow } from "./narrow.ts";
import { useArea, useNearSpace, useVisits, VisitedProvider } from "./places.ts";
import { useApi, useSpace } from "./queries.ts";
import { Places } from "./Rail.tsx";
import rail from "./Rail.module.css";
import { Sidebar } from "./Sidebar.tsx";
import styles from "./Window.module.css";

// The window: the sidebar, and beside it what the address shows. A narrow
// one shows one thing at a time, over the places of the space: a page, the
// sessions, or a conversation, which has the whole of it.
export function Window() {
  useSpaceEvents();
  const narrow = useNarrow();
  const visited = useVisits();
  const listed = useListed();
  const chats = useArea() === "chat";
  const api = useApi();
  const space = useSpace()?.name ?? "";
  // Which bird each agent is, wherever it is named.
  const { data: agents } = useQuery({
    ...agentsQuery(api, space),
    enabled: space !== "",
  });
  const worn = useMemo(() => plumages(agents ?? []), [agents]);
  return (
    <VisitedProvider value={visited}>
      <PlumageContext value={worn}>
        <div className={styles.window} data-narrow={narrow || undefined}>
          {(!narrow || listed) && <Sidebar narrow={narrow} />}
          <main className={styles.work} hidden={listed}>
            <Outlet />
          </main>
          {narrow && (listed || !chats) && <Foot />}
        </div>
      </PlumageContext>
    </VisitedProvider>
  );
}

// Whether a narrow window shows the sessions in place of a conversation:
// the history remembers it, so that the way back leads to them.
function useListed() {
  const narrow = useNarrow();
  const chats = useArea() === "chat";
  const list = useRouterState({
    select: ({ location }) => !!location.state.list,
  });
  return narrow && chats && list;
}

function Foot() {
  const space = useNearSpace();
  const router = useRouter();
  if (!space) return null;
  return (
    <div className={rail.foot}>
      <Places
        space={space.name}
        onChat={() =>
          void router.navigate({
            to: "/s/$space/chat/new",
            params: { space: space.name },
            state: { list: true },
          })
        }
      />
    </div>
  );
}

// Goes from a conversation to the sessions, where the window is too narrow
// to show both.
export function ToSessions() {
  const narrow = useNarrow();
  const router = useRouter();
  if (!narrow) return null;
  return (
    <IconButton
      label="Sessions"
      glyph={ChevronLeft}
      onClick={() => void router.navigate({ to: ".", state: { list: true } })}
    />
  );
}
