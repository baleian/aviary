import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, beforeEach, expect, test, vi } from "vitest";
import { messageOf } from "../../client/a2a.ts";
import type { Item, Message, Turn } from "../../client/api.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions } from "../../example/sessions.ts";
import { surface } from "../../example/surfaces.ts";
import { nearPictures, open, sidebar } from "../../testing.tsx";

// The renderer of surfaces is read before a test waits for what it draws.
beforeAll(async () => {
  await import("../../a2ui/Surface.tsx");
}, 60_000);

beforeEach(nearPictures);

const session = sessions.find((s) => s.title === "Sign-ups this month")!;
const path = "/s/research/chat/" + session.id;
const turn = (seq: number, items: Item[] = []): Turn => ({
  id: "turn-" + seq,
  seq,
  state: "completed",
  created_at: "2026-01-01T00:00:00Z",
  revision: 4,
  message: {
    messageId: "m" + seq,
    role: "ROLE_USER",
    parts: [{ text: "Turn " + seq }],
  },
  items,
});
afterEach(() => {
  vi.restoreAllMocks();
});

const svg = (name: string) =>
  `<svg xmlns="http://www.w3.org/2000/svg"><text>${name}</text></svg>`;
const picture = (name: string) => ({
  type: "image",
  name: name + ".svg",
  data: btoa(svg(name)),
  mimeType: "image/svg+xml",
});
function inspectImages(user: ReturnType<typeof userEvent.setup>) {
  const blobs = new Map<string, Blob>();
  vi.spyOn(URL, "createObjectURL").mockImplementation((bytes) => {
    const url = "blob:test-" + blobs.size;
    blobs.set(url, bytes as Blob);
    return url;
  });
  const saves: { name: string; bytes: Blob }[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    saves.push({ name: this.download, bytes: blobs.get(this.href)! });
  });
  return async (name: string, inline = true) => {
    const file = name + ".svg";
    const preview = await screen.findByRole("button", {
      name: "Open " + file,
    });
    await user.click(preview);
    const viewer = within(await screen.findByRole("dialog", { name: file }));
    if (inline) {
      const image = preview.querySelector("img")!;
      expect(await blobs.get(image.src)!.text()).toBe(svg(name));
    }
    const bytes = await waitFor(() => {
      const blob = blobs.get(viewer.getByRole("img").getAttribute("src")!);
      expect(blob).toBeTruthy();
      return blob!;
    });
    await user.click(viewer.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(saves).toHaveLength(1));
    const saved = saves.pop()!;
    expect([await bytes.text(), saved.name, await saved.bytes.text()]).toEqual([
      svg(name),
      file,
      svg(name),
    ]);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  };
}

test.each(["message", "tool_call"] as const)(
  "view and save the right %s image across item pages",
  async (type) => {
    const user = userEvent.setup();
    const inspect = inspectImages(user);
    const image = (name: string): Item => ({
      type,
      id: name,
      status: "completed",
      content: [picture(name)],
    });
    const first = {
      ...turn(1, [
        image("A"),
        ...Array.from({ length: 31 }, () => ({
          type: "message" as const,
          text: "earlier",
        })),
      ]),
      next_item: 32,
    };
    const pages: string[] = [];
    open(path, {
      send: async (input, init) => {
        const url = new URL(String(input));
        if (url.pathname.endsWith("/turns"))
          return Response.json({ turns: [first] });
        if (url.pathname.endsWith("/turn-1/items")) {
          const after = url.searchParams.get("after");
          pages.push(after ?? "first");
          return Response.json(
            after ? { revision: 4, items: [image("B")] } : first,
          );
        }
        return exampleFetch(input, init);
      },
    });
    for (const name of ["A", "B", "A"]) {
      await inspect(name, type === "tool_call");
    }
    expect(pages).toEqual(["32"]);
    expect(screen.queryByText("Next items")).toBeNull();
  },
);

test("reads the rest of a turn by itself once the server has room", async () => {
  let asked = 0;
  open(path, {
    send: async (input, init) => {
      const { pathname } = new URL(String(input));
      const said = (text: string): Item => ({ type: "message", text });
      if (pathname.endsWith("/turns"))
        return Response.json({
          turns: [{ ...turn(1, [said("The beginning.")]), next_item: 1 }],
        });
      if (!pathname.endsWith("/items")) return exampleFetch(input, init);
      return ++asked === 1
        ? Response.json(
            { code: "request_busy", message: "retry later" },
            { status: 429 },
          )
        : Response.json({ revision: 4, items: [said("The rest.")] });
    },
  });
  await screen.findByText("The rest.", {}, { timeout: 3000 });
  expect(asked).toBe(2);
});

const form = (id: string, value: string) =>
  surface(
    id,
    [
      { id: "root", component: "Column", children: ["field", "send"] },
      {
        id: "field",
        component: "TextField",
        label: "Name",
        value: { "@path": "/name" },
      },
      {
        id: "send",
        component: "Button",
        child: "label",
        action: {
          event: { name: "save", context: { name: { "@path": "/name" } } },
        },
      },
      { id: "label", component: "Text", text: "Save name" },
    ],
    { name: value },
  );

test.each([
  [4, 3],
  [3, 4],
])(
  "restore edited surfaces in turn order when #%i loads before #%i",
  async (firstEdit, secondEdit) => {
    const user = userEvent.setup();
    const original = turn(1, [form("a", "initial"), form("b", "separate")]);
    const another = turn(2, [form("a", "another turn")]);
    const edit = (seq: number, name: string) => ({
      ...turn(seq),
      message: {
        messageId: "m" + seq,
        ...messageOf({
          text: "Saved " + seq,
          act: {
            task: original.id,
            surface: "a",
            action: { name: "save" },
            data: { name, notes: "x".repeat(8500) },
          },
        }),
      },
    });
    const updates = [edit(3, "first"), edit(4, "latest")];
    const bodies = new Map<string, string>();
    const previews = updates.map((t) => {
      const data = JSON.stringify(t.message);
      expect(data.length).toBeGreaterThan(8192);
      bodies.set(t.id, data);
      return {
        ...t,
        message: {
          role: "ROLE_USER",
          parts: [t.message.parts[0]],
          referenceTaskIds: t.message.referenceTaskIds,
        },
        excerpts: [
          {
            turn_id: t.id,
            item: 0,
            at: "/message",
            body: "message",
            json: true,
            end: new TextEncoder().encode(data).length,
          },
        ],
      };
    });
    const reads: string[] = [];
    const presses: unknown[] = [];
    const mount = () =>
      open(path, {
        send: async (input, init) => {
          const url = new URL(String(input));
          if (url.pathname.endsWith("/turns"))
            return Response.json({
              turns: [...previews.toReversed(), another, original],
            });
          if (url.pathname.endsWith("/bodies/message")) {
            const id = url.pathname.split("/").at(-3)!;
            reads.push(id);
            if (id === "turn-" + secondEdit) await later;
            return new Response(bodies.get(id));
          }
          if (url.pathname.endsWith("/message:stream")) {
            presses.push(JSON.parse(String(init?.body)).message);
            return new Response(null, { status: 503 });
          }
          return exampleFetch(input, init);
        },
      });
    let release!: () => void;
    const later = new Promise<void>((done) => {
      release = done;
    });
    mount();
    const article = (seq: number) =>
      within(document.querySelector<HTMLElement>(`[data-turn="turn-${seq}"]`)!);
    await screen.findByDisplayValue("another turn");
    await waitFor(() => expect(reads).toHaveLength(2));
    await waitFor(() =>
      expect(
        article(1).getByRole("button", { name: "Go to turn #" + secondEdit }),
      ).toBeTruthy(),
    );
    expect(article(1).queryAllByRole("textbox", { hidden: true })).toHaveLength(
      0,
    );
    release();
    const input = await article(1).findByDisplayValue("latest");
    expect(article(1).getByDisplayValue("separate")).toBeTruthy();
    expect(article(2).getByDisplayValue("another turn")).toBeTruthy();
    expect(reads.sort()).toEqual(
      ["turn-" + firstEdit, "turn-" + secondEdit].sort(),
    );
    await user.type(input, "!");
    await user.click(
      article(1).getAllByRole("button", { name: "Save name" })[0]!,
    );
    await waitFor(() => expect(presses).toHaveLength(1));
    expect(presses[0]).toMatchObject({
      referenceTaskIds: [original.id],
      metadata: {
        a2uiRendererDataModel: { surfaces: { a: { name: "latest!" } } },
      },
      parts: [
        { text: "Save name" },
        {
          data: [{ action: { surfaceId: "a", context: { name: "latest!" } } }],
        },
      ],
    });
  },
);

const activity =
  "https://github.com/baleian/aviary/blob/main/docs/src/content/docs/reference/extensions/activity/v1.md";

// Hold the first send between acceptance and the read back from history.
function liveTurn(
  items?: (url: URL) => Promise<Response>,
  body?: (id: string) => Promise<Response>,
) {
  const original = turn(1, [form("a", "initial"), form("b", "separate")]);
  const presses: Message[] = [];
  const reads: string[] = [];
  let saved: Turn | undefined;
  let beforeRead: (() => Promise<void>) | undefined;
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  open(path, {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith(`/${session.id}/turns`)) {
        if (beforeRead) await beforeRead();
        return Response.json({ turns: saved ? [saved, original] : [original] });
      }
      if (items && url.pathname.endsWith("/items")) return items(url);
      const read = /\/bodies\/(.*)$/.exec(url.pathname)?.[1];
      if (read) {
        reads.push(read);
        return body ? body(read) : Response.json(presses[0]);
      }
      if (url.pathname.endsWith("/message:stream")) {
        presses.push(JSON.parse(String(init?.body)).message);
        if (presses.length > 1)
          return Response.json(
            { error: { message: "queue full" } },
            { status: 400 },
          );
        return new Response(
          new ReadableStream<Uint8Array>({
            start(c) {
              stream = c;
            },
          }),
          { headers: { "content-type": "text/event-stream" } },
        );
      }
      return exampleFetch(input, init);
    },
  });
  const write = (event: object) =>
    stream.enqueue(
      new TextEncoder().encode(`data: ${JSON.stringify(event)}\n\n`),
    );
  const { id, seq, created_at } = turn(2);
  const status = (state = "TASK_STATE_WORKING") => ({
    state,
    timestamp: created_at,
  });
  const publish = (wait?: () => Promise<void>) => {
    saved = record([]);
    saved.state = "running";
    beforeRead = wait;
  };
  const accept = () => {
    if (!saved) publish();
    write({
      task: {
        id,
        contextId: session.id,
        status: status(),
        metadata: {
          [activity]: { id, seq, created_at, state: "running", items: [] },
        },
      },
    });
  };
  const tell = (type: string, data: object) =>
    write({
      statusUpdate: {
        taskId: id,
        contextId: session.id,
        status: status(
          type === "turn.completed" ? "TASK_STATE_COMPLETED" : undefined,
        ),
        metadata: { [activity]: { type, data } },
      },
    });
  function record(items: Item[]) {
    const message = presses[0]!;
    const row: Turn = {
      ...turn(2, items),
      message,
    };
    const end = new TextEncoder().encode(JSON.stringify(message)).length;
    if (end > 8192) {
      row.message = {
        messageId: message.messageId,
        role: "ROLE_USER",
        parts: [message.parts[0]!],
        referenceTaskIds: message.referenceTaskIds,
      };
      row.excerpts = [
        {
          turn_id: id,
          item: 0,
          at: "/message",
          body: "message",
          json: true,
          end,
        },
      ];
    }
    return row;
  }
  async function finish(items: Item[] = []) {
    saved = record([...items, { type: "message", text: "Stored answer" }]);
    tell("turn.completed", {});
    stream.close();
    await screen.findByText("Stored answer");
  }
  return { publish, accept, tell, finish, presses, reads };
}

test.each([
  [12, "stay", "after"],
  [9000, "stay", "after"],
  [9000, "stay", "before"],
  [8500, "return during execution", "after"],
  [8500, "return before acceptance", "after"],
  [12, "return before acceptance", "before"],
  [8500, "return before acceptance", "before"],
  [8500, "return with history ahead of the stream", "before"],
] as const)(
  "keep drafts for a %i character Surface submission (%s, edit %s acceptance)",
  async (size, visit, edit) => {
    const user = userEvent.setup();
    const live = liveTurn();
    const previewFirst = visit === "return with history ahead of the stream";
    let release!: () => void;
    const paused = new Promise<void>((resolve) => (release = resolve));
    const readHistory = vi.fn(() => paused);
    const returnToSession = async () => {
      await user.click(
        sidebar().getByRole("link", { name: /Summarize the retrieval paper/ }),
      );
      await screen.findByRole("region", {
        name: "Summarize the retrieval paper",
      });
      expect(screen.queryByRole("button", { name: "Save name" })).toBeNull();
      if (previewFirst) {
        // Let the cached page go stale before returning to it.
        const now = Date.now;
        vi.spyOn(Date, "now").mockImplementation(() => now() + 2000);
        live.publish(readHistory);
      }
      await user.click(
        sidebar().getByRole("link", { name: /Sign-ups this month/ }),
      );
    };
    let a = await screen.findByDisplayValue("initial");
    let b = screen.getByDisplayValue("separate");
    const save = () => screen.getAllByRole("button", { name: "Save name" });
    fireEvent.change(a, { target: { value: "x".repeat(size) } });
    await user.click(save()[0]!);
    await waitFor(() => expect(live.presses).toHaveLength(1));
    if (visit === "return before acceptance" || previewFirst) {
      await returnToSession();
      a = await screen.findByDisplayValue("initial");
      b = screen.getByDisplayValue("separate");
      expect(live.reads).toEqual([]);
    }
    const writeDrafts = () => {
      fireEvent.change(a, { target: { value: "later" } });
      fireEvent.change(b, { target: { value: "separate-draft" } });
    };
    const checkDrafts = () => {
      expect(screen.getByDisplayValue("later")).toBe(a);
      expect(screen.getByDisplayValue("separate-draft")).toBe(b);
      expect(live.reads).toEqual([]);
    };
    if (previewFirst)
      await waitFor(() => expect(readHistory).toHaveBeenCalled());
    if (edit === "before") writeDrafts();
    if (previewFirst) {
      const buttons = save();
      release();
      await screen.findByRole("button", { name: "Go to turn #2" });
      expect(screen.queryByRole("button", { name: "Save name" })).toBeNull();
      for (const button of buttons)
        expect(button).toHaveProperty("disabled", true);
      checkDrafts();
      expect(live.presses).toHaveLength(1);
    }
    live.accept();
    live.tell("message.delta", { text: "Accepted" });
    await screen.findByText("Accepted");
    expect(screen.queryByRole("button", { name: "Go to turn #2" })).toBeNull();
    expect(save()).toHaveLength(2);
    if (visit === "return during execution") {
      await returnToSession();
      a = await screen.findByDisplayValue("x".repeat(size));
      b = screen.getByDisplayValue("separate");
    }
    if (edit === "after") {
      expect(screen.getByDisplayValue("x".repeat(size))).toBe(a);
      expect(screen.getByDisplayValue("separate")).toBe(b);
      writeDrafts();
    }
    checkDrafts();
    await live.finish();
    expect(
      screen.queryByRole("button", { name: "Load full message" }) !== null,
    ).toBe(size > 8192);
    checkDrafts();
    for (const [index, surface, name] of [
      [0, "a", "later"],
      [1, "b", "separate-draft"],
      [0, "a", "later"],
    ] as const) {
      const before = live.presses.length;
      await user.click(save()[index]!);
      await waitFor(() => expect(live.presses).toHaveLength(before + 1));
      expect(live.presses.at(-1)).toMatchObject({
        referenceTaskIds: ["turn-1"],
        metadata: {
          a2uiRendererDataModel: { surfaces: { [surface]: { name } } },
        },
        parts: [
          { text: "Save name" },
          { data: [{ action: { surfaceId: surface, context: { name } } }] },
        ],
      });
    }
    expect(live.reads).toEqual([]);
    if (visit === "stay" && edit === "before") {
      await returnToSession();
      await screen.findByDisplayValue("x".repeat(size));
      expect(screen.getByDisplayValue("separate")).toBeTruthy();
      expect(live.reads).toHaveLength(1);
    }
  },
);

test("show and save replacement images during a stream and after refresh", async () => {
  const user = userEvent.setup();
  const inspect = inspectImages(user);
  const decode = vi.spyOn(globalThis, "atob");
  const live = liveTurn();
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const id = "draw";
  live.tell("tool.call", {
    id,
    status: "in_progress",
    content: [picture("A")],
  });
  await inspect("A");
  live.tell("tool.update", { id, status: "in_progress" });
  live.tell("message.delta", { text: "Drawing" });
  await screen.findByText("Drawing");
  await inspect("A");
  const decoded = decode.mock.calls.filter(
    ([data]) => data === picture("A").data,
  ).length;
  expect(decoded).toBe(1);
  const final = { id, status: "completed", content: [picture("B")] };
  live.tell("tool.update", final);
  await inspect("B");
  await live.finish([{ type: "tool_call", ...final }]);
  await inspect("B");
  expect(live.reads).toEqual([]);
});

test("an open image stays as its turn goes on and ends, and leads to the others", async () => {
  const user = userEvent.setup();
  const live = liveTurn();
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const drew = (name: string) => ({
    id: name,
    status: "completed",
    content: [picture(name)],
  });
  live.tell("tool.call", drew("A"));
  await user.click(await screen.findByRole("button", { name: "Open A.svg" }));
  const viewer = await screen.findByRole("dialog", { name: "A.svg" });
  live.tell("tool.call", drew("B"));
  await within(viewer).findByRole("button", { name: "Next" });
  await live.finish(
    ["A", "B"].map((name): Item => ({ type: "tool_call", ...drew(name) })),
  );
  expect(viewer.isConnected).toBe(true);
  expect(viewer.getAttribute("aria-label")).toBe("A.svg");
  await user.keyboard("{ArrowRight}");
  expect(viewer.getAttribute("aria-label")).toBe("B.svg");
  await user.keyboard("{ArrowRight}{ArrowLeft}");
  expect(viewer.getAttribute("aria-label")).toBe("A.svg");
});

test("an open image keeps its place as another takes it", async () => {
  const user = userEvent.setup();
  const live = liveTurn();
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const draw = (id: string, name: string) =>
    live.tell("tool.call", {
      id,
      status: "completed",
      content: [picture(name)],
    });
  const viewer = () => screen.getByRole("dialog").getAttribute("aria-label");
  const next = async (key: "Left" | "Right", name: string) => {
    await user.keyboard(`{Arrow${key}}`);
    expect(viewer()).toBe(name + ".svg");
  };
  // The agent gets an image and reads it from where it was saved. Folded,
  // the calls show it once.
  draw("get", "A");
  draw("read", "A");
  draw("other", "B");
  await screen.findByRole("button", { name: "Open B.svg" });
  // It leads on to the other one, and not to the same once more.
  await user.click(screen.getAllByRole("button", { name: "Open A.svg" })[0]!);
  await screen.findByRole("dialog", { name: "A.svg" });
  await screen.findByText("1 / 2");
  await next("Right", "B");
  await next("Left", "A");
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await user.click(screen.getAllByRole("button", { name: "Open A.svg" })[1]!);
  await screen.findByRole("dialog", { name: "A.svg" });
  live.tell("message.delta", { text: "Both are there." });
  await waitFor(() =>
    expect(document.querySelectorAll("[aria-label='Open A.svg']")).toHaveLength(
      1,
    ),
  );
  await next("Right", "B");
  await next("Left", "A");
  await next("Left", "A");
  // The call has another image in place of the one that is open.
  live.tell("tool.update", { id: "get", content: [picture("C")] });
  live.tell("tool.update", { id: "read", content: [picture("C")] });
  await waitFor(() =>
    expect(document.querySelector("[aria-label='Open A.svg']")).toBeNull(),
  );
  expect(viewer()).toBe("A.svg");
  await next("Right", "B");
  await next("Left", "C");
});

// A picture whose bytes the content has not, and where they are.
const { data: _data, ...unread } = picture("");
const apart = (name: string, body: string, at = 0) => ({
  content: { ...unread, name: name + ".svg", data: "" },
  ref: {
    at: `/content/${at}/data`,
    body,
    end: picture(name).data.length,
    sha256: name,
  },
});

test("later tools and text flow while a replaced image is still loading", async () => {
  const user = userEvent.setup();
  const inspect = inspectImages(user);
  let release!: (value: Response) => void;
  const slow = new Promise<Response>((resolve) => (release = resolve));
  const live = liveTurn(undefined, async (id) =>
    id === "3" ? slow : new Response(svg("B")),
  );
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const drew = (name: string, body: string) => {
    const { content, ref } = apart(name, body);
    return { id: "draw", content: [content], bodies: [ref] };
  };
  live.tell("tool.call", { status: "in_progress", ...drew("A", "3") });
  await waitFor(() => expect(live.reads).toEqual(["3"]));
  live.tell("tool.call", {
    id: "read",
    status: "completed",
    title: "Read report",
  });
  live.tell("message.delta", { text: "Already streaming" });
  await screen.findByText("Already streaming");
  await screen.findByText("2 steps");
  live.tell("tool.update", drew("B", "4"));
  await inspect("B");
  release(
    Response.json({ code: "body_gone", message: "Changed" }, { status: 410 }),
  );
  live.tell("tool.update", { id: "draw", status: "completed" });
  live.tell("message.delta", { text: " while loading" });
  await screen.findByText("Already streaming while loading");
  await inspect("B");
  expect(screen.queryByRole("button", { name: "Open A.svg" })).toBeNull();
  const final = { id: "draw", content: [picture("C")] };
  live.tell("tool.update", final);
  await inspect("C");
  expect(screen.queryByRole("button", { name: "Open B.svg" })).toBeNull();
  expect(new Set(live.reads)).toEqual(new Set(["3", "4"]));
  await live.finish([{ type: "tool_call", ...final }]);
  await inspect("C");
});

test.each(["tool_call", "message", "thought"] as const)(
  "open the pictures of a %s automatically, even with the work folded",
  async (type) => {
    const user = userEvent.setup();
    const inspect = inspectImages(user);
    const names = ["A", "B"];
    const pictures = names.map((name, at) => apart(name, name, at));
    const saved = turn(1, [
      {
        type,
        id: "image",
        status: "completed",
        content: pictures.map(({ content }) => content),
      } as Item,
    ]);
    saved.excerpts = pictures.map(({ ref }) => ({
      ...ref,
      turn_id: saved.id,
      item: 1,
    }));
    const reads = new Set<string>();
    open(path, {
      send: async (input, init) => {
        const url = new URL(String(input));
        if (url.pathname.endsWith("/turns"))
          return Response.json({ turns: [saved] });
        const read = /\/turn-1\/bodies\/(.*)$/.exec(url.pathname)?.[1];
        if (read) {
          reads.add(read);
          expect(url.searchParams.get("decode")).toBe("base64");
          return new Response(svg(read));
        }
        return exampleFetch(input, init);
      },
    });
    for (const name of names) await inspect(name, type === "tool_call");
    expect([...reads].sort()).toEqual(names);
  },
);

test("one folded group spans all pages, with lazy output for only the long call", async () => {
  const user = userEvent.setup();
  const tools: Item[] = Array.from({ length: 100 }, (_, i) => ({
    type: "tool_call",
    id: String(i),
    status: "completed",
    kind: "read",
    title: "Read part-" + (i + 1),
    content: [20, 50, 80].includes(i + 1)
      ? [picture(String(i + 1))]
      : undefined,
  }));
  const text = "Start log\n" + "x".repeat(8000) + "\nEnd log";
  tools[99] = {
    ...(tools[99] as Extract<Item, { type: "tool_call" }>),
    content: [{ type: "text", text: "Start log" }],
  };
  const pages: number[] = [];
  const reads: string[] = [];
  open(path, {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/turns"))
        return Response.json({
          turns: [{ ...turn(1, tools.slice(0, 32)), next_item: 32 }],
        });
      if (url.pathname.endsWith("/items")) {
        const start = Number(url.searchParams.get("after"));
        pages.push(start);
        return Response.json({
          revision: 4,
          ...(start === 96
            ? {
                items: [
                  ...tools.slice(start),
                  { type: "message", text: "Completed audit." },
                ],
                excerpts: [
                  {
                    turn_id: "turn-1",
                    item: 100,
                    at: "/content/0/text",
                    body: "301",
                    end: text.length,
                  },
                ],
              }
            : { items: tools.slice(start, start + 32), next_item: start + 32 }),
        });
      }
      if (url.pathname.includes("/bodies/")) {
        reads.push(url.pathname.split("/").at(-1)!);
        return new Response(text);
      }
      return exampleFetch(input, init);
    },
  });
  const group = await screen.findByText("Read 100 files");
  expect(group.closest("details")!.open).toBe(false);
  expect(screen.getByText("Completed audit.")).toBeTruthy();
  expect(pages).toEqual([32, 64, 96]);
  const images = () =>
    screen.getAllByRole("button", { name: /^Open (20|50|80)\.svg$/ });
  await waitFor(() => expect(images()).toHaveLength(3));
  await user.click(group);
  await waitFor(() => expect(images()).toHaveLength(3));
  expect(screen.getAllByText(/^part-\d+$/).map((x) => x.textContent)).toEqual(
    tools.map((_, i) => "part-" + (i + 1)),
  );
  await user.click(screen.getByText("part-100"));
  expect(screen.getByText(/truncated/)).toBeTruthy();
  expect(screen.getByText("Start log")).toBeTruthy();
  expect(screen.queryByText("Download content")).toBeNull();
  expect(reads).toEqual([]);
  await user.click(screen.getByText("Show full result"));
  expect(await screen.findByText(/End log/)).toBeTruthy();
  expect(reads).toEqual(["301"]);
  expect(screen.queryByText(/truncated/)).toBeNull();
});

test("a newer live checkpoint never replaces an assembled turn with its first page", async () => {
  const user = userEvent.setup();
  const pages: string[] = [];
  let release!: (response: Response) => void;
  const next = new Promise<Response>((resolve) => (release = resolve));
  const live = liveTurn(async (url) => {
    const revision = url.searchParams.get("revision")!;
    pages.push(revision);
    switch (revision) {
      case "4":
        return Response.json({
          revision: 4,
          items: [{ type: "message", text: "Original reply" }],
        });
      case "5":
        return Response.json(
          { code: "changed", message: "Changed" },
          { status: 412 },
        );
      default:
        return next;
    }
  });
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const snapshot = (revision: number) =>
    live.tell("turn.snapshot", {
      ...turn(2, [{ type: "message", text: "First page" }]),
      state: "running",
      revision,
      next_item: 1,
    });
  snapshot(4);
  const previous = await screen.findByText("Original reply");
  snapshot(5);
  await waitFor(() => expect(pages).toEqual(["4", "5"]));
  expect(previous.isConnected).toBe(true);
  snapshot(6);
  await waitFor(() => expect(pages).toEqual(["4", "5", "6"]));
  expect(previous.isConnected).toBe(true);
  release(
    Response.json({
      revision: 6,
      items: [{ type: "message", text: "Latest reply" }],
    }),
  );
  await screen.findByText("Latest reply");
  expect(screen.queryByText("Original reply")).toBeNull();
  await live.finish();
});

test("the final snapshot keeps streamed steps and text on screen until its last page arrives", async () => {
  const user = userEvent.setup();
  let release!: (response: Response) => void;
  const page = new Promise<Response>((resolve) => (release = resolve));
  const items = vi.fn(() => page);
  let show!: (response: Response) => void;
  const source = new Promise<Response>((resolve) => (show = resolve));
  const load = vi.fn(() => source);
  const live = liveTurn(items, load);
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  const tools = Array.from({ length: 33 }, (_, i) => ({
    type: "tool_call" as const,
    id: String(i),
    title: "Read file-" + i,
    status: "completed" as const,
  }));
  for (const { id, title, status } of tools)
    live.tell("tool.call", { id, title, status });
  const prefix = "Last " + "a".repeat(4300);
  live.tell("message.delta", { text: prefix, begins: true });
  const did = /^Read file-0, .* 29 more calls$/;
  await screen.findByText(did);
  live.tell("message.delta", { text: "piece" });
  const answer = await screen.findByText(/piece$/);
  live.tell("turn.snapshot", { ...turn(2, tools.slice(0, 32)), next_item: 32 });
  await waitFor(() => expect(items).toHaveBeenCalledOnce());
  expect(answer.isConnected).toBe(true);
  expect(screen.getByText(did)).toBeTruthy();
  release(
    Response.json({
      revision: 4,
      items: [tools[32], { type: "message", text: prefix.slice(0, 4096) }],
      excerpts: [
        {
          turn_id: "turn-2",
          item: 34,
          at: "/text",
          body: "34",
          end: prefix.length + 5,
        },
      ],
    }),
  );
  await waitFor(() => expect(load).toHaveBeenCalledOnce());
  expect(screen.getByText(/piece$/)).toBeTruthy();
  show(new Response(prefix + "saved"));
  await screen.findByText(/saved$/);
  expect(screen.queryByText(/piece$/)).toBeNull();
  expect(screen.getByText(did)).toBeTruthy();
  await live.finish(tools);
});

// A long change of a file, whose lines are in a body.
const apartIn = (content: ReturnType<typeof patch>, body: string) => ({
  content: [{ ...content, patch: { ...content.patch, text: "" } }],
  bodies: [
    {
      at: "/content/0/patch/text",
      body,
      end: content.patch.text.length,
    },
  ],
});

const patch = (path: string, before: string, after: string) => ({
  type: "diff",
  changes: [{ path, operation: "modify" }],
  patch: {
    format: "git_patch",
    text: `--- ${path}\n+++ ${path}\n@@ -1 +1 @@\n-${before}\n+${after}\n`,
  },
});

test.each([true, false])(
  "Changes follows live edits without rereading an earlier patch (delayed %s)",
  async (delayed) => {
    const user = userEvent.setup();
    const patches = [
      patch("/a.ts", "original", "middle"),
      patch("/c.ts", "first", "second"),
      patch("/c.ts", "first", "replacement"),
    ];
    const long = (nth: number) => apartIn(patches[nth]!, String(nth));
    let release!: () => void;
    const gate = new Promise<void>((resolve) => (release = resolve));
    const live = liveTurn(undefined, async (id) => {
      if (delayed && id === "0") await gate;
      return new Response(patches[Number(id)]!.patch.text);
    });
    await user.click(
      (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
    );
    await waitFor(() => expect(live.presses).toHaveLength(1));
    live.accept();
    live.tell("tool.call", { id: "a", status: "completed", ...long(0) });
    await user.click(await screen.findByRole("button", { name: "Changes" }));
    const panel = within(
      await screen.findByRole("region", { name: "Changes" }),
    );
    await waitFor(() => expect(live.reads).toEqual(["0"]));
    if (!delayed) expect(await panel.findByText("middle")).toBeTruthy();
    live.tell("tool.call", {
      id: "b",
      status: "completed",
      content: [patch("/a.ts", "middle", "final")],
    });
    live.tell("tool.call", { id: "c", status: "in_progress", ...long(1) });
    live.tell("message.delta", { text: "Still working" });
    await screen.findByText("Still working");
    release();
    expect(await panel.findByText("final")).toBeTruthy();
    expect(panel.getByText("original")).toBeTruthy();
    expect(panel.queryByText("middle")).toBeNull();
    expect(live.reads).toEqual(["0"]);
    await user.click(panel.getByRole("button", { name: "Collapse all" }));
    expect(panel.queryByText("final")).toBeNull();
    live.tell("tool.update", { id: "c", status: "completed" });
    expect(await panel.findByText("second")).toBeTruthy();
    expect(panel.queryByText("final")).toBeNull();
    live.tell("tool.update", { id: "c", ...long(2) });
    expect(await panel.findByText("replacement")).toBeTruthy();
    expect(panel.queryByText("second")).toBeNull();
    expect(panel.queryByText("final")).toBeNull();
    await user.click(panel.getByRole("button", { name: /^a[.]ts/ }));
    expect(panel.getByText("final")).toBeTruthy();
    expect(live.reads).toEqual(["0", "1", "2"]);
    await live.finish();
  },
);

test("Changes keeps the search, its focus and what is scrolled while a later edit is read", async () => {
  const user = userEvent.setup();
  const patches = [
    patch("/src/0.ts", "old 0", "new 0"),
    patch("/src/late.ts", "early", "late"),
  ];
  let release!: () => void;
  const gate = new Promise<void>((resolve) => (release = resolve));
  const live = liveTurn(undefined, async (id) => {
    if (id === "1") await gate;
    return new Response(patches[Number(id)]!.patch.text);
  });
  const tell = (item: number, nth: number) =>
    live.tell("tool.call", {
      id: String(item),
      status: "completed",
      ...apartIn(patches[nth]!, String(nth)),
    });
  await user.click(
    (await screen.findAllByRole("button", { name: "Save name" }))[0]!,
  );
  await waitFor(() => expect(live.presses).toHaveLength(1));
  live.accept();
  tell(1, 0);
  for (let at = 1; at < 8; at++)
    live.tell("tool.call", {
      id: String(at + 1),
      status: "completed",
      content: [patch(`/src/${at}.ts`, "old " + at, "new " + at)],
    });
  await user.click(await screen.findByRole("button", { name: "Changes" }));
  const panel = within(await screen.findByRole("region", { name: "Changes" }));
  await panel.findByText("8 / 8");
  const filter = panel.getByRole("searchbox", { name: "Filter files" });
  await user.type(filter, "src");
  const files = panel.getByRole("navigation", { name: "Files" });
  files.scrollTop = 150;
  const line = panel.getByText("new 5");
  expect(panel.getByText("+8")).toBeTruthy();

  tell(9, 1);
  // The last review is not told as the result of the edit.
  await panel.findByText("Checking for changes…");
  expect(panel.queryByText("+8")).toBeNull();
  expect(document.activeElement).toBe(filter);
  release();
  await panel.findByText("late");
  expect(panel.queryByText("Checking for changes…")).toBeNull();
  expect(panel.getByText("+9")).toBeTruthy();
  expect(panel.getByText("9 / 9")).toBeTruthy();
  expect(panel.getByDisplayValue("src")).toBe(filter);
  expect(document.activeElement).toBe(filter);
  expect(panel.getByRole("navigation", { name: "Files" })).toBe(files);
  expect(files.scrollTop).toBe(150);
  expect(panel.getByText("new 5")).toBe(line);
  await live.finish();
});
