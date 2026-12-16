import {
  type MutationState,
  useMutation,
  useMutationState,
  useQueryClient,
} from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import type { Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { keepSession } from "./queries.ts";

// Whether the session forks now: one that goes on, has a sandbox and no turn
// that goes on, or one that has ended while its snapshot is kept. Whoever
// reads a session may fork it.
export function forkable(session: Session): boolean {
  if (session.ended_at) {
    return (
      session.snapshot_until !== undefined &&
      Date.parse(session.snapshot_until) > Date.now()
    );
  }
  if (session.waiting_turn_id) return false;
  const turn = session.last_turn;
  return (
    session.sandbox !== undefined &&
    session.sandbox !== "lost" &&
    (!turn || (turn.state !== "queued" && turn.state !== "running"))
  );
}

// The title that the app gives a fork of the session: the session's after
// "(fork) ", in the 200 characters that a title may have.
export function forkTitle(session: Session): string {
  return [...`(fork) ${session.title ?? ""}`.trimEnd()].slice(0, 200).join("");
}

// What tells forks apart from the app's other mutations.
const forking = ["fork"];

// Forks a session. The fork shows at once, at the session's address after
// "fork", where the fork takes its place once the server has made it.
export function useFork(space: string) {
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return useMutation({
    mutationKey: forking,
    mutationFn: (session: Session) => api.fork(session.id, forkTitle(session)),
    onMutate: (session) =>
      void navigate({
        to: "/s/$space/chat/$session/fork",
        params: { space, session: session.id },
      }),
    onSuccess: (forked) => keepSession(queryClient, space, me, forked),
  });
}

// The sessions that the app forks now, until the server has made their
// forks, wherever in the app each fork began.
export function useForking(): Session[] {
  return useMutationState({
    filters: { mutationKey: forking, status: "pending" },
    select: (mutation) => mutation.state.variables as Session,
  });
}

// The newest fork of the session that the app asked for, while the app
// remembers it: whether it goes on, the fork once it is made, and why it was
// not if it failed.
export function useForkOf(
  id: string,
): MutationState<Session, Error, Session> | undefined {
  return useMutationState({
    filters: {
      mutationKey: forking,
      predicate: (mutation) =>
        (mutation.state.variables as Session | undefined)?.id === id,
    },
    select: (mutation) =>
      mutation.state as MutationState<Session, Error, Session>,
  }).at(-1);
}
