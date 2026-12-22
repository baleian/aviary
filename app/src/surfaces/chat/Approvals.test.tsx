import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import type { Approval, Message, Turn } from "../../client/api.ts";
import { changed } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { open } from "../../testing.tsx";

const webhook = () => sessions.find((s) => s.title?.startsWith("웹훅 발송"))!;
const second: Approval = {
  type: "approval",
  id: "2",
  tool_call: { id: "next", kind: "execute", title: "make deploy" },
  options: [{ id: "deploy", name: "Deploy", kind: "allow_once" }],
};
const chat = `/s/platform/chat/${webhook().id}`;
const prompt = "git push origin retry-backoff";

function addApproval() {
  const session = webhook();
  const turn = turns.get(session.id)!.at(-1)!;
  const first = turn.items!.find((item) => item.type === "approval")!;
  turn.items = [...turn.items!, second];
  return { session, turn, first };
}

// Accept the addressed answer and return the task snapshot before the
// runner has confirmed it.
function accept(turn: Turn, url: string, init: RequestInit, sent: string[]) {
  const { message } = JSON.parse(String(init.body)) as {
    message: Message & {
      parts: { metadata: Record<string, { id: string }> }[];
    };
  };
  const request = Object.values(message.parts[0]!.metadata)[0]!.id;
  sent.push(request);
  turn.items = turn.items!.map((item) =>
    item.type === "approval" && item.id === request
      ? { ...item, answer: message }
      : item,
  );
  return exampleFetch(
    url.replace("/message:stream", `/tasks/${turn.id}:subscribe`),
    init,
  );
}

test.each([chat, "/s/platform/overview"])(
  "keeps the next approval usable after an answer is accepted in %s",
  async (path) => {
    const user = userEvent.setup();
    const { session, turn, first } = addApproval();
    const sent: string[] = [];
    open(path, {
      send: (input, init) => {
        if (!String(input).endsWith("/message:stream"))
          return exampleFetch(input, init);
        const response = accept(turn, String(input), init!, sent);
        changed(session);
        return response;
      },
    });
    const group = (
      await screen.findByText(prompt, { selector: "pre" })
    ).closest<HTMLElement>('[role="group"]')!;
    await user.click(within(group).getByRole("button", { name: "Allow once" }));
    await waitFor(() =>
      expect(screen.queryByText(prompt, { selector: "pre" })).toBeNull(),
    );
    await user.click(screen.getByRole("button", { name: "Deploy" }));
    expect(sent).toEqual([first.id, second.id]);
  },
);

test("refreshes a waiting turn when the session summary is unchanged", async () => {
  open(chat);
  await screen.findByRole("button", { name: "Allow once" });
  const { session, turn, first } = addApproval();
  changed(session);
  await screen.findByRole("button", { name: "Deploy" });
  turn.items = turn.items!.map((item) =>
    item === first ? { ...first, waiting: false } : item,
  );
  changed(session);
  await waitFor(() =>
    expect(screen.queryByRole("button", { name: "Allow once" })).toBeNull(),
  );
  expect(screen.getByRole("button", { name: "Deploy" })).toBeTruthy();
});

test("updates after the task stream closes while history is still loading", async () => {
  const user = userEvent.setup();
  const { session, turn } = addApproval();
  const sent: string[] = [];
  let release: (() => void) | undefined;
  open(chat, {
    send: async (input, init) => {
      const url = String(input);
      if (url.endsWith("/message:stream")) {
        return accept(turn, url, init!, sent);
      }
      const res = await exampleFetch(input, init);
      if (sent.length && !release && url.includes("/turns?")) {
        await new Promise<void>((resolve) => {
          release = resolve;
        });
      }
      return res;
    },
  });
  await user.click(await screen.findByRole("button", { name: "Allow once" }));
  await waitFor(() => expect(release).toBeDefined());
  turn.items = [
    ...turn.items!,
    { type: "approval", id: "3", options: [{ id: "verify", name: "Verify" }] },
  ];
  changed(session);
  try {
    await screen.findByRole("button", { name: "Verify" });
  } finally {
    release?.();
  }
});
