import { screen, waitFor, within } from "@testing-library/react";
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

test("shows an agent beside the list: what runs it, and how to call it over A2A", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  const list = await screen.findByRole("region", { name: "Agents" });
  await user.click(within(list).getByRole("link", { name: /^reviewer/ }));
  const agent = await screen.findByRole("region", { name: "reviewer" });
  const id = history.location.pathname.split("/").at(-1)!;
  const fact = (name: string) =>
    within(agent).getByText(name).nextElementSibling!.textContent;
  expect(fact("Harness")).toBe("codex");
  expect(fact("Model")).toBe("gpt-5.2");
  expect(fact("MCP servers")).toBe("github, search");
  expect(fact("A2UI")).toBe("Off");
  expect(fact("Sessions")).toBe("7 open");
  // Its address, and a command and a program that call it, with the
  // person's token where callers sign in.
  const address = `http://example.invalid/a2a/agents/${id}`;
  expect(
    within(
      within(agent).getByRole("region", { name: "A2A address" }),
    ).getByText(address),
  ).toBeTruthy();
  const curl = within(agent).getByRole("region", { name: "curl" });
  expect(curl.textContent).toContain(`curl -X POST ${address}/message:send`);
  expect(curl.textContent).toContain('"Authorization: Bearer $TOKEN"');
  expect(
    within(agent).getByRole("region", { name: "Python" }).textContent,
  ).toContain(`create_client("${address}", config)`);

  // A chat begins with the agent that the person came from.
  await user.click(within(agent).getByRole("link", { name: "New chat" }));
  expect(
    await screen.findByRole("textbox", { name: "Message reviewer" }),
  ).toBeTruthy();
});

test("lets only the editors of a space register and change its agents", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/default/agents");
  const list = await screen.findByRole("region", { name: "Agents" });
  expect(within(list).queryByRole("link", { name: "New" })).toBeNull();
  await user.click(within(list).getByRole("link", { name: /^assistant/ }));
  const agent = await screen.findByRole("region", { name: "assistant" });
  expect(within(agent).queryByRole("button", { name: "Change" })).toBeNull();
  // Without the person's token where no one signs in.
  history.push("/s/default/agents/new");
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/default/agents"),
  );
});

test("registers an agent with a model of a provider of its space, changes it and deletes it", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/payments/agents");
  const list = await screen.findByRole("region", { name: "Agents" });
  await user.click(within(list).getByRole("link", { name: "New" }));
  const form = await screen.findByRole("region", { name: "New agent" });
  await user.click(within(form).getByRole("button", { name: "Register" }));
  expect(within(form).getByText("Give a name")).toBeTruthy();
  expect(within(form).getByText("Give a model")).toBeTruthy();
  await user.type(
    within(form).getByRole("textbox", { name: "Name" }),
    "dispute-helper",
  );
  await user.type(
    within(form).getByRole("textbox", { name: "Description" }),
    "Answers questions about disputes",
  );
  // Its harness, among the installation's, and its provider, among the
  // space's, whose models are offered.
  await user.click(within(form).getByRole("combobox", { name: "Harness" }));
  await user.click(await screen.findByRole("option", { name: "opencode" }));
  await user.click(
    within(form).getByRole("combobox", { name: "Model provider" }),
  );
  await user.click(await screen.findByRole("option", { name: "local" }));
  await user.type(
    within(form).getByRole("combobox", { name: "Model" }),
    "qwen3-coder",
  );
  expect(
    await within(form).findByText("The provider lists 2 models"),
  ).toBeTruthy();
  await user.click(within(form).getByRole("checkbox", { name: /stripe/ }));
  await user.click(within(form).getByRole("switch", { name: "A2UI" }));
  await user.type(
    within(form).getByRole("textbox", { name: "Instructions" }),
    "Be brief.",
  );
  await user.click(within(form).getByRole("button", { name: "Register" }));

  // The agent that was registered, as the space's members see it.
  const agent = await screen.findByRole("region", { name: "dispute-helper" });
  const id = history.location.pathname.split("/").at(-1)!;
  expect(history.location.pathname).toBe(`/s/payments/agents/${id}`);
  expect(within(agent).getByText("opencode")).toBeTruthy();
  // Its model, with the provider that has it, which leads to the provider.
  expect(within(agent).getByText("Model").nextElementSibling!.textContent).toBe(
    "qwen3-coder · local",
  );
  expect(
    within(agent).getByRole("link", { name: "local" }).getAttribute("href"),
  ).toMatch(/^\/s\/payments\/manage\/providers\/[0-9a-f-]{36}$/);
  expect(within(agent).getByText("stripe")).toBeTruthy();
  expect(within(agent).getByText("A2UI").nextElementSibling!.textContent).toBe(
    "On",
  );
  expect(within(agent).getByText("Be brief.")).toBeTruthy();
  expect(
    await within(list).findByRole("link", { name: /dispute-helper/ }),
  ).toBeTruthy();

  // Its harness does not change, and the rest does.
  await user.click(within(agent).getByRole("button", { name: "Change" }));
  const changing = await screen.findByRole("region", {
    name: "dispute-helper",
  });
  expect(history.location.pathname).toBe(`/s/payments/agents/${id}/edit`);
  expect(
    within(changing).getByRole("combobox", { name: "Harness" }),
  ).toHaveProperty("disabled", true);
  expect(
    within(changing)
      .getByRole("switch", { name: "A2UI" })
      .getAttribute("aria-checked"),
  ).toBe("true");
  await user.type(
    within(changing).getByRole("textbox", { name: "Name" }),
    "-2",
  );
  await user.click(within(changing).getByRole("button", { name: "Save" }));
  const changed = await screen.findByRole("region", {
    name: "dispute-helper-2",
  });
  await waitFor(() =>
    expect(
      within(list).getByRole("link", { name: /dispute-helper-2/ }),
    ).toBeTruthy(),
  );

  await user.click(within(changed).getByRole("button", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog");
  expect(
    within(sure).getByText("Delete the agent “dispute-helper-2”?"),
  ).toBeTruthy();
  expect(within(sure).getByText("It has no open sessions.")).toBeTruthy();
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() =>
    expect(within(list).queryByText("dispute-helper-2")).toBeNull(),
  );
  expect(history.location.pathname).toBe("/s/payments/agents");
});
