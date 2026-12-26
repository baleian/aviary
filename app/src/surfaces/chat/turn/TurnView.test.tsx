import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, onTestFinished, test, vi } from "vitest";
import {
  Api,
  type Approval,
  type Item,
  type ToolCall,
  type Turn,
  type Work,
} from "../../../client/api.ts";
import { TurnView } from "./TurnView.tsx";

const api = new Api("https://api.example.com", vi.fn<typeof fetch>());
vi.mock("../../../shell/queries.ts", () => ({
  useApi: () => api,
  useMe: () => ({}),
}));

const at = (second: number) =>
  new Date(Date.UTC(2026, 11, 1, 9) + second * 1000).toISOString();

const run = (command: string, from: number, to?: number): ToolCall => ({
  type: "tool_call",
  id: command,
  kind: "execute",
  // As Claude Code tells a call for as long as it goes on.
  status: to === undefined ? "pending" : "completed",
  input: { command },
  started_at: at(from),
  ...(to !== undefined && { ended_at: at(to) }),
});

const said = (text: string): Item => ({ type: "message", text });
const gave = (id: string): Item => ({ type: "subagent", id });
const work = (id: string, title: string, to?: number): Work => ({
  id: `${title} ${id}`,
  kind: "subagent",
  subagent_id: id,
  title,
  state: to === undefined ? "running" : "ended",
  started_at: at(0),
  ...(to !== undefined && { ended_at: at(to) }),
});

// Draws a turn with the items, and what draws it again as it has become.
function open(
  items: Item[],
  state: Turn["state"] = "completed",
  { subagents, ...more }: Partial<Turn> & { subagents?: Work[] } = {},
) {
  const onWork = vi.fn<(work: string) => void>();
  const drawn = (items: Item[], turn: Partial<Turn>, subagents?: Work[]) => (
    <QueryClientProvider client={client}>
      <TurnView
        turn={{
          id: "t",
          seq: 1,
          created_at: at(0),
          message: { role: "ROLE_USER", messageId: "m", parts: [] },
          state: "completed",
          items,
          ...turn,
        }}
        session="s"
        mine
        agent="coder"
        subagents={subagents}
        onWork={onWork}
      />
    </QueryClientProvider>
  );
  const client = new QueryClient();
  const view = render(drawn(items, { state, ...more }, subagents));
  return {
    onWork,
    become: (items: Item[], turn: Partial<Turn>, subagents?: Work[]) =>
      view.rerender(drawn(items, turn, subagents)),
  };
}

function clockAt(second: number) {
  vi.useFakeTimers({ now: Date.parse(at(second)) });
  onTestFinished(() => void vi.useRealTimers());
}
const pass = (seconds: number) =>
  act(() => vi.advanceTimersByTime(seconds * 1000));

// All that the line of the step has, or the line that the steps fold into.
const line = (command: string) =>
  screen.getByText(command).parentElement!.textContent;
const folded = () =>
  screen
    .getAllByText(/^(Ran|Running) /)
    .map((detail) => detail.closest("summary")!.textContent);

test("tells how long a step took, and how long one goes on, only once that is long", () => {
  clockAt(84);
  open(
    [run("ls", 0, 4.9), run("make", 5, 79), run("make test", 80)],
    "running",
  );
  expect(line("ls")).toBe("Ranls");
  expect(line("make")).toBe("Ranmake1m 14s");
  expect(line("make test")).toBe("Runningmake test");
  pass(1);
  expect(line("make test")).toBe("Runningmake test5s");
  pass(60);
  expect(line("make test")).toBe("Runningmake test1m 5s");
});

test("tells how long folded steps took: all of them, or the one that the line is about", () => {
  const { become } = open([run("ls", 0, 1), run("make", 2, 76)]);
  expect(folded()).toEqual(["Ran 2 commands1m 15s"]);
  become([run("ls", 0, 1), run("pwd", 2, 4)], {});
  expect(folded()).toEqual(["Ran 2 commands"]);
  become([run("make", 0, 74)], {});
  expect(folded()).toEqual(["Ran make1m 14s"]);
  const failed = { ...run("make test", 80, 90), status: "failed" };
  become([run("make", 0, 74), failed], {});
  expect(folded()).toEqual(["2 stepsRan make test10s1 failed"]);
});

test("does not tell the time that a person took to allow a step as the step's", () => {
  clockAt(3600);
  const asks: Approval = {
    type: "approval",
    id: "1",
    tool_call: { id: "make" },
    options: [{ id: "once", kind: "allow_once", name: "Allow once" }],
  };
  const { become } = open([run("make", 0), asks], "running", { waiting: true });
  expect(line("make")).toBe("Runmake");
  const allowed: Approval = { ...asks, outcome: "selected", option_id: "once" };
  become([run("make", 0), allowed], { state: "running" });
  expect(line("make")).toBe("Runningmake");
  become([run("make", 0, 3601), allowed], {});
  expect(folded()).toEqual(["Ran make"]);
});

const agents = () =>
  screen.queryAllByRole("list", { name: "Agents called" }).map((list) =>
    within(list)
      .getAllByRole("listitem")
      .map((one) => one.textContent),
  );

test("shows the subagents where they began, and opens what one did", async () => {
  const { onWork } = open(
    [run("ls", 0, 1), gave("x"), gave("y"), said("Two look."), gave("x")],
    "completed",
    {
      subagents: [
        work("x", "Read the docs", 48),
        work("y", "Read the tests"),
        work("x", "Read them again", 9),
      ],
    },
  );
  expect(agents()).toEqual([
    ["Read the docs48s", expect.stringMatching(/^Read the tests\d/)],
    ["Read them again9s"],
  ]);
  const [first, second] = screen.getAllByRole("list");
  const between = screen.getByText("Two look.");
  const follows = Node.DOCUMENT_POSITION_FOLLOWING;
  expect(first!.compareDocumentPosition(between)).toBe(follows);
  expect(between.compareDocumentPosition(second!)).toBe(follows);
  await userEvent.click(screen.getByRole("button", { name: /^Read them/ }));
  expect(onWork).toHaveBeenCalledWith("Read them again x");
});

test("tells that a subagent began before its work is read", () => {
  const { become } = open([gave("x"), said("One looks.")]);
  expect(agents()).toEqual([["Subagent"]]);
  become([gave("x"), said("One looks.")], {}, [work("x", "Read the docs", 48)]);
  expect(agents()).toEqual([["Read the docs48s"]]);
});

test("tells a button that a person pressed from words, however much it sent", () => {
  const answer = { type: "answer", surface: "mail" } as const;
  open([
    { ...answer, text: "Send", action: null },
    { ...answer, text: "Discard", action: { name: "Discard" } },
    { ...answer, text: "Mention the new SSO" },
  ]);
  const pressed = (text: string) =>
    screen.getByText(text).hasAttribute("data-pressed");
  expect(pressed("Send")).toBe(true);
  expect(pressed("Discard")).toBe(true);
  expect(pressed("Mention the new SSO")).toBe(false);
});

test("lists subagents that have no place in a turn at its end, once all of it is known", () => {
  // The session tells of the work before the turn tells where it began.
  const subagents = [work("x", "Read the docs", 48), work("z", "Ask z", 7)];
  const { become } = open([said("One looks.")], "running", { subagents });
  expect(agents()).toEqual([]);
  become([gave("x")], { state: "running" }, subagents);
  expect(agents()).toEqual([["Read the docs48s"]]);
  become([gave("x")], { next_item: 2 }, subagents);
  expect(agents()).toEqual([["Read the docs48s"]]);
  become([gave("x"), said("One looked.")], {}, subagents);
  expect(agents()).toEqual([["Read the docs48s"], ["Ask z7s"]]);
});
