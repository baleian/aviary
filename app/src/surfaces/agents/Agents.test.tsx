import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { exampleFetch } from "../../example/fetch.ts";
import type { Fetch } from "../../platform/platform.ts";
import { open, sidebar } from "../../testing.tsx";

test("lists the agents of the space by their names", async () => {
  open("/s/payments/agents");
  const agents = within(await screen.findByRole("list")).getAllByRole(
    "listitem",
  );
  expect(agents.map((agent) => agent.querySelector("b")?.textContent)).toEqual([
    "chargeback-writer",
    "fraud-analyst",
    "invoice-checker",
    "ledger-auditor",
    "payments-engineer",
    "refund-helper",
  ]);
  const auditor = within(agents[3]!);
  expect(
    auditor.getByText("Checks the ledger against the processor's reports"),
  ).toBeTruthy();
  expect(auditor.getByText("codex · gpt-5.2")).toBeTruthy();
  expect(auditor.getByText("1 open session")).toBeTruthy();
  expect(within(agents[0]!).queryByText(/open session/)).toBeNull();
  const link = screen.getByRole("link", { name: "Agents" });
  expect(link.getAttribute("aria-current")).toBe("page");
});

test("finds an agent of a space with many by its name, by what it does, or by what runs it", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  const list = await screen.findByRole("region", { name: "Agents" });
  const names = () =>
    within(list)
      .queryAllByRole("listitem")
      .map((row) => row.querySelector("b")!.textContent);
  expect(names()).toHaveLength(28);
  const find = within(list).getByRole("textbox", { name: "Find an agent" });
  await user.type(find, "TRANSLAT");
  expect(names()).toEqual(["translator"]);
  await user.clear(find);
  await user.type(find, "haiku");
  expect(names()).toEqual([
    "oncall-assistant",
    "support-triager",
    "translator",
  ]);
  await user.clear(find);
  await user.type(find, "no such agent");
  expect(names()).toEqual([]);
  expect(within(list).getByText("None found")).toBeTruthy();
});

test("says that the space has no agents", async () => {
  open("/s/growth/agents");
  expect(await screen.findByText("No agents")).toBeTruthy();
});

test("says that the agents were not read, and tries again", async () => {
  const user = userEvent.setup();
  let down = true;
  const send: Fetch = async (input, init) =>
    down && String(input).includes("/v1/agents")
      ? Response.json(
          { code: "unavailable", message: "the store is not reached" },
          { status: 503 },
        )
      : exampleFetch(input, init);
  open("/s/default/agents", { send });
  expect(await screen.findByText("Could not load the agents")).toBeTruthy();
  expect(screen.getByText("the store is not reached")).toBeTruthy();
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("researcher")).toBeTruthy();
});
