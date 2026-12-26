import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import type { Fetch } from "../../platform/platform.ts";
import { device, hold, open, sidebar } from "../../testing.tsx";

const lunch = sessions.find((other) => other.title === "점심 메뉴 추천")!;
const conversation = `/s/default/chat/${lunch.id}`;

async function chooseAgent(
  user: ReturnType<typeof userEvent.setup>,
  name: string,
) {
  await user.click(await screen.findByRole("combobox", { name: "Agent" }));
  await user.click(
    await screen.findByRole("option", { name: new RegExp("^" + name) }),
  );
  await screen.findByRole("textbox", { name: "Message " + name });
}

function failedSends(...failures: string[]) {
  const requests: string[] = [];
  const replies = failures.map(() => hold());
  let sent = 0;
  const send: Fetch = async (input, init) => {
    const path = new URL(String(input)).pathname;
    if (path.endsWith("/tasks/task-42")) {
      requests.push("get");
      throw new TypeError("disconnected");
    }
    if (!path.endsWith("/message:stream") && !path.endsWith("/message:send"))
      return exampleFetch(input, init);
    requests.push("send");
    const index = sent++;
    const failure = failures[index];
    await replies[index]!.pending;
    if (failure === "lost") throw new TypeError("disconnected");
    if (failure === "empty")
      return new Response("", {
        headers: { "Content-Type": "text/event-stream" },
      });
    if (failure === "refused")
      return Response.json(
        { error: { message: "queue full" } },
        { status: 400 },
      );
    return Response.json(
      {
        error: {
          code: 500,
          message: "busy",
          status: "INTERNAL",
          details: [
            {
              "@type": "type.googleapis.com/google.rpc.ErrorInfo",
              domain: "a2a-protocol.org",
              reason: "SERVER_ERROR",
              metadata: { code: "task_response_busy", taskId: "task-42" },
            },
          ],
        },
      },
      { status: 500 },
    );
  };
  return { requests, send, replies };
}

test.each([
  ["new", "lost", "Check your sessions"],
  ["new", "busy", "Check task task-42"],
  ["existing", "lost", "Check this session"],
  ["existing", "busy", "Check task task-42"],
  ["again", "empty", "Check this session"],
  ["again", "busy", "Check task task-42"],
  ["again", "refused", "Not sent: queue full"],
])("reports %s send after %s response", async (where, failure, notice) => {
  const user = userEvent.setup();
  const on = device();
  const { requests, send, replies } = failedSends(failure);
  const path = where === "new" ? "/s/default/chat/new" : conversation;
  if (where === "again") {
    const sdk = sessions.find((s) => s.title === "Bump the payment SDK to v4")!;
    open(`/s/platform/chat/${sdk.id}`, { send });
    await user.click(await screen.findByRole("button", { name: "Send again" }));
  } else {
    open(path, { on, send });
    await user.type(
      await screen.findByRole("textbox", { name: /^Message / }),
      "Hello{Enter}",
    );
  }
  // A pending turn temporarily hides Send again.
  if (where !== "new") await screen.findByText("Sending");
  replies[0]!.release();
  await screen.findByText(notice, { exact: false });
  if (failure !== "refused")
    expect(screen.queryByText(/^Not sent:/)).toBeNull();
  if (where !== "again") {
    const draft = () =>
      screen.findByRole<HTMLTextAreaElement>("textbox", { name: /^Message / });
    expect((await draft()).value).toBe("Hello");
    cleanup();
    open(path, { on, send });
    const field = await draft();
    expect(field.value).toBe("Hello");
    expect(screen.getByText(notice, { exact: false })).toBeTruthy();
    if (where === "new") {
      await chooseAgent(user, "coder");
      expect(screen.queryByText(notice, { exact: false })).toBeNull();
      await chooseAgent(user, "assistant");
    } else {
      await user.click(
        await sidebar().findByRole("link", { name: /Fizz buzz/ }),
      );
      await screen.findByRole("region", { name: "Fizz buzz in Go" });
      expect(screen.queryByText(notice, { exact: false })).toBeNull();
      await user.click(
        await sidebar().findByRole("link", { name: /점심 메뉴 추천/ }),
      );
    }
    await screen.findByText(notice, { exact: false });
    const restored = await draft();
    await user.clear(restored);
    await user.type(restored, "Next");
    expect(screen.queryByText(notice, { exact: false })).toBeNull();
  }
  expect(requests).toEqual(failure === "busy" ? ["send", "get"] : ["send"]);
});

test.each([
  "untouched",
  "text",
  "file",
  "cleared",
  "removed",
  "sent",
  "refused",
])("a delayed failure only restores the untouched draft (%s)", async (next) => {
  const user = userEvent.setup();
  const messages: string[][] = [];
  const { pending, release } = hold();
  const send: Fetch = async (input, init) => {
    if (!String(input).endsWith("/message:stream"))
      return exampleFetch(input, init);
    const { message } = JSON.parse(String(init?.body));
    messages.push(
      message.parts.map(
        (part: { text?: string; filename?: string }) =>
          part.text ?? part.filename,
      ),
    );
    if (messages.length === 1) {
      await pending;
      throw new TypeError("lost");
    }
    if (next === "sent") return exampleFetch(input, init);
    return Response.json(
      { error: { message: "second refused" } },
      { status: 400 },
    );
  };
  open(conversation, { send });
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  const field = chat.getByRole<HTMLTextAreaElement>("textbox");
  const button = chat.getByRole<HTMLButtonElement>("button", { name: "Send" });
  const attach = async (name: string) => {
    await user.upload(
      chat.getByLabelText("Files to attach"),
      new File(["file"], name, { type: "text/plain" }),
    );
    await waitFor(() => expect(button.disabled).toBe(false));
  };
  if (next !== "file") await attach("A.txt");
  await user.type(field, "A{Enter}");
  await chat.findByText("Sending");
  expect(messages[0]).toEqual(next === "file" ? ["A"] : ["A", "A.txt"]);
  if (next === "file" || next === "removed") await attach("B.txt");
  else if (next !== "untouched") await user.type(field, "B");
  if (next === "cleared") await user.clear(field);
  if (next === "removed")
    await user.click(chat.getByRole("button", { name: "Remove B.txt" }));
  if (next === "sent" || next === "refused") {
    await user.click(button);
    await chat.findByText(
      next === "sent" ? /You said: “B”/ : "Not sent: second refused",
    );
  }
  release();
  await waitFor(() => expect(chat.queryByText("Sending")).toBeNull());
  if (next !== "untouched")
    expect((await chat.findByRole("alert")).textContent).toContain(
      "Earlier message",
    );
  if (next === "sent" || next === "cleared" || next === "removed") {
    expect(field.value).toBe("");
    expect(chat.queryByRole("list", { name: "Attached" })).toBeNull();
  } else if (next === "refused") {
    expect(field.value).toBe("B");
    expect(chat.getByText("Not sent: second refused")).toBeTruthy();
    expect(chat.queryByRole("list", { name: "Attached" })).toBeNull();
  } else {
    if (next === "untouched") await chat.findByText(/Check this session/);
    await user.click(button);
    await chat.findByText("Not sent: second refused");
    expect(messages[1]).toEqual(
      next === "untouched"
        ? ["A", "A.txt"]
        : next === "text"
          ? ["B"]
          : ["B.txt"],
    );
  }
});

test("a removed upload finishing during a send cannot change its draft", async () => {
  const user = userEvent.setup();
  const upload = hold();
  const request = hold();
  const send: Fetch = async (input, init) => {
    if (String(input).endsWith("/files?name=gone.txt")) await upload.pending;
    if (String(input).endsWith("/message:stream")) {
      await request.pending;
      throw new TypeError("lost");
    }
    return exampleFetch(input, init);
  };
  open(conversation, { send });
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  await user.upload(
    chat.getByLabelText("Files to attach"),
    new File(["old"], "gone.txt"),
  );
  await chat.findByText("Uploading");
  await user.click(chat.getByRole("button", { name: "Remove gone.txt" }));
  const field = chat.getByRole<HTMLTextAreaElement>("textbox");
  await user.type(field, "A{Enter}");
  await chat.findByText("Sending");
  await act(async () => upload.release());
  request.release();
  await chat.findByText(/Check this session/);
  expect(field.value).toBe("A");
  expect(chat.queryByRole("list", { name: "Attached" })).toBeNull();
});

test("stops the upload of a file that is removed, or left behind", async () => {
  const user = userEvent.setup();
  const uploads = new Map<string, AbortSignal>();
  const send: Fetch = async (input, init) => {
    const name = new URL(String(input)).searchParams.get("name");
    if (!name) return exampleFetch(input, init);
    uploads.set(name, init!.signal!);
    return Response.json(
      { code: "request_busy", message: "retry later" },
      { status: 429 },
    );
  };
  open(conversation, { send });
  const chat = within(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  );
  await user.upload(chat.getByLabelText("Files to attach"), [
    new File(["a"], "removed.txt"),
    new File(["b"], "left.txt"),
  ]);
  expect(await chat.findAllByText("Uploading")).toHaveLength(2);
  const stopped = () =>
    [...uploads].filter(([, signal]) => signal.aborted).map(([name]) => name);
  expect([...uploads.keys()]).toEqual(["removed.txt", "left.txt"]);
  expect(stopped()).toEqual([]);
  await user.click(chat.getByRole("button", { name: "Remove removed.txt" }));
  expect(stopped()).toEqual(["removed.txt"]);
  await switchSession(user, "other");
  expect(stopped()).toEqual(["removed.txt", "left.txt"]);
});

test("goes on with an upload while a message is on its way, and stops it if nobody comes back", async () => {
  const user = userEvent.setup();
  const request = hold();
  let upload: AbortSignal | undefined;
  const send: Fetch = async (input, init) => {
    if (String(input).endsWith("/files?name=next.txt")) {
      upload = init!.signal!;
      return Response.json(
        { code: "request_busy", message: "retry later" },
        { status: 429 },
      );
    }
    if (!String(input).endsWith("/message:stream"))
      return exampleFetch(input, init);
    await request.pending;
    throw new TypeError("lost");
  };
  open(conversation, { send });
  const chat = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.type(within(chat).getByRole("textbox"), "A{Enter}");
  await within(chat).findByText("Sending");
  await user.upload(
    within(chat).getByLabelText("Files to attach"),
    new File(["b"], "next.txt"),
  );
  await switchSession(user, "other");
  await switchSession(user, "back");
  const attached = await screen.findByRole("list", { name: "Attached" });
  expect(within(attached).getByText("Uploading")).toBeTruthy();
  expect(upload!.aborted).toBe(false);
  await switchSession(user, "other");
  request.release();
  await waitFor(() => expect(upload!.aborted).toBe(true));
});

async function switchSession(
  user: ReturnType<typeof userEvent.setup>,
  to: "other" | "back",
) {
  const name = to === "other" ? "Fizz buzz in Go" : "점심 메뉴 추천";
  await user.click(
    await sidebar().findByRole("link", { name: new RegExp(name) }),
  );
  return within(
    await screen.findByRole("region", { name }),
  ).getByRole<HTMLTextAreaElement>("textbox");
}

test.each([
  ["away", "refused", "Not sent: queue full"],
  ["away", "lost", "Check this session"],
  ["away", "busy", "Check task task-42"],
  ["back", "refused", "Not sent: queue full"],
  ["back", "lost", "Check this session"],
  ["back", "busy", "Check task task-42"],
])(
  "restores a send when %s at the time of the %s response",
  async (when, failure, notice) => {
    const user = userEvent.setup();
    const { send, replies, requests } = failedSends(failure);
    open(conversation, { send });
    await user.type(
      await screen.findByRole("textbox", { name: /^Message / }),
      "A{Enter}",
    );
    await screen.findByText("Sending");
    const other = await switchSession(user, "other");
    await user.type(other, "Other");
    if (when === "away") {
      await act(async () => replies[0]!.release());
      expect(requests).toEqual(failure === "busy" ? ["send", "get"] : ["send"]);
      expect(other.value).toBe("Other");
      expect(screen.queryByText(notice, { exact: false })).toBeNull();
    }
    const field = await switchSession(user, "back");
    if (when === "back") {
      await screen.findByText("Sending");
      replies[0]!.release();
    }
    await waitFor(() => expect(screen.queryByText("Sending")).toBeNull());
    expect(field.value).toBe("A");
    expect(screen.getByText(notice, { exact: false })).toBeTruthy();
    expect(requests).toEqual(failure === "busy" ? ["send", "get"] : ["send"]);
  },
);

test.each(["first", "second", "together", "away"])(
  "keeps both send notices when replies arrive %s",
  async (order) => {
    const user = userEvent.setup();
    const { send, replies, requests } = failedSends("busy", "refused");
    open(conversation, { send });
    let field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: /^Message /,
    });
    await user.type(field, "A{Enter}B{Enter}");
    await waitFor(() => expect(screen.getAllByText("Sending")).toHaveLength(2));
    if (order === "away") await switchSession(user, "other");
    if (order === "first") {
      replies[0]!.release();
      await screen.findByText(/Check task task-42/);
    } else if (order === "second") {
      replies[1]!.release();
      await screen.findByText("Not sent: queue full");
    }
    await act(async () => replies.forEach((reply) => reply.release()));
    if (order === "away") field = await switchSession(user, "back");
    await waitFor(() => expect(screen.queryByText("Sending")).toBeNull());
    expect(field.value).toBe("B");
    expect(screen.getByText("Not sent: queue full")).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toContain(
      "Check task task-42",
    );
    expect(requests).toEqual(["send", "send", "get"]);
  },
);

test.each(["edit", "clear", "attach", "remove", "send"])(
  "revokes restoration on return after %s",
  async (change) => {
    const user = userEvent.setup();
    const { send, replies } = failedSends("busy", "refused");
    open(conversation, { send });
    await user.type(
      await screen.findByRole("textbox", { name: /^Message / }),
      "A{Enter}",
    );
    await screen.findByText("Sending");
    await switchSession(user, "other");
    const field = await switchSession(user, "back");
    if (change === "attach" || change === "remove") {
      await user.upload(
        screen.getByLabelText("Files to attach"),
        new File(["file"], "B.txt"),
      );
      const remove = await screen.findByRole("button", {
        name: "Remove B.txt",
      });
      if (change === "remove") await user.click(remove);
    } else {
      await user.type(field, "B");
      if (change === "clear") await user.clear(field);
      if (change === "send") {
        await user.type(field, "{Enter}");
        replies[1]!.release();
        await screen.findByText("Not sent: queue full");
      }
    }
    replies[0]!.release();
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Check task task-42",
    );
    expect(field.value).toBe(change === "edit" || change === "send" ? "B" : "");
    expect(!!screen.queryByRole("button", { name: "Remove B.txt" })).toBe(
      change === "attach",
    );
    if (change === "send")
      expect(screen.getByText("Not sent: queue full")).toBeTruthy();
  },
);

test("offers what to ask of an agent, which fills the field and is not sent", async () => {
  const user = userEvent.setup();
  let sent = 0;
  open("/s/platform/chat/new", {
    send: (input, init) => {
      if (/\/message:(stream|send)$/.test(new URL(String(input)).pathname))
        sent++;
      return exampleFetch(input, init);
    },
  });
  await chooseAgent(user, "reviewer");
  const field = () =>
    screen.getByRole<HTMLTextAreaElement>("textbox", { name: /^Message / });
  const offers = () => screen.getByRole("list", { name: "Examples" });
  await user.click(
    within(offers()).getByRole("button", {
      name: "Review the open pull request",
    }),
  );
  expect(field().value).toBe("Review the open pull request");
  expect(document.activeElement).toBe(field());
  // They are away while something is written, and back once it is not.
  expect(offers().dataset.away).toBe("true");
  await user.clear(field());
  expect(offers().dataset.away).toBeUndefined();

  // An example goes with its agent. What the person wrote stays.
  await user.click(within(offers()).getAllByRole("button")[1]!);
  await chooseAgent(user, "docs-writer");
  expect(field().value).toBe("");
  expect(
    within(offers()).getByRole("button", { name: /release|릴리스/ }),
  ).toBeTruthy();
  await user.type(field(), "Mine");
  await chooseAgent(user, "sql-helper");
  expect(field().value).toBe("Mine");
  // One without examples offers none.
  expect(screen.queryByRole("list", { name: "Examples" })).toBeNull();
  expect(sent).toBe(0);
});

test("names the agent of a bird as soon as the pointer is on it, and writes to that one once it is pressed", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  const birds = within(
    await screen.findByRole("group", { name: "Other agents" }),
  );
  const reviewer = birds.getByRole("button", { name: "reviewer" });
  expect(screen.queryByText("reviewer")).toBeNull();
  await user.hover(reviewer);
  expect(screen.getByText("reviewer")).toBeTruthy();
  await user.click(reviewer);
  expect(
    screen.getByRole("textbox", { name: "Message reviewer" }),
  ).toBeTruthy();
});

test("a new chat's pending send stays with its recipient", async () => {
  const user = userEvent.setup();
  const { send, replies } = failedSends("busy");
  open("/s/default/chat/new", { send });
  await chooseAgent(user, "coder");
  await user.type(
    await screen.findByRole("textbox", { name: "Message coder" }),
    "A{Enter}",
  );
  await switchSession(user, "other");
  await user.click(await sidebar().findByRole("link", { name: "New chat" }));
  const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Message coder",
  });
  replies[0]!.release();
  await screen.findByText(/Check task task-42/);
  expect(field.value).toBe("A");
});

test.each(["writing", "sending"])(
  "keeps the nearest earlier send while %s a third message",
  async (when) => {
    const user = userEvent.setup();
    const { send, replies } = failedSends("lost", "busy", "refused");
    open(conversation, { send });
    const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
      name: /^Message /,
    });
    await user.type(field, "A{Enter}B{Enter}C");
    if (when === "sending") {
      await user.type(field, "{Enter}");
      replies[2]!.release();
      await screen.findByText("Not sent: queue full");
    }
    replies[1]!.release();
    await screen.findByText(/Check task task-42/);
    replies[0]!.release();
    await waitFor(() => expect(screen.queryByText("Sending")).toBeNull());
    expect(field.value).toBe("C");
    expect(screen.getByRole("alert").textContent).toContain(
      "Check task task-42",
    );
    expect(screen.queryByText(/Check this session/)).toBeNull();
  },
);

test("keeps the result of a file-only send that fails while away", async () => {
  const user = userEvent.setup();
  const { send, replies } = failedSends("busy");
  open(conversation, { send });
  await user.upload(
    await screen.findByLabelText("Files to attach"),
    new File(["file"], "A.txt"),
  );
  const button = screen.getByRole<HTMLButtonElement>("button", {
    name: "Send",
  });
  await waitFor(() => expect(button.disabled).toBe(false));
  await user.click(button);
  await screen.findByText("Sending");
  await switchSession(user, "other");
  await act(async () => replies[0]!.release());
  const field = await switchSession(user, "back");
  expect(field.value).toBe("");
  expect(screen.queryByRole("list", { name: "Attached" })).toBeNull();
  expect(screen.getByText(/Check task task-42/)).toBeTruthy();
  await user.type(field, "New message");
  expect(screen.queryByText(/Check task task-42/)).toBeNull();
});

test.each(["left", "returned", "older first", "newer first"])(
  "only the latest send from the current new chat opens its session (%s)",
  async (order) => {
    const user = userEvent.setup();
    const first = hold();
    const second = hold();
    const a = `Older request (${order})`;
    const b = `Newer request (${order})`;
    const send: Fetch = async (input, init) => {
      const response = await exampleFetch(input, init);
      if (String(input).endsWith("/message:stream")) {
        const { message } = JSON.parse(String(init?.body));
        await (message.parts[0].text === a ? first : second).pending;
      }
      return response;
    };
    const { history } = open("/s/default/chat/new", { send });
    const field = await screen.findByRole("textbox", { name: /^Message / });
    const complete = async (title: string) => {
      await sidebar().findByRole("link", {
        name: (name) => name.includes(title),
      });
      const session = sessions.find((item) => item.title === title)!;
      await waitFor(() =>
        expect(turns.get(session.id)?.[0]?.state).toBe("completed"),
      );
      return `/s/default/chat/${session.id}`;
    };
    await user.type(field, a + "{Enter}");
    if (order === "left" || order === "returned") {
      await switchSession(user, "other");
      if (order === "returned") {
        await user.click(
          await sidebar().findByRole("link", { name: "New chat" }),
        );
        await screen.findByRole("region", { name: "New chat" });
      }
      const current = history.location.pathname;
      first.release();
      await complete(a);
      expect(history.location.pathname).toBe(current);
      return;
    }
    await user.type(field, b + "{Enter}");
    if (order === "older first") {
      first.release();
      await complete(a);
      expect(history.location.pathname).toBe("/s/default/chat/new");
    }
    second.release();
    const latest = await complete(b);
    await screen.findByRole("region", { name: b });
    if (order === "newer first") {
      first.release();
      await complete(a);
    }
    expect(history.location.pathname).toBe(latest);
  },
);

test.each(["edit", "send"])(
  "keeps an earlier failure with an unsent draft while away until the next %s",
  async (action) => {
    const user = userEvent.setup();
    const { send, replies, requests } = failedSends("busy", "refused");
    open(conversation, { send });
    await user.type(
      await screen.findByRole("textbox", { name: /^Message / }),
      "A{Enter}B",
    );
    await screen.findByText("Sending");
    await switchSession(user, "other");
    await act(async () => replies[0]!.release());
    expect(requests).toEqual(["send", "get"]);
    expect(screen.queryByText(/Check task task-42/)).toBeNull();
    const field = await switchSession(user, "back");
    expect(field.value).toBe("B");
    expect(screen.getByRole("alert").textContent).toContain(
      "Check task task-42",
    );
    if (action === "send") {
      await user.type(field, "{Enter}");
      replies[1]!.release();
      await screen.findByText("Not sent: queue full");
    } else {
      await user.type(field, " edited");
    }
    expect(screen.queryByText(/Check task task-42/)).toBeNull();
    await switchSession(user, "other");
    await switchSession(user, "back");
    expect(screen.queryByText(/Check task task-42/)).toBeNull();
  },
);

test("an earlier failure follows its original new chat recipient", async () => {
  const user = userEvent.setup();
  const { send, replies } = failedSends("busy");
  open("/s/default/chat/new", { send });
  await chooseAgent(user, "coder");
  await user.type(
    screen.getByRole("textbox", { name: "Message coder" }),
    "A{Enter}B",
  );
  await switchSession(user, "other");
  await act(async () => replies[0]!.release());
  await user.click(await sidebar().findByRole("link", { name: "New chat" }));
  const field = await screen.findByRole<HTMLTextAreaElement>("textbox", {
    name: "Message coder",
  });
  expect(field.value).toBe("B");
  expect(screen.getByRole("alert").textContent).toContain("Check task task-42");
  await chooseAgent(user, "assistant");
  expect(screen.queryByText(/Check task task-42/)).toBeNull();
  await chooseAgent(user, "coder");
  expect(screen.getByRole("alert").textContent).toContain("Check task task-42");
});
