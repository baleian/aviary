import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, test, vi } from "vitest";
import type { Item, Turn } from "../../client/api.ts";
import { add, begin, beside, listed } from "../../example/background.ts";
import { changed } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { open } from "../../testing.tsx";

// Nothing is laid out here: all counts as in view.
beforeEach(() => vi.stubGlobal("IntersectionObserver", undefined));

const lunch = () => sessions.find(({ title }) => title === "점심 메뉴 추천")!;

const picture = (name: string) => ({
  type: "image",
  name: `${name}.svg`,
  mimeType: "image/svg+xml",
  data: btoa(`<svg xmlns="http://www.w3.org/2000/svg">${name}</svg>`),
});

const drew = (...names: string[]): Item[] =>
  names.map((name) => ({
    type: "tool_call",
    id: name,
    title: "draw",
    kind: "other",
    status: "completed",
    content: [picture(name)],
  }));

const said = (text: string): Item => ({ type: "message", text });

const turn = (seq: number, items: Item[], ...sent: string[]): Turn => ({
  id: `turn-${String(seq).padStart(3, "0")}`,
  seq,
  state: "completed",
  created_at: "2026-01-01T00:00:00Z",
  revision: 1,
  message: {
    messageId: `m${seq}`,
    role: "ROLE_USER",
    parts: [
      { text: `Request ${seq}` },
      ...sent.map((name) => ({
        raw: picture(name).data,
        filename: `${name}.svg`,
        mediaType: "image/svg+xml",
      })),
    ],
  },
  items,
});

// Opens the session with the turns, and then the picture over the window.
async function view(name: string, history: Turn[], send = exampleFetch) {
  const user = userEvent.setup();
  const session = lunch();
  turns.set(session.id, history);
  session.last_turn = history.at(-1);
  open(`/s/default/chat/${session.id}`, { send });
  await user.click(
    await screen.findByRole("button", { name: `Open ${name}.svg` }),
  );
  await screen.findByRole("dialog", { name: `${name}.svg` });
  return { user, session };
}

const viewer = () => screen.getByRole("dialog");
const shown = () => viewer().getAttribute("aria-label")!.replace(".svg", "");
const arrow = (name: "Previous" | "Next") =>
  within(viewer()).getByRole("button", { name });
const leads = (name: "Previous" | "Next") =>
  arrow(name).getAttribute("aria-disabled") !== "true";

test("goes through the pictures of every turn, and no further than the first and the last", async () => {
  const { user } = await view("e", [
    turn(1, [said("Which one?")], "a"),
    turn(2, [...drew("b"), said("Another:"), ...drew("c")]),
    turn(3, [said("Nothing to draw.")]),
    turn(4, [...drew("d", "e"), said("Both.")]),
  ]);
  expect(leads("Next")).toBe(false);
  await user.keyboard("{ArrowRight}");
  expect(shown()).toBe("e");
  // Which it is of those of its turn.
  expect(within(viewer()).getByText("2 / 2")).toBeTruthy();

  const seen = [];
  for (let at = 0; at < 6; at++) {
    await user.keyboard("{ArrowLeft}");
    seen.push(shown());
  }
  expect(seen).toEqual(["d", "c", "b", "a", "a", "a"]);
  expect(leads("Previous")).toBe(false);
  await user.click(arrow("Previous"));
  expect(shown()).toBe("a");
  await user.click(arrow("Next"));
  expect(shown()).toBe("b");
  expect(within(viewer()).getByText("1 / 2")).toBeTruthy();
});

test("reads the turns before those that the window has, as far as there is a picture", async () => {
  const history = Array.from({ length: 45 }, (_, at) => turn(at + 1, []));
  // As large as each other, they are compared once they are read.
  history[1] = turn(2, drew("first", "other"));
  history[44] = turn(45, drew("last"));
  const reads: (string | null)[] = [];
  let fails = true;
  const { user } = await view("last", history, async (input, init) => {
    const { pathname, searchParams } = new URL(String(input));
    if (!pathname.endsWith("/turns")) return exampleFetch(input, init);
    reads.push(searchParams.get("before"));
    if (searchParams.get("before") === "6" && fails) {
      fails = false;
      return Response.json({ message: "no database" }, { status: 503 });
    }
    return exampleFetch(input, init);
  });
  expect(reads).toEqual([null]);
  await user.keyboard("{ArrowLeft}");
  // One that cannot be read is told by the arrow, which can be tried again.
  await waitFor(() => expect(reads).toEqual([null, "26", "6"]));
  await waitFor(() =>
    expect(arrow("Previous").getAttribute("aria-busy")).toBeNull(),
  );
  expect(shown()).toBe("last");
  expect(leads("Previous")).toBe(true);
  await user.keyboard("{ArrowLeft}");
  await waitFor(() => expect(shown()).not.toBe("last"));
  expect(shown()).toBe("other");
  expect(reads).toEqual([null, "26", "6", "6"]);
  await user.keyboard("{ArrowLeft}");
  expect(shown()).toBe("first");
  expect(leads("Previous")).toBe(false);
  await user.keyboard("{ArrowRight}{ArrowRight}");
  expect(shown()).toBe("last");
});

test.each(["tool_call", "message"] as const)(
  "waits for the picture of a %s that is next, whichever is read first",
  async (type) => {
    const names = ["one", "two"];
    const bytes = (name: string) => atob(picture(name).data);
    const line = (name: string) =>
      JSON.stringify({ ...picture(name), data: bytes(name).length }) + "\n";
    const big = turn(1, [
      ...names.map((id): Item => ({ type, id, status: "completed" })),
      said("Both."),
    ]);
    big.excerpts = names.flatMap((name, at) => {
      const ref = { turn_id: big.id, item: at + 1, generation: 1 };
      return [
        { ...ref, field: "content", format: "blocks", end: line(name).length },
        {
          ...ref,
          field: "content.data",
          format: "binary",
          end: bytes(name).length,
        },
      ];
    });
    const waiting = new Map<string, () => void>();
    const { user } = await view(
      "c",
      [big, turn(2, drew("c"))],
      async (input, init) => {
        const { pathname, searchParams: asked } = new URL(String(input));
        if (!pathname.endsWith("/source")) return exampleFetch(input, init);
        const name = names[Number(asked.get("item")) - 1]!;
        if (asked.get("field") === "content.data") {
          await new Promise<void>((come) => waiting.set(name, come));
          return new Response(bytes(name));
        }
        return new Response(line(name));
      },
    );
    await waitFor(() => expect(waiting.size).toBe(2));
    await user.keyboard("{ArrowLeft}");
    waiting.get("one")!();
    await within(document.body).findByRole("button", {
      name: "Open one.svg",
      hidden: true,
    });
    expect(shown()).toBe("c");
    expect(arrow("Previous").getAttribute("aria-busy")).toBe("true");
    waiting.get("two")!();
    await waitFor(() => expect(shown()).toBe("two"));
    await user.keyboard("{ArrowLeft}");
    expect(shown()).toBe("one");
  },
);

test("goes on to a picture that comes while another is open", async () => {
  const { user, session } = await view("a", [turn(1, drew("a"))]);
  const over = viewer();
  expect(within(over).queryByRole("button", { name: "Next" })).toBeNull();
  // Another window sends a message, which is answered with a picture.
  const more = turn(2, drew("b"));
  act(() => {
    turns.get(session.id)!.push(more);
    session.last_turn = more;
    changed(session);
  });
  await waitFor(() => expect(leads("Next")).toBe(true));
  expect(shown()).toBe("a");
  await user.keyboard("{ArrowRight}");
  expect(shown()).toBe("b");
  expect(viewer()).toBe(over);
  expect(leads("Next")).toBe(false);
});

test("reads what the agent said by itself between two turns as it comes to it", async () => {
  // Nothing comes near of itself.
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  const session = lunch();
  const history = [turn(1, drew("first")), turn(2, drew("last"))];
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  // The turn comes with the last ten, and without what they have.
  const names = Array.from({ length: 12 }, (_, at) => `between-${at + 1}`);
  for (const name of names) {
    const response = begin(session.id, {
      kind: "response",
      turn_id: history[0]!.id,
      turn_seq: 1,
      started_at: "2026-01-01T01:00:00Z",
      ended_at: "2026-01-01T01:00:10Z",
    });
    add(response, "tool.update", { ...drew(name)[0] });
    if (name === names.at(-1))
      add(response, "message.delta", { text: "가".repeat(400_000) });
  }
  listed(session.id, history);
  expect(history[0]!.follow_ups!.filter(({ events }) => events)).toEqual([]);
  const { user } = await view("last", history);
  for (const name of [...names.toReversed(), "first"]) {
    await user.keyboard("{ArrowLeft}");
    await waitFor(() => expect(shown()).toBe(name));
  }
  expect(leads("Previous")).toBe(false);
});

test("goes through what a subagent drew apart from the conversation", async () => {
  const user = userEvent.setup();
  const session = lunch();
  const asked = turn(1, drew("a", "b"));
  turns.set(session.id, [asked]);
  session.last_turn = asked;
  beside.set(session.id, { kept: [], approvals: [], tracked: true });
  const work = begin(session.id, {
    kind: "subagent",
    title: "Draw the rest",
    subagent_id: "artist",
    turn_id: asked.id,
    turn_seq: 1,
    started_at: "2026-01-01T01:00:00Z",
    cancellable: true,
  });
  const [c, d] = drew("c", "d");
  add(work, "tool.update", { ...c });
  // The panel reads 500 at once.
  for (let at = 0; at < 1200; at++)
    add(work, "message.delta", { text: `${at} `, message_id: "said" });
  add(work, "tool.update", { ...d });
  open(`/s/default/chat/${session.id}`);
  await user.click(await screen.findByRole("button", { name: /^Background/ }));
  const panel = within(
    await screen.findByRole("region", { name: "Background" }),
  );
  await user.click(await panel.findByTitle(/^Draw the rest/));
  await user.click(await panel.findByRole("button", { name: "Open d.svg" }));
  await screen.findByRole("dialog", { name: "d.svg" });
  expect(leads("Next")).toBe(false);
  await user.keyboard("{ArrowLeft}");
  await waitFor(() => expect(shown()).toBe("c"));
  expect(within(viewer()).getByText("1 / 2")).toBeTruthy();
  expect(leads("Previous")).toBe(false);
});
