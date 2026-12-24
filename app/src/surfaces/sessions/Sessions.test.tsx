import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { cells, open, openToAnyone, rows, sidebar } from "../../testing.tsx";

const page = () => screen.findByRole("region", { name: "Sessions" });
const titles = (list: HTMLElement) => rows(list).map((row) => cells(row)[0]);

test("lists the sessions of a space, whoever opened them, with how each is", async () => {
  open("/s/payments/sessions");
  const list = await page();
  await within(list).findByRole("table");
  const row = rows(list).find((row) =>
    row.textContent!.includes("Count the rate limit for each API key"),
  )!;
  const [, agent, owner, status] = cells(row);
  expect(agent).toContain("payments-engineer");
  expect(owner).toContain("Ada Kim");
  expect(status).toBe("Running");
  // How many are how, of all that the space has.
  expect(
    await within(list).findByRole("radio", { name: /^Running ?1$/ }),
  ).toBeTruthy();
});

test("narrows the sessions in the address, which leads back to the same list", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/sessions");
  const list = await page();
  await user.click(await within(list).findByRole("radio", { name: /^Queued/ }));
  await waitFor(() => expect(history.location.search).toBe("?view=queued"));
  await user.type(
    within(list).getByRole("textbox", { name: "Find a session" }),
    "flaky",
  );
  await waitFor(() =>
    expect(history.location.search).toBe("?view=queued&q=flaky"),
  );
  await waitFor(() => expect(rows(list)).toHaveLength(1));
  const [title] = titles(list);

  await user.click(within(list).getByRole("link", { name: title }));
  await screen.findByRole("region", { name: title });
  history.back();
  const again = await page();
  expect(
    within(again).getByRole<HTMLInputElement>("textbox", {
      name: "Find a session",
    }).value,
  ).toBe("flaky");
  await waitFor(() => expect(rows(again)).toHaveLength(1));

  // What finds nothing says so, and is cleared at once.
  await user.type(
    within(again).getByRole("textbox", { name: "Find a session" }),
    " nowhere",
  );
  expect(await within(again).findByText("No matching sessions")).toBeTruthy();
  await user.click(
    within(again).getByRole("button", { name: "Clear filters" }),
  );
  await waitFor(() => expect(rows(again).length).toBeGreaterThan(10));
  expect(history.location.search).toBe("");
});

test("answers what waits for the person, one after another", async () => {
  const user = userEvent.setup();
  open("/s/platform/sessions?view=needs");
  const list = await page();
  const lines = () => within(list).getAllByRole("listitem");
  await waitFor(() => expect(lines()).toHaveLength(2));
  const asked = () =>
    within(list).queryAllByRole("group", { name: "Waits for an answer" });
  // The first is open, and the other tells what it is of.
  await waitFor(() => expect(asked()).toHaveLength(1));
  expect(lines()[0]!.contains(asked()[0]!)).toBe(true);
  const [first, second] = lines().map(
    (line) =>
      within(line).queryByRole("link") ??
      within(line).getAllByRole("button")[0]!,
  );
  const names = [first!.textContent, second!.textContent];
  expect(names).toContain("Rotate the staging DB credentials");

  // One opens in place of another, and what follows it once it is answered.
  await user.click(second!);
  await waitFor(() => expect(lines()[1]!.contains(asked()[0]!)).toBe(true));
  expect(asked()).toHaveLength(1);
  await user.click(
    within(lines()[0]!).getByRole("button", { name: names[0]! }),
  );
  await waitFor(() => expect(lines()[0]!.contains(asked()[0]!)).toBe(true));
  await waitFor(() => expect(asked()[0]!.closest("[inert]")).toBeNull());
  await user.click(
    within(asked()[0]!).getByRole("button", { name: "Allow once" }),
  );
  await waitFor(() => expect(lines()).toHaveLength(1));
  expect(within(list).getByRole("link", { name: names[1]! })).toBeTruthy();
  await waitFor(() => expect(asked()).toHaveLength(1));
});

test("leads from a figure of the overview to the sessions that it counts", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/overview");
  const now = within(
    await screen.findByRole("region", { name: "Sessions now" }),
  );
  await user.click(now.getByRole("link", { name: "Failed" }));
  const list = await page();
  expect(history.location.search).toBe("?view=failed");
  await waitFor(() =>
    expect(titles(list)[0]).toContain("Bump the payment SDK to v4"),
  );
  // Why it failed is told with it.
  expect(titles(list)[0]).toContain("429");
});

test("offers whose sessions only where callers sign in", async () => {
  const signedIn = open("/s/platform/sessions");
  const user = userEvent.setup();
  const list = await page();
  await within(list).findByRole("table");
  const all = rows(list).length;
  await user.click(within(list).getByRole("radio", { name: "Mine" }));
  await waitFor(() => expect(rows(list).length).toBeLessThan(all));
  expect(rows(list).every((row) => cells(row)[2]!.includes("Ada Kim"))).toBe(
    true,
  );
  signedIn.close();
  open("/s/platform/sessions", { send: openToAnyone });
  const toAll = await page();
  expect(within(toAll).queryByRole("radio", { name: "Mine" })).toBeNull();
  // Nor has a session an owner to be found by.
  expect(
    within(toAll)
      .getByRole("textbox", { name: "Find a session" })
      .getAttribute("placeholder"),
  ).toBe("Title, agent or ID");
});

test("goes between the chats and the console, which keeps the page that it had", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/sessions");
  await page();
  expect(sidebar().queryByRole("link", { name: "New chat" })).toBeNull();
  await user.click(sidebar().getByRole("link", { name: /^Chat/ }));
  expect(await sidebar().findByRole("link", { name: "New chat" })).toBeTruthy();
  await user.click(sidebar().getByRole("link", { name: /^Console/ }));
  await page();
  expect(history.location.pathname).toBe("/s/platform/sessions");
});
