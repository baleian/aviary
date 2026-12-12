import { useMutation, useQueryClient } from "@tanstack/react-query";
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
  const turn = session.last_turn;
  return (
    session.sandbox !== undefined &&
    session.sandbox !== "lost" &&
    (!turn || (turn.state !== "queued" && turn.state !== "running"))
  );
}

// Forks a session, and opens the fork.
export function useFork(space: string) {
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  return useMutation({
    mutationFn: (session: Session) => api.fork(session.id),
    onSuccess: async (forked) => {
      keepSession(queryClient, space, me, forked);
      await navigate({
        to: "/s/$space/chat/$session",
        params: { space, session: forked.id },
      });
    },
  });
}
