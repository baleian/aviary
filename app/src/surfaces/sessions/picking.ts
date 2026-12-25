import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { busy, type Session } from "../../client/api.ts";
import { useApi, useMe } from "../../shell/queries.ts";
import { manages } from "../../shell/roles.ts";
import { keepSession } from "../chat/queries.ts";

// How many sessions are on their way to their end at once.
const atOnce = 6;

// What came of ending a session: it is on its way, it has ended, or why it
// has not.
type Came = "ending" | "ended" | Error;

export type Picking = ReturnType<typeof usePicking>;

// The sessions of a list that the person picks to end them together. Each is
// ended by a request of its own, so that one that cannot be leaves the others
// be, and tells why.
export function usePicking(space: string, listed: Session[]) {
  const api = useApi();
  const me = useMe();
  const queryClient = useQueryClient();
  const [on, turn] = useState(false);
  const [picked, pick] = useState<ReadonlySet<string>>(new Set());
  const [came, tell] = useState<ReadonlyMap<string, Came>>(new Map());
  // What is ended is what the person sees: none that has left the list.
  const able = listed.filter(
    (session) =>
      manages(me, session) &&
      !busy(session) &&
      came.get(session.id) !== "ended",
  );
  const chosen = able.filter(({ id }) => picked.has(id));

  const end = async () => {
    tell(new Map(chosen.map(({ id }) => [id, "ending"])));
    const left = chosen.values();
    const work = async () => {
      for (const { id } of left) {
        const what = await api.end(id).then(
          (ended): Came => {
            keepSession(queryClient, space, me, ended);
            return "ended";
          },
          (error: Error) => error,
        );
        // Not once the person has turned to something else.
        tell((now) => (now.has(id) ? new Map(now).set(id, what) : now));
      }
    };
    await Promise.all(Array.from({ length: atOnce }, work));
  };

  return {
    on,
    able,
    chosen,
    came,
    can: (session: Session) => able.includes(session),
    has: (session: Session) => picked.has(session.id),
    toggle: ({ id }: Session) =>
      pick((now) => {
        const next = new Set(now);
        if (!next.delete(id)) next.add(id);
        return next;
      }),
    toggleAll: () =>
      pick(
        new Set(chosen.length === able.length ? [] : able.map(({ id }) => id)),
      ),
    start: () => turn(true),
    stop: () => {
      turn(false);
      pick(new Set());
      tell(new Map());
    },
    end,
  };
}
