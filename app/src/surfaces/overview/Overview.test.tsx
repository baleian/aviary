import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { agents, me } from "../../example/installation.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { open, sidebar } from "../../testing.tsx";

test("shows what goes on in a space: what needs the person, the agents with their sessions, and what happened last", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await screen.findByRole("region", { name: "Agents" });
  await user.click(sidebar().getByRole("link", { name: "Overview" }));
  const page = await screen.findByRole("region", { name: "Overview" });
  const stat = (name: string) =>
    within(page).getByText(name).previousElementSibling!.textContent;
  await waitFor(() => expect(stat("Need you")).toBe("2"));
  expect(stat("Open sessions")).toBe("51");

  // The agents that need the person first, each with how many sessions it
  // has open and what goes on with it.
  const agents = within(
    within(page).getByRole("region", { name: "Agents" }),
  ).getAllByRole("listitem");
  expect(agents).toHaveLength(28);
  expect(agents[0]!.textContent).toMatch(
    /^rreviewercodex · gpt-5\.27 openNeeds you/,
  );
  expect(agents[1]!.textContent).toMatch(/^bbackend-engineer.*6 openNeeds you/);
  expect(agents[2]!.textContent).toMatch(/^qqa-runner.*8 open1 queued/);

  // What happened last in the sessions: those that wait for the person say
  // so, and lead to the session.
  const activity = within(page).getByRole("region", { name: "Activity" });
  const told = () =>
    within(activity)
      .getAllByRole("listitem")
      .map((entry) => entry.textContent);
  expect(
    told().filter((entry) => entry!.includes("waits for you")),
  ).toHaveLength(2);
  expect(told().some((entry) => /\d+ turns ended/.test(entry!))).toBe(true);
  await user.click(within(activity).getByRole("radio", { name: "Failed" }));
  expect(told()).toHaveLength(1);
  expect(told()[0]).toContain("Bump the payment SDK to v4 failed");
  await user.click(within(activity).getByRole("radio", { name: "Needs you" }));
  await user.click(
    within(activity).getAllByRole("link", { name: "Review" })[0]!,
  );
  expect(
    await screen.findByRole("region", {
      name: /웹훅 발송에 재시도와 백오프 넣기|Rotate the staging DB credentials/,
    }),
  ).toBeTruthy();
});
test("answers what waits for the person where the overview shows it", async () => {
  const user = userEvent.setup();
  // A session of the person's whose newest turn asks before it runs a
  // command.
  const session = sessions.find(
    (other) =>
      other.owner?.subject === me.subject &&
      !other.ended_at &&
      other.last_turn?.state === "completed" &&
      agents.some(
        (agent) => agent.id === other.agent_id && agent.space === "platform",
      ),
  )!;
  const now = new Date().toISOString();
  const told = turns.get(session.id)!;
  const seq = told.length + 1;
  told.push({
    id: `asks-${seq}`,
    seq,
    state: "running",
    waiting: true,
    created_at: now,
    started_at: now,
    message: { messageId: "m", role: "ROLE_USER", parts: [{ text: "Deploy" }] },
    items: [
      {
        type: "approval",
        id: "1",
        tool_call: { id: "call", kind: "execute", title: "make deploy" },
        options: [
          { id: "allow", name: "Allow once", kind: "allow_once" },
          { id: "reject", name: "Reject", kind: "reject_once" },
        ],
      },
    ],
  });
  session.active_at = now;
  session.last_turn = {
    id: `asks-${seq}`,
    seq,
    state: "running",
    waiting: true,
    created_at: now,
  };

  open("/s/platform/overview");
  const page = await screen.findByRole("region", { name: "Overview" });
  const needs = await within(page).findByRole("region", { name: "Needs you" });
  const asked = () =>
    within(needs).queryAllByRole("group", { name: "Waits for an answer" });
  await waitFor(() => expect(asked().length).toBeGreaterThan(0));
  const before = asked().length;
  const stat = () =>
    within(page).getByText("Need you").previousElementSibling!.textContent;
  expect(stat()).toBe(String(before));
  const ask = asked().find((group) =>
    within(group).queryByText("make deploy"),
  )!;
  // The turn goes on with the answer, and waits for the person no longer.
  await user.click(within(ask).getByRole("button", { name: "Allow once" }));
  await waitFor(() => expect(stat()).toBe(String(before - 1)));
  expect(within(page).queryByText("make deploy")).toBeNull();
});
