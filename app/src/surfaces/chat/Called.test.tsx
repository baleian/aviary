import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, expect, test, vi } from "vitest";
import type { Turn } from "../../client/api.ts";
import { begin, beside } from "../../example/background.ts";
import { changed, happened } from "../../example/events.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { open } from "../../testing.tsx";

// Nothing is laid out here: all counts as in view.
beforeEach(() => vi.stubGlobal("IntersectionObserver", undefined));
afterEach(() => vi.unstubAllGlobals());

const titled = (title: string) =>
  sessions.find((session) => session.title === title)!;
const papers = titled("검색 논문 두 편 비교");
const reply = titled("Reply to Northwind about the login loop");
const probes = titled("Add a /healthz probe to the worker");

const called = () => screen.findByRole("list", { name: "Agents called" });

test("tells which agents a turn called and for what, and goes to their sessions and back", async () => {
  const user = userEvent.setup();
  const { history } = open(`/s/research/chat/${papers.id}`);
  const lines = within(await called()).getAllByRole("link");
  expect(lines).toHaveLength(2);
  expect(lines[0]!.textContent).toContain("paper-reader");
  await waitFor(() =>
    expect(lines.map((line) => line.textContent)).toEqual([
      expect.stringContaining("late-interaction.pdf를 세 문장으로 요약해줘."),
      expect.stringContaining("dense-retrieval.pdf를 세 문장으로 요약해줘."),
    ]),
  );

  await user.click(lines[0]!);
  const child = sessions.find(({ parent_session: by }) => by === papers.id)!;
  await waitFor(() =>
    expect(history.location.pathname).toBe(`/s/research/chat/${child.id}`),
  );
  await user.click(
    await screen.findByRole("link", {
      name: "Called by analyst 검색 논문 두 편 비교",
    }),
  );
  await waitFor(() =>
    expect(history.location.pathname).toBe(`/s/research/chat/${papers.id}`),
  );
});

test("says in the caller's conversation that an agent it called needs the person", async () => {
  const child = sessions.find(({ parent_session: by }) => by === reply.id)!;
  open(`/s/support/chat/${reply.id}`);
  const line = within(await called()).getByRole("link");
  expect(within(line).getByLabelText("Running")).toBeTruthy();

  child.waiting_turn_id = child.last_turn!.id;
  act(() => changed(child));
  expect(await within(line).findByText("Needs you")).toBeTruthy();
});

test("folds the many subagents of a turn, and opens what one did beside it", async () => {
  const user = userEvent.setup();
  open(`/s/platform/chat/${probes.id}`);
  const many = await screen.findByText("10 agents");
  expect(await screen.findByText("2 running")).toBeTruthy();
  // They are where they began, before what the agent said of them.
  expect(
    many.compareDocumentPosition(screen.getByText(/^둘 다 띄워 두었고/)),
  ).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  expect(screen.queryByRole("list", { name: "Agents called" })).toBeNull();
  await user.click(many);
  await user.click(
    within(await called()).getByRole("button", {
      name: /^Check billing for a readiness probe/,
    }),
  );
  const panel = await screen.findByRole("region", { name: "Background" });
  expect(
    await within(panel).findByRole("heading", {
      name: "Check billing for a readiness probe",
    }),
  ).toBeTruthy();
  // On the way back the list unfolds what has ended, and is at that one.
  await user.click(
    within(panel).getByRole("button", { name: "Back to all background work" }),
  );
  const row = await within(panel).findByTitle(/^Check billing for a readiness/);
  await waitFor(() => expect(document.activeElement).toBe(row));
});

test("finds the subagents of a turn after the many commands that ended later", async () => {
  const fizz = titled("Fizz buzz in Go");
  const [turn] = turns.get(fizz.id)!;
  beside.set(fizz.id, { kept: [], approvals: [], tracked: true });
  const after = (seconds: number) =>
    new Date(Date.parse(turn!.created_at) + seconds * 1000).toISOString();
  begin(fizz.id, {
    kind: "subagent",
    title: "Look up the rules",
    turn_id: turn!.id,
    started_at: after(4),
    ended_at: after(9),
  });
  for (let at = 0; at < 60; at++) {
    begin(fizz.id, {
      kind: "terminal",
      title: `make part-${at}`,
      started_at: after(10 + at),
      ended_at: after(10 + at),
    });
  }
  open(`/s/default/chat/${fizz.id}`);
  expect(
    within(await called()).getByRole("button", { name: /^Look up the rules/ }),
  ).toBeTruthy();
});

test("shows a call into a session that was open with the turn that made it", async () => {
  // The analyst asked the first reader once more, in its next turn.
  const [child] = sessions.filter(({ parent_session: by }) => by === papers.id);
  const [first] = turns.get(papers.id)!;
  const now = new Date().toISOString();
  const next: Turn = {
    ...first!,
    id: `${first!.id.slice(0, -1)}1`,
    seq: 2,
    state: "running",
    created_at: now,
    started_at: now,
    ended_at: undefined,
    items: [],
  };
  const [read] = turns.get(child!.id)!;
  const again: Turn = {
    ...read!,
    id: `${read!.id.slice(0, -1)}1`,
    seq: 2,
    state: "running",
    created_at: now,
    started_at: now,
    ended_at: undefined,
    message: { ...read!.message, parts: [{ text: "Which data set?" }] },
    items: [],
    parent_turn: next.id,
  };
  turns.get(papers.id)!.push(next);
  papers.last_turn = next;
  open(`/s/research/chat/${papers.id}`);
  expect(within(await called()).getAllByRole("link")).toHaveLength(2);

  turns.get(child!.id)!.push(again);
  child!.last_turn = again;
  act(() => changed(child!));
  await waitFor(() =>
    expect(screen.getAllByRole("list", { name: "Agents called" })).toHaveLength(
      2,
    ),
  );
  const [before, after] = screen
    .getAllByRole("list", { name: "Agents called" })
    .map((list) => within(list).getAllByRole("link"));
  // The first call is as it ended, though its session works again.
  expect(within(before![0]!).queryByLabelText("Running")).toBeNull();
  expect(after).toHaveLength(1);
  expect(within(after![0]!).getByLabelText("Running")).toBeTruthy();
  expect(await within(after![0]!).findByText("Which data set?")).toBeTruthy();
});

test("tells the messages of agents from those of the person", async () => {
  const [child] = sessions.filter(({ parent_session: by }) => by === papers.id);
  const [read] = turns.get(child!.id)!;
  const { parent_turn: _, parent_session: __, ...own } = read!;
  turns.get(child!.id)!.push(
    { ...own, id: `${read!.id.slice(0, -1)}2`, seq: 2 },
    {
      ...read!,
      id: `${read!.id.slice(0, -1)}3`,
      seq: 3,
      // Its session has been deleted since.
      parent_session: undefined,
    },
  );
  open(`/s/research/chat/${child!.id}`);
  expect(
    await screen.findByRole("link", { name: /^Called by analyst/ }),
  ).toBeTruthy();
  expect(screen.getAllByText("Called by an agent")).toHaveLength(1);
});

test("tells at once who called in a session that is open", async () => {
  const [, child] = sessions.filter(
    ({ parent_session: by }) => by === papers.id,
  );
  const [read] = turns.get(child!.id)!;
  open(`/s/research/chat/${child!.id}`);
  expect(
    await screen.findAllByRole("link", { name: /^Called by analyst 검색/ }),
  ).toHaveLength(1);

  const now = new Date().toISOString();
  const next: Turn = {
    ...read!,
    id: `${read!.id.slice(0, -1)}4`,
    seq: 2,
    state: "running",
    created_at: now,
    started_at: now,
    ended_at: undefined,
    message: { ...read!.message, parts: [{ text: "Which data set?" }] },
    items: [],
  };
  turns.get(child!.id)!.push(next);
  child!.last_turn = next;
  act(() => {
    happened(child!.id, "task", { task: next.id, seq: next.seq });
    changed(child!);
  });
  expect(await screen.findByText("Which data set?")).toBeTruthy();
  await waitFor(() =>
    expect(
      screen.getAllByRole("link", { name: /^Called by analyst 검색/ }),
    ).toHaveLength(2),
  );
  expect(screen.getByRole("button", { name: /^Stop/ })).toBeTruthy();
});
