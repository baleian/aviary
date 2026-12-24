import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import type { Asked, UsageStats } from "../../client/api.ts";
import { changed } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { agents } from "../../example/installation.ts";
import { sessions } from "../../example/sessions.ts";
import type { Fetch } from "../../platform/platform.ts";
import { readSettings } from "../../shell/settings.ts";
import { device, hold, open, sidebar } from "../../testing.tsx";
import { dayOf } from "../../ui/when.ts";
import { startOf } from "./period.ts";

afterEach(() => vi.useRealTimers());

const none = { requests: 0, distinct_sessions: 0, failed_requests: 0 };

// The example installation, but for what was asked of its agents, which is as
// told for each part of a period. asked has the requests for it.
function asking(told: (nth: number) => Asked) {
  const asked: URLSearchParams[] = [];
  const send: Fetch = async (input, init) => {
    const { pathname, searchParams } = new URL(String(input));
    if (!pathname.endsWith("/sessions/stats") || !searchParams.has("since"))
      return exampleFetch(input, init);
    asked.push(searchParams);
    const real = await exampleFetch(input, init);
    const stats = (await real.json()) as UsageStats;
    const buckets = stats.buckets.map(({ start }, nth) => ({
      start,
      ...told(nth),
    }));
    const sum = (of: (asked: Asked) => number | undefined) =>
      buckets.reduce((all, bucket) => all + (of(bucket) ?? 0), 0);
    return Response.json({
      ...stats,
      buckets,
      total: {
        period: {
          requests: sum((b) => b.requests),
          distinct_sessions: 3,
          failed_requests: sum((b) => b.failed_requests),
          reported_requests: sum((b) => b.requests),
          usage: {
            total_tokens: sum((b) => b.usage?.total_tokens),
            cached_read_tokens: sum((b) => b.usage?.cached_read_tokens),
          },
        },
      },
    });
  };
  return { send, asked };
}

const usage = async () =>
  within(await screen.findByRole("region", { name: "Usage" }));
const period = (page: Awaited<ReturnType<typeof usage>>) =>
  page.getByRole("button", { name: /^Period: / });

// The numbers beside the names, once they are read.
const numbers = (page: Awaited<ReturnType<typeof usage>>) =>
  page
    .getAllByRole("figure")
    .map((figure) => figure.querySelector("figcaption > b")!.textContent);

test("shows what was asked over a period, and what that was at each part of it", async () => {
  const { send } = asking((nth) =>
    nth === 2
      ? {
          requests: 12,
          distinct_sessions: 3,
          failed_requests: 3,
          usage: { total_tokens: 90_000, cached_read_tokens: 78_000 },
        }
      : nth === 6
        ? {
            requests: 3,
            distinct_sessions: 1,
            failed_requests: 0,
            usage: { total_tokens: 8000, cached_read_tokens: 5000 },
          }
        : none,
  );
  open("/s/platform/overview", { send });
  const page = await usage();
  // Of the tokens, only those that were new to the models.
  await waitFor(() => expect(numbers(page)).toEqual(["15", "3", "15k"]));
  expect(page.getByText("in 3 sessions")).toBeTruthy();
  expect(page.getByText("20%")).toBeTruthy();
  const strip = page.getByRole("img", { name: "Requests, Last 7 days" });
  const heights = [...strip.children].map(
    (bar) => (bar.firstElementChild as HTMLElement | null)?.style.height,
  );
  expect(heights).toEqual([
    undefined,
    undefined,
    "100%",
    undefined,
    undefined,
    undefined,
    "25%",
  ]);

  // A bar that is pointed at tells all of its time. That of today goes on.
  strip.getBoundingClientRect = () => new DOMRect(0, 0, 70, 40);
  fireEvent.pointerMove(strip, { clientX: 25, pointerType: "mouse" });
  const day = startOf(new Date(), "1d", -4);
  const name = new Intl.DateTimeFormat("en-US", {
    weekday: "short",
    month: "short",
    day: "numeric",
  });
  expect(page.getByRole("status").textContent).toBe(
    `${name.format(day)}12 requests in 3 sessions3 failed12k tokens`,
  );
  fireEvent.pointerMove(strip, { clientX: 69, pointerType: "mouse" });
  expect(page.getByRole("status").textContent).toBe(
    `${name.format(new Date())}, so far3 requests in 1 session3k tokens`,
  );
  fireEvent.pointerLeave(strip, { pointerType: "mouse" });
  expect(page.queryByRole("status")).toBeNull();

  // So do the arrow keys, and the table that is there to be read out.
  act(() => strip.focus());
  await userEvent.keyboard("{ArrowRight}{ArrowRight}{ArrowRight}");
  expect(page.getByRole("status").textContent).toContain("12 requests");
  await userEvent.keyboard("{Escape}");
  expect(page.queryByRole("status")).toBeNull();
  const read = within(page.getByRole("table")).getAllByRole("row");
  expect(read).toHaveLength(8);
  expect(read[3]!.textContent).toBe(`${name.format(day)}123312000`);
});

test("takes a period until now, or days of the calendar, which go along to an agent", async () => {
  const user = userEvent.setup();
  const { send, asked } = asking(() => none);
  const on = device();
  const { history } = open("/s/platform/overview", { send, on });
  const page = await usage();
  await user.click(period(page));
  await user.click(
    await screen.findByRole("button", { name: "Last 24 hours" }),
  );
  await waitFor(() => expect(asked.at(-1)!.get("bucket")).toBe("1h"));
  expect(asked.at(-1)!.get("since")).toBe(
    startOf(new Date(), "1h", -23).toISOString(),
  );
  expect(period(page).textContent).toBe("Last 24 hours");
  expect(screen.queryByRole("grid")).toBeNull();
  // The device keeps it.
  expect(
    readSettings(on as unknown as Parameters<typeof readSettings>[0]).period,
  ).toBe("24h");

  // One day shows its hours at once, and another all the days between them.
  await user.click(period(page));
  await user.click(await screen.findByRole("button", { name: "Month before" }));
  const day = (nth: number) =>
    screen.getAllByRole("gridcell").flatMap((cell) => {
      const button = within(cell).queryByRole("button", { hidden: true });
      return button?.textContent === String(nth) ? [button] : [];
    })[0]!;
  await user.click(day(20));
  const now = new Date();
  const of = (nth: number) =>
    new Date(now.getFullYear(), now.getMonth() - 1, nth).toISOString();
  await waitFor(() => expect(asked.at(-1)!.get("since")).toBe(of(20)));
  expect(asked.at(-1)!.get("until")).toBe(of(21));
  expect(asked.at(-1)!.get("bucket")).toBe("1h");
  await user.click(day(11));
  await waitFor(() => expect(asked.at(-1)!.get("since")).toBe(of(11)));
  expect(asked.at(-1)!.get("until")).toBe(of(21));
  expect(asked.at(-1)!.get("bucket")).toBe("1d");
  expect(screen.queryByRole("grid")).toBeNull();
  const address = history.location.search;
  expect(address).toMatch(/^\?from=\d{4}-\d\d-11&to=\d{4}-\d\d-20$/);

  // The agent shows the same days of its own.
  const table = within(await screen.findByRole("table", { name: "Agents" }));
  await user.click(table.getByRole("link", { name: "reviewer" }));
  await screen.findByRole("region", { name: "reviewer" });
  expect(history.location.search).toBe(address);
  const reviewer = agents.find(({ name }) => name === "reviewer")!;
  await waitFor(() => expect(asked.at(-1)!.get("agent")).toBe(reviewer.id));
  expect(asked.at(-1)!.get("since")).toBe(of(11));

  // What is not about usage leaves them behind, and so does a period until now.
  await user.click(period(await usage()));
  await user.click(await screen.findByRole("button", { name: "Last 7 days" }));
  await waitFor(() => expect(history.location.search).toBe(""));
  history.replace(`/s/platform/overview${address}`);
  await usage();
  await user.click(sidebar().getByRole("link", { name: /^Sessions/ }));
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/platform/sessions"),
  );
  expect(history.location.search).toBe("");
});

test("picks days by the keyboard, up to today", async () => {
  const user = userEvent.setup();
  const { send, asked } = asking(() => none);
  // Where the address comes from, tomorrow may have begun.
  const next = dayOf(startOf(new Date(), "1d", 1));
  open(`/s/platform/overview?from=2026-01-01&to=${next}`, { send });
  await user.click(period(await usage()));
  const grid = await screen.findByRole("grid");
  const today = within(grid)
    .getAllByRole("button", { hidden: true })
    .find((day) => day.getAttribute("aria-current") === "date")!;
  expect(today.tabIndex).toBe(0);
  act(() => today.focus());
  await user.keyboard("{ArrowRight}");
  expect(document.activeElement).toBe(today);
  await user.keyboard("{PageUp}{ArrowUp}{Enter}{ArrowLeft}{ArrowLeft}{Enter}");
  const now = new Date();
  const last = new Date(now.getFullYear(), now.getMonth(), 0).getDate();
  const at = (days: number) =>
    new Date(
      now.getFullYear(),
      now.getMonth() - 1,
      Math.min(now.getDate(), last) + days,
    ).toISOString();
  await waitFor(() => expect(asked.at(-1)!.get("since")).toBe(at(-9)));
  expect(asked.at(-1)!.get("until")).toBe(at(-6));
});

test("never shows what was asked of one agent for another", async () => {
  const { send, asked } = asking(() => ({ ...none, requests: 1 }));
  const [one, other] = agents.filter(({ space }) => space === "platform");
  const held = hold();
  const { history } = open(`/s/platform/agents/${one!.id}`, {
    send: async (input, init) => {
      const { searchParams } = new URL(String(input));
      if (searchParams.get("agent") === other!.id) await held.pending;
      return send(input, init);
    },
  });
  await waitFor(async () => expect(numbers(await usage())[0]).toBe("7"));
  act(() => history.push(`/s/platform/agents/${other!.id}`));
  await screen.findByRole("region", { name: other!.name });
  expect(numbers(await usage())).toEqual(["—", "—", "—"]);
  held.release();
  await waitFor(async () => expect(numbers(await usage())[0]).toBe("7"));
  expect(asked.map((of) => of.get("agent"))).toEqual([one!.id, other!.id]);
});

test("reads usage again once it changed, but the more seldom the longer that takes", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const { send, asked } = asking(() => none);
  let takes = 0;
  const slow: Fetch = async (input, init) => {
    if (takes && new URL(String(input)).searchParams.has("since"))
      await new Promise((resolve) => setTimeout(resolve, takes));
    return send(input, init);
  };
  open("/s/platform/overview", { send: slow });
  await usage();
  await waitFor(() => expect(asked).toHaveLength(1));
  const pass = (seconds: number) =>
    act(() => vi.advanceTimersByTimeAsync(seconds * 1000));
  const reviewer = agents.find(({ name }) => name === "reviewer")!;
  const session = sessions.find(({ agent_id }) => agent_id === reviewer.id)!;
  const change = () => act(async () => changed(session));

  // Nothing has changed.
  await pass(50);
  expect(asked).toHaveLength(1);
  // Usage follows the counts, which follow the first change, by three seconds
  // each. What changes meanwhile is read with it.
  takes = 300;
  await change();
  await pass(2);
  await change();
  await pass(3);
  expect(asked).toHaveLength(1);
  await pass(2);
  expect(asked).toHaveLength(2);

  // What took 0.3 seconds is not read again for 30.
  await change();
  await pass(26);
  expect(asked).toHaveLength(2);
  await pass(5);
  expect(asked).toHaveLength(3);
});
