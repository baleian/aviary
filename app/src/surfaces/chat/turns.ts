import {
  type QueryClient,
  skipToken,
  useQueries,
  useQuery,
  useQueryClient,
  useSuspenseInfiniteQuery,
} from "@tanstack/react-query";
import { useCallback, useEffect, useState, useSyncExternalStore } from "react";
import { ApiError, type ItemPage, type Turn } from "../../client/api.ts";
import { blocked } from "../../client/turn.ts";
import { useApi, useTalk } from "../../shell/queries.ts";
import { paced } from "./paced.ts";
import { remainingItems, turnsQuery } from "./queries.ts";

const soughtKey = (session: string) => ["sought-turn", session];

// A turn that another panel had the conversation go to. One that is far
// before the turns that were read stays once the conversation is there.
interface Sought {
  id: string;
  seq: number;
  there?: boolean;
}

// Has the conversation of the session go to the turn, or to none any more.
export function seekTurn(client: QueryClient, session: string, turn?: Sought) {
  client.setQueryData<Sought | null>(soughtKey(session), turn ?? null);
}

// One that the conversation has gone to is over as the person leaves it.
export function useSoughtTurn(session: string): Sought | undefined {
  const client = useQueryClient();
  useEffect(
    () => () => {
      client.setQueryData<Sought | null>(soughtKey(session), (sought) =>
        sought?.there ? null : sought,
      );
    },
    [client, session],
  );
  return (
    useQuery<Sought | null>({
      queryKey: soughtKey(session),
      queryFn: skipToken,
    }).data ?? undefined
  );
}

// The turns of a session as the window has them, the oldest first: what
// the server has of them, read, and with what their streams tell of those
// that the window follows in its place, shown.
export function useTurns(session: string) {
  const api = useApi();
  const turns = useSuspenseInfiniteQuery(turnsQuery(api, session));
  const talk = useTalk();
  // A stream tells a turn piece by piece, hundreds of times a second, and
  // drawing the turns can take longer than a piece takes to come: they
  // are taken as all the pieces until then left them, at the pace of the
  // screen at most.
  const watch = useCallback(
    (changed: () => void) => {
      const { told, stop } = paced(changed);
      const leave = talk.subscribe(session, told);
      return () => {
        leave();
        stop();
      };
    },
    [talk, session],
  );
  const followed = useSyncExternalStore(watch, () => talk.turns(session));
  const read = turns.data.pages.flat().toReversed();
  const first = [
    ...read.map(
      (turn) => followed.find((other) => other.id === turn.id) ?? turn,
    ),
    ...followed.filter((turn) => !read.some((other) => other.id === turn.id)),
  ];
  const pages = useQueries({
    queries: first
      .filter((turn) => turn.next_item)
      .map((turn) => ({
        queryKey: ["turn-items", session, turn.id, turn.revision],
        queryFn: async ({ signal }: { signal: AbortSignal }) => {
          try {
            return await remainingItems(api, session, turn, signal);
          } catch (error) {
            // A superseded revision can never be fetched again. The live
            // subscription will supply the next one, with its own cursor.
            if (
              turn.state === "running" &&
              !turn.waiting &&
              !blocked(turn) &&
              error instanceof ApiError &&
              error.status === 412
            )
              return null;
            throw error;
          }
        },
        // A live task and its history can share an item revision but carry
        // different previews of the original user message.
        select: (page: ItemPage | null) =>
          page && {
            ...turn,
            ...page,
            excerpts: [
              ...(turn.excerpts ?? []).filter((ref) => !ref.item),
              ...(page.excerpts ?? []).filter((ref) => ref.item),
            ],
          },
        staleTime: Infinity,
        gcTime: 0,
        retry: false,
      })),
  });
  // Keep the last complete view of the running turn until all pages of
  // its next snapshot arrive. Never carry a pending question across revisions.
  const [previous, setPrevious] = useState<Turn>();
  const retries = new Map<string, () => void>();
  let page = 0;
  const shown = first.map((turn) => {
    if (!turn.next_item) return turn;
    const rest = pages[page++]!;
    if (rest.isError)
      retries.set(turn.id, () => {
        void rest.refetch();
        void turns.refetch();
      });
    if (
      !rest.data &&
      previous?.id === turn.id &&
      !turn.waiting &&
      !blocked(turn) &&
      (rest.isPending || rest.data === null)
    )
      return previous;
    return rest.data ?? turn;
  });
  const complete = shown.find(
    (turn) =>
      turn.state === "running" &&
      !blocked(turn) &&
      !turn.waiting &&
      !turn.next_item &&
      !!turn.items?.length,
  );
  if (
    complete?.id !== previous?.id ||
    complete?.revision !== previous?.revision ||
    // Live pieces have no record revision until the first snapshot.
    (complete?.revision === undefined && complete !== previous)
  )
    setPrevious(complete);
  return { turns, read, shown, followed, retries };
}
