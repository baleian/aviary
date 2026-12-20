import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { messageOf } from "../../client/a2a.ts";
import type { Item, Message, Turn } from "../../client/api.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions } from "../../example/sessions.ts";
import { surface } from "../../example/surfaces.ts";
import { open, sidebar } from "../../testing.tsx";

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
      if (pages.length < 2)
        await user.click(
          screen.getByRole("button", {
            name: name === "A" ? "Next items" : "First items",
          }),
        );
    }
    expect(pages).toEqual(["32", "first"]);
  },
);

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
  "restore edited surfaces in turn order when opening #%i then #%i",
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
            field: "message",
            generation: 1,
            format: "json",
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
          if (url.pathname.endsWith("/source")) {
            const id = url.pathname.split("/").at(-2)!;
            reads.push(id);
            return new Response(bodies.get(id));
          }
          if (url.pathname.endsWith("/message:stream")) {
            presses.push(JSON.parse(String(init?.body)).message);
            return new Response(null, { status: 503 });
          }
          return exampleFetch(input, init);
        },
      });
    const first = mount();
    await screen.findByDisplayValue("another turn");
    first.close();
    mount();
    await screen.findByDisplayValue("another turn");
    expect(reads).toEqual([]);
    const article = (seq: number) =>
      within(document.querySelector<HTMLElement>(`[data-turn="turn-${seq}"]`)!);
    const load = async (seq: number) => {
      const row = article(seq);
      await user.click(row.getByRole("button", { name: "Load full message" }));
      await waitFor(() =>
        expect(
          row.queryByRole("button", { name: "Load full message" }),
        ).toBeNull(),
      );
    };
    expect(article(1).queryByRole("button", { name: "Save name" })).toBeNull();
    expect(article(1).queryAllByRole("textbox", { hidden: true })).toHaveLength(
      0,
    );
    await user.click(article(1).getByRole("button", { name: "Go to turn #3" }));
    expect(document.activeElement).toBe(
      document.querySelector('[data-turn="turn-3"]'),
    );
    await load(firstEdit);
    expect(article(1).queryByRole("button", { name: "Save name" })).toBeNull();
    expect(article(1).queryAllByRole("textbox", { hidden: true })).toHaveLength(
      0,
    );
    expect(
      article(1).getByRole("button", { name: "Go to turn #" + secondEdit }),
    ).toBeTruthy();
    await load(secondEdit);
    const input = await article(1).findByDisplayValue("latest");
    expect(article(1).getByDisplayValue("separate")).toBeTruthy();
    expect(article(2).getByDisplayValue("another turn")).toBeTruthy();
    expect(reads).toEqual(["turn-" + firstEdit, "turn-" + secondEdit]);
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
function liveTurn() {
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
      if (url.pathname.endsWith("/source")) {
        reads.push(url.pathname);
        return Response.json(presses[0]);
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
          field: "message",
          format: "json",
          generation: 1,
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
      await screen.findByRole("button", { name: "Go to turn #2" });
      expect(live.reads).toEqual([]);
      await user.click(
        screen.getByRole("button", { name: "Load full message" }),
      );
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
