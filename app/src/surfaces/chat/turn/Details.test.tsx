import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test, vi } from "vitest";
import type { A2A } from "../../../client/a2a.ts";
import { after } from "../../../client/turn.ts";
import { Talk } from "../../../client/talk.ts";
import { Api, type Excerpt, type Turn } from "../../../client/api.ts";
import { TurnView } from "./TurnView.tsx";
import { TurnIndex } from "../TurnIndex.tsx";
import { Ask } from "./Ask.tsx";
import { Details } from "./Details.tsx";

const send = vi.fn<typeof fetch>();
const api = new Api("https://api.example.com", send);
vi.mock("../../../shell/queries.ts", () => ({ useApi: () => api }));

const ref: Excerpt = {
  turn_id: "t",
  item: 1,
  field: "text",
  format: "utf8",
  generation: 1,
  end: 65539,
};
const turn: Turn = {
  id: "t",
  seq: 2,
  state: "completed",
  created_at: "",
  message: { role: "ROLE_USER", messageId: "m", parts: [] },
  revision: 3,
  items: [{ type: "message", text: "x" }],
  excerpts: [ref],
};

test("continue at the first unread byte when a range splits a character", async () => {
  const user = userEvent.setup();
  const bytes = new TextEncoder().encode("a".repeat(65535) + "🐈");
  send.mockReset().mockImplementation(async (_, options) => {
    const range = new Headers(options?.headers).get("Range");
    const first = range === "bytes=0-65535";
    expect(range).toBe(first ? "bytes=0-65535" : "bytes=65535-65538");
    return new Response(first ? bytes.slice(0, 65536) : bytes.slice(65535), {
      status: 206,
      headers: {
        "Content-Range": first
          ? "bytes 0-65535/65539"
          : "bytes 65535-65538/65539",
      },
    });
  });
  render(<Details session="s" turn={turn} after={0} show={vi.fn()} />);
  expect(send).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Read" }));
  await user.click(
    await screen.findByRole("button", { name: "Continue reading" }),
  );
  expect(await screen.findByText("🐈")).toBeTruthy();
  expect(send).toHaveBeenCalledTimes(2);
});

test("jump to a waiting item, then open its exact generation before answering", async () => {
  const user = userEvent.setup();
  const show = vi.fn();
  const text =
    '{"id":"call","title":"read file","input":{"target":9007199254740993}}';
  const field = {
    ...ref,
    item: 41,
    field: "tool_call",
    format: "json",
    end: text.length,
    generation: 8,
  };
  const page = {
    revision: 3,
    items: [{ type: "approval", id: "9" }],
    excerpts: [field],
  };
  send
    .mockReset()
    .mockResolvedValueOnce(Response.json(page))
    .mockResolvedValueOnce(new Response(text));
  const { rerender } = render(
    <Details
      session="s"
      turn={{ ...turn, next_item: 1, waiting_item: 41 }}
      after={0}
      show={show}
    />,
  );
  await user.click(
    screen.getByRole("button", { name: "Show pending request" }),
  );
  await waitFor(() => expect(show).toHaveBeenCalledTimes(1));
  expect(String(send.mock.calls[0]![0])).toContain(
    "/turns/t/items?revision=3&after=40",
  );
  const [next, after] = show.mock.calls[0]!;
  expect(next.next_item).toBeUndefined();
  expect(after).toBe(40);
  rerender(<Details session="s" turn={next} after={after} show={show} />);
  await user.click(screen.getByRole("button", { name: "Load full approval" }));
  await waitFor(() => expect(show).toHaveBeenCalledTimes(2));
  expect(String(send.mock.calls[1]![0])).toContain(
    "/turns/t/source?item=41&field=tool_call&generation=8",
  );
  expect(show.mock.calls[1]![0].items[0].tool_call).toEqual(JSON.parse(text));
  expect(show.mock.calls[1]![0].excerpts).toEqual([]);
  rerender(<Ask request={show.mock.calls[1]![0].items[0]} />);
  expect(screen.getByText(/9007199254740993/)).toBeTruthy();
  expect(screen.queryByText(/9007199254740992/)).toBeNull();
});

test("a short response never enables reuse of an input preview", async () => {
  const user = userEvent.setup();
  const show = vi.fn();
  send.mockReset().mockResolvedValueOnce(new Response("{}"));
  render(
    <Details
      session="s"
      turn={{
        ...turn,
        excerpts: [{ ...ref, item: 0, field: "message", format: "json" }],
      }}
      after={0}
      show={show}
    />,
  );
  await user.click(screen.getByRole("button", { name: "Load full message" }));
  expect((await screen.findByRole("alert")).textContent).toContain(
    "could not be read",
  );
  expect(show).not.toHaveBeenCalled();
});

vi.mock("../../../a2ui/Surface.tsx", () => ({
  Surface: () => <div>Loaded surface</div>,
}));

const props = { session: "s", mine: true, agent: "Agent" };
test.each([
  ["excerpt", true],
  ["excerpt", false],
  ["previous page", true],
  ["previous page", false],
] as const)(
  "keep items after a surface visible (%s, waiting %s)",
  async (where, waiting) => {
    const user = userEvent.setup();
    const onAnswer = vi.fn(async () => {});
    const paged = where === "previous page";
    const messages = JSON.stringify([{ text: "x".repeat(5000) }]);
    const tail: Turn["items"] = [
      { type: "answer", surface: "f", text: "Previous answer" },
      waiting
        ? {
            type: "approval",
            id: "7",
            options: [{ id: "allow", name: "Allow once" }],
          }
        : { type: "message", text: "Final reply" },
    ];
    const record: Turn = {
      ...turn,
      state: waiting ? "running" : "completed",
      waiting,
      waiting_item: waiting ? (paged ? 34 : 3) : undefined,
      items: [
        { type: "surface", id: "f", asked: true, messages: [] },
        ...(paged
          ? Array.from({ length: 31 }, () => ({
              type: "message" as const,
              text: "Earlier",
            }))
          : tail),
      ],
      next_item: paged ? 32 : undefined,
      excerpts: paged
        ? []
        : [{ ...ref, field: "messages", format: "json", end: messages.length }],
    };
    send
      .mockReset()
      .mockResolvedValueOnce(
        paged
          ? Response.json({ revision: 3, items: tail })
          : new Response(messages),
      );
    render(<TurnView {...props} turn={record} onAnswer={onAnswer} />);
    if (paged)
      await user.click(screen.getByRole("button", { name: "Next items" }));
    expect(await screen.findByText("Previous answer")).toBeTruthy();
    const label = waiting ? "Allow once" : "Final reply";
    expect(screen.getByText(label).closest("details")).toBeNull();
    if (!paged) {
      await user.click(
        screen.getByRole("button", { name: "Load full surface" }),
      );
      await screen.findByText("Loaded surface");
      if (!waiting) {
        expect(screen.getByText(label).closest("details")).toBeTruthy();
        await user.click(screen.getByText("1 answer"));
        expect(screen.getByText("Previous answer")).toBeTruthy();
      }
    }
    if (waiting) {
      await user.click(screen.getByRole("button", { name: label }));
      expect(onAnswer).toHaveBeenCalledExactlyOnceWith("t", "7", "allow");
    } else expect(screen.getAllByText(label)).toHaveLength(1);
    expect(send).toHaveBeenCalledTimes(1);
  },
);

test("show the scope of step counts and request searches", async () => {
  const user = userEvent.setup();
  const text = "x".repeat(512) + "beyond";
  const tools = Array.from({ length: 100 }, (_, i) => ({
    type: "tool_call" as const,
    id: String(i),
  }));
  const record: Turn = {
    ...turn,
    message: { ...turn.message, parts: [{ text: text.slice(0, 512) }] },
    items: tools.slice(0, 32),
    next_item: 32,
    excerpts: [{ ...ref, item: 0, field: "message", format: "json" }],
  };
  render(
    <TurnIndex
      turns={[record]}
      more={false}
      loading={false}
      failed={false}
      earlier={vi.fn()}
      jump={vi.fn()}
    />,
  );
  await user.click(screen.getByRole("button", { name: "Jump to turn" }));
  expect(await screen.findByText("32 steps shown")).toBeTruthy();
  expect(
    screen.getByText("Search covers loaded requests and previews only."),
  ).toBeTruthy();
  await user.type(
    screen.getByLabelText("Find a request or turn number"),
    "beyond",
  );
  expect(
    screen.getByText("No matches in loaded requests and previews"),
  ).toBeTruthy();
});

test.each([false, true])(
  "reach the last reply after a stream closes and on re-entry (long %s)",
  async (long) => {
    const user = userEvent.setup();
    const text = long ? "Final reply " + "x".repeat(6000) : "Final reply";
    const final = { type: "message" as const, text };
    const stream = {
      async *follow() {
        yield { turn: { ...turn, items: [final], excerpts: [] } };
      },
    };
    let finish!: () => void;
    const refresh = new Promise<void>((resolve) => {
      finish = resolve;
    });
    const talk = new Talk(stream as unknown as A2A, () => refresh);
    const end = talk.follow("agent", "s", "t");
    await waitFor(() => expect(talk.turns("s")).toHaveLength(1));
    const record = {
      ...turn,
      items: [{ type: "message" as const, text: "Introduction" }],
      excerpts: [],
      next_item: 1,
      last_message_item: 2049,
    };
    const view = () => (
      <TurnView {...props} turn={talk.turns("s")[0] ?? record} />
    );
    const live = render(view());
    expect(screen.getByText(/^Final reply/)).toBeTruthy();
    finish();
    await end;
    expect(talk.turns("s")).toHaveLength(0);
    live.rerender(view());
    for (const page of [live, null]) {
      const shown = page ?? render(view());
      send
        .mockReset()
        .mockResolvedValueOnce(
          Response.json({
            revision: 3,
            items: [{ ...final, text: text.slice(0, 1024) }],
            excerpts: long ? [{ ...ref, item: 2049, end: text.length }] : [],
          }),
        )
        .mockResolvedValueOnce(
          long
            ? new Response(text)
            : Response.json({ revision: 3, items: record.items, next_item: 1 }),
        );
      await user.click(
        screen.getByRole("button", { name: "Show last message" }),
      );
      expect(String(send.mock.calls[0]![0])).toContain("revision=3&after=2048");
      expect(screen.getAllByText(/^Final reply/)).toHaveLength(1);
      expect(screen.queryByText("Introduction")).toBeNull();
      expect(screen.queryByText("Next items")).toBeNull();
      if (long) {
        await user.click(screen.getByRole("button", { name: "Read" }));
        expect(await screen.findByText(text)).toBeTruthy();
        send.mockResolvedValueOnce(
          Response.json({ revision: 3, items: record.items, next_item: 1 }),
        );
      }
      await user.click(screen.getByRole("button", { name: "First items" }));
      expect(await screen.findByText("Introduction")).toBeTruthy();
      expect(screen.queryByText(/^Final reply/)).toBeNull();
      shown.unmount();
    }
  },
);

function toolPictures() {
  const client = new QueryClient();
  const cache = client.getQueryCache();
  const files = () =>
    cache
      .getAll()
      .filter((q) =>
        ["picture", "file", "thumbnail", "size"].includes(
          String(q.queryKey[0]),
        ),
      );
  const image = (name: string) => ({
    type: "image",
    name: name + ".svg",
    mimeType: "image/svg+xml",
    data: btoa(`<svg><text>${name}</text></svg>`),
  });
  const id = "draw";
  const start: Turn = {
    ...turn,
    state: "running",
    items: [],
    revision: undefined,
    excerpts: [],
  };
  let current = after(
    start,
    {
      type: "tool.call",
      data: { id, content: [image("A")], status: "in_progress" },
    },
    turn.created_at,
  );
  const view = () => (
    <QueryClientProvider client={client}>
      <TurnView {...props} turn={current} />
    </QueryClientProvider>
  );
  const page = render(view());
  const replace = (name: string) => {
    current = after(
      current,
      { type: "tool.update", data: { id, content: [image(name)] } },
      turn.created_at,
    );
    page.rerender(view());
  };
  return { files, replace, unmount: page.unmount };
}

test("release replaced tool pictures and viewer data while keeping the current image", async () => {
  const user = userEvent.setup();
  const { files, replace, unmount } = toolPictures();
  const open = async (name: string) => {
    await user.click(
      await screen.findByRole("button", { name: "Open " + name + ".svg" }),
    );
    await screen.findByRole("dialog", { name: name + ".svg" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  };
  await open("A");
  for (const name of ["B", "C"]) {
    replace(name);
    await screen.findByRole("button", { name: "Open " + name + ".svg" });
  }
  const step = screen.getByText("1 step");
  for (let i = 0; i < 2; i++) {
    fireEvent.click(step);
    expect(screen.getByRole("button", { name: "Open C.svg" })).toBeTruthy();
  }
  await open("C");
  await waitFor(() => expect(files().length).toBe(1));
  expect(files()[0]?.getObserversCount()).toBe(1);
  unmount();
  await waitFor(() => expect(files().length).toBe(0));
});

test("release file card queries after a broken live picture is replaced or removed", async () => {
  const { files, replace, unmount } = toolPictures();
  for (const name of ["A", "B", "C"]) {
    if (name !== "A") replace(name);
    const button = await screen.findByRole("button", {
      name: "Open " + name + ".svg",
    });
    fireEvent.error(button.querySelector("img")!);
    expect(await screen.findByTitle(name + ".svg")).toBeTruthy();
    await waitFor(() => {
      const keys = files().map((q) => q.queryKey);
      expect(keys.map(([kind]) => kind).sort()).toEqual([
        "picture",
        "size",
        "thumbnail",
      ]);
      expect(new Set(keys.map(([, key]) => key)).size).toBe(1);
    });
  }
  unmount();
  await waitFor(() => expect(files()).toHaveLength(0));
});

test("a saved snapshot replaces live items while keeping the input and exact approval target", () => {
  const saved = after(
    { ...turn, state: "running", items: [{ type: "message", text: "live" }] },
    {
      type: "turn.snapshot",
      data: {
        id: "t",
        state: "running",
        revision: 7,
        next_item: 2,
        waiting_item: 2,
        approvals: [{ id: "a" }],
        items: [
          { type: "message", text: "saved" },
          {
            type: "approval",
            id: "a",
            tool_call: { id: "r", input: { target: "9007199254740993" } },
          },
        ],
        excerpts: [ref],
      },
    },
    "",
  );
  expect(saved.message).toBe(turn.message);
  expect(saved.items).toHaveLength(2);
  expect(saved).toMatchObject({
    revision: 7,
    waiting: true,
    waiting_item: 2,
    next_item: 2,
    excerpts: [ref],
  });
  const item = saved.items![1]!;
  if (item.type !== "approval") throw new Error("missing approval");
  render(<Ask request={item} />);
  expect(screen.getByText(/9007199254740993/)).toBeTruthy();
  expect(
    after(saved, { type: "turn.snapshot", data: { id: "other" } }, ""),
  ).toBe(saved);
});
