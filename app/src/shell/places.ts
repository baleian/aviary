import { useRouterState } from "@tanstack/react-router";
import { createContext, useContext, useState } from "react";
import { useSpace, useSpaces } from "./queries.ts";

// A part of the app: the conversations of a space, the pages that manage the
// space, or the settings of the app.
type Area = "chat" | "console" | "settings";

function areaOf(pathname: string): Area {
  if (pathname.startsWith("/settings")) return "settings";
  return /^\/s\/[^/]+\/(?!chat(\/|$)).+/.test(pathname) ? "console" : "chat";
}

export function useArea(): Area {
  return useRouterState({
    select: ({ location: { pathname } }) => areaOf(pathname),
  });
}

// The places that a space has, one of which an address is at. What the
// agents connect to is one place, however many pages it has.
export type Place =
  "chat" | "overview" | "agents" | "sessions" | "connections" | undefined;

export function placeOf(pathname: string): Place {
  const [, place, page] =
    /^\/s\/[^/]+\/(chat|overview|agents|sessions|manage)(?:\/([^/]+))?/.exec(
      pathname,
    ) ?? [];
  if (place !== "manage") return place as Place;
  return page ? "connections" : undefined;
}

export function usePlace(): Place {
  return useRouterState({
    select: ({ location: { pathname } }) => placeOf(pathname),
  });
}

// The page of a space that an address is at, without what it shows of the
// space: every space has it. Not every space has a secret store, whose page
// is beside that of the model providers.
export function sectionOf(pathname: string): string | undefined {
  const section =
    /^\/s\/[^/]+\/(overview|sessions|agents|manage(?:\/[^/]+)?)(\/|$)/.exec(
      pathname,
    )?.[1];
  return section === "manage/secret-store" ? "manage/providers" : section;
}

// Where the person was last: the space, and in each space the chat, with
// the address at which they left it and that of the last session in it.
export interface Visited {
  space?: string;
  chats: ReadonlyMap<string, { left: string; session?: string }>;
}

const VisitedContext = createContext<Visited>({ chats: new Map() });
export const VisitedProvider = VisitedContext.Provider;

// Which going to the chat, or from the settings back to a space, takes the
// person back to.
export const useVisited = () => useContext(VisitedContext);

export function useVisits(): Visited {
  const [visited, visit] = useState<Visited>({ chats: new Map() });
  const at = useRouterState({ select: (state) => state.resolvedLocation });
  // An address that leads to nothing is not one to come back to.
  const found = useRouterState({
    select: ({ matches }) =>
      matches.every(({ status }) => status === "success"),
  });
  const named = at && /^\/s\/([^/]+)\/./.exec(at.pathname)?.[1];
  if (!named) return visited;
  const space = decodeURIComponent(named);
  const { chats } = visited;
  let chat = chats.get(space);
  const open = /^\/s\/[^/]+\/chat\/([^/]+)$/.exec(at.pathname)?.[1];
  if (open && found && chat?.left !== at.href) {
    const session = open === "new" ? chat?.session : at.href;
    chat = { left: at.href, session };
  }
  if (visited.space !== space || chats.get(space) !== chat)
    visit({ space, chats: chat ? new Map(chats).set(space, chat) : chats });
  return visited;
}

// The space whose places the window leads to: that of the address, or in
// the settings of the app the one that the person came from.
export function useNearSpace() {
  const spaces = useSpaces();
  const visited = useVisited();
  return (
    useSpace() ?? spaces.find(({ name }) => name === visited.space) ?? spaces[0]
  );
}
