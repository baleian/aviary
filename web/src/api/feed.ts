import { useEffect, useEffectEvent, useSyncExternalStore } from "react";
import { queryClient } from "../query.ts";
import { api } from "./client.ts";
import type { Session } from "./types.ts";

// The feed keeps a project's cached sessions up to date. It follows the
// project's change stream and writes each changed session into the query
// cache.
//
// The stream does not replay earlier changes, so sessions are read once the
// stream is open, and read again each time it reopens.

// A page of an agent's sessions, newest first, and whether the agent has
// older ones.
export interface SessionPage {
  sessions: Session[];
  more: boolean;
}

// The most sessions that the API lists at once.
const LISTED = 100;

// The latest version of each session that the stream reported, and when, as
// a counter that grows with each report.
const told = new Map<string, { session: Session; at: number }>();
let clock = 0;
// Whether sessions can be read without missing a change: the stream is
// open, or cannot be opened.
let ready = false;
const listeners = new Set<() => void>();

function setReady(value: boolean) {
  ready = value;
  for (const listener of listeners) listener();
}

// take writes a session into the query cache: into its agent's lists that
// have it, and at the top of those that it is newer than. A list that lacks
// an older session gets it with its page.
export function take(session: Session) {
  told.set(session.id, { session, at: ++clock });
  // Update the session's own query only if it was loaded.
  queryClient.setQueryData<Session>(["session", session.id], (read) =>
    read ? session : read,
  );
  queryClient.setQueriesData<SessionPage>(
    { queryKey: ["sessions", session.agent_id] },
    (page) => {
      if (!page) return page;
      const list = page.sessions;
      if (list.some((other) => other.id === session.id)) {
        const sessions = list.map((other) =>
          other.id === session.id ? session : other,
        );
        return { ...page, sessions };
      }
      return !list.length || session.id > list[0].id
        ? { ...page, sessions: [session, ...list] }
        : page;
    },
  );
}

// readSessions reads up to count of an agent's sessions that the caller may
// read, or with mine only the caller's own, newest first: the newest, or
// those before the session with the ID before. A session that changes while
// they are read is returned as the stream reported it, which is newer, and a
// session created meanwhile is included, whoever created it.
export async function readSessions(
  agent: string,
  count: number,
  { before, mine }: { before?: string; mine?: boolean } = {},
): Promise<SessionPage> {
  const since = clock;
  // Ask for one more than is returned, to tell whether there are older ones.
  const limit = Math.min(count + 1, LISTED);
  const { sessions } = await api.get<{ sessions: Session[] }>(
    `/v1/agents/${agent}/sessions?limit=${limit}` +
      (before ? `&before=${before}` : "") +
      (mine ? "&mine=true" : ""),
  );
  const newer = [...told.values()].filter((each) => each.at > since);
  let read = sessions.map(
    (session) =>
      newer.find((each) => each.session.id === session.id)?.session ?? session,
  );
  if (!before) {
    const newest = sessions[0]?.id ?? "";
    const created = newer
      .map((each) => each.session)
      .filter((session) => session.agent_id === agent && session.id > newest)
      .sort((a, b) => (a.id < b.id ? 1 : -1));
    read = [...created, ...read];
  }
  return { sessions: read.slice(0, limit - 1), more: read.length >= limit };
}

// readSession reads a session. If the session changes while it is read, it
// is returned as the stream reported it, which is newer.
export async function readSession(id: string): Promise<Session> {
  const since = clock;
  const session = await api.get<Session>("/v1/sessions/" + id);
  const newer = told.get(id);
  return newer && newer.at > since ? newer.session : session;
}

// useFeed follows the changes of the project with the ID, if it is set.
// onChange is called with each changed session after the cache has it.
export function useFeed(
  project: string | undefined,
  onChange?: (session: Session) => void,
) {
  const tell = useEffectEvent((session: Session) => {
    take(session);
    onChange?.(session);
  });
  useEffect(() => {
    if (!project) return;
    let opened = false;
    const stop = api.changes(project, {
      onSession: tell,
      onOpen: () => {
        if (opened) {
          void queryClient.invalidateQueries({ queryKey: ["sessions"] });
          void queryClient.invalidateQueries({ queryKey: ["session"] });
        }
        opened = true;
        setReady(true);
      },
      // Without the stream, the web UI shows what it loads, without live
      // updates.
      onError: () => setReady(true),
    });
    return () => {
      stop();
      told.clear();
      setReady(false);
    };
  }, [project]);
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

// useFeedReady reports whether the sessions of the project can be read
// without missing a change.
export function useFeedReady(): boolean {
  return useSyncExternalStore(subscribe, () => ready);
}
