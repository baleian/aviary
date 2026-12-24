import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { tell } from "../../example/events.ts";
import { exampleFetch } from "../../example/fetch.ts";
import { providers } from "../../example/installation.ts";
import { accessToken } from "../../example/provider.ts";
import type { Fetch } from "../../platform/platform.ts";
import { cells, open, rows, sidebar } from "../../testing.tsx";

// The link to one of the pages of what the agents of a space connect to.
const tab = (name: string) =>
  within(screen.getByRole("navigation", { name: "Connections" })).queryByRole(
    "link",
    { name },
  );

test("opens the settings of a space beside its name: what it is, and what it has", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await user.click(await screen.findByRole("combobox", { name: /platform/ }));
  await user.click(await screen.findByRole("link", { name: "Space settings" }));
  const page = await screen.findByRole("region", { name: "Space settings" });
  expect(history.location.pathname).toBe("/s/platform/manage");
  const row = (name: string) =>
    within(page).getByText(name).parentElement!.textContent;
  expect(row("Your role")).toMatch(/^Your roleYou can .*Editor$/);
  expect(row("Created")).toBe("CreatedDec 1, 2026");
  expect(row("Agents")).toBe("Agents28");
  await waitFor(() => expect(row("Model providers")).toBe("Model providers4"));
  await waitFor(() => expect(row("MCP servers")).toBe("MCP servers24"));

  // The secret store that it declares has a page of its own.
  await user.click(within(page).getByRole("link", { name: "platform/aviary" }));
  await screen.findByRole("region", { name: "Secret store" });
  expect(history.location.pathname).toBe("/s/platform/manage/secret-store");
  expect(tab("Secret store")!.getAttribute("aria-current")).toBe("page");
  expect(
    sidebar()
      .getByRole("link", { name: "Connections" })
      .getAttribute("aria-current"),
  ).toBe("page");
});

test("lists the keys of the secret store that a space names, those that it lacks first", async () => {
  const user = userEvent.setup();
  open("/s/platform/manage/secret-store");
  const store = await screen.findByRole("region", { name: "Secret store" });
  expect(within(store).getByText("https://vault.example.com")).toBeTruthy();
  expect(within(store).getByText("platform/aviary")).toBeTruthy();
  expect(await within(store).findByText("Reached")).toBeTruthy();
  const keys = () => rows(store).map(cells);
  expect(keys()).toHaveLength(25);
  expect(keys()[0]).toEqual([
    "pagerduty",
    "pagerdutyauthorization header",
    "Missing",
  ]);
  expect(keys()).toContainEqual([
    "gateway",
    "gatewayx-gateway-key header",
    "Found",
  ]);
  expect(keys()).toContainEqual(["openai", "openai", "Found"]);
  await user.click(within(store).getByRole("radio", { name: /^Missing/ }));
  expect(keys()).toHaveLength(1);
  // What names a key is a press away.
  await user.click(within(store).getByRole("link", { name: "pagerduty" }));
  expect(await screen.findByRole("region", { name: "pagerduty" })).toBeTruthy();
});

test("does not tell a key as missing while the secret store is not reached", async () => {
  open("/s/platform/manage/secret-store", {
    send: async (input, init) => {
      const response = await exampleFetch(input, init);
      if (!String(input).endsWith("/secret-store/check")) return response;
      const { keys } = (await response.json()) as { keys: { key: string }[] };
      return Response.json({
        reached: false,
        reason: "permission denied",
        keys: keys.map(({ key }) => ({ key, present: false })),
      });
    },
  });
  const store = await screen.findByRole("region", { name: "Secret store" });
  expect(await within(store).findByText("Not reached")).toBeTruthy();
  expect(within(store).getByText("permission denied")).toBeTruthy();
  expect(new Set(rows(store).map((row) => cells(row)[2]))).toEqual(
    new Set(["Unknown"]),
  );
});

test("shows a member what a space is, without what only its editors check", async () => {
  const user = userEvent.setup();
  const requests: string[] = [];
  const send: Fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const first = open("/s/default/manage", { send });
  const page = await screen.findByRole("region", { name: "Space settings" });
  expect(within(page).getByText("Name").parentElement!.textContent).toBe(
    "Namedefault",
  );
  expect(within(page).getByText("Member")).toBeTruthy();
  expect(within(page).getByText("None")).toBeTruthy();
  await user.click(sidebar().getByRole("link", { name: "Connections" }));
  await screen.findByRole("region", { name: "Model providers" });
  expect(tab("MCP servers")).toBeTruthy();
  expect(tab("Secret store")).toBeNull();

  // Where the space declares a store, a member sees where it is and what
  // names its keys, and does not check it.
  first.close();
  open("/s/support/manage/secret-store", { send });
  const store = await screen.findByRole("region", { name: "Secret store" });
  expect(within(store).getByText("support/aviary")).toBeTruthy();
  expect(within(store).queryByRole("button")).toBeNull();
  expect(rows(store).map(cells)).toContainEqual(["openai", "openai"]);
  // The app asks for nothing that the server would refuse.
  expect(requests.filter((path) => path.includes("check"))).toEqual([]);
});

test("lists the model providers of a space to its editors, with whether each answers", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/manage");
  await screen.findByRole("region", { name: "Space settings" });
  await user.click(sidebar().getByRole("link", { name: "Connections" }));
  const list = await screen.findByRole("region", { name: "Model providers" });
  expect(history.location.pathname).toBe("/s/platform/manage/providers");
  // In the order of their names: where each is, how its key is kept, how
  // many agents use it, and what a check of it finds.
  await waitFor(() =>
    expect(rows(list).map((row) => row.textContent)).toEqual([
      "anthropichttps://api.anthropic.com/v1Stored secret9 agents3 models",
      "gatewayhttps://llm-gateway.example.com/platform/v1Sender's tokenNo agents3 models",
      "localhttp://localhost:8000/v1No key7 agents2 models",
      "openaihttps://api.openai.com/v1Secret store · openai12 agents3 models",
    ]),
  );

  // One opens beside the list, as it is kept.
  await user.click(within(list).getByRole("link", { name: /gateway/ }));
  const form = await screen.findByRole("region", { name: "gateway" });
  expect(
    within(form).getByRole<HTMLInputElement>("textbox", { name: "URL" }).value,
  ).toBe("https://llm-gateway.example.com/platform/v1");
  expect(
    within(form).getByRole("combobox", { name: "How the key is kept" })
      .textContent,
  ).toBe("The sender's own token");
  expect(
    within(form)
      .getAllByRole<HTMLInputElement>("textbox", { name: "Header name" })
      .map((name) => name.value),
  ).toEqual(["x-team", "x-gateway-key"]);
  // Nothing to save until something changes.
  expect(
    within(form).getByRole<HTMLButtonElement>("button", { name: "Save" })
      .disabled,
  ).toBe(true);
});

test("lists the MCP servers of a space, with how many tools each lists or that it runs in the sandbox", async () => {
  const user = userEvent.setup();
  open("/s/platform/manage/mcp-servers");
  const list = await screen.findByRole("region", { name: "MCP servers" });
  const listed = () => rows(list).map((row) => row.textContent);
  expect(listed()).toHaveLength(24);
  await waitFor(() => {
    expect(listed()).toContain(
      "githubhttps://mcp.example.com/github1 header18 agents6 tools",
    );
    // A command is not checked.
    expect(listed()).toContain(
      "browsernpx @example/browser—2 agentsRuns in the sandbox",
    );
    expect(listed()).toContain(
      "status-pagehttps://mcp.example.com/status-page1 headerNo agentsNot reached",
    );
    expect(listed()).toContain(
      "wikihttps://mcp.example.com/wiki1 headerNo agentsNo tools",
    );
  });
  // A space with many has what finds one.
  await user.type(
    within(list).getByRole("textbox", { name: "Find a server" }),
    "SEARCH",
  );
  expect(
    rows(list).map((row) => within(row).getByRole("link").textContent),
  ).toEqual(["docs-search", "search"]);
});

test("shows the model providers of a space to its members, to read and not to change or check", async () => {
  const user = userEvent.setup();
  const requests: string[] = [];
  const send: Fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const { history } = open("/s/default/manage", { send });
  await screen.findByRole("region", { name: "Space settings" });
  await user.click(sidebar().getByRole("link", { name: "Connections" }));
  const list = await screen.findByRole("region", { name: "Model providers" });
  expect(rows(list).map((row) => row.textContent)).toEqual([
    "anthropichttps://api.anthropic.com/v1Stored secret1 agent—",
    "localhttp://localhost:8000/v1No key1 agent—",
    "openaihttps://api.openai.com/v1Stored secret1 agent—",
  ]);
  expect(within(list).queryByRole("link", { name: "New provider" })).toBeNull();

  // One opens to be read: a value in plain text as it is, and of the
  // others how they are kept.
  await user.click(within(list).getByRole("link", { name: /anthropic/ }));
  const one = await screen.findByRole("region", { name: "anthropic" });
  const has = (term: string) =>
    within(one).getByText(term).nextElementSibling!.textContent;
  expect(has("URL")).toBe("https://api.anthropic.com/v1");
  expect(has("Key")).toBe("Stored secret");
  expect(has("Headers")).toBe("anthropic-version2023-06-01");
  expect(has("Used by")).toBe("assistant");
  expect(within(one).queryByRole("textbox")).toBeNull();
  expect(
    within(one)
      .getAllByRole("button")
      .map((button) => button.getAttribute("aria-label")),
  ).toEqual(["Close"]);
  await user.click(within(one).getByRole("button", { name: "Close" }));
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/default/manage/providers"),
  );

  // Only the space's editors register one.
  history.push("/s/default/manage/providers/new");
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/default/manage/providers"),
  );
  expect(
    screen.queryByRole("region", { name: "New model provider" }),
  ).toBeNull();
  expect(requests.filter((path) => path.includes("check"))).toEqual([]);
});

test("shows the MCP servers of a space to its members: where each is with what its requests carry, or the command that runs it", async () => {
  const user = userEvent.setup();
  const requests: string[] = [];
  const send: Fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const { history } = open("/s/support/manage/mcp-servers", { send });
  const list = await screen.findByRole("region", { name: "MCP servers" });
  expect(rows(list).map((row) => row.textContent)).toEqual([
    "browsernpx @example/browser—1 agentRuns in the sandbox",
    "githubhttps://mcp.example.com/github1 header1 agent—",
    "searchhttps://mcp.example.com/search1 header2 agents—",
    "zendeskhttps://mcp.example.com/zendesk1 header2 agents—",
  ]);
  expect(within(list).queryByRole("link", { name: "New server" })).toBeNull();

  await user.click(within(list).getByRole("link", { name: /github/ }));
  const at = await screen.findByRole("region", { name: "github" });
  const has = (within_: HTMLElement, term: string) =>
    within(within_).getByText(term).nextElementSibling!.textContent;
  expect(has(at, "Transport")).toBe("At a URL");
  expect(has(at, "URL")).toBe("https://mcp.example.com/github");
  // What authorizes its requests is told only where it is not its headers.
  expect(within(at).queryByText("Authorization")).toBeNull();
  expect(has(at, "Headers")).toBe("authorizationSecret store · github");
  expect(has(at, "Used by")).toBe("bug-reproducer");
  expect(within(at).queryByRole("textbox")).toBeNull();

  await user.click(within(list).getByRole("link", { name: /browser/ }));
  const command = await screen.findByRole("region", { name: "browser" });
  expect(has(command, "Transport")).toBe("A command in the sandbox");
  expect(has(command, "Command")).toBe("npx");
  expect(has(command, "Arguments")).toBe("@example/browser");
  expect(has(command, "Environment")).toBe("None");

  history.push("/s/support/manage/mcp-servers/new");
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/support/manage/mcp-servers"),
  );
  expect(requests.filter((path) => path.includes("check"))).toEqual([]);
});

test("registers a model provider after a check, changes it unless someone else did first, and deletes it", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/payments/manage/providers");
  const list = await screen.findByRole("region", { name: "Model providers" });
  await user.click(within(list).getByRole("link", { name: "New provider" }));
  const form = await screen.findByRole("region", {
    name: "New model provider",
  });
  // What a provider lacks is said once the person tries to keep it.
  await user.click(within(form).getByRole("button", { name: "Register" }));
  expect(within(form).getByText("Give a name")).toBeTruthy();
  expect(within(form).getByText("Give a URL")).toBeTruthy();
  await user.type(
    within(form).getByRole("textbox", { name: "Name" }),
    "staging",
  );
  // What was written is not lost without a word.
  await user.click(within(list).getByRole("link", { name: /openai/ }));
  const asked = await screen.findByRole("alertdialog");
  expect(within(asked).getByText("Discard your changes?")).toBeTruthy();
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));

  await user.type(
    within(form).getByRole("textbox", { name: "URL" }),
    "https://unreachable.example.com/v1",
  );
  await user.click(
    within(form).getByRole("combobox", { name: "How the key is kept" }),
  );
  await user.click(await screen.findByRole("option", { name: "Secret" }));
  await user.type(form.querySelector('input[type="password"]')!, "sk-staging");
  await user.click(within(form).getByRole("button", { name: "Add a header" }));
  await user.type(
    within(form).getByRole("textbox", { name: "Header name" }),
    "X-Team",
  );
  await user.type(
    within(form).getByRole("textbox", { name: "Header value" }),
    "payments",
  );

  // A provider that is not well is kept only if the person says so.
  await user.click(within(form).getByRole("button", { name: "Register" }));
  expect(
    await within(form).findByText(
      "Not reached: the endpoint did not answer within 10 seconds",
    ),
  ).toBeTruthy();
  expect(within(list).queryByText("staging")).toBeNull();
  await user.click(within(form).getByRole("button", { name: "Save anyway" }));
  const saved = await screen.findByRole("region", { name: "staging" });
  const id = history.location.pathname.split("/").at(-1)!;
  expect(history.location.pathname).toBe(`/s/payments/manage/providers/${id}`);
  const row = (name: RegExp) =>
    within(list).getByRole("link", { name }).closest('[role="row"]')!;
  await within(list).findByRole("link", { name: /staging/ });
  expect(row(/staging/).textContent).toContain("Stored secret");
  expect(row(/staging/).textContent).toContain("No agents");
  // Its secret is stored, and not shown again.
  expect(
    within(saved).getByRole("combobox", { name: "How the key is kept" })
      .textContent,
  ).toBe("Keep the stored secret");
  expect(
    within(saved).getByRole<HTMLInputElement>("textbox", {
      name: "Header name",
    }).value,
  ).toBe("x-team");

  // Someone else changes it while the person does.
  const name = within(saved).getByRole("textbox", { name: "Name" });
  await user.type(name, "-eu");
  await exampleFetch(`http://example.invalid/v1/providers/${id}`, {
    method: "PUT",
    headers: { authorization: `Bearer ${accessToken}` },
    body: JSON.stringify({
      name: "staging-2",
      url: "http://localhost:8000/v1",
    }),
  });
  await user.click(within(saved).getByRole("button", { name: "Save" }));
  // As the person has it, it is still not reached.
  await user.click(
    await within(saved).findByRole("button", { name: "Save anyway" }),
  );
  expect(
    await within(saved).findByText("Someone changed it since you opened it."),
  ).toBeTruthy();
  await user.click(within(saved).getByRole("button", { name: "See theirs" }));
  const theirs = await screen.findByRole("region", { name: "staging-2" });
  expect(
    within(theirs).getByRole<HTMLInputElement>("textbox", { name: "URL" })
      .value,
  ).toBe("http://localhost:8000/v1");

  // A change is checked and kept at once if the provider is well.
  await user.type(within(theirs).getByRole("textbox", { name: "Name" }), "b");
  await user.click(within(theirs).getByRole("button", { name: "Save" }));
  const changed = await screen.findByRole("region", { name: "staging-2b" });
  expect(
    within(changed).getByRole<HTMLButtonElement>("button", { name: "Save" })
      .disabled,
  ).toBe(true);
  await waitFor(() =>
    expect(row(/staging-2b/).textContent).toContain("2 models"),
  );

  await user.click(within(changed).getByRole("button", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog");
  expect(
    within(sure).getByText("Delete the model provider “staging-2b”?"),
  ).toBeTruthy();
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() =>
    expect(within(list).queryByText("staging-2b")).toBeNull(),
  );
  expect(history.location.pathname).toBe("/s/payments/manage/providers");

  // One that agents use is not deleted.
  await user.click(within(list).getByRole("link", { name: /openai/ }));
  const used = await screen.findByRole("region", { name: "openai" });
  expect(
    within(used).getByRole<HTMLButtonElement>("button", { name: "Delete" })
      .disabled,
  ).toBe(true);
});

test("registers an MCP server at a URL or as a command, and deletes one, which its agents lose", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/payments/manage/mcp-servers");
  const list = await screen.findByRole("region", { name: "MCP servers" });
  const row = (name: RegExp) =>
    within(list).getByRole("link", { name }).closest('[role="row"]')!;
  await user.click(within(list).getByRole("link", { name: "New server" }));
  const form = await screen.findByRole("region", { name: "New MCP server" });
  await user.type(within(form).getByRole("textbox", { name: "Name" }), "notes");
  await user.type(
    within(form).getByRole("textbox", { name: "URL" }),
    "https://mcp.example.com/notes",
  );
  // The sender's token is what authorizes the requests, and no header.
  await user.click(within(form).getByRole("button", { name: "Add a header" }));
  await user.type(
    within(form).getByRole("textbox", { name: "Header name" }),
    "Authorization",
  );
  await user.type(
    within(form).getByRole("textbox", { name: "Header value" }),
    "Bearer x",
  );
  await user.click(
    within(form).getByRole("combobox", {
      name: "What authorizes the requests",
    }),
  );
  await user.click(
    await screen.findByRole("option", { name: "The sender's own token" }),
  );
  await user.click(within(form).getByRole("button", { name: "Register" }));
  expect(
    within(form).getByText(
      "The sender's token takes the place of the authorization header",
    ),
  ).toBeTruthy();
  await user.click(
    within(form).getByRole("button", { name: "Remove the header" }),
  );
  // One that lists its tools is kept at once.
  await user.click(within(form).getByRole("button", { name: "Register" }));
  const saved = await screen.findByRole("region", { name: "notes" });
  expect(history.location.pathname).toMatch(/mcp-servers\/0193a8b0-0003/);
  await waitFor(() =>
    expect(row(/notes/).textContent).toBe(
      "noteshttps://mcp.example.com/notesSender's tokenNo agents5 tools",
    ),
  );
  await user.click(within(saved).getByRole("button", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog");
  expect(within(sure).getByText("Delete the MCP server “notes”?")).toBeTruthy();
  expect(within(sure).getByText("No agent uses it.")).toBeTruthy();
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(within(list).queryByText("notes")).toBeNull());

  // A command, which the harness runs in the sandbox, is not checked.
  await user.click(within(list).getByRole("link", { name: "New server" }));
  const command = await screen.findByRole("region", {
    name: "New MCP server",
  });
  await user.type(
    within(command).getByRole("textbox", { name: "Name" }),
    "shell-tools",
  );
  await user.click(
    within(command).getByRole("radio", { name: "A command in the sandbox" }),
  );
  expect(within(command).queryByRole("button", { name: "Check" })).toBeNull();
  await user.type(
    within(command).getByRole("textbox", { name: "Command" }),
    "uvx",
  );
  await user.type(
    within(command).getByRole("textbox", { name: "Arguments" }),
    "mcp-shell{Enter}--safe",
  );
  const env = within(command).getByRole("textbox", { name: "Environment" });
  await user.type(env, "LEVEL");
  await user.click(within(command).getByRole("button", { name: "Register" }));
  expect(within(command).getByText("“LEVEL” is not NAME=value")).toBeTruthy();
  await user.type(env, "=2");
  await user.click(within(command).getByRole("button", { name: "Register" }));
  const kept = await screen.findByRole("region", { name: "shell-tools" });
  await within(list).findByRole("link", { name: /shell-tools/ });
  expect(row(/shell-tools/).textContent).toBe(
    "shell-toolsuvx mcp-shell --safe—No agentsRuns in the sandbox",
  );
  expect(
    within(kept).getByRole<HTMLTextAreaElement>("textbox", {
      name: "Environment",
    }).value,
  ).toBe("LEVEL=2");
  await user.click(within(kept).getByRole("button", { name: "Delete" }));
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", {
      name: "Delete",
    }),
  );
  await waitFor(() =>
    expect(within(list).queryByText("shell-tools")).toBeNull(),
  );

  // Deleting one that agents use says who loses it.
  await user.click(within(list).getByRole("link", { name: /zendesk/ }));
  const used = await screen.findByRole("region", { name: "zendesk" });
  await user.click(within(used).getByRole("button", { name: "Delete" }));
  const asked = await screen.findByRole("alertdialog");
  expect(
    within(asked).getByText("The agent refund-helper loses it."),
  ).toBeTruthy();
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
});

test("follows a model provider that a member reads as the space's editors change it, and says once it is gone", async () => {
  const kept = providers.find(
    (provider) => provider.space === "default" && provider.name === "local",
  )!;
  const at = providers.indexOf(kept);
  try {
    open(`/s/default/manage/providers/${kept.id}`);
    const one = await screen.findByRole("region", { name: "local" });
    const has = (term: string) =>
      within(one).getByText(term).nextElementSibling!.textContent;
    expect(has("URL")).toBe("http://localhost:8000/v1");
    expect(has("Key")).toBe("None");

    // An editor of the space gives it another address, and a key in plain
    // text, which the space's members read as it is.
    const changed = {
      ...kept,
      url: "http://localhost:9000/v1",
      api_key: { value: "local-key" },
      updated_at: new Date().toISOString(),
    };
    providers[at] = changed;
    tell("default", "provider", changed);
    await waitFor(() => expect(has("URL")).toBe("http://localhost:9000/v1"));
    expect(has("Key")).toBe("local-key");

    providers.splice(at, 1);
    tell("default", "deleted", { kind: "provider", id: kept.id });
    expect(await screen.findByText("No such model provider")).toBeTruthy();
  } finally {
    // The other tests have the provider as it was.
    providers.splice(at, providers[at]?.id === kept.id ? 1 : 0, kept);
  }
});

test("filters the MCP registry to the connections with issues and clears the filter", async () => {
  const user = userEvent.setup();
  open("/s/platform/manage/mcp-servers");
  const page = await screen.findByRole("region", { name: "MCP servers" });
  const list = within(page);
  await user.click(await list.findByRole("radio", { name: /^Issues ?2$/ }));
  expect(rows(page)).toHaveLength(2);
  expect(list.getByText("status-page")).toBeTruthy();
  expect(list.getByText("wiki")).toBeTruthy();
  await user.click(list.getByRole("radio", { name: "All" }));
  expect(rows(page)).toHaveLength(24);
});
