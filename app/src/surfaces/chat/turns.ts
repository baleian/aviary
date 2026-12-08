import { useSuspenseInfiniteQuery } from "@tanstack/react-query";
import { useSyncExternalStore } from "react";
import { useApi, useTalk } from "../../shell/queries.ts";
import { turnsQuery } from "./queries.ts";

// The turns of a session as the window has them, the oldest first: what
// the server has of them, read, and with what their streams tell of those
// that the window follows in its place, shown.
export function useTurns(session: string) {
  const turns = useSuspenseInfiniteQuery(turnsQuery(useApi(), session));
  const talk = useTalk();
  const followed = useSyncExternalStore(talk.subscribe, () =>
    talk.turns(session),
  );
  const read = turns.data.pages.flat().toReversed();
  const shown = [
    ...read.map(
      (turn) => followed.find((other) => other.id === turn.id) ?? turn,
    ),
    ...followed.filter((turn) => !read.some((other) => other.id === turn.id)),
  ];
  return { turns, read, shown };
}
