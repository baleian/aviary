import { useSuspenseInfiniteQuery } from "@tanstack/react-query";
import { useCallback, useSyncExternalStore } from "react";
import { useApi, useTalk } from "../../shell/queries.ts";
import { paced } from "./paced.ts";
import { turnsQuery } from "./queries.ts";

// The turns of a session as the window has them, the oldest first: what
// the server has of them, read, and with what their streams tell of those
// that the window follows in its place, shown.
export function useTurns(session: string) {
  const turns = useSuspenseInfiniteQuery(turnsQuery(useApi(), session));
  const talk = useTalk();
  // A stream tells a turn piece by piece, hundreds of times a second, and
  // drawing the turns can take longer than a piece takes to come: they
  // are taken as all the pieces until then left them, at the pace of the
  // screen at most.
  const watch = useCallback(
    (changed: () => void) => {
      const { told, stop } = paced(changed);
      const leave = talk.subscribe(told);
      return () => {
        leave();
        stop();
      };
    },
    [talk],
  );
  const followed = useSyncExternalStore(watch, () => talk.turns(session));
  const read = turns.data.pages.flat().toReversed();
  const shown = [
    ...read.map(
      (turn) => followed.find((other) => other.id === turn.id) ?? turn,
    ),
    ...followed.filter((turn) => !read.some((other) => other.id === turn.id)),
  ];
  return { turns, read, shown, followed };
}
