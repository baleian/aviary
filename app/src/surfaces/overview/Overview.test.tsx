import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { expect, test } from "vitest";
import { exampleFetch } from "../../example/fetch.ts";
import { agents, me } from "../../example/installation.ts";
import { sessions, turns } from "../../example/sessions.ts";
import { cells, open, rows, sidebar } from "../../testing.tsx";

// How many sessions of the space are in the state now.
const counted = (page: HTMLElement, name: string) =>
  within(within(page).getByRole("region", { name: "Sessions now" }))
    .getByText(name)
    .closest("div")!
    .querySelector("dd")!.textContent;

// Tells of only such activity.
async function only(user: UserEvent, activity: HTMLElement, which: string) {
  await user.click(
    within(activity).getByRole("combobox", { name: "Which activity" }),
  );
  await user.click(await screen.findByRole("option", { name: which }));
}

test("shows what goes on in a space: what needs the person, the agents with their sessions, and what happened last", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await screen.findByRole("region", { name: "Agents" });
  await user.click(sidebar().getByRole("link", { name: "Overview" }));
  const page = await screen.findByRole("region", { name: "Overview" });
  await waitFor(() => expect(counted(page, "Needs you")).toBe("2"));
  expect(counted(page, "Open")).toBe("66");
  // It says so in a sentence, over all else.
  expect(within(page).getByRole("heading", { level: 1 }).textContent).toBe(
    "Two agents need you.",
  );

  // The agents that need the person first, each with how many sessions it
  // has open and what goes on with it.
  const agents = rows(within(page).getByRole("region", { name: "Agents" }));
  expect(agents).toHaveLength(28);
  expect(within(agents[0]!).getByText("backend-engineer")).toBeTruthy();
  expect(
    within(agents[0]!).getByText("Needs you · 1 failed · 1 in background"),
  ).toBeTruthy();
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
  expect(told().filter((entry) => entry!.includes("Needs you"))).toHaveLength(
    2,
  );
  expect(told().some((entry) => /\d+ sessions answered/.test(entry!))).toBe(
    true,
  );
  const grouped = told().length;
  await user.click(
    within(activity).getAllByRole("button", { name: /sessions answered/ })[0]!,
  );
  expect(told().length).toBeGreaterThan(grouped);
  await user.click(within(activity).getByRole("button", { name: "Show less" }));
  expect(told()).toHaveLength(grouped);
  await only(user, activity, "Failed");
  await waitFor(() => expect(told()).toHaveLength(1));
  expect(told()[0]).toContain("Bump the payment SDK to v4");
  expect(told()[0]).toContain("Failed · backend-engineer");
  await only(user, activity, "Needs you");
  await waitFor(() => expect(told()).toHaveLength(2));
  await user.click(within(activity).getAllByRole("link")[0]!);
  expect(
    await screen.findByRole("region", {
      name: /웹훅 발송에 재시도와 백오프 넣기|Rotate the staging DB credentials/,
    }),
  ).toBeTruthy();
});
test("keeps the oldest request visible past 499 newer sessions and reads the waiting task behind a queue", async () => {
  const waiting = sessions.find(
    (s) => s.title === "웹훅 발송에 재시도와 백오프 넣기",
  )!;
  const { last_turn, active_at } = waiting;
  const length = sessions.length;
  waiting.active_at = "2020-01-01T00:00:00Z";
  waiting.last_turn = {
    id: "later",
    seq: last_turn!.seq + 21,
    state: "queued",
    created_at: waiting.active_at,
  };
  const history = turns.get(waiting.id)!;
  const oldLength = history.length;
  // The newest page has no copy of the request. Some of the messages
  // queued after the request were cancelled before they ran.
  for (let n = 1; n <= 21; n++) {
    history.push({
      ...waiting.last_turn,
      ...(n < 21 && {
        id: "cancelled-" + n,
        seq: last_turn!.seq + n,
        state: "cancelled" as const,
        ended_at: waiting.active_at,
      }),
      message: {
        messageId: "later-" + n,
        role: "ROLE_USER",
        parts: [{ text: "Next job " + n }],
      },
    });
  }
  const newer = new Date().toISOString();
  for (let n = 0; n < 499; n++) {
    sessions.push({
      id: "newer-" + String(n).padStart(4, "0"),
      agent_id: waiting.agent_id,
      title: "Newer " + n,
      created_at: newer,
      active_at: newer,
      owner: waiting.owner,
    });
  }
  const paths: string[] = [];
  const page = open("/s/platform/overview", {
    send: (input, init) => {
      const url = new URL(String(input));
      paths.push(
        url.searchParams.has("turn") ? url.pathname + url.search : url.pathname,
      );
      if (url.pathname.endsWith("/sessions") && url.searchParams.has("before"))
        paths.push("next-page");
      return exampleFetch(input, init);
    },
  });
  try {
    const overview = within(
      await screen.findByRole("region", { name: "Overview" }),
    );
    const inbox = within(
      await overview.findByRole("region", { name: "Needs you" }),
    );
    expect(
      await inbox.findByText("git push origin retry-backoff"),
    ).toBeTruthy();
    expect(paths).toContain(
      `/v1/sessions/${waiting.id}/turns?turn=${last_turn!.id}`,
    );
    expect(paths.some((path) => path.endsWith("/turns"))).toBe(false);
    expect(paths.some((path) => path.includes("/tasks/"))).toBe(false);
    expect(paths).not.toContain("next-page");
    expect(
      paths.filter((path) => path.endsWith("/sessions/recent")),
    ).toHaveLength(1);
    const quiet = within(
      overview.getByRole("group", { name: /Recent sessions for reviewer,/ }),
    );
    expect(await quiet.findByRole("link", { name: /Needs you/ })).toBeTruthy();
    const busy = within(
      overview.getByRole("group", {
        name: /Recent sessions for backend-engineer,/,
      }),
    );
    expect(busy.getAllByRole("link")).toHaveLength(20);
    expect(
      counted(screen.getByRole("region", { name: "Overview" }), "Open"),
    ).toBe("565");
    // The way to the chats tells how many of them wait.
    expect(
      sidebar().getByRole("link", { name: /^Chat/ }).textContent,
    ).toContain("2");
    const user = userEvent.setup();
    const activity = within(overview.getByRole("region", { name: "Activity" }));
    await user.click(
      activity.getByRole("button", { name: "Show more activity" }),
    );
    await waitFor(() => expect(paths).toContain("next-page"));
    await only(
      user,
      overview.getByRole("region", { name: "Activity" }),
      "Needs you",
    );
    expect(await activity.findByText(waiting.title!)).toBeTruthy();
    await user.click(inbox.getByRole("link", { name: waiting.title! }));
    const chat = within(
      await screen.findByRole("region", { name: waiting.title! }),
    );
    expect(
      await chat.findByRole("group", { name: "Waits for an answer" }),
    ).toBeTruthy();
    expect(chat.getByText("Next job 21")).toBeTruthy();
    expect(paths.some((path) => path.endsWith("/turns"))).toBe(true);
  } finally {
    page.close();
    waiting.last_turn = last_turn;
    waiting.active_at = active_at;
    sessions.splice(length);
    history.splice(oldLength);
  }
});

test("clears an answered request from both windows and their sidebars", async () => {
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
  // It has waited longer than the others, so it is the first to answer.
  session.waiting_since = "2020-01-01T00:00:00Z";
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
  // Two are there to answer. The rest is a press away.
  await waitFor(() => expect(asked()).toHaveLength(2));
  const before = 3;
  const stat = () => counted(page, "Needs you");
  await waitFor(() => expect(stat()).toBe(String(before)));
  expect(
    within(needs).getByRole("link", { name: "View all" }).getAttribute("href"),
  ).toBe("/s/platform/sessions?view=needs");
  open("/s/platform/overview");
  await waitFor(() =>
    expect(screen.getAllByRole("region", { name: "Overview" })).toHaveLength(2),
  );
  const second = screen.getAllByRole("region", { name: "Overview" })[1]!;
  const other = within(second);
  await other.findByText("make deploy");
  const otherStat = () => counted(second, "Needs you");
  expect(otherStat()).toBe(String(before));
  const ask = asked().find((group) =>
    within(group).queryByText("make deploy"),
  )!;
  // The turn goes on with the answer, and waits for the person no longer.
  await waitFor(() => expect(ask.closest("[inert]")).toBeNull());
  await user.click(within(ask).getByRole("button", { name: "Allow once" }));
  await waitFor(() => expect(stat()).toBe(String(before - 1)));
  expect(within(page).queryByText("make deploy")).toBeNull();
  // Another takes its place, and no press that was meant for the one before.
  await waitFor(() => expect(asked()).toHaveLength(2));
  const [next, kept] = asked();
  expect(next!.closest("[inert]")).toBeTruthy();
  expect(kept!.closest("[inert]")).toBeNull();
  await waitFor(() => expect(next!.closest("[inert]")).toBeNull());
  expect(within(needs).queryByRole("link", { name: "View all" })).toBeNull();
  await waitFor(() => expect(otherStat()).toBe(String(before - 1)));
  expect(other.queryByText("make deploy")).toBeNull();
  for (const side of screen.getAllByRole("complementary")) {
    await waitFor(() =>
      expect(
        within(side).getByRole("link", { name: /^Chat/ }).textContent,
      ).toContain(String(before - 1)),
    );
  }
});

test("keeps requests and the server total available when activity fails", async () => {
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
  const shown = await screen.findByRole("region", { name: "Overview" });
  const page = within(shown);
  expect(await page.findByText("Activity unavailable.")).toBeTruthy();
  expect(counted(shown, "Open")).toBe("66");
  expect(counted(shown, "Needs you")).toBe("2");
  offline = false;
  await user.click(page.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(page.queryByText("Activity unavailable.")).toBeNull(),
  );
});

test("orders sessions by activity, not by state, and links each tick to its session", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/overview");
  const agents = await screen.findByRole("region", { name: "Agents" });
  const table = within(agents);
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
  // What a tick stands for is over it as soon as the pointer is on it.
  await user.hover(failed);
  expect(
    screen.getByText("Bump the payment SDK to v4", { selector: "b" }),
  ).toBeTruthy();
  expect(screen.getByText(/^Failed · .+ \d\d:\d\d$/)).toBeTruthy();
  await user.click(table.getByRole("button", { name: "Requests" }));
  await waitFor(() =>
    expect(cells(rows(agents)[0]!)[0]).toContain("incident-scribe"),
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

test("keeps recent links and the exact inbox usable without statistics, and recovers independently", async () => {
  const user = userEvent.setup();
  let unavailable = "stats";
  open("/s/platform/overview", {
    send: async (input, init) => {
      const url = new URL(String(input));
      if (url.pathname.endsWith("/sessions/" + unavailable))
        return Response.json(
          { message: "offline", code: "unavailable" },
          { status: 503 },
        );
      return exampleFetch(input, init);
    },
  });
  const shown = await screen.findByRole("region", { name: "Overview" });
  const page = within(shown);
  const openCount = () => counted(shown, "Open");
  const reviewer = () =>
    within(page.getByRole("group", { name: /Recent sessions for reviewer,/ }));
  expect(
    await page.findByText(/Could not load the session counts/),
  ).toBeTruthy();
  expect(openCount()).toBe("—");
  expect(counted(shown, "Needs you")).toBe("2");
  expect(
    await reviewer().findByRole("link", { name: /Needs you/ }),
  ).toBeTruthy();
  unavailable = "recent";
  await user.click(page.getByRole("button", { name: "Refresh" }));
  expect(
    await page.findByText(/Could not load the recent sessions/),
  ).toBeTruthy();
  await waitFor(() => expect(openCount()).toBe("66"));
  expect(reviewer().queryByRole("link")).toBeNull();
  unavailable = "";
  await user.click(page.getByRole("button", { name: "Refresh" }));
  expect(
    await reviewer().findByRole("link", { name: /Needs you/ }),
  ).toBeTruthy();
  expect(page.queryByRole("alert")).toBeNull();
});

test("leads from a space without agents to a new one, and keeps what went on with those that were deleted", async () => {
  const user = userEvent.setup();
  let deleted = false;
  open("/s/payments/overview", {
    send: async (input, init) => {
      const { pathname } = new URL(String(input));
      if (pathname.endsWith("/agents")) return Response.json({ agents: [] });
      if (!deleted && /\/sessions(\/recent)?$/.test(pathname))
        return Response.json({ sessions: [] });
      return exampleFetch(input, init);
    },
  });
  const page = within(await screen.findByRole("region", { name: "Overview" }));
  expect(await page.findByText("No agents yet")).toBeTruthy();
  expect(page.queryByRole("region", { name: "Activity" })).toBeNull();
  deleted = true;
  await user.click(page.getByRole("button", { name: "Refresh" }));
  expect(await page.findByRole("region", { name: "Activity" })).toBeTruthy();
  expect(page.getByText("No agents yet")).toBeTruthy();
  await user.click(page.getByRole("link", { name: "New agent" }));
  expect(await screen.findByRole("region", { name: "New agent" })).toBeTruthy();
});
