import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { exampleFetch } from "../../example/fetch.ts";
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
  await waitFor(() => expect(stat("Awaiting you")).toBe("2"));
  expect(stat("Open sessions")).toBe("66");

  // The agents that need the person first, each with how many sessions it
  // has open and what goes on with it.
  const agents = within(
    within(page).getByRole("region", { name: "Agents" }),
  ).getAllByRole("listitem");
  expect(agents).toHaveLength(28);
  expect(within(agents[0]!).getByText("backend-engineer")).toBeTruthy();
  expect(within(agents[0]!).getByText("Needs you · 1 failed")).toBeTruthy();
  expect(within(agents[0]!).getByLabelText("8 open sessions")).toBeTruthy();
  expect(within(agents[1]!).getByText("reviewer")).toBeTruthy();
  expect(within(agents[1]!).getByText("Needs you")).toBeTruthy();
  expect(within(agents[1]!).getByLabelText("5 open sessions")).toBeTruthy();
  expect(within(agents[2]!).getByText("qa-runner")).toBeTruthy();
  expect(within(agents[2]!).getByLabelText("42 open sessions")).toBeTruthy();
  expect(within(agents[2]!).getByText("1 queued")).toBeTruthy();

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
  const grouped = told().length;
  await user.click(
    within(activity).getAllByRole("button", { name: /turns ended/ })[0]!,
  );
  expect(told().length).toBeGreaterThan(grouped);
  await user.click(
    within(activity).getByRole("button", { name: "Group completed turns" }),
  );
  expect(told()).toHaveLength(grouped);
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
    within(page).getByText("Awaiting you").previousElementSibling!.textContent;
  expect(stat()).toBe(String(before));
  const ask = asked().find((group) =>
    within(group).queryByText("make deploy"),
  )!;
  // The turn goes on with the answer, and waits for the person no longer.
  await user.click(within(ask).getByRole("button", { name: "Allow once" }));
  await waitFor(() => expect(stat()).toBe(String(before - 1)));
  expect(within(page).queryByText("make deploy")).toBeNull();
});

test("keeps the server total when activity is unavailable and retries from the overview", async () => {
  const user = userEvent.setup();
  let offline = true;
  open("/s/platform/overview", {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (
        offline &&
        url.pathname === "/v1/spaces/platform/sessions" &&
        !url.searchParams.has("ended")
      ) {
        return Response.json(
          { code: "unavailable", message: "Could not load activity" },
          { status: 503 },
        );
      }
      return exampleFetch(input, init);
    },
  });
  const page = within(await screen.findByRole("region", { name: "Overview" }));
  expect(await page.findByText("Activity unavailable.")).toBeTruthy();
  const stat = (name: string) =>
    page.getByText(name).previousElementSibling!.textContent;
  expect(stat("Open sessions")).toBe("66");
  expect(stat("Awaiting you")).toBe("—");
  offline = false;
  await user.click(page.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(stat("Awaiting you")).toBe("2"));
  expect(page.queryByText("Activity unavailable.")).toBeNull();
});

test("orders sessions by activity, not by state, and links each tick to its session", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/overview");
  const table = within(await screen.findByRole("region", { name: "Agents" }));
  const ticks = within(
    await table.findByRole("group", {
      name: /Recent sessions for backend-engineer,/,
    }),
  );
  const failed = await ticks.findByRole("link", {
    name: /Bump the payment SDK to v4 · Failed/,
  });
  const links = ticks.getAllByRole("link");
  expect(links.at(-1)!.getAttribute("aria-label")).toMatch(/Needs you/);
  expect(links.at(-2)!.getAttribute("aria-label")).toMatch(/Idle/);
  expect(links.at(-4)).toBe(failed);
  await user.click(
    table.getByRole("combobox", { name: "Sort agent workload" }),
  );
  await user.click(await screen.findByRole("option", { name: "Most turns" }));
  await waitFor(() =>
    expect(
      within(table.getAllByRole("listitem")[0]!).getByText("qa-runner"),
    ).toBeTruthy(),
  );
  expect(
    within(
      table.getByRole("group", { name: /Recent sessions for qa-runner,/ }),
    ).getAllByRole("link"),
  ).toHaveLength(20);
  await user.click(
    table.getByRole("link", {
      name: /Bump the payment SDK to v4 · Failed · #4/,
    }),
  );
  await waitFor(() =>
    expect(history.location.pathname).toBe(
      "/s/platform/chat/" +
        sessions.find((s) => s.title === "Bump the payment SDK to v4")!.id,
    ),
  );
});
