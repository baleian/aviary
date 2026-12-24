import { useRouterState } from "@tanstack/react-router";
import { createContext, useContext, useEffect, useState } from "react";

// A part of the app: the conversations of a space, the console that
// manages the space, or the settings of the app.
export type Area = "chat" | "console" | "settings";

export function areaOf(pathname: string): Area {
  if (pathname.startsWith("/settings")) return "settings";
  return /^\/s\/[^/]+\/(?!chat(\/|$)).+/.test(pathname) ? "console" : "chat";
}

export function useArea(): Area {
  return useRouterState({
    select: ({ location: { pathname } }) => areaOf(pathname),
  });
}

// The page of the console that an address is at, without what it shows of
// the space: every space has it.
export function sectionOf(pathname: string): string | undefined {
  return /^\/s\/[^/]+\/(overview|sessions|agents|manage(?:\/(?:providers|mcp-servers))?)(\/|$)/.exec(
    pathname,
  )?.[1];
}

export type Places = ReadonlyMap<string, string>;
export const placeIn = (space: string, area: Area) => `${area} ${space}`;

const PlacesContext = createContext<Places>(new Map());
export const PlacesProvider = PlacesContext.Provider;
export const usePlaces = () => useContext(PlacesContext);

// Where the person was last in the chat and in the console of each space,
// which is where going from one to the other takes them back to.
export function useVisited(): Places {
  const [places] = useState(() => new Map<string, string>());
  const at = useRouterState({ select: (state) => state.resolvedLocation });
  useEffect(() => {
    const space = at && /^\/s\/([^/]+)\/./.exec(at.pathname)?.[1];
    if (space)
      places.set(
        placeIn(decodeURIComponent(space), areaOf(at.pathname)),
        at.href,
      );
  }, [places, at]);
  return places;
}
