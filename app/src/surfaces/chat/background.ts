import {
  type InfiniteData,
  infiniteQueryOptions,
  type QueryClient,
  queryOptions,
  skipToken,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { useEffect, useRef } from "react";
import {
  type Api,
  pageSize,
  type SessionWork,
  type Turn,
  type Work,
  type WorkApproval,
  type WorkEvent,
  workOf,
} from "../../client/api.ts";
import {
  addressed,
  continued,
  joined,
  recent,
  type Stretch,
  type Told,
  toldBy,
} from "../../client/work.ts";
import { useApi } from "../../shell/queries.ts";
import { usePast } from "../../ui/now.ts";

const openKey = (session: string) => ["background", session];
const endedKey = (session: string) => ["ended-work", session];
const heardKey = (session: string) => ["output", session];
const eventsKey = (session: string, work: string) => [
  "work-events",
  session,
  work,
];

// The last responses that the agent began by itself after a turn, in order,
// and whether there are some before them.
export interface FollowUps {
  works: readonly Work[];
  earlier: boolean;
}

// What goes on in a session beside its turns, as the window has it: its open
// requests, its work that goes on or that ended since, and what followed each
// of its turns.
export interface Beside extends Omit<SessionWork, "response"> {
  followUps: Readonly<Record<string, FollowUps>>;
}
const none: Beside = { work: [], approvals: [], followUps: {} };

const inOrder = (a: { id: string }, b: { id: string }) =>
  a.id < b.id ? -1 : 1;
const responses = (followUps: Beside["followUps"]) =>
  Object.values(followUps).flatMap(({ works }) => works);

// What goes on with the answer of the turn, of what followed it: the first
// follow-ups, as long as they are of the turn's own work. One after another
// that is not would seem to go on with that.
export function goingOn(turn: Turn, all?: FollowUps): readonly Work[] {
  if (!all || turn.state !== "completed") return [];
  const end = all.works.findIndex((work) => !work.continues);
  return end < 0 ? all.works : all.works.slice(0, end);
}

// What is known of work that ended without its harness saying how.
export function unsure(work: Work): string {
  return work.stop_reason === "out_of_memory"
    ? "Out of memory"
    : "Outcome unknown";
}

// What a work is called: a command as it was run, and a subagent as its
// harness names it.
export function nameOf(work: Work): string {
  return (
    work.title?.trim() ||
    work.description?.trim() ||
    (work.kind === "terminal" ? "Command" : "Subagent")
  );
}

// Whether the work can be asked to stop: again too, if it did not in the
// time that the harness had.
export function useStoppable(work: Work): boolean {
  const late = usePast(work.cancel?.at, work.cancel?.confirm_by);
  return !work.ended_at && !!work.cancellable && (!work.cancel || late);
}

// What goes on in the session beside its turns, as its stream told last.
export function useBackground(session: string): Beside {
  return (
    useQuery<Beside>({ queryKey: openKey(session), queryFn: skipToken }).data ??
    none
  );
}

// The session's commands and subagents that have ended, the last first, a
// page at a time.
export const endedQuery = (api: Api, session: string) =>
  infiniteQueryOptions({
    queryKey: endedKey(session),
    queryFn: ({ pageParam, signal }) =>
      api.endedWork(session, pageParam, signal),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: ({ work }) =>
      work.length === pageSize.work ? work.at(-1)!.id : undefined,
  });

// Keeps what goes on in the session as its stream tells it when it begins.
// What ended while no stream told it is read again.
export function keepBackground(
  client: QueryClient,
  session: string,
  { response, ...told }: SessionWork,
) {
  const { work, followUps } =
    client.getQueryData<Beside>(openKey(session)) ?? none;
  // One that is new to the window can have come after others that no stream
  // told of, and one that went on has ended if it is not the last any more.
  // The turns have them all, if they still have the turn that it followed.
  const read = client.getQueryData<InfiniteData<Turn[]>>(["turns", session]);
  const missed =
    !!read?.pages
      .flat()
      .flatMap(({ id }) => followUps[id]?.works ?? [])
      .some((one) => !one.ended_at && one.id !== response?.id) ||
    (!!response && !responses(followUps).some(({ id }) => id === response.id));
  client.setQueryData<Beside>(openKey(session), {
    ...told,
    work: once([...told.work, ...work.filter((one) => one.ended_at)]),
    followUps: response ? withResponse(followUps, response) : followUps,
  });
  if (missed) void client.invalidateQueries({ queryKey: ["turns", session] });
  void client.invalidateQueries({ queryKey: endedKey(session) });
  heard(client, session);
}

// What followed the turns with another response, or with one of them as it is
// now. One that has ended does not change.
function withResponse(
  all: Beside["followUps"],
  one: Work,
): Beside["followUps"] {
  const turn = one.turn_id!;
  const { works, earlier } = all[turn] ?? { works: [], earlier: false };
  const had = works.find(({ id }) => id === one.id);
  if (had?.ended_at) return all;
  const others = works.filter((other) => other !== had);
  return {
    ...all,
    [turn]: {
      works: [...others, { ...had, ...one }].sort(inOrder),
      earlier,
    },
  };
}

// Keeps what followed the turns, which were read with the last of it, and
// returns the turns alone.
export function keepFollowUps(
  client: QueryClient,
  session: string,
  read: readonly Turn[],
): Turn[] {
  client.setQueryData<Beside>(openKey(session), (was = none) => {
    const followUps = { ...was.followUps };
    for (const { id, follow_ups, earlier_follow_ups } of read) {
      if (!follow_ups?.length) continue;
      const last = { works: follow_ups, earlier: !!earlier_follow_ups };
      followUps[id] = followUps[id] ? withRead(followUps[id], last) : last;
    }
    return { ...was, followUps };
  });
  return read.map(
    ({ follow_ups: _last, earlier_follow_ups: _more, ...turn }) => turn,
  );
}

// What the window has with what was read, which has the last ones, but may be
// older than what the stream told meanwhile.
function withRead(had: FollowUps, read: FollowUps): FollowUps {
  const known = new Map(had.works.map((one) => [one.id, one]));
  const first = read.works[0]!.id;
  const last = read.works.at(-1)!.id;
  // Without the first of those read, some before it may be missing.
  const before = known.has(first)
    ? had.works.filter(({ id }) => id < first)
    : [];
  return {
    works: [
      ...before,
      ...read.works.map((one) => {
        const was = known.get(one.id);
        return one.ended_at && !was?.ended_at ? one : { ...one, ...was };
      }),
      ...had.works.filter(({ id }) => id > last),
    ],
    earlier: before.length > 0 ? had.earlier : read.earlier,
  };
}

// Keeps what followed the turn before the response, which was the first that
// the window had when it was read.
export function keepEarlier(
  client: QueryClient,
  session: string,
  turn: string,
  before: string,
  read: FollowUps,
) {
  client.setQueryData<Beside>(openKey(session), (was = none) => {
    const had = was.followUps[turn];
    if (had?.works[0]?.id !== before) return was;
    const all = { ...read, works: [...read.works, ...had.works] };
    return { ...was, followUps: { ...was.followUps, [turn]: all } };
  });
}

// Nothing goes on in a session that has ended.
export function endBackground(client: QueryClient, session: string) {
  const { tracked } = client.getQueryData<Beside>(openKey(session)) ?? none;
  keepBackground(client, session, { tracked, work: [], approvals: [] });
}

// Keeps a work of the session as it is now.
export function keepWork(client: QueryClient, session: string, work: Work) {
  client.setQueryData<Beside>(openKey(session), (was = none) =>
    work.kind === "response"
      ? { ...was, followUps: withResponse(was.followUps, work) }
      : { ...was, work: once([work, ...was.work]) },
  );
}

// Each work once, as the first of the list has it: what goes on in the order
// in which it began, and then what ended, the last first.
export function once(all: readonly Work[]): Work[] {
  const each = new Map<string, Work>();
  for (const work of all) if (!each.has(work.id)) each.set(work.id, work);
  const end = ({ ended_at }: Work) => (ended_at ? Date.parse(ended_at) : NaN);
  return [...each.values()].sort((a, b) => {
    if (!a.ended_at !== !b.ended_at) return a.ended_at ? 1 : -1;
    const began = a.id < b.id ? -1 : 1;
    return a.ended_at ? end(b) - end(a) || -began : began;
  });
}

// Keeps a request of the session as it is now, until it is closed.
export function keepApproval(
  client: QueryClient,
  session: string,
  approval: WorkApproval,
) {
  client.setQueryData<Beside>(openKey(session), (was = none) => {
    const others = was.approvals.filter((other) => other.id !== approval.id);
    return {
      ...was,
      approvals: approval.outcome
        ? others
        : [...others, approval].sort(inOrder),
    };
  });
}

// Counts that the session's work has more events: what shows some of them
// reads on.
export function heard(client: QueryClient, session: string) {
  client.setQueryData<number>(heardKey(session), (count = 0) => count + 1);
}

// Stops a work of the session, or answers one of its requests. What the
// server answers is as old as its request: the stream may have told since
// that the work ended, or that the request is closed.
export function useWorkActions(session: string) {
  const api = useApi();
  const client = useQueryClient();
  const now = () => client.getQueryData<Beside>(openKey(session)) ?? none;
  return {
    stop: async (work: Work) => {
      const asked = await api.cancelWork(session, work.id);
      const { work: all, followUps } = now();
      if (
        [...all, ...responses(followUps)].some(
          (other) => other.id === asked.id && !other.ended_at,
        )
      ) {
        keepWork(client, session, asked);
      }
    },
    answer: async (approval: string, option: string) => {
      const answered = await api.answerApproval(session, approval, option);
      if (now().approvals.some((other) => other.id === answered.id)) {
        keepApproval(client, session, answered);
      }
    },
  };
}

// The requests of a session that no turn waits for, with the work that
// asks, where the session itself is not open.
export const approvalsQuery = (api: Api, session: string) =>
  queryOptions({
    queryKey: ["waiting", session, "background"],
    queryFn: ({ signal }) => api.work(session, signal),
  });

// What the events of a command tell of it, beside what it printed.
export interface Command {
  // As a list of work does not have it if it is long.
  command?: string;
  cwd?: string;
  exitStatus?: { exitCode?: number | null; signal?: string | null } | null;
}

// What a window has of a work's events, and what they come to: what an
// agent said and did, or of a command, what is known beside its output.
export interface Read extends Told {
  stretches: readonly Stretch[];
  command: Command;
  // How much the server had told of when they were read, and whether the
  // work had ended by then, when there are no more after them.
  heard?: number;
  whole: boolean;
}

function readBy(told: Told, work: Work, was?: Read, count?: number): Read {
  const terminal = work.kind === "terminal";
  const all = was ? joined(was, told) : told;
  return {
    ...(terminal ? recent(all) : all),
    command: commandIn(told.events, was?.command),
    stretches: terminal
      ? []
      : continued(was?.stretches ?? [], told.events, work.subagent_id),
    heard: count,
    whole: work.ended_at !== undefined,
  };
}

function commandIn(events: readonly WorkEvent[], was: Command = {}): Command {
  return events.reduce((known, { type, data }) => {
    if (type !== "terminal.update") return known;
    const { command, cwd, exitStatus } = data as Command;
    return {
      command: command ?? known.command,
      cwd: cwd ?? known.cwd,
      exitStatus: exitStatus ?? known.exitStatus,
    };
  }, was);
}

function known(command: Command): Command {
  return Object.fromEntries(
    Object.entries(command).filter(([, value]) => value != null),
  );
}

// The events of the work, once they are wanted: the last of them, and those
// that come while it goes on, which are read when the server says that there
// are more, one request at a time. earlier reads those before them, and whole
// reads what the list left out of one of them.
export function useWorkEvents(session: string, work: Work, wanted = true) {
  const api = useApi();
  const client = useQueryClient();
  const queryKey = eventsKey(session, work.id);
  const over = work.ended_at !== undefined;
  const count = useQuery({
    queryKey: heardKey(session),
    queryFn: skipToken as typeof skipToken | (() => number),
    // What has ended is read once more, whatever else goes on.
    select: (count) => (over ? undefined : count),
  }).data;
  const given = work.events;
  const { data, error, isFetching, refetch } = useQuery<Read>({
    queryKey,
    queryFn: async ({ signal }) => {
      for (;;) {
        const was = client.getQueryData<Read>(queryKey);
        const page = await api.workEvents(
          session,
          work.id,
          was?.last === undefined ? {} : { after: was.last },
          signal,
        );
        // Earlier events may have been read meanwhile.
        const now = client.getQueryData<Read>(queryKey);
        const told = toldBy(page, workOf(session, work.id));
        if (was?.last === undefined || !now) {
          return readBy(told, work, undefined, count);
        }
        const read = readBy({ ...told, earlier: false }, work, now, count);
        if (!page.more) return read;
        client.setQueryData(queryKey, { ...read, whole: false });
      }
    },
    enabled: false,
    structuralSharing: false,
    initialData:
      given && (() => readBy(toldBy(given, workOf(session, work.id)), work)),
  });
  const due =
    wanted && (!data || (!data.whole && (over || data.heard !== count)));
  // A failed request is made again once there is more to read.
  const tried = useRef<{ count?: number; over: boolean }>(undefined);
  useEffect(() => {
    if (!due || isFetching) return;
    const same = tried.current?.count === count && tried.current?.over === over;
    if (error && same) return;
    tried.current = { count, over };
    void refetch();
  }, [due, isFetching, error, refetch, count, over]);

  return {
    read: data,
    error: data ? undefined : error,
    retry: () => void refetch(),
    earlier: async () => {
      const { first } = client.getQueryData<Read>(queryKey) ?? {};
      if (first === undefined) return;
      const page = await api.workEvents(session, work.id, { before: first });
      client.setQueryData<Read>(queryKey, (now) => {
        if (!now || now.first !== first) return now;
        const all = joined(toldBy(page, workOf(session, work.id)), now);
        return {
          ...now,
          ...all,
          command: { ...commandIn(page.events), ...known(now.command) },
          stretches:
            work.kind === "terminal"
              ? []
              : continued([], all.events, work.subagent_id),
        };
      });
    },
    whole: async (seq: number) => {
      const event = addressed(
        await api.workEvent(session, work.id, seq),
        workOf(session, work.id),
      );
      client.setQueryData<Read>(queryKey, (now) => {
        if (!now) return now;
        const events = now.events.map((other): WorkEvent => {
          if (other.seq !== seq) return other;
          // Nothing is left out of these fields any more.
          const fields = Object.keys(other.omitted ?? {});
          return {
            ...event,
            omitted: Object.fromEntries(fields.map((field) => [field, 0])),
          };
        });
        return {
          ...now,
          events,
          stretches: continued([], events, work.subagent_id),
        };
      });
    },
  };
}
