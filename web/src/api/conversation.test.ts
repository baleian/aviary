// @vitest-environment happy-dom
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { queryClient } from "../query.ts";
import { a2a } from "./a2a.ts";
import { api, ApiError, type TurnEvent } from "./client.ts";
import {
  advance,
  answerRequest,
  answerSurface,
  endSession,
  followTurn,
  joinTurn,
  noteTurn,
  olderSessions,
  olderTurns,
  renameSession,
  rereadSession,
  saveAttachment,
  sendMessage,
  startSession,
  stopTurn,
  suggestTitle,
  uploadAttachment,
  useTurns,
} from "./conversation.ts";
import type { SessionPage } from "./feed.ts";
import type { Session, Turn } from "./types.ts";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  queryClient.clear();
});

// answering stubs api.get and returns a function that answers the next
// request.
function answering() {
  let answer!: (body: unknown) => void;
  vi.spyOn(api, "get").mockReturnValue(
    new Promise((resolve) => {
      answer = resolve;
    }),
  );
  return (body: unknown) => answer(body);
}

// reading stubs the request of A2A for a session's turns, or for one turn,
// and returns a function that answers the next request.
function reading<Read extends "turns" | "turn">(what: Read) {
  type Answer = Awaited<ReturnType<(typeof a2a)[Read]>>;
  let answer!: (read: Answer) => void;
  const pending = new Promise<Answer>((resolve) => {
    answer = resolve;
  });
  vi.spyOn(a2a, what).mockReturnValue(pending as never);
  return answer;
}

const TURNS = ["turns", "s1"];
const turn = (seq: number, more: Partial<Turn> = {}) =>
  ({ id: "t" + seq, seq, ...more }) as Turn;
const seqs = () =>
  queryClient.getQueryData<Turn[]>(TURNS)!.map((each) => each.seq);

it("adds earlier turns before the turns that they were read for", async () => {
  queryClient.setQueryData(TURNS, [turn(21), turn(22)]);
  let answer = reading("turns");
  let read = olderTurns("a1", "s1");
  expect(a2a.turns).toHaveBeenCalledWith("a1", "s1", 20, 21);
  answer([turn(20), turn(19)]);
  await read;
  expect(seqs()).toEqual([19, 20, 21, 22]);

  // The turns are read again while the earlier ones are loading.
  answer = reading("turns");
  read = olderTurns("a1", "s1");
  queryClient.setQueryData(TURNS, [turn(41), turn(42)]);
  answer([turn(18), turn(17)]);
  await read;
  expect(seqs()).toEqual([41, 42]);
});

const LIST = ["sessions", "a1", "list"];
const session = (id: string) => ({ id, agent_id: "a1" }) as Session;
const listed = () => {
  const page = queryClient.getQueryData<SessionPage>(LIST)!;
  return [page.sessions.map((each) => each.id), page.more];
};

it("adds older sessions after the sessions that they were read for", async () => {
  queryClient.setQueryData<SessionPage>(LIST, {
    sessions: [session("s9"), session("s8")],
    more: true,
  });
  let answer = answering();
  let read = olderSessions("a1");
  expect(api.get).toHaveBeenCalledWith(
    "/v1/agents/a1/sessions?limit=21&before=s8",
  );
  answer({ sessions: [session("s7"), session("s6")] });
  await read;
  expect(listed()).toEqual([["s9", "s8", "s7", "s6"], false]);

  // The list is read again while the older ones are loading.
  answer = answering();
  read = olderSessions("a1");
  queryClient.setQueryData<SessionPage>(LIST, {
    sessions: [session("s9"), session("s8")],
    more: true,
  });
  answer({ sessions: [session("s5")] });
  await read;
  expect(listed()).toEqual([["s9", "s8"], true]);
});

it("adds a turn that the session got to the turns that were read", async () => {
  queryClient.setQueryData(TURNS, []);
  const invalidate = vi
    .spyOn(queryClient, "invalidateQueries")
    .mockResolvedValue();
  const join = async (seq: number) => {
    const answer = reading("turn");
    const joined = joinTurn("a1", "s1", "t" + seq);
    expect(a2a.turn).toHaveBeenCalledWith("a1", "t" + seq);
    answer(turn(seq));
    await joined;
  };
  await join(1);
  await join(2);
  // A turn that is already there is left alone.
  await join(2);
  await join(1);
  expect(seqs()).toEqual([1, 2]);
  expect(invalidate).not.toHaveBeenCalled();

  // If other turns are missing too, all are read again.
  await join(5);
  expect(seqs()).toEqual([1, 2]);
  expect(invalidate).toHaveBeenCalledWith({ queryKey: TURNS });
});

const NOW = "2026-11-22T10:00:05.000Z";
const event = (
  type: string,
  data: Record<string, unknown> = {},
): TurnEvent => ({
  type,
  data,
});

it("says where a turn is after each event that tells it", () => {
  const queued = turn(1, { state: "queued" });
  expect(advance(queued, event("turn.queued", { position: 2 }), NOW)).toEqual({
    ...queued,
    position: 2,
  });
  expect(advance(queued, event("turn.started"), NOW)).toEqual({
    ...queued,
    state: "running",
    started_at: NOW,
  });
  const running = turn(1, { state: "running", started_at: "earlier" });
  // A time that the turn already has is kept.
  expect(advance(running, event("turn.started"), NOW)).toEqual(running);
  const ended = { ...running, ended_at: "later" };
  expect(advance(ended, event("turn.cancelled"), NOW).ended_at).toBe("later");
  const usage = { input_tokens: 5, output_tokens: 7 };
  expect(
    advance(
      running,
      event("turn.completed", { stop_reason: "end_turn", usage }),
      NOW,
    ),
  ).toEqual({
    ...running,
    state: "completed",
    stop_reason: "end_turn",
    usage,
    ended_at: NOW,
  });
  const failure = { reason: "timed_out", message: "too long" };
  expect(advance(running, event("turn.failed", failure), NOW)).toEqual({
    ...running,
    state: "failed",
    failure,
    ended_at: NOW,
  });
  expect(advance(running, event("turn.cancelled"), NOW)).toEqual({
    ...running,
    state: "cancelled",
    ended_at: NOW,
  });
  expect(advance(queued, event("turn.expired"), NOW)).toEqual({
    ...queued,
    state: "expired",
    ended_at: NOW,
  });
  expect(advance(running, event("message.delta", { text: "x" }), NOW)).toBe(
    running,
  );
});

// following follows the cached turn t2 with the stream of A2A stubbed, and
// returns a function that delivers the next event of the stream that is
// open. The function also has what else a stream does: turn begins it with
// the turn as it is, end ends it, and fail breaks it. opened is how many
// streams were opened, close what closes them, and stop what stops
// following.
function following(onError = vi.fn(), onTitle?: (title: unknown) => void) {
  type Stream = Parameters<typeof a2a.follow>[2];
  const streams: Stream[] = [];
  const close = vi.fn();
  vi.spyOn(a2a, "follow").mockImplementation((_agent, _turn, stream) => {
    streams.push(stream);
    return close;
  });
  const stop = followTurn("a1", "s1", "t2", onError, onTitle);
  expect(a2a.follow).toHaveBeenCalledWith("a1", "t2", expect.anything());
  const tell = (type: string, data: Record<string, unknown> = {}) =>
    streams.at(-1)!.onEvent({ type, data });
  return Object.assign(tell, {
    turn: (told: Turn) => streams.at(-1)!.onTurn(told),
    end: () => streams.at(-1)!.onEnd(),
    fail: (error: unknown) => streams.at(-1)!.onError(error),
    opened: () => streams.length,
    close,
    stop,
  });
}

const read = () => queryClient.getQueryData<Turn[]>(TURNS)!;

it("keeps a turn as its events say it stands, with what it has said so far", () => {
  queryClient.setQueryData(TURNS, [turn(1), turn(2, { state: "queued" })]);
  const [first] = read();
  const tell = following();
  tell("turn.queued", { position: 2 });
  expect(read()[1]).toMatchObject({ state: "queued", position: 2 });
  tell("turn.started");
  expect(read()[1].state).toBe("running");
  const started = read()[1].started_at;
  expect(Date.parse(started!)).toBeGreaterThan(Date.now() - 5000);
  tell("message.delta", { text: "Hel" });
  tell("message.delta", { text: "lo" });
  expect(read()[1].items).toEqual([{ type: "message", text: "Hello" }]);
  expect(read()[1].started_at).toBe(started);

  // A pending request makes the turn wait until it is answered.
  tell("approval.requested", { id: "1", options: [] });
  expect(read()[1].approvals).toMatchObject([{ id: "1" }]);
  tell("approval.resolved", { id: "1", outcome: "selected", option_id: "a" });
  expect(read()[1].approvals).toEqual([]);
  expect(read()[1].items!.length).toBe(2);

  // An event that is not about the turn changes nothing, and other turns
  // are untouched.
  const before = read();
  tell("session.update", { title: "A title" });
  expect(read()).toBe(before);
  expect(read()[0]).toBe(first);
});

it("shows what a turn has said once when its events come again", () => {
  queryClient.setQueryData(TURNS, [turn(1), turn(2, { state: "queued" })]);
  const tell = following();
  tell("turn.started");
  tell("message.delta", { text: "Hel" });
  tell("approval.requested", { id: "1", options: [] });
  const started = read()[1].started_at;
  tell("turn.rewound");
  expect(read()[1]).toMatchObject({ state: "running", started_at: started });
  expect(read()[1].items).toEqual([]);
  expect(read()[1].approvals).toEqual([]);
  tell("turn.started");
  tell("message.delta", { text: "Hel" });
  tell("message.delta", { text: "lo" });
  expect(read()[1].items).toEqual([{ type: "message", text: "Hello" }]);
});

it("leaves a turn as its record has it once the turn has ended", () => {
  const record = turn(2, {
    state: "completed",
    ended_at: "2026-11-22T10:00:09Z",
    items: [{ type: "message", text: "From the record." }],
  });
  queryClient.setQueryData(TURNS, [record]);
  // The events start again from the first, though the record was read
  // meanwhile.
  const tell = following();
  tell("turn.started");
  tell("message.delta", { text: "From" });
  expect(read()[0]).toBe(record);
});

it("takes an agent that says something for one that has the message", () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "queued" })]);
  const tell = following();
  tell("thought.delta", { text: "Hm." });
  expect(read()[0]).toMatchObject({
    state: "running",
    items: [{ type: "thought", text: "Hm." }],
  });
  expect(read()[0].started_at).toBeTruthy();
});

it("puts the record of a turn in its place once the turn has ended", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const onError = vi.fn();
  const tell = following(onError);
  tell("message.delta", { text: "Almost." });
  const answer = reading("turn");
  tell("turn.completed", { stop_reason: "end_turn" });
  // The turn ends at once, with what it said.
  expect(read()[0]).toMatchObject({
    state: "completed",
    stop_reason: "end_turn",
    items: [{ type: "message", text: "Almost." }],
  });
  expect(read()[0].ended_at).toBeTruthy();
  expect(a2a.turn).toHaveBeenCalledWith("a1", "t2");
  const record = turn(2, {
    state: "completed",
    ended_at: "2026-11-22T10:00:09Z",
    items: [{ type: "message", text: "From the record." }],
  });
  answer(record);
  await waitFor(() => expect(read()[0]).toEqual(record));
  expect(onError).not.toHaveBeenCalled();
  // The stream ends with the turn, and is not opened again.
  tell.end();
  expect(tell.opened()).toBe(1);

  // If the record cannot be read, the turn stays as its events reported it.
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const failed = new Error("no answer");
  vi.spyOn(a2a, "turn").mockRejectedValue(failed);
  tell("turn.cancelled");
  await waitFor(() => expect(onError).toHaveBeenCalledWith(failed));
  expect(read()[0].state).toBe("cancelled");
});

it("keeps what the events of a turn told when the turns are read again", async () => {
  const told = turn(2, {
    state: "queued",
    position: 3,
    items: [{ type: "message", text: "So far." }],
  });
  queryClient.setQueryData(TURNS, [
    turn(1, { ended_at: "x", items: [{ type: "message", text: "Old." }] }),
    told,
  ]);
  // The agent lists the newest turn first, and a turn that has not ended
  // with what it had said when it was read.
  const answer = reading("turns");
  const wrapper = ({ children }: { children: ReactNode }) =>
    createElement(QueryClientProvider, { client: queryClient }, children);
  const { result } = renderHook(() => useTurns("a1", "s1"), { wrapper });
  expect(a2a.turns).toHaveBeenCalledWith("a1", "s1", 20);
  answer([
    turn(2, {
      state: "running",
      started_at: "y",
      items: [{ type: "message", text: "So" }],
    }),
    turn(1, { ended_at: "x", items: [{ type: "message", text: "New." }] }),
  ]);
  await waitFor(() => expect(result.current.data![1].state).toBe("running"));
  expect(result.current.data).toEqual([
    turn(1, { ended_at: "x", items: [{ type: "message", text: "New." }] }),
    turn(2, {
      state: "running",
      started_at: "y",
      position: 3,
      items: [{ type: "message", text: "So far." }],
    }),
  ]);
});

it("keeps a turn that was added while the turns were read", async () => {
  queryClient.setQueryData(TURNS, [turn(1, { ended_at: "x" })]);
  const answer = reading("turns");
  const wrapper = ({ children }: { children: ReactNode }) =>
    createElement(QueryClientProvider, { client: queryClient }, children);
  const { result } = renderHook(() => useTurns("a1", "s1"), { wrapper });
  // A message is sent before the response, which has the turns as they
  // were.
  queryClient.setQueryData(TURNS, [...read(), turn(2, { state: "queued" })]);
  answer([turn(1, { ended_at: "x", state: "completed" })]);
  await waitFor(() => expect(result.current.data![0].state).toBe("completed"));
  expect(result.current.data!.map((each) => each.seq)).toEqual([1, 2]);
});

// answered stubs api.post to respond with body.
const answered = (body: unknown) =>
  vi.spyOn(api, "post").mockResolvedValue(body);

it("keeps a session that it starts as if it had been read", async () => {
  queryClient.setQueryData<SessionPage>(LIST, {
    sessions: [session("s8")],
    more: false,
  });
  const post = answered(session("s9"));
  expect(await startSession("a1", "Fix the cart")).toEqual(session("s9"));
  expect(post).toHaveBeenCalledWith("/v1/agents/a1/sessions", {
    title: "Fix the cart",
  });
  expect(queryClient.getQueryData(["session", "s9"])).toEqual(session("s9"));
  expect(queryClient.getQueryData(["turns", "s9"])).toEqual([]);
  expect(listed()).toEqual([["s9", "s8"], false]);
});

it("adds the turn of a message that it sends to the turns that were read", async () => {
  queryClient.setQueryData(TURNS, [turn(1)]);
  const queued = turn(2, { state: "queued" });
  const send = vi.spyOn(a2a, "send").mockResolvedValue(queued);
  expect(await sendMessage("a1", "s1", "Next")).toEqual(queued);
  expect(send).toHaveBeenCalledWith("a1", "s1", "Next", [], undefined);
  expect(seqs()).toEqual([1, 2]);
  // The session's update may have added the turn before the response.
  await sendMessage("a1", "s1", "Next");
  expect(seqs()).toEqual([1, 2]);
  // A message that a person sends from a surface says what they did there.
  const action = { turn: "t1", surface: "form", name: "go" };
  await sendMessage("a1", "s1", "Go", [], action);
  expect(send).toHaveBeenLastCalledWith("a1", "s1", "Go", [], action);
});

it("uploads a file under its name, and sends a message with the files that it carries", async () => {
  const uploaded = {
    id: "a1",
    name: "보고서 (2).pdf",
    media_type: "x",
    size: 5,
  };
  const upload = vi.spyOn(api, "upload").mockResolvedValue(uploaded);
  const file = new File(["to do"], "보고서 (2).pdf");
  const progress = () => {};
  expect(await uploadAttachment("s1", file, progress)).toBe(uploaded);
  expect(upload).toHaveBeenCalledWith(
    "/v1/sessions/s1/attachments?name=%EB%B3%B4%EA%B3%A0%EC%84%9C%20(2).pdf",
    file,
    progress,
  );

  queryClient.setQueryData(TURNS, [turn(1)]);
  const carried = turn(2, { state: "queued", attachments: [uploaded] });
  const send = vi.spyOn(a2a, "send").mockResolvedValue(carried);
  expect(await sendMessage("a1", "s1", "", ["a1", "a2"])).toEqual(carried);
  expect(send).toHaveBeenCalledWith("a1", "s1", "", ["a1", "a2"], undefined);
  expect(read()[1].attachments).toEqual([uploaded]);
});

it("says at once that a turn was asked to stop, and keeps it as it ended", async () => {
  const items = [{ type: "message" as const, text: "So far." }];
  queryClient.setQueryData(TURNS, [
    turn(1),
    turn(2, { state: "running", items }),
  ]);
  const [first] = read();
  // The agent answers once the turn has ended.
  let answer!: (ended: Turn) => void;
  const cancel = vi.spyOn(a2a, "cancel").mockReturnValue(
    new Promise((resolve) => {
      answer = resolve;
    }),
  );
  const stopped = stopTurn("a1", "s1", "t2");
  expect(cancel).toHaveBeenCalledWith("a1", "t2");
  const asked = read()[1].cancel_requested_at!;
  expect(Date.parse(asked)).toBeGreaterThan(Date.now() - 5000);
  expect(read()[1]).toEqual(
    turn(2, { state: "running", items, cancel_requested_at: asked }),
  );
  const record = turn(2, {
    state: "cancelled",
    ended_at: "x",
    cancel_requested_at: "c",
    items,
  });
  answer(record);
  await stopped;
  expect(read()[1]).toEqual(record);
  expect(read()[0]).toBe(first);

  // A turn that was asked to stop before keeps when, and a turn that has
  // ended stays as its record has it.
  queryClient.setQueryData(TURNS, [
    turn(2, { state: "running", cancel_requested_at: "earlier" }),
  ]);
  const again = stopTurn("a1", "s1", "t2");
  expect(read()[0].cancel_requested_at).toBe("earlier");
  const ended = turn(2, { state: "completed", ended_at: "x" });
  queryClient.setQueryData(TURNS, [ended]);
  await again;
  expect(read()[0]).toEqual(ended);
});

it("takes a turn that ended by itself for stopped", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const refusal = { code: "turn_ended", message: "the turn has ended" };
  const cancel = vi
    .spyOn(a2a, "cancel")
    .mockRejectedValueOnce(new ApiError(400, refusal, {}));
  // The turn is read as it ended.
  const record = turn(2, { state: "completed", ended_at: "x" });
  const got = vi.spyOn(a2a, "turn").mockResolvedValue(record);
  await stopTurn("a1", "s1", "t2");
  expect(got).toHaveBeenCalledWith("a1", "t2");
  expect(read()[0]).toEqual(record);
  // Any other error is for the caller to show, and the turn was not asked
  // to stop.
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const other = new ApiError(403, { code: "forbidden", message: "no" }, {});
  cancel.mockRejectedValueOnce(other);
  await expect(stopTurn("a1", "s1", "t2")).rejects.toBe(other);
  expect(read()[0]).toEqual(turn(2, { state: "running" }));
});

it("has the browser save the file of an attachment under its name", async () => {
  const file = new Blob(["to do"], { type: "text/plain" });
  const download = vi.spyOn(api, "download").mockResolvedValue(file);
  const address = vi
    .spyOn(URL, "createObjectURL")
    .mockReturnValue("blob:the-file");
  const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  let saved: [string, string] | undefined;
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    saved = [this.getAttribute("href")!, this.download];
  });
  vi.useFakeTimers();
  try {
    await saveAttachment({
      id: "a1",
      name: "보고서 (2).pdf",
      media_type: "application/pdf",
      size: 5,
    });
    expect(download).toHaveBeenCalledWith("/v1/attachments/a1");
    expect(address).toHaveBeenCalledWith(file);
    expect(saved).toEqual(["blob:the-file", "보고서 (2).pdf"]);
    // The object URL is revoked once the browser has the file.
    expect(revoke).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1000);
    expect(revoke).toHaveBeenCalledWith("blob:the-file");
  } finally {
    vi.useRealTimers();
  }
});

it("reads a session and its turns again", async () => {
  const invalidate = vi
    .spyOn(queryClient, "invalidateQueries")
    .mockResolvedValue();
  await rereadSession("s1");
  expect(invalidate).toHaveBeenCalledWith({ queryKey: ["session", "s1"] });
  expect(invalidate).toHaveBeenCalledWith({ queryKey: TURNS });
});

it("answers a request for approval, unless the turn waits for none", async () => {
  const approve = vi.spyOn(a2a, "approve").mockResolvedValue(turn(2));
  expect(await answerRequest("a1", "t2", "7", "once")).toBe(true);
  expect(approve).toHaveBeenCalledWith("a1", "t2", "7", "once");
  // Someone else has answered.
  const taken = {
    code: "unsupported_operation",
    message: "the task waits for no answer",
  };
  approve.mockRejectedValueOnce(new ApiError(400, taken, {}));
  expect(await answerRequest("a1", "t2", "7", "once")).toBe(false);
  const ended = new ApiError(400, { code: "turn_ended", message: "over" }, {});
  approve.mockRejectedValueOnce(ended);
  await expect(answerRequest("a1", "t2", "7", "once")).rejects.toBe(ended);
});

it("answers on a surface, unless the turn waits for no answer", async () => {
  const answer = vi.spyOn(a2a, "answer").mockResolvedValue(turn(2));
  const said = { text: "Go", action: { name: "go" }, data: { name: "Ada" } };
  expect(await answerSurface("a1", "t2", "form", said)).toBe(true);
  expect(answer).toHaveBeenCalledWith("a1", "t2", "form", said);
  const taken = {
    code: "unsupported_operation",
    message: "the task waits for no answer",
  };
  answer.mockRejectedValueOnce(new ApiError(400, taken, {}));
  expect(await answerSurface("a1", "t2", "form", said)).toBe(false);
  const other = new ApiError(403, { code: "forbidden", message: "no" }, {});
  answer.mockRejectedValueOnce(other);
  await expect(answerSurface("a1", "t2", "form", said)).rejects.toBe(other);
});

it("begins with the turn as its stream tells it", () => {
  queryClient.setQueryData(TURNS, [
    turn(1),
    turn(2, { state: "queued", cancel_requested_at: "c" }),
  ]);
  const [first] = read();
  const tell = following();
  const request = { id: "1", options: [] };
  const drawn = { type: "surface" as const, messages: [], asked: true };
  const told = turn(2, {
    state: "running",
    started_at: "s",
    items: [
      { type: "approval", ...request },
      { type: "approval", id: "0", options: [], outcome: "selected" },
      { ...drawn, id: "form" },
      { ...drawn, id: "plan" },
      { type: "message", text: "Hel" },
    ],
    approvals: [request],
    surfaces: ["form"],
  });
  tell.turn(told);
  expect(read()[1]).toEqual({
    ...told,
    // The surface that waits says so, as after the event that told it.
    items: told.items!.with(2, { ...drawn, id: "form", waiting: true }),
    // The agent may not have been asked to stop yet.
    cancel_requested_at: "c",
  });
  expect(read()[0]).toBe(first);
  // What the events tell from then on is added to what the turn had.
  tell("message.delta", { text: "lo" });
  tell("message.delta", { text: "Next.", begins: true });
  tell("surface.answered", { id: "form", text: "Go" });
  expect(read()[1].items!.map((item) => item.type)).toEqual([
    "approval",
    "approval",
    "surface",
    "surface",
    "message",
    "message",
    "answer",
  ]);
  expect(read()[1].items![4]).toEqual({ type: "message", text: "Hello" });
  expect(read()[1].surfaces).toEqual([]);

  // A turn that its stream tells as ended is kept as that.
  const record = turn(2, { state: "completed", ended_at: "x", items: [] });
  tell.turn(record);
  expect(read()[1]).toMatchObject({ state: "completed", ended_at: "x" });
  tell.end();
  expect(tell.opened()).toBe(1);
});

it("follows a turn again from where it waits, when it is looked at again", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const tell = following();
  tell("approval.requested", { id: "1", options: [] });
  // The stream ends where the turn waits for a person.
  tell.end();
  expect(tell.opened()).toBe(1);
  // The session has news of the turn: it may have gone on.
  await noteTurn("a1", "s1", turn(2, { state: "running" }));
  expect(tell.opened()).toBe(2);
  // News that comes while the stream is open is looked at once it ends.
  await noteTurn("a1", "s1", turn(2, { state: "running" }));
  expect(tell.opened()).toBe(2);
  tell.turn(
    turn(2, { state: "running", approvals: [{ id: "1", options: [] }] }),
  );
  tell.end();
  expect(tell.opened()).toBe(3);
  tell.turn(turn(2, { state: "running", surfaces: ["form"] }));
  tell.end();
  expect(tell.opened()).toBe(3);

  // An answer that is sent from here has the turn followed again, whether
  // or not it was taken.
  const approve = vi.spyOn(a2a, "approve").mockResolvedValue(turn(2));
  await answerRequest("a1", "t2", "1", "once");
  expect(tell.opened()).toBe(4);
  tell.turn(turn(2, { state: "running", surfaces: ["form"] }));
  tell.end();
  const taken = { code: "unsupported_operation", message: "no answer" };
  approve.mockRejectedValueOnce(new ApiError(400, taken, {}));
  await answerRequest("a1", "t2", "1", "once");
  expect(tell.opened()).toBe(5);
  // Another turn is not followed for it.
  await answerRequest("a1", "t9", "1", "once");
  await noteTurn("a1", "s1", turn(9, { state: "running" }));
  expect(tell.opened()).toBe(5);
});

it("follows a turn again, later, when its stream breaks or ends early", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  vi.useFakeTimers();
  const onError = vi.fn();
  const tell = following(onError);
  // The connection breaks, the API fails, and a Supervisor that stops ends
  // the stream of a turn that goes on.
  const breaks = [
    () => tell.fail(new TypeError("network error")),
    () => tell.fail(new ApiError(503, null, {})),
    () => tell.end(),
  ];
  for (const [at, stream] of breaks.entries()) {
    stream();
    expect(tell.opened()).toBe(at + 1);
    // The wait grows with each stream that told nothing.
    await vi.advanceTimersByTimeAsync([1000, 2000, 5000][at] - 1);
    expect(tell.opened()).toBe(at + 1);
    await vi.advanceTimersByTimeAsync(1);
    expect(tell.opened()).toBe(at + 2);
  }
  // A stream that told something is followed again soon after it breaks.
  tell("message.delta", { text: "Hello" });
  tell.end();
  await vi.advanceTimersByTimeAsync(1000);
  expect(tell.opened()).toBe(5);
  expect(onError).not.toHaveBeenCalled();
  // A turn that is looked at again meanwhile is followed at once.
  tell.end();
  await noteTurn("a1", "s1", turn(2, { state: "running" }));
  expect(tell.opened()).toBe(6);
  await vi.advanceTimersByTimeAsync(60000);
  expect(tell.opened()).toBe(6);
});

it("gives up a stream that the agent refuses, unless the turn has ended", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  vi.useFakeTimers();
  const onError = vi.fn();
  const tell = following(onError);
  const refusal = new ApiError(403, { code: "forbidden", message: "no" }, {});
  tell.fail(refusal);
  expect(onError).toHaveBeenCalledWith(refusal);
  await vi.advanceTimersByTimeAsync(60000);
  expect(tell.opened()).toBe(1);

  // A turn that ended before its stream could tell is read as it ended.
  const record = turn(2, { state: "completed", ended_at: "x" });
  const got = vi.spyOn(a2a, "turn").mockResolvedValue(record);
  const over = { code: "turn_ended", message: "the turn has ended" };
  tell.fail(new ApiError(400, over, {}));
  await vi.advanceTimersByTimeAsync(0);
  expect(got).toHaveBeenCalledWith("a1", "t2");
  expect(read()[0]).toEqual(record);
  expect(onError).toHaveBeenCalledTimes(1);
  expect(tell.opened()).toBe(1);
});

it("leaves a turn alone once it no longer follows it", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  vi.useFakeTimers();
  const tell = following();
  tell.fail(new TypeError("network error"));
  tell.stop();
  expect(tell.close).toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(60000);
  await noteTurn("a1", "s1", turn(2, { state: "running" }));
  expect(tell.opened()).toBe(1);
});

it("passes on the title that a harness suggests for the session", () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const onTitle = vi.fn();
  const tell = following(vi.fn(), onTitle);
  tell("message.delta", { text: "Hello" });
  expect(onTitle).not.toHaveBeenCalled();
  tell("session.update", { title: "A title" });
  expect(onTitle).toHaveBeenCalledWith("A title");
  // onTitle is optional.
  following()("session.update", { title: "Another" });
});

const titled = (id: string, title: string) =>
  ({ ...session(id), title }) as Session;
const title = (id: string) =>
  queryClient.getQueryData<Session>(["session", id])!.title;

it("gives a session the title that a person wrote", async () => {
  queryClient.setQueryData(["session", "s9"], titled("s9", "Before"));
  queryClient.setQueryData<SessionPage>(LIST, {
    sessions: [titled("s9", "Before")],
    more: false,
  });
  const patch = vi.spyOn(api, "patch").mockResolvedValue(titled("s9", "After"));
  await renameSession("s9", "After");
  expect(patch).toHaveBeenCalledWith("/v1/sessions/s9", { title: "After" });
  expect(title("s9")).toBe("After");
  const page = queryClient.getQueryData<SessionPage>(LIST)!;
  expect(page.sessions[0].title).toBe("After");
});

it("takes the title that a harness suggests only in the place of none, or of its own", async () => {
  const patch = vi
    .spyOn(api, "patch")
    .mockImplementation((path, body) =>
      Promise.resolve(titled(path.split("/").pop()!, (body as Session).title)),
    );
  // A session without a title takes it, truncated.
  queryClient.setQueryData(["session", "s1"], titled("s1", ""));
  await suggestTitle("s1", "word ".repeat(40));
  expect(title("s1").length).toBe(120);
  expect(title("s1").endsWith("…")).toBe(true);
  // And a later one: the first was not written by a person.
  await suggestTitle("s1", "Second thoughts");
  expect(title("s1")).toBe("Second thoughts");

  // So does a session that the web UI named after its first message.
  vi.spyOn(api, "post").mockResolvedValue(titled("s2", "Fix the cart"));
  await startSession("a1", "Fix the cart");
  await suggestTitle("s2", "Cart totals");
  expect(title("s2")).toBe("Cart totals");

  // A title that was already there is someone's, and stays.
  queryClient.setQueryData(["session", "s3"], titled("s3", "Named elsewhere"));
  await suggestTitle("s3", "Suggested");
  expect(title("s3")).toBe("Named elsewhere");

  // So does what a person wrote here, even nothing.
  await renameSession("s1", "");
  expect(title("s1")).toBe("");
  patch.mockClear();
  await suggestTitle("s1", "Suggested");
  await suggestTitle("s2", "  ");
  await suggestTitle("s2", 7);
  await suggestTitle("unread", "Suggested");
  expect(patch).not.toHaveBeenCalled();
  expect(title("s1")).toBe("");
});

it("keeps a session that it ends as the API then has it", async () => {
  queryClient.setQueryData(["session", "s9"], session("s9"));
  const ended = { ...session("s9"), ended_at: "2026-11-22T11:00:00Z" };
  const remove = vi.spyOn(api, "delete").mockResolvedValue(ended);
  await endSession("s9");
  expect(remove).toHaveBeenCalledWith("/v1/sessions/s9");
  expect(queryClient.getQueryData(["session", "s9"])).toEqual(ended);
});

it("takes from its session that a turn has left the queue, and was told to stop", async () => {
  const items = [{ type: "message" as const, text: "So far." }];
  const ended = turn(1, { state: "completed", ended_at: "x" });
  queryClient.setQueryData(TURNS, [
    ended,
    turn(2, { state: "queued", position: 1, items }),
  ]);
  // The turn left the queue, and its harness does not have the message
  // yet.
  await noteTurn("a1", "s1", turn(2, { state: "running" }));
  expect(read()[1]).toEqual(turn(2, { state: "running", position: 1, items }));
  await noteTurn(
    "a1",
    "s1",
    turn(2, { state: "running", started_at: "s", cancel_requested_at: "c" }),
  );
  expect(read()[1]).toEqual(
    turn(2, {
      state: "running",
      started_at: "s",
      cancel_requested_at: "c",
      position: 1,
      items,
    }),
  );

  // A turn only moves forward: what its events reported is newer than what
  // its session reports after them.
  await noteTurn("a1", "s1", turn(2, { state: "queued", started_at: "later" }));
  expect(read()[1]).toMatchObject({ state: "running", started_at: "s" });

  // A turn that has ended, and one that is not cached, are left alone.
  const before = read();
  await noteTurn("a1", "s1", turn(1, { state: "running" }));
  await noteTurn("a1", "s1", turn(9, { state: "running" }));
  expect(read()).toBe(before);
  expect(read()[0]).toBe(ended);
});

it("reads the record of a turn that its session says has ended, once", async () => {
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const answer = reading("turn");
  const noted = noteTurn(
    "a1",
    "s1",
    turn(2, { state: "completed", ended_at: "2026-11-22T10:00:09Z" }),
  );
  expect(a2a.turn).toHaveBeenCalledWith("a1", "t2");
  // The turn's events report the same meanwhile.
  following()("turn.completed", { stop_reason: "end_turn" });
  expect(a2a.turn).toHaveBeenCalledTimes(1);
  const record = turn(2, {
    state: "completed",
    ended_at: "2026-11-22T10:00:09Z",
    items: [{ type: "message", text: "From the record." }],
  });
  answer(record);
  await noted;
  expect(read()[0]).toEqual(record);
  // A turn that ends later is read again.
  queryClient.setQueryData(TURNS, [turn(2, { state: "running" })]);
  const again = reading("turn");
  const later = noteTurn(
    "a1",
    "s1",
    turn(2, { state: "failed", ended_at: "x" }),
  );
  again(record);
  await later;
  expect(read()[0]).toEqual(record);
});
