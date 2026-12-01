import { useQuery } from "@tanstack/react-query";
import { clip } from "../lib/format.ts";
import { queryClient } from "../query.ts";
import { a2a } from "./a2a.ts";
import { api, ApiError, isLast, type TurnEvent } from "./client.ts";
import {
  readSession,
  readSessions,
  type SessionPage,
  take,
  useFeedReady,
} from "./feed.ts";
import { add, NOTHING, recorded, type Said } from "./items.ts";
import type {
  Acted,
  Answer,
  ApprovalRequest,
  Attachment,
  Limits,
  Session,
  Turn,
  Usage,
} from "./types.ts";

// A conversation is read and held over A2A: the session's agent is an agent
// of the protocol, the session is a context of it, and a turn is a task.
// The functions below that do so take the ID of the session's agent first.

// How many sessions or turns a list reads at a time.
const PAGE = 20;

const listKey = (agent: string) => ["sessions", agent, "list"];
const turnsKey = (session: string) => ["turns", session];

// The titles that the web UI gave sessions: after the first message, or as
// the harness suggested. A session that a person renamed here has false.
const given = new Map<string, string | false>();

// The longest title taken from a harness.
const SUGGESTED = 120;

// useSessionList reads an agent's sessions, newest first: one page, and the
// pages that olderSessions() added since. The feed keeps them up to date.
export function useSessionList(agent: string) {
  const ready = useFeedReady();
  return useQuery({
    queryKey: listKey(agent),
    queryFn: () => {
      // Read again as many as are shown, up to what one request returns.
      const shown = queryClient.getQueryData<SessionPage>(listKey(agent));
      return readSessions(agent, Math.max(shown?.sessions.length ?? 0, PAGE));
    },
    enabled: ready,
  });
}

// olderSessions reads the page after the listed sessions and appends it.
export async function olderSessions(agent: string): Promise<void> {
  const key = listKey(agent);
  const last = queryClient.getQueryData<SessionPage>(key)?.sessions.at(-1);
  if (!last) return;
  const older = await readSessions(agent, PAGE, { before: last.id });
  // The list may have been read again meanwhile and end elsewhere.
  queryClient.setQueryData<SessionPage>(key, (list) =>
    list?.sessions.at(-1)?.id === last.id
      ? { sessions: [...list.sessions, ...older.sessions], more: older.more }
      : list,
  );
}

// useSession reads a session. The feed keeps it up to date.
export function useSession(id: string) {
  const ready = useFeedReady();
  return useQuery({
    queryKey: ["session", id],
    queryFn: () => readSession(id),
    enabled: ready,
  });
}

// useTurns reads a session's newest turns, oldest first: one page, and the
// pages that olderTurns() added since. followTurn() keeps the turn that has
// not ended up to date.
export function useTurns(agent: string, session: string) {
  return useQuery({
    queryKey: turnsKey(session),
    queryFn: async () => {
      const turns = await a2a.turns(agent, session, PAGE);
      // A turn that has not ended keeps what its stream told, which is
      // newer than what it had said when the turns were read.
      const shown = queryClient.getQueryData<Turn[]>(turnsKey(session)) ?? [];
      const read = turns.reverse().map((turn) => {
        const told = shown.find((other) => other.id === turn.id);
        return turn.ended_at || !told
          ? turn
          : { ...turn, items: told.items, position: told.position };
      });
      // Keep the turns added while the turns were read.
      const last = read.at(-1)?.seq ?? 0;
      return [...read, ...shown.filter((turn) => turn.seq > last)];
    },
    // Read the turns when their session opens and not again on their own,
    // which would drop the older pages that were added.
    refetchOnMount: "always",
    staleTime: Infinity,
  });
}

// olderTurns reads the page before the shown turns and prepends it.
export async function olderTurns(
  agent: string,
  session: string,
): Promise<void> {
  const key = turnsKey(session);
  const first = queryClient.getQueryData<Turn[]>(key)?.[0];
  if (!first) return;
  const turns = await a2a.turns(agent, session, PAGE, first.seq);
  // The turns may have been read again meanwhile and begin elsewhere.
  queryClient.setQueryData<Turn[]>(key, (list) =>
    list?.[0]?.seq === first.seq ? [...turns.reverse(), ...list] : list,
  );
}

// startSession creates an agent's session with a title and caches it, so
// that its conversation opens without a wait. servers, if set, are the MCP
// servers that it starts with instead of the agent's.
export async function startSession(
  agent: string,
  title: string,
  servers?: string[],
): Promise<Session> {
  const session = await api.post<Session>(`/v1/agents/${agent}/sessions`, {
    title,
    ...(servers && { mcp_servers: servers }),
  });
  queryClient.setQueryData<Session>(["session", session.id], session);
  queryClient.setQueryData<Turn[]>(turnsKey(session.id), []);
  take(session);
  given.set(session.id, session.title);
  return session;
}

// renameSession sets the title that a person wrote.
export async function renameSession(id: string, title: string) {
  take(await api.patch<Session>("/v1/sessions/" + id, { title }));
  given.set(id, false);
}

// suggestTitle applies a title that a session's harness suggests. It never
// replaces a title that a person wrote: it applies only while the session
// has no title, or the one that the web UI gave.
export async function suggestTitle(id: string, title: unknown) {
  if (typeof title !== "string" || !title.trim()) return;
  const session = queryClient.getQueryData<Session>(["session", id]);
  const mine = given.get(id);
  if (!session || mine === false) return;
  if (session.title && session.title !== mine) return;
  const renamed = await api.patch<Session>("/v1/sessions/" + id, {
    title: clip(title, SUGGESTED),
  });
  take(renamed);
  given.set(id, renamed.title);
}

// setMcpServer turns one of the project's MCP servers on or off for a
// session's next turns. The cached session changes at once, and is read
// again if the API rejects the change.
export async function setMcpServer(
  session: Session,
  server: string,
  enabled: boolean,
): Promise<void> {
  const before = session.mcp_servers ?? [];
  const after = enabled
    ? [...before, server]
    : before.filter((other) => other !== server);
  queryClient.setQueryData<Session>(
    ["session", session.id],
    (read) => read && { ...read, mcp_servers: after },
  );
  try {
    take(
      await api.put<Session>(
        `/v1/sessions/${session.id}/mcp-servers/${server}`,
        { enabled },
      ),
    );
  } catch (error) {
    await rereadSession(session.id);
    throw error;
  }
}

// resetMcpServers resets a session to its agent's MCP servers.
export async function resetMcpServers(session: Session): Promise<void> {
  take(await api.delete<Session>(`/v1/sessions/${session.id}/mcp-servers`));
}

// endSession ends a session. Its sandbox is deleted with everything in it,
// and its attachments can no longer be downloaded. It fails with session_busy
// while one of the session's turns has not ended.
export async function endSession(id: string) {
  take(await api.delete<Session>("/v1/sessions/" + id));
}

// useLimits reads the installation's limits on files.
export function useLimits() {
  return useQuery({
    queryKey: ["limits"],
    queryFn: () => api.get<Limits>("/v1/limits"),
    staleTime: Infinity,
  });
}

// uploadAttachment uploads a file to attach to a message in the session, and
// returns the attachment. onProgress is called with the number of bytes
// sent.
export function uploadAttachment(
  session: string,
  file: File,
  onProgress?: (sent: number) => void,
): Promise<Attachment> {
  const name = encodeURIComponent(file.name);
  return api.upload<Attachment>(
    `/v1/sessions/${session}/attachments?name=${name}`,
    file,
    onProgress,
  );
}

// sendMessage sends a message to a session with the given attachment IDs, in
// order, and adds the turn that it starts to the cached turns.
export async function sendMessage(
  agent: string,
  session: string,
  text: string,
  attachments: string[] = [],
  action?: Acted,
): Promise<Turn> {
  const turn = await a2a.send(agent, session, text, attachments, action);
  // The session's update may have added the turn already.
  queryClient.setQueryData<Turn[]>(turnsKey(session), (list = []) =>
    list.some((other) => other.id === turn.id) ? list : [...list, turn],
  );
  return turn;
}

// saveAttachment downloads an attachment and has the browser save it under
// its name. A plain link would not work: the API serves the file only to an
// authenticated caller.
export async function saveAttachment(attachment: Attachment): Promise<void> {
  saveFile(
    attachment.name,
    await api.download("/v1/attachments/" + attachment.id),
  );
}

// saveFile has the browser save a file under a name.
export function saveFile(name: string, file: Blob) {
  const address = URL.createObjectURL(file);
  const link = document.createElement("a");
  link.href = address;
  link.download = name;
  link.click();
  // The browser has begun to save the file by now.
  setTimeout(() => URL.revokeObjectURL(address), 1000);
}

// stopTurn asks the agent to stop a turn, or takes the turn out of the
// queue, and caches the turn as it ended. The agent answers only once a
// running turn has ended, so the cached turn says at once that it was asked
// to stop.
export async function stopTurn(
  agent: string,
  session: string,
  id: string,
): Promise<void> {
  const change = (next: (turn: Turn) => Turn) =>
    queryClient.setQueryData<Turn[]>(turnsKey(session), (list) =>
      list?.map((turn) =>
        turn.id === id && !turn.ended_at ? next(turn) : turn,
      ),
    );
  const asked = new Date().toISOString();
  change((turn) => ({
    ...turn,
    cancel_requested_at: turn.cancel_requested_at ?? asked,
  }));
  try {
    const record = await a2a.cancel(agent, id);
    change(() => record);
  } catch (error) {
    // The turn ended by itself meanwhile.
    if (error instanceof ApiError && error.code === "turn_ended") {
      return readEnded(agent, session, id);
    }
    // The turn was not asked to stop after all.
    change((turn) =>
      turn.cancel_requested_at === asked
        ? { ...turn, cancel_requested_at: undefined }
        : turn,
    );
    throw error;
  }
}

// answerRequest answers a turn's approval request with one of its options.
// The turn's events report when the harness has the answer. It reports
// whether the turn still waited for an answer: a request takes one, and
// someone else may have given it.
export async function answerRequest(
  agent: string,
  turn: string,
  request: string,
  option: string,
): Promise<boolean> {
  return answered(turn, a2a.approve(agent, turn, request, option));
}

// answerSurface answers a surface that the turn's agent waits on. The turn's
// events report when the agent has the answer. It reports whether the turn
// still waited for an answer: someone else may have answered first.
export async function answerSurface(
  agent: string,
  turn: string,
  surface: string,
  answer: Answer,
): Promise<boolean> {
  return answered(turn, a2a.answer(agent, turn, surface, answer));
}

// answered reports whether the turn took the answer that was sent, and has
// the turn followed again from where it is then: its stream ended where it
// waited for the answer.
async function answered(turn: string, sent: Promise<Turn>): Promise<boolean> {
  try {
    await sent;
    return true;
  } catch (error) {
    // The turn waits for no answer any more.
    if (error instanceof ApiError && error.code === "unsupported_operation") {
      return false;
    }
    throw error;
  } finally {
    followers.get(turn)?.();
  }
}

// rereadSession reads a session and its turns again, after the API reported
// that the cached ones are out of date.
export function rereadSession(session: string): Promise<unknown> {
  return Promise.all([
    queryClient.invalidateQueries({ queryKey: ["session", session] }),
    queryClient.invalidateQueries({ queryKey: turnsKey(session) }),
  ]);
}

// joinTurn reads a turn that the session got after its turns were read, and
// appends it.
export async function joinTurn(
  agent: string,
  session: string,
  id: string,
): Promise<void> {
  const key = turnsKey(session);
  const turn = await a2a.turn(agent, id);
  const list = queryClient.getQueryData<Turn[]>(key);
  if (!list || list.some((other) => other.id === turn.id)) return;
  // If the turn is not the next one, others are missing too.
  if (turn.seq !== (list.at(-1)?.seq ?? 0) + 1) {
    return queryClient.invalidateQueries({ queryKey: key });
  }
  queryClient.setQueryData<Turn[]>(key, [...list, turn]);
}

// The turns that are followed, by their IDs, each with what looks at the
// turn again.
const followers = new Map<string, () => void>();

// Delays before a turn whose stream broke is followed again, in ms: longer
// each time, up to the last.
const RETRY = [1000, 2000, 5000, 15000];

// waiting returns the requests of a turn that wait for a person, as what the
// turn has said and done so far has them.
function waiting(said: Said) {
  const approvals = said.items.filter(
    (item) => item.type === "approval" && !item.outcome,
  );
  const surfaces = said.items.flatMap((item) =>
    item.type === "surface" && item.waiting ? [item.id] : [],
  );
  return { approvals: approvals as ApprovalRequest[], surfaces };
}

// followTurn follows a turn that has not ended. It keeps the cached turn as
// the turn's stream tells it: the turn as it is when the stream begins,
// with what the agent has said and done so far, and what its events add
// from then on. Once the turn ends, it replaces the cached turn with the
// turn's record. onTitle is called with a title that the harness suggests
// for the session. It returns a function that stops following.
//
// A stream ends where its turn waits for a person. The turn is followed
// again when it is looked at again: after an answer that was sent from here,
// and when its session has news of it. A stream that breaks, or that ends
// with a turn that neither has ended nor waits, begins again after a delay.
// If the agent refuses the stream, followTurn gives up with onError.
export function followTurn(
  agent: string,
  session: string,
  id: string,
  onError: (error: unknown) => void,
  onTitle?: (title: unknown) => void,
): () => void {
  const key = turnsKey(session);
  const change = (next: (turn: Turn) => Turn) =>
    queryClient.setQueryData<Turn[]>(key, (list) =>
      list?.map((turn) => (turn.id === id ? next(turn) : turn)),
    );
  const ended = () =>
    !!queryClient.getQueryData<Turn[]>(key)?.find((turn) => turn.id === id)
      ?.ended_at;
  let said = NOTHING;
  let close = () => {};
  // Whether a stream of the turn is open, and whether the turn was looked
  // at again since it opened.
  let open = false;
  let stale = false;
  // Whether the stream last told that the turn waits for a person.
  let waits = false;
  let broken = 0;
  let retry: ReturnType<typeof setTimeout> | undefined;
  const later = () => {
    retry = setTimeout(start, RETRY[Math.min(broken++, RETRY.length - 1)]);
  };

  function start() {
    clearTimeout(retry);
    open = true;
    stale = false;
    close = a2a.follow(agent, id, {
      onTurn: (told) => {
        broken = 0;
        said = recorded(told);
        waits = !!(told.approvals?.length || told.surfaces?.length);
        change((turn) =>
          // An ended turn's record has more than its stream tells.
          turn.ended_at
            ? turn
            : {
                ...told,
                items: said.items,
                // The agent may not have been asked to stop yet.
                cancel_requested_at:
                  told.cancel_requested_at ?? turn.cancel_requested_at,
              },
        );
      },
      onEvent: (event) => {
        broken = 0;
        if (event.type === "session.update") onTitle?.(event.data.title);
        const before = said;
        said = add(said, event.type, event.data);
        waits = ["approval.requested", "surface.waiting"].includes(event.type);
        const now = new Date().toISOString();
        change((turn) => {
          if (turn.ended_at) return turn;
          if (said === before) return advance(turn, event, now);
          return {
            // An agent that says or does something has received the message.
            ...advance(turn, { type: "turn.started", data: {} }, now),
            ...waiting(said),
            items: said.items,
          };
        });
        if (isLast(event.type)) readEnded(agent, session, id).catch(onError);
      },
      onEnd: () => {
        open = false;
        if (ended()) return;
        if (stale) start();
        else if (!waits) later();
      },
      onError: (error) => {
        open = false;
        if (!(error instanceof ApiError) || error.status >= 500) {
          later();
        } else if (error.code === "turn_ended") {
          // The turn ended before its stream could tell.
          readEnded(agent, session, id).catch(onError);
        } else {
          onError(error);
        }
      },
    });
  }

  const again = () => {
    if (open) stale = true;
    else start();
  };
  followers.set(id, again);
  start();
  return () => {
    clearTimeout(retry);
    close();
    if (followers.get(id) === again) followers.delete(id);
  };
}

// The reads of ended turns' records in progress.
const ending = new Map<string, Promise<void>>();

// readEnded replaces a cached turn that has ended with its record. Calls for
// the same turn share one read.
function readEnded(agent: string, session: string, id: string): Promise<void> {
  let reading = ending.get(id);
  if (!reading) {
    reading = a2a
      .turn(agent, id)
      .then((record) => {
        queryClient.setQueryData<Turn[]>(turnsKey(session), (list) =>
          list?.map((turn) => (turn.id === id ? record : turn)),
        );
      })
      .finally(() => ending.delete(id));
    ending.set(id, reading);
  }
  return reading;
}

// noteTurn applies a session's newest turn, as the project's stream reports
// it. A turn's events do not report when it leaves the queue, or that
// someone else asked it to stop; its session does. A turn only moves
// forward: what its events reported stays. A turn that is followed is looked
// at again: it may have gone on from where its stream ended.
export function noteTurn(
  agent: string,
  session: string,
  last: Turn,
): Promise<void> {
  const key = turnsKey(session);
  const list = queryClient.getQueryData<Turn[]>(key);
  const shown = list?.find((turn) => turn.id === last.id);
  if (!shown || shown.ended_at) return Promise.resolve();
  // The turn has ended before its events report it.
  if (last.ended_at) return readEnded(agent, session, last.id);
  queryClient.setQueryData<Turn[]>(key, (turns) =>
    turns?.map((turn) =>
      turn.id !== last.id || turn.ended_at
        ? turn
        : {
            ...turn,
            state: turn.state === "queued" ? last.state : turn.state,
            started_at: turn.started_at ?? last.started_at,
            cancel_requested_at:
              turn.cancel_requested_at ?? last.cancel_requested_at,
          },
    ),
  );
  followers.get(last.id)?.();
  return Promise.resolve();
}

// advance returns a turn after one of its lifecycle events. now is the
// current time, which these events do not carry.
export function advance(turn: Turn, event: TurnEvent, now: string): Turn {
  const ended = { ended_at: turn.ended_at ?? now };
  switch (event.type) {
    case "turn.queued":
      return { ...turn, position: Number(event.data.position) || 0 };
    case "turn.started":
      return {
        ...turn,
        state: "running",
        started_at: turn.started_at ?? now,
      };
    case "turn.completed":
      return {
        ...turn,
        ...ended,
        state: "completed",
        stop_reason: event.data.stop_reason as string | undefined,
        usage: event.data.usage as Usage | undefined,
      };
    case "turn.failed":
      return {
        ...turn,
        ...ended,
        state: "failed",
        failure: event.data as Turn["failure"],
      };
    case "turn.cancelled":
      return { ...turn, ...ended, state: "cancelled" };
    case "turn.expired":
      return { ...turn, ...ended, state: "expired" };
    default:
      return turn;
  }
}
