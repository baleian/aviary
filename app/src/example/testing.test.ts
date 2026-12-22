// @vitest-environment node
import { expect, test } from "vitest";
import { decide, say } from "./a2a.ts";
import { sessions, turns } from "./sessions.ts";
import { resetExample } from "./testing.ts";

test("a reset lets pending work finish against its own history", async () => {
  const chat = sessions.find((s) => s.title === "Fizz buzz in Go")!;
  const approval = sessions.find(
    (s) => s.title === "Rotate the staging DB credentials",
  )!;
  const messages = turns.get(chat.id)!;
  const requests = turns.get(approval.id)!;
  const initial = structuredClone([messages, requests]);

  say(chat.id, "First", chat.owner!);
  say(chat.id, "Second", chat.owner!);
  decide(requests.at(-1)!.id, "allow");
  expect(messages.at(-1)!.state).toBe("queued");
  expect(requests.at(-1)!.waiting).toBe(false);
  await resetExample();

  expect(messages.slice(-2).map((turn) => turn.state)).toEqual([
    "completed",
    "completed",
  ]);
  expect(requests.at(-1)!.state).toBe("completed");
  expect([turns.get(chat.id), turns.get(approval.id)]).toEqual(initial);
});
