import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { sessions, turns } from "../../example/sessions.ts";
import { exampleFetch } from "../../example/fetch.ts";
import type { Fetch } from "../../platform/platform.ts";
import { open, sidebar } from "../../testing.tsx";

// The example's session with the title.
const named = (title: string) =>
  sessions.find((session) => session.title === title)!;

// The newest fork of the session.
const forkOf = (source: { id: string }) =>
  sessions.findLast((session) => session.forked_from === source.id);

// The session's line in the list, once the list is there.
const lineOf = async (title: string) => {
  await screen.findByRole("complementary");
  return within((await sidebar().findByText(title)).closest("div")!);
};

test("forks a session from the menu of its line, and opens the fork", async () => {
  const user = userEvent.setup();
  const source = named("점심 메뉴 추천");
  const { history } = open("/s/default/chat");
  const line = await lineOf(source.title!);
  await user.click(line.getByRole("button", { name: "Session menu" }));
  await user.click(await screen.findByRole("menuitem", { name: "Fork" }));
  await waitFor(() => expect(forkOf(source)).toBeTruthy());
  const fork = forkOf(source)!;
  await waitFor(() =>
    expect(history.location.pathname).toBe(`/s/default/chat/${fork.id}`),
  );
  // The fork has the session's turns, under the title that the app gave
  // it, and the list has both.
  const shown = await screen.findByRole("region", {
    name: `(fork) ${source.title}`,
  });
  expect(await within(shown).findAllByRole("article")).toHaveLength(
    turns.get(source.id)!.length,
  );
  expect(await sidebar().findByText(`(fork) ${source.title}`)).toBeTruthy();
  expect(sidebar().getByText(source.title!)).toBeTruthy();
});

test("forks a session from the menu beside its title, also by its key", async () => {
  const user = userEvent.setup();
  const source = named("Draft the December release notes");
  const { history } = open(`/s/platform/chat/${source.id}`);
  const shown = await screen.findByRole("region", { name: source.title });
  await user.click(within(shown).getByRole("button", { name: "Session menu" }));
  await screen.findByRole("menu");
  await user.keyboard("f");
  await waitFor(() => expect(forkOf(source)).toBeTruthy());
  await waitFor(() =>
    expect(history.location.pathname).toBe(
      `/s/platform/chat/${forkOf(source)!.id}`,
    ),
  );
});

test("forks a session from the end of its last turn alone", async () => {
  const user = userEvent.setup();
  const source = named("환불 요청 #8812 검토");
  const { history } = open(`/s/payments/chat/${source.id}`);
  const shown = await screen.findByRole("region", { name: source.title });
  const forks = await within(shown).findAllByRole("button", { name: "Fork" });
  expect(forks).toHaveLength(1);
  const last = within(shown).getAllByRole("article").at(-1)!;
  expect(within(last).getByRole("button", { name: "Fork" })).toBe(forks[0]);
  await user.click(forks[0]!);
  await waitFor(() =>
    expect(history.location.pathname).toBe(
      `/s/payments/chat/${forkOf(source)?.id}`,
    ),
  );
});

test("forks a session that has ended while its snapshot is kept, into one that goes on", async () => {
  const user = userEvent.setup();
  const source = named("Move the cron jobs off the old host");
  const { history } = open("/s/platform/agents");
  await screen.findByText(/incident reports/);
  await user.click(sidebar().getByRole("button", { name: "Archived" }));
  const line = await lineOf(source.title!);
  await user.click(line.getByRole("button", { name: "Session menu" }));
  await user.click(await screen.findByRole("menuitem", { name: "Fork" }));
  await waitFor(() => expect(forkOf(source)).toBeTruthy());
  const fork = forkOf(source)!;
  expect(fork.ended_at).toBeUndefined();
  await waitFor(() =>
    expect(history.location.pathname).toBe(`/s/platform/chat/${fork.id}`),
  );
  const shown = await screen.findByRole("region", {
    name: `(fork) ${source.title}`,
  });
  expect(
    await within(shown).findByRole("textbox", { name: /^Message/ }),
  ).toBeTruthy();
});

test("forks no session that has ended once its snapshot is gone", async () => {
  const source = named("Postmortem: checkout outage");
  open(`/s/platform/chat/${source.id}`);
  const shown = await screen.findByRole("region", { name: source.title });
  expect(await within(shown).findByText("Ended")).toBeTruthy();
  expect(
    within(shown).queryByRole("button", { name: "Session menu" }),
  ).toBeNull();
  expect(within(shown).queryByRole("button", { name: "Fork" })).toBeNull();
});

test("says why a session did not fork, where its fork was", async () => {
  const user = userEvent.setup();
  const source = named("11월 비용 리포트 요약");
  const { history } = open(`/s/platform/chat/${source.id}`);
  const shown = await screen.findByRole("region", { name: source.title });
  // The session has lost its sandbox since it was read.
  delete source.sandbox;
  await user.click(within(shown).getByRole("button", { name: "Session menu" }));
  await user.click(await screen.findByRole("menuitem", { name: "Fork" }));
  const fork = await screen.findByRole("region", {
    name: `(fork) ${source.title}`,
  });
  expect(
    await within(fork).findByText(
      "Not forked: the session has no sandbox: its next message gets one",
    ),
  ).toBeTruthy();
  expect(within(fork).queryByText("Forking")).toBeNull();
  await user.click(
    within(fork).getByRole("link", { name: "Back to the session" }),
  );
  expect(
    await screen.findByRole("region", { name: source.title }),
  ).toBeTruthy();
  expect(history.location.pathname).toBe(`/s/platform/chat/${source.id}`);
});

test("opens a fork at once, and takes no message for it until the server has made it", async () => {
  const user = userEvent.setup();
  const source = named("Summarize the retrieval paper");
  let answer = () => {};
  const answered = new Promise<void>((resolve) => (answer = resolve));
  // The server takes its time to fork.
  const send: Fetch = async (input, init) => {
    if (new URL(String(input)).pathname.endsWith("/fork")) await answered;
    return exampleFetch(input, init);
  };
  const { history } = open(`/s/research/chat/${source.id}`, { send });
  const shown = await screen.findByRole("region", { name: source.title });
  await user.click(await within(shown).findByRole("button", { name: "Fork" }));
  // The fork is there at once, with the session's turns, and so is its line,
  // which is the one shown.
  const coming = await screen.findByRole("region", {
    name: `(fork) ${source.title}`,
  });
  expect(history.location.pathname).toBe(`/s/research/chat/${source.id}/fork`);
  expect(within(coming).getByText("Forking")).toBeTruthy();
  expect(within(coming).getAllByRole("article")).toHaveLength(
    turns.get(source.id)!.length,
  );
  const field = within(coming).getByRole("textbox", { name: /^Message/ });
  expect((field as HTMLTextAreaElement).disabled).toBe(true);
  const line = (title: string) =>
    sidebar().getByText(title).closest("a")!.getAttribute("aria-current");
  expect(line(`(fork) ${source.title}`)).toBe("page");
  expect(line(source.title!)).toBeNull();
  answer();
  await waitFor(() =>
    expect(history.location.pathname).toBe(
      `/s/research/chat/${forkOf(source)?.id}`,
    ),
  );
  const opened = await screen.findByRole("region", {
    name: `(fork) ${source.title}`,
  });
  expect(within(opened).queryByText("Forking")).toBeNull();
  const written = within(opened).getByRole("textbox", { name: /^Message/ });
  expect((written as HTMLTextAreaElement).disabled).toBe(false);
  expect(sidebar().getAllByText(`(fork) ${source.title}`)).toHaveLength(1);
});

test("leads to the session from the address of a fork that the app does not know of", async () => {
  const source = named("Fizz buzz in Go");
  const { history } = open(`/s/default/chat/${source.id}/fork`);
  expect(
    await screen.findByRole("region", { name: source.title }),
  ).toBeTruthy();
  expect(history.location.pathname).toBe(`/s/default/chat/${source.id}`);
});
