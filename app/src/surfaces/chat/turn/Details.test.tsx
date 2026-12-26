import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  render as draw,
  type RenderOptions,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { beforeEach, expect, onTestFinished, test, vi } from "vitest";
import type { A2A } from "../../../client/a2a.ts";
import { after } from "../../../client/turn.ts";
import { Talk } from "../../../client/talk.ts";
import {
  Api,
  type Excerpt,
  type Item,
  type Turn,
} from "../../../client/api.ts";
import { TurnView } from "./TurnView.tsx";
import { Pictured } from "../files/Pictured.tsx";
import { TurnIndex } from "../TurnIndex.tsx";
import { Ask } from "./Ask.tsx";
import { Step } from "./Steps.tsx";
import { remainingItems } from "../queries.ts";
import { Details } from "./Details.tsx";

beforeEach(() => vi.stubGlobal("IntersectionObserver", undefined));

const send = vi.fn<typeof fetch>();
const api = new Api("https://api.example.com", send);
vi.mock("../../../shell/queries.ts", () => ({ useApi: () => api }));

const ref: Excerpt = {
  turn_id: "t",
  item: 1,
  at: "/text",
  body: "7",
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

// A turn is drawn with the queries of its window, where its pictures open.
const render = (ui: ReactElement, options?: RenderOptions) => {
  const client = new QueryClient();
  return draw(ui, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>
        <Pictured>{children}</Pictured>
      </QueryClientProvider>
    ),
    ...options,
  });
};

test("reads all the long values of a field and puts each in its place", async () => {
  const user = userEvent.setup();
  const show = vi.fn();
  const texts = new Map([
    ["1", "# Notes 🐈"],
    ["2", '{"lines":[1,2],"id":9007199254740993}'],
  ]);
  send.mockReset().mockImplementation(async (input) => {
    const url = new URL(String(input));
    const [, base, body] = /^(.*)\/bodies\/(.*)$/.exec(url.pathname)!;
    expect(base).toBe("/v1/sessions/s/turns/t");
    const text = texts.get(body!)!;
    expect(url.search).toBe(`?end=${new Blob([text]).size}`);
    return new Response(text);
  });
  const at = (at: string, body: string, json?: boolean): Excerpt => ({
    ...ref,
    at,
    body,
    json,
    end: new Blob([texts.get(body)!]).size,
  });
  render(
    <Details
      base="/v1/sessions/s/turns/t"
      name="input"
      refs={[at("/input/files/0/a~1b.md", "1"), at("/input/of", "2", true)]}
      item={{ type: "tool_call", id: "write" }}
      value={{ files: [{ "a/b.md": "# Not" }], of: null, mode: "w" }}
      expanded={false}
      show={show}
    />,
  );
  expect(send).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Show full input" }));
  await waitFor(() =>
    expect(show).toHaveBeenCalledExactlyOnceWith({
      files: [{ "a/b.md": "# Notes 🐈" }],
      of: { lines: [1, 2], id: "9007199254740993" },
      mode: "w",
    }),
  );
});

test("join a waiting item, then open all of it before answering", async () => {
  const user = userEvent.setup();
  const show = vi.fn();
  const text = `{"target":9007199254740993,"why":"${"x".repeat(1 << 20)}"}`;
  const page = {
    revision: 3,
    items: [
      {
        type: "approval",
        id: "9",
        tool_call: { id: "call", title: "read file", input: null },
      },
    ],
    excerpts: [
      {
        ...ref,
        item: 41,
        at: "/tool_call/input",
        body: "8",
        end: text.length,
        json: true,
      },
    ],
  };
  send
    .mockReset()
    .mockResolvedValueOnce(Response.json(page))
    .mockResolvedValueOnce(new Response(text));
  const first = {
    ...turn,
    state: "running" as const,
    waiting: true,
    items: Array(40).fill({ type: "message", text: "before" }),
    excerpts: [],
    next_item: 40,
    waiting_item: 41,
  };
  const next = await remainingItems(
    api,
    "s",
    first,
    new AbortController().signal,
  );
  expect(String(send.mock.calls[0]![0])).toContain(
    "/turns/t/items?revision=3&after=40",
  );
  expect(next.next_item).toBeUndefined();
  expect(next.items).toHaveLength(41);
  render(<TurnView {...props} turn={{ ...first, ...next }} onAnswer={show} />);
  // It is not read of itself: it is very long.
  expect(screen.queryByText(/9007199254740993/)).toBeNull();
  expect(screen.queryByRole("group")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Load full approval" }));
  await screen.findByText(/9007199254740993/);
  expect(
    screen.getByRole("group", { name: "Waits for an answer" }),
  ).toBeTruthy();
  expect(String(send.mock.calls[1]![0])).toContain(
    `/turns/t/bodies/8?end=${text.length}`,
  );
  expect(screen.queryByText(/9007199254740992/)).toBeNull();
});

test("a short response never enables reuse of an input preview", async () => {
  const user = userEvent.setup();
  const show = vi.fn();
  send.mockReset().mockResolvedValueOnce(new Response("{}"));
  render(
    <Details
      base=""
      name="message"
      refs={[{ ...ref, item: 0, at: "/message", json: true }]}
      expanded={false}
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
        : [{ ...ref, at: "/messages", json: true, end: messages.length }],
    };
    send
      .mockReset()
      .mockResolvedValueOnce(
        paged
          ? Response.json({ revision: 3, items: tail })
          : new Response(messages),
      );
    const joined = paged
      ? {
          ...record,
          ...(await remainingItems(
            api,
            "s",
            record,
            new AbortController().signal,
          )),
        }
      : record;
    render(<TurnView {...props} turn={joined} onAnswer={onAnswer} />);
    await screen.findByText("Loaded surface");
    const label = waiting ? "Allow once" : "Final reply";
    if (!waiting) {
      expect(screen.getByText(label).closest("details")).toBeTruthy();
      await user.click(screen.getByText("1 answer"));
      expect(screen.getByText("Previous answer")).toBeTruthy();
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
    excerpts: [{ ...ref, item: 0, at: "/message", json: true }],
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
      last_message_item: 129,
    };
    const view = () => (
      <TurnView {...props} turn={talk.turns("s")[0] ?? record} />
    );
    const live = render(view());
    expect(screen.getByText(/^Final reply/)).toBeTruthy();
    finish();
    await end;
    expect(talk.turns("s")).toHaveLength(0);
    for (const page of [live, null]) {
      send.mockReset().mockImplementation(async (input) => {
        const url = new URL(String(input));
        if (url.pathname.includes("/bodies/")) return new Response(text);
        const offset = Number(url.searchParams.get("after"));
        const count = Math.min(32, 129 - offset);
        const more = offset + count < 129;
        const items = Array.from({ length: count }, (_, i) => ({
          type: "tool_call",
          id: String(offset + i),
        }));
        return Response.json({
          revision: 3,
          items: more
            ? items
            : [...items.slice(0, -1), { ...final, text: text.slice(0, 1024) }],
          next_item: more ? offset + count : undefined,
          excerpts:
            !more && long ? [{ ...ref, item: 129, end: text.length }] : [],
        });
      });
      const joined = await remainingItems(
        api,
        "s",
        record,
        new AbortController().signal,
      );
      const full = <TurnView {...props} turn={{ ...record, ...joined }} />;
      const shown = page ?? render(full);
      if (page) page.rerender(full);
      expect(send).toHaveBeenCalledTimes(4);
      expect(screen.getByText("Introduction")).toBeTruthy();
      expect(screen.getByText("127 calls")).toBeTruthy();
      expect(screen.getAllByText(/^Final reply/)).toHaveLength(1);
      expect(screen.queryByText("Next items")).toBeNull();
      if (long) {
        await user.click(screen.getByRole("button", { name: "Show more" }));
        expect(await screen.findByText(text)).toBeTruthy();
        await user.click(screen.getByRole("button", { name: "Show less" }));
        expect(screen.queryByText(text)).toBeNull();
      }
      shown.unmount();
    }
  },
);

function toolPictures() {
  const client = new QueryClient();
  const cache = client.getQueryCache();
  // What the page reads of files. The others are let go of after a while.
  const files = () =>
    cache
      .getAll()
      .filter(
        (q) =>
          q.isActive() &&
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
  const steps = () => page.container.querySelector("details > summary")!;
  return { files, replace, steps, unmount: page.unmount };
}

test("shows a picture that two calls got once, until each call shows its own", async () => {
  const user = userEvent.setup();
  const image = (letter: string) => ({
    type: "image",
    mimeType: "image/svg+xml",
    data: btoa(`<svg><text>${letter}</text></svg>`),
  });
  const call = (id: string, filename: string, letter: string): Item => ({
    type: "tool_call",
    id,
    title: id,
    status: "completed",
    input: { filename },
    content: [image(letter)],
  });
  render(
    <TurnView
      {...props}
      turn={{
        ...turn,
        excerpts: [],
        items: [
          call("get", "a.svg", "A"),
          call("read", "copy.svg", "A"),
          // As large as the others, and not the same.
          call("draw", "b.svg", "B"),
          { type: "message", text: "Two pictures." },
        ],
      }}
    />,
  );
  const names = (list: HTMLElement) =>
    within(list)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label"));
  const drawn = screen.getByRole("list", { name: "Pictures" });
  await waitFor(() =>
    expect(names(drawn)).toEqual(["Open a.svg", "Open b.svg"]),
  );
  expect(within(drawn).getAllByRole("listitem")).toHaveLength(2);
  await user.click(within(drawn).getByRole("button", { name: "Open b.svg" }));
  const viewer = await screen.findByRole("dialog", { name: "b.svg" });
  expect(within(viewer).getByText("2 / 2")).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  await user.click(screen.getByText("get, read, draw"));
  expect(
    screen.getAllByRole("list", { name: "Pictures" }).flatMap(names),
  ).toEqual(["Open a.svg", "Open copy.svg", "Open b.svg"]);
});

test("reads each picture by its address once it is near, and one too large only when it is asked for", async () => {
  const come: (() => void)[] = [];
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      readonly #seen: IntersectionObserverCallback;
      constructor(seen: IntersectionObserverCallback) {
        this.#seen = seen;
      }
      observe() {
        const entry = { isIntersecting: true } as IntersectionObserverEntry;
        const self = this as unknown as IntersectionObserver;
        come.push(() => this.#seen([entry], self));
      }
      disconnect() {}
    },
  );
  const waiting = new Map<string, (response: Response) => void>();
  send.mockReset().mockImplementation((input) => {
    const { pathname, search } = new URL(String(input));
    expect(search).toBe("?end=12&decode=base64");
    return new Promise((answer) => waiting.set(pathname.at(-1)!, answer));
  });
  // Two calls got the same picture, and two others another.
  const pictures = [
    { sha256: "same", size: 9 },
    { sha256: "same", size: 9 },
    { sha256: "other", size: 9 },
    { sha256: "large", size: 48 * 2 ** 20 },
  ];
  render(
    <TurnView
      {...props}
      turn={{
        ...turn,
        excerpts: [],
        items: [
          ...pictures.map(({ sha256, size }, at): Item => ({
            type: "tool_call",
            id: `call-${at}`,
            title: "draw",
            status: "completed",
            content: [
              {
                type: "image",
                name: `${at}.svg`,
                mimeType: "image/svg+xml",
                digest: sha256,
                size,
                url: `/v1/sessions/s/turns/t/bodies/${at}?end=12&decode=base64`,
              },
            ],
          })),
          { type: "message", text: "Three pictures." },
        ],
      }}
    />,
  );
  const drawn = screen.getByRole("list", { name: "Pictures" });
  expect(drawn.children).toHaveLength(3);
  expect(waiting.size).toBe(0);
  act(() => come.forEach((near) => near()));
  await waitFor(() => expect([...waiting.keys()].sort()).toEqual(["0", "2"]));
  waiting.get("2")!(new Response("<svg/>"));
  expect(
    await screen.findByRole("button", { name: "Open 2.svg" }),
  ).toBeTruthy();
  // One that could not be read is still told of.
  waiting.get("0")!(Response.json({}, { status: 410 }));
  expect(await screen.findByTitle("0.svg")).toBeTruthy();
  expect(screen.getByText("48.0 MB")).toBeTruthy();
  expect([...waiting.keys()]).not.toContain("3");
});

test("shows the top of a picture that is too long to make out whole", async () => {
  const { replace, unmount } = toolPictures();
  const loaded = async (name: string, width: number, height: number) => {
    const button = await screen.findByRole("button", {
      name: `Open ${name}.svg`,
    });
    const image = button.querySelector("img")!;
    Object.defineProperties(image, {
      naturalWidth: { value: width },
      naturalHeight: { value: height },
    });
    fireEvent.load(image);
    return [button.dataset.long, image.getAttribute("height")];
  };
  expect(await loaded("A", 1280, 5200)).toEqual(["true", null]);
  replace("B");
  expect(await loaded("B", 720, 1280)).toEqual([undefined, "480"]);
  // A small one is no trouble.
  replace("C");
  expect(await loaded("C", 20, 300)).toEqual([undefined, "300"]);
  unmount();
});

test("release replaced tool pictures and viewer data while keeping the current image", async () => {
  const user = userEvent.setup();
  const { files, replace, unmount, steps } = toolPictures();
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
  const step = steps();
  for (let i = 0; i < 2; i++) {
    fireEvent.click(step);
    expect(screen.getByRole("button", { name: "Open C.svg" })).toBeTruthy();
  }
  await open("C");
  await waitFor(() => expect(files().length).toBe(1));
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

test("while watching a snapshot read only the growing text suffix, then start with previews on re-entry", async () => {
  const user = userEvent.setup();
  const first = "first " + "x".repeat(5000);
  const suffix = " 김";
  const total = first.length + 4;
  const ranges: (string | null)[] = [];
  send.mockReset().mockImplementation(async (_, options) => {
    const range = new Headers(options?.headers).get("Range");
    ranges.push(range);
    if (range)
      return new Response(suffix, {
        status: 206,
        headers: {
          "Content-Range": `bytes ${first.length}-${total - 1}/${total}`,
        },
      });
    return new Response(ranges.length === 1 ? first : first + suffix);
  });
  const saved = {
    ...turn,
    items: [
      { type: "message" as const, text: "first" },
      { type: "message" as const, text: "Still here" },
    ],
    excerpts: [{ ...ref, end: total }],
  };
  const active = render(
    <TurnView
      {...props}
      turn={{
        ...saved,
        state: "running",
        excerpts: [{ ...ref, end: first.length }],
      }}
    />,
  );
  expect(await screen.findByText(first)).toBeTruthy();
  active.rerender(<TurnView {...props} turn={saved} />);
  expect(await screen.findByText(first + suffix)).toBeTruthy();
  expect(ranges).toEqual([null, `bytes=${first.length}-`]);
  active.unmount();
  render(<TurnView {...props} turn={saved} />);
  expect(screen.getByText("first")).toBeTruthy();
  expect(screen.getByText("Still here")).toBeTruthy();
  expect(ranges).toHaveLength(2);
  await user.click(screen.getByText("Show more"));
  expect(await screen.findByText(first + suffix)).toBeTruthy();
  await user.click(screen.getByText("Show less"));
  expect(screen.getByText("first")).toBeTruthy();
});

test("shows the latest steps of what goes on, and folds them as the agent speaks", () => {
  const read = (name: string): Item => ({
    type: "tool_call",
    id: name,
    kind: "read",
    title: `Read ${name}`,
    status: "completed",
    locations: [{ path: name }],
  });
  const files = ["a.go", "b.go", "c.go", "d.go", "e.go", "f.go"];
  const at = (state: Turn["state"], ...items: Item[]) => (
    <TurnView {...props} turn={{ ...turn, state, items, excerpts: [] }} />
  );
  const seen = () => files.filter((name) => screen.queryByText(name));
  const drawn = render(at("running", ...files.slice(0, 4).map(read)));
  expect(seen()).toEqual(["a.go", "b.go", "c.go", "d.go"]);
  expect(document.querySelector("article summary")).toHaveProperty(
    "hidden",
    true,
  );
  drawn.rerender(at("running", ...files.map(read)));
  expect(seen()).toEqual(["d.go", "e.go", "f.go"]);

  // The line that tells all of it opens all of it, which then stays open.
  // happy-dom toggles on a mouse's click that a handler prevents.
  fireEvent(
    screen.getByText("Read 6 files"),
    new Event("click", { bubbles: true, cancelable: true }),
  );
  expect(seen()).toEqual(files);
  const said: Item = { type: "message", text: "All read" };
  drawn.rerender(at("completed", ...files.map(read), said));
  expect(screen.getByText("a.go").closest("details")!.open).toBe(true);
  drawn.unmount();

  // Where they did not, it is one line from when the agent speaks.
  render(at("running", ...files.map(read), said));
  expect(screen.getByText("Read 6 files").closest("details")!.open).toBe(false);
});

test("a step that failed is what the work is about only if it is the last", () => {
  const run = (id: string, status: "failed" | "completed"): Item => ({
    type: "tool_call",
    id,
    kind: "execute",
    title: "go test",
    status,
    input: { command: "go test" },
  });
  const worked = (...items: Item[]) =>
    render(<TurnView {...props} turn={{ ...turn, items, excerpts: [] }} />);
  const passed = worked(run("1", "failed"), run("2", "completed"));
  expect(screen.getByText("Ran 2 commands")).toBeTruthy();
  expect(screen.getByText("1 failed").dataset.past).toBeDefined();
  passed.unmount();
  worked(run("1", "completed"), run("2", "failed"));
  expect(screen.getByText("Ran go test")).toBeTruthy();
  expect(screen.getByText("1 failed").dataset.past).toBeUndefined();
});

test("a plan does not part the work that it is of", () => {
  const call: Item = {
    type: "tool_call",
    id: "1",
    kind: "read",
    title: "Read a.go",
    status: "completed",
  };
  render(
    <TurnView
      {...props}
      turn={{
        ...turn,
        items: [
          { type: "thought", text: "First" },
          { type: "plan", entries: [{ content: "Read", status: "completed" }] },
          call,
          { ...call, id: "2", title: "Read b.go" },
        ],
        excerpts: [],
      }}
    />,
  );
  const [plan, work] = document.querySelectorAll("article details");
  expect(plan!.textContent).toContain("1 of 1");
  expect(work!.querySelector("summary")!.textContent).toContain("Read 2 files");
  expect(work!.textContent).toContain("Thought");
});

test("tells each tool by its name and what it was given, and no words of a thought that is alone", async () => {
  const user = userEvent.setup();
  const call = (id: string, tool: string, input: object): Item => ({
    type: "tool_call",
    id,
    kind: "other",
    title: `studio: ${tool}`,
    status: "completed",
    mcp: { server: "s", tool },
    input,
  });
  const items: Item[] = [
    { type: "thought", text: "Look at it first." },
    { type: "message", text: "I'll see what there is." },
    call("1", "get_workflow", { action: "list" }),
    call("2", "get_workflow", { action: "analyze", filename: "cover.json" }),
    call("3", "enqueue", { seed: 7 }),
    { type: "thought", text: "Sum it up." },
    { type: "message", text: "It is queued." },
  ];
  render(<TurnView {...props} turn={{ ...turn, items, excerpts: [] }} />);
  // All of it is where it was told.
  const [thought, steps] = [
    screen.getAllByText("Thought")[0]!,
    screen.getByText("get_workflow ×2, enqueue"),
  ];
  const lines = [
    thought,
    screen.getByText("I'll see what there is."),
    steps,
    screen.getByText("It is queued."),
  ];
  for (const [at, line] of lines.slice(1).entries()) {
    expect(
      lines[at]!.compareDocumentPosition(line) &
        Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  }
  expect(thought.closest("summary")!.textContent).toBe("Thought");
  expect(screen.queryByText("Look at it first.")).toBeNull();
  await user.click(thought);
  expect(screen.getByText("Look at it first.")).toBeTruthy();

  await user.click(steps);
  expect(
    [...steps.closest("details")!.querySelectorAll("b, b + span, details")].map(
      ({ textContent }) => textContent,
    ),
  ).toEqual([
    "get_workflow",
    "list",
    "get_workflow",
    "analyze · cover.json",
    "enqueue",
    "seed 7",
    "ThoughtSum it up.",
  ]);
});

test("asks to allow a tool of an MCP server by its name, whatever its kind", () => {
  const call = {
    id: "1",
    kind: "fetch",
    title: "studio: get_page",
    input: { url: "https://example.com" },
  };
  const asked = (mcp?: { server: string; tool: string }) =>
    render(
      <Ask
        request={{ type: "approval", id: "a", tool_call: { ...call, mcp } }}
      />,
    );
  asked().unmount();
  const { container } = asked({ server: "s", tool: "get_page" });
  expect(container.textContent).toContain("Allow this?get_page");
  // The person answers for all that it is given.
  expect(container.textContent).toContain("https://example.com");
});

test("a long plan that goes on shows what is done now with what is next to it", async () => {
  const user = userEvent.setup();
  const entries = Array.from({ length: 20 }, (_, at) => ({
    content: `Step ${at + 1}`,
    status: (["completed", "in_progress", "pending"] as const)[
      Math.sign(at - 9) + 1
    ],
  }));
  const shown = (state: Turn["state"], ended_at?: string) => {
    const { unmount } = render(
      <TurnView
        {...props}
        turn={{
          ...turn,
          state,
          ended_at,
          items: [{ type: "plan", entries }],
          excerpts: [],
        }}
      />,
    );
    return unmount;
  };
  const steps = () =>
    screen.getAllByRole("listitem").map((entry) => entry.textContent);
  const unmount = shown("running");
  expect(screen.getByText("9 of 20")).toBeTruthy();
  expect(steps()).toEqual([9, 10, 11, 12, 13, 14].map((at) => `Step ${at}`));
  await user.click(screen.getByRole("button", { name: "Show all 20" }));
  expect(steps()).toHaveLength(20);
  unmount();
  shown("completed", new Date().toISOString());
  expect(document.querySelectorAll("article li")).toHaveLength(20);
});

test("a live tool result can expand independently of the text that follows it", async () => {
  const user = userEvent.setup();
  const text = "Tool start " + "a".repeat(5200) + " Tool end";
  const items: Turn["items"] = [
    {
      type: "tool_call",
      id: "check",
      title: "Long log",
      content: [{ type: "text", text: text.slice(0, 1024) }],
    },
    { type: "message", text: "message " + "m".repeat(5500) + " complete" },
  ];
  send.mockReset().mockResolvedValueOnce(new Response(text));
  render(
    <TurnView
      {...props}
      turn={{
        ...turn,
        state: "running",
        items,
        // The tool gave the same as its output.
        excerpts: ["/content/0/text", "/output"].map((at) => ({
          ...ref,
          at,
          end: text.length,
          sha256: "same",
        })),
      }}
    />,
  );
  // The work folds into its line once the agent speaks.
  const [folded, step] = screen.getAllByText("Long log");
  await user.click(folded!);
  await user.click(step!);
  expect(screen.getByText(/truncated.*bytes/)).toBeTruthy();
  expect(screen.queryByText(/Tool end/)).toBeNull();
  expect(screen.getByText(/ complete$/)).toBeTruthy();
  expect(send).not.toHaveBeenCalled();
  expect(screen.queryByText("Show full output")).toBeNull();
  await user.click(screen.getByText("Show full result"));
  expect(await screen.findByText(text)).toBeTruthy();
  await user.click(screen.getByText("Show less"));
  expect(screen.queryByText(/Tool end/)).toBeNull();
});

test.each(["input", "output"])(
  "the long %s keeps the tool error visible exactly once",
  async (field) => {
    const errors = vi.spyOn(console, "error");
    onTestFinished(() => errors.mockRestore());
    const user = userEvent.setup();
    const call = {
      type: "tool_call" as const,
      id: "run",
      title: "Run check",
      status: "failed" as const,
      output: "ERROR-1234",
    };
    const full = call.output + " " + "x".repeat(5000);
    send.mockReset().mockResolvedValueOnce(new Response(full));
    const excerpts = [{ ...ref, at: `/${field}`, end: full.length }];
    const view = render(
      <TurnView
        {...props}
        turn={{ ...turn, state: "running", items: [call], excerpts }}
      />,
      { reactStrictMode: true },
    );
    await user.click(screen.getByText("Run check", { selector: "b" }));
    expect(screen.getAllByText("ERROR-1234")).toHaveLength(1);
    if (field === "output") {
      await user.click(screen.getByText("Show full output"));
      expect(await screen.findByText(full)).toBeTruthy();
      expect(screen.queryByText(call.output)).toBeNull();
      await user.click(screen.getByText("Show less"));
      expect(screen.getAllByText(call.output)).toHaveLength(1);
    } else {
      expect(screen.getByText("Show full input")).toBeTruthy();
      view.rerender(
        <TurnView
          {...props}
          turn={{
            ...turn,
            state: "running",
            items: [
              { ...call, content: [{ type: "text", text: "actual result" }] },
            ],
            excerpts,
          }}
        />,
      );
      expect(screen.getByText("actual result")).toBeTruthy();
      expect(screen.queryByText("ERROR-1234")).toBeNull();
      expect(screen.getByText("Show full input")).toBeTruthy();
    }
    expect(errors).not.toHaveBeenCalled();
  },
);

test("shows v2 paths and patch lines on the tool and a patchless operation for approval", () => {
  const content = {
    type: "diff",
    changes: [{ operation: "modify", path: "/app.ts" }],
    patch: {
      format: "git_patch",
      text: "--- /app.ts\n+++ /app.ts\n@@ -1 +1 @@\n-alpha\n+beta\n",
    },
  };
  const call = {
    id: "edit",
    kind: "edit",
    status: "completed",
    content: [content],
  };
  const { rerender } = render(
    <Step call={{ type: "tool_call", ...call }} over />,
  );
  expect(screen.getByText("beta")).toBeTruthy();
  expect(screen.getByText("alpha")).toBeTruthy();
  rerender(
    <Ask
      request={{
        type: "approval",
        id: "permission",
        tool_call: { ...call, content: [{ ...content, patch: undefined }] },
      }}
    />,
  );
  expect(screen.getAllByText("/app.ts").length).toBeGreaterThan(0);
  expect(screen.getByText("Modified · Line changes unavailable")).toBeTruthy();
  expect(screen.queryByText("alpha")).toBeNull();
});

test("tells a command by what the agent says that it is for, and shows all of it inside", async () => {
  const user = userEvent.setup();
  const command = "cat > sum.py <<'EOF'\nprint(1 + 1)\nEOF\npython sum.py";
  const run = (input: object): Turn => ({
    ...turn,
    excerpts: [],
    items: [
      {
        type: "tool_call",
        id: "run",
        kind: "execute",
        title: command,
        status: "completed",
        input,
      },
    ],
  });
  const view = (current: Turn) => (
    <QueryClientProvider client={new QueryClient()}>
      <TurnView {...props} turn={current} />
    </QueryClientProvider>
  );
  const { container, rerender } = render(
    view(run({ command, description: "Add two numbers" })),
  );
  const [work] = container.querySelectorAll("details");
  const line = () => work!.querySelector("summary")!.textContent;
  // One step is told, not counted.
  expect(line()).toBe("Add two numbers");
  // A command that no one described goes by its first line.
  rerender(view(run({ command })));
  expect(line()).toBe("Ran cat > sum.py <<'EOF' …");

  await user.click(work!.querySelector("summary")!);
  const step = work!.querySelector("details")!;
  expect(step.querySelector("summary")!.textContent).toBe(
    "Rancat > sum.py <<'EOF' …",
  );
  expect(step.querySelector("pre")!.textContent).toBe(command);
});
