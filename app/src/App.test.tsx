import { createMemoryHistory } from "@tanstack/react-router";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, test, vi } from "vitest";
import { App } from "./App.tsx";
import { Api } from "./client/api.ts";
import { decide, pacing, say } from "./example/a2a.ts";
import { tell } from "./example/events.ts";
import { exampleFetch } from "./example/fetch.ts";
import { agents, me, providers } from "./example/installation.ts";
import { accessToken, approve } from "./example/provider.ts";
import { sessions, turns } from "./example/sessions.ts";
import { exampleShell } from "./example/shell.ts";
import type { Platform, Socket, Store } from "./platform/platform.ts";
import { screens } from "./surfaces/chat/__mocks__/screen.ts";

// No terminal draws in a test: its screen is one that a test reads and
// types on. Nor does an editor: a test writes in a field in its place. And
// no PDF is read: one has its pages, with nothing drawn on them.
vi.mock("./surfaces/chat/screen.ts");
vi.mock("./surfaces/chat/editor.ts");
vi.mock("./surfaces/chat/pdf.ts");

function store(): Store {
  const kept = new Map<string, string>();
  return {
    read: (name) => kept.get(name) ?? null,
    write: (name, text) =>
      void (text === null ? kept.delete(name) : kept.set(name, text)),
  };
}

// A device that keeps the app's settings, and a sign-in, for as long as the
// test runs.
function device() {
  return { settings: store(), secrets: store(), drafts: store() };
}

// open renders the app at the path, on the example installation unless send
// is another, and on a device of its own unless on is one. A person who
// leaves to sign in comes back at once, signed in, unless sent tells where
// the provider sends them back to instead: left has the pages that they
// left for, and sockets the sockets that were opened, each with the
// protocols that it offered.
function open(
  path: string,
  {
    send = exampleFetch,
    on = device(),
    sent = approve,
  }: {
    send?: typeof fetch;
    on?: ReturnType<typeof device>;
    sent?: (page: URL) => URL | null;
  } = {},
) {
  const history = createMemoryHistory({ initialEntries: [path] });
  const left: URL[] = [];
  const sockets: { socket: Socket; protocols: string[] }[] = [];
  const platform: Platform = {
    ...on,
    server: "http://example.invalid",
    fetch: send,
    socket(_address, protocols) {
      const socket = exampleShell();
      sockets.push({ socket, protocols });
      return socket;
    },
    client: async () => null,
    redirectUri: "http://app.example.invalid/callback",
    leave(page) {
      left.push(page);
      const back = sent(page);
      if (back) history.replace(back.pathname + back.search);
    },
  };
  const app = render(<App platform={platform} history={history} />);
  return { history, left, sockets, close: app.unmount };
}

// The sidebar, which names who is signed in.
const sidebar = () => within(screen.getByRole("complementary"));

// The settings are set on the document, which the tests share, and so is
// how long the example's agents take.
afterEach(() => {
  delete document.documentElement.dataset.theme;
  delete document.documentElement.dataset.font;
  pacing.ms = 0;
  screens.length = 0;
  vi.unstubAllGlobals();
});

// The example installation, as one whose callers do not sign in.
const openToAnyone: typeof fetch = async (input, init) => {
  const { pathname } = new URL(String(input));
  if (pathname === "/v1/auth") return Response.json({ issuers: [] });
  if (pathname === "/v1/me") {
    return Response.json({ kind: "anyone", admin: true });
  }
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
};

test("opens the first space, and names who is signed in", async () => {
  const { history } = open("/");
  await screen.findByRole("button", { name: /default/ });
  // The newest of the person's sessions in it.
  expect(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(/^\/s\/default\/chat\/[0-9a-f-]+$/);
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
  expect(screen.getByText("Member")).toBeTruthy();
});

test("goes to another space", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/default/agents");
  await user.click(await screen.findByRole("button", { name: /default/ }));
  await user.click(
    await screen.findByRole("menuitemradio", { name: /platform/ }),
  );
  await screen.findByRole("button", { name: /platform/ });
  expect(history.location.pathname).toMatch(/^\/s\/platform\/chat\//);
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  expect(screen.getByText("Editor")).toBeTruthy();
});

test("collapses the sidebar into a rail, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/agents", { on });
  await user.click(
    await screen.findByRole("button", { name: "Collapse sidebar" }),
  );
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Expand sidebar" }),
  );
  expect(sidebar().queryByText("Ada Kim")).toBeNull();
  expect(screen.getByRole("button", { name: "Ada Kim" })).toBeTruthy();
  const link = screen.getByRole("link", { name: "Agents" });
  expect(link.textContent).toBe("");
  expect(link.getAttribute("aria-current")).toBe("page");

  // The rail still goes to another space.
  await user.click(screen.getByRole("button", { name: "platform" }));
  await user.click(
    await screen.findByRole("menuitemradio", { name: /support/ }),
  );
  await screen.findByRole("button", { name: "support" });
  expect(
    await screen.findByRole("region", { name: "Sort this morning's tickets" }),
  ).toBeTruthy();

  close();
  open("/s/platform/agents", { on });
  await user.click(
    await screen.findByRole("button", { name: "Expand sidebar" }),
  );
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Agents" }).textContent).toBe(
    "Agents",
  );
});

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
  const send: typeof fetch = async (input, init) =>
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

test("says that the address names no space of the caller's", async () => {
  open("/s/nowhere");
  expect(await screen.findByText("No such space")).toBeTruthy();
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
});

test("says that the address leads nowhere", async () => {
  open("/elsewhere");
  expect(await screen.findByText("Page not found")).toBeTruthy();
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
});

test("says that the caller has no space", async () => {
  const send: typeof fetch = async (input, init) =>
    String(input).endsWith("/v1/spaces")
      ? Response.json({ spaces: [] })
      : exampleFetch(input, init);
  open("/", { send });
  expect(await screen.findByText("No spaces")).toBeTruthy();
  expect(screen.queryByRole("button", { name: /Aviary/ })).toBeNull();
});

test("opens to anyone where callers do not sign in, and names no one", async () => {
  const { left } = open("/s/default/agents", { send: openToAnyone });
  await screen.findByRole("button", { name: /default/ });
  expect(await screen.findByText("researcher")).toBeTruthy();
  expect(screen.queryByText("Administrator")).toBeNull();
  expect(left).toEqual([]);
});

test("has the person sign in at the identity provider first", async () => {
  // The provider keeps the person at its page.
  const { history, left } = open("/s/payments/agents", { sent: () => null });
  await waitFor(() => expect(left).toHaveLength(1));
  const page = left[0]!;
  expect(page.origin + page.pathname).toBe(
    "https://idp.example.com/realms/company/protocol/openid-connect/auth",
  );
  expect(page.searchParams.get("client_id")).toBe("aviary-cli");
  expect(screen.queryByRole("button", { name: "Ada Kim" })).toBeNull();

  // It sends them back, and they are where they were going.
  const back = approve(page);
  history.replace(back.pathname + back.search);
  expect(await screen.findByText("ledger-auditor")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/payments/agents");
  expect(sidebar().getByText("Ada Kim")).toBeTruthy();
});

test("signs out, and in again as whom the provider asks for", async () => {
  const user = userEvent.setup();
  const on = device();
  const { left, close } = open("/s/payments/agents", { on });
  await user.click(await screen.findByRole("button", { name: "Ada Kim" }));
  await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
  expect(await screen.findByText("Signed out")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Ada Kim" })).toBeNull();
  expect(left).toHaveLength(1);

  // Another window on the device is signed out too.
  close();
  const again = open("/s/payments/agents", { on });
  await user.click(await screen.findByRole("button", { name: "Sign in" }));
  expect(await screen.findByRole("button", { name: "Ada Kim" })).toBeTruthy();
  expect(again.left).toHaveLength(1);
  expect(again.left[0]!.searchParams.get("prompt")).toBe("login");
  expect(again.history.location.pathname).toMatch(/^\/s\/default\/chat\//);
});

test("says why the provider did not sign the person in, and tries again", async () => {
  const user = userEvent.setup();
  let allowed = false;
  const { left } = open("/s/payments/agents", {
    sent(page) {
      if (allowed) return approve(page);
      const state = page.searchParams.get("state");
      return new URL(
        `http://app.example.invalid/callback?error=access_denied&state=${state}`,
      );
    },
  });
  expect(await screen.findByText("Could not sign in")).toBeTruthy();
  expect(
    screen.getByText("The identity provider refused: access_denied"),
  ).toBeTruthy();
  allowed = true;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByRole("button", { name: "Ada Kim" })).toBeTruthy();
  expect(left).toHaveLength(2);
});

test("has the person sign in again when the server takes their token no longer", async () => {
  const user = userEvent.setup();
  let revoked = false;
  const send: typeof fetch = async (input, init) => {
    const { pathname } = new URL(String(input));
    return revoked && pathname.startsWith("/v1/") && pathname !== "/v1/auth"
      ? Response.json(
          { code: "unauthenticated", message: "the token has expired" },
          { status: 401 },
        )
      : exampleFetch(input, init);
  };
  const { history, left } = open("/s/default/agents", {
    send,
    // By the time the provider sends them back, the server takes its tokens.
    sent(page) {
      revoked = false;
      return approve(page);
    },
  });
  await screen.findByText("researcher");
  expect(left).toHaveLength(1);
  revoked = true;
  await user.click(screen.getByRole("button", { name: /default/ }));
  await user.click(
    await screen.findByRole("menuitemradio", { name: /support/ }),
  );
  expect(
    await screen.findByRole("region", { name: "Sort this morning's tickets" }),
  ).toBeTruthy();
  expect(left).toHaveLength(2);
  expect(history.location.pathname).toMatch(/^\/s\/support\/chat\//);
});

test("says that the installation is not reached, and tries again", async () => {
  const user = userEvent.setup();
  let down = true;
  const send: typeof fetch = async (input, init) => {
    if (down) throw new TypeError("Failed to fetch");
    return exampleFetch(input, init);
  };
  open("/", { send });
  expect(await screen.findByText("Could not reach the server")).toBeTruthy();
  expect(screen.getByText("Failed to fetch")).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByRole("button", { name: "Ada Kim" })).toBeTruthy();
});

test("sets the theme and the typeface, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { history, close } = open("/s/payments/agents", { on });
  await user.click(await screen.findByRole("button", { name: "Ada Kim" }));
  await user.click(await screen.findByRole("menuitem", { name: "Settings" }));
  const theme = await screen.findByRole("radiogroup", { name: "Theme" });
  expect(history.location.pathname).toBe("/settings/appearance");
  expect(document.documentElement.dataset.theme).toBe("system");
  await user.click(within(theme).getByRole("radio", { name: "Dark" }));
  expect(document.documentElement.dataset.theme).toBe("dark");
  const font = screen.getByRole("radiogroup", { name: "Font" });
  await user.click(within(font).getByRole("radio", { name: "System" }));
  expect(document.documentElement.dataset.font).toBe("system");

  close();
  open("/settings", { on });
  const kept = await screen.findByRole("radiogroup", { name: "Theme" });
  expect(document.documentElement.dataset.theme).toBe("dark");
  const dark = within(kept).getByRole("radio", { name: "Dark" });
  expect(dark.getAttribute("aria-checked")).toBe("true");
  expect(document.documentElement.dataset.font).toBe("system");
});

test("goes back from the settings to where the person was", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/payments/agents");
  await user.click(await screen.findByRole("button", { name: "Ada Kim" }));
  await user.click(await screen.findByRole("menuitem", { name: "Settings" }));
  await user.click(await screen.findByRole("link", { name: "Account" }));
  expect(await screen.findByText("idp.example.com")).toBeTruthy();
  expect(history.location.pathname).toBe("/settings/account");
  await user.click(screen.getByRole("button", { name: "Back to the app" }));
  expect(await screen.findByText("ledger-auditor")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/payments/agents");
});

test("goes from settings that were opened by their address to the app", async () => {
  const user = userEvent.setup();
  const { history } = open("/settings/account");
  await user.click(
    await screen.findByRole("button", { name: "Back to the app" }),
  );
  expect(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(/^\/s\/default\/chat\//);
});

test("signs out from the account in the settings", async () => {
  const user = userEvent.setup();
  open("/settings/account");
  await user.click(await screen.findByRole("button", { name: "Sign out" }));
  expect(await screen.findByText("Signed out")).toBeTruthy();
});

test("has settings, but no account, where callers do not sign in", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/default/agents", { send: openToAnyone });
  await user.click(await screen.findByRole("link", { name: "Settings" }));
  expect(await screen.findByRole("radiogroup", { name: "Theme" })).toBeTruthy();
  expect(screen.queryByRole("link", { name: "Account" })).toBeNull();
  history.push("/settings/account");
  await waitFor(() =>
    expect(history.location.pathname).toBe("/settings/appearance"),
  );
});

test("opens the settings of a space beside its name: what it is, and what its secret store lacks", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: "Space settings" }));
  const page = await screen.findByRole("region", { name: "platform" });
  expect(history.location.pathname).toBe("/s/platform/manage");
  const row = (name: string) => within(page).getByText(name).parentElement!;
  expect(row("Your role").textContent).toBe("Your roleEditor");
  expect(row("Created").textContent).toBe("CreatedDec 1, 2026");
  expect(within(page).getByRole("link", { name: /Agents/ }).textContent).toBe(
    "Agents28",
  );
  // An editor of the space sees how much it has registered.
  await waitFor(() =>
    expect(row("Model providers").textContent).toBe("Model providers4"),
  );
  expect(row("MCP servers").textContent).toBe("MCP servers24");

  // The store that the space declares, and whether it has the keys that
  // the space's values name: those that it lacks first, with what names
  // them.
  const store = within(page).getByRole("region", { name: "Secret store" });
  expect(within(store).getByText("https://vault.example.com")).toBeTruthy();
  expect(within(store).getByText("platform/aviary")).toBeTruthy();
  expect(await within(store).findByText("Reached")).toBeTruthy();
  expect(within(store).getByText("25 keys, 1 missing")).toBeTruthy();
  const keys = within(within(store).getByRole("list", { name: "Keys" }))
    .getAllByRole("listitem")
    .map((key) => key.textContent);
  expect(keys[0]).toBe("pagerdutypagerduty (authorization)Missing");
  expect(keys).toContain("gatewaygateway (x-gateway-key)");
  expect(keys).toContain("openaiopenai");

  // The sidebar names the space and leads back to where the person was.
  expect(sidebar().queryByRole("link", { name: "Chat" })).toBeNull();
  expect(
    sidebar()
      .getByRole("link", { name: "Overview" })
      .getAttribute("aria-current"),
  ).toBe("page");
  await user.click(sidebar().getByRole("button", { name: "Back to the app" }));
  expect(await screen.findByText("backend-engineer")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/platform/agents");
});

test("shows a member what a space is and how much it has, without what only its editors check", async () => {
  const requests: string[] = [];
  const send: typeof fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const first = open("/s/default/manage", { send });
  const page = await screen.findByRole("region", { name: "default" });
  expect(within(page).getByText("Member")).toBeTruthy();
  expect(within(page).getByRole("link", { name: /Agents/ }).textContent).toBe(
    "Agents3",
  );
  const row = (name: string) => within(page).getByText(name).parentElement!;
  await waitFor(() =>
    expect(row("Model providers").textContent).toBe("Model providers3"),
  );
  expect(row("MCP servers").textContent).toBe("MCP servers1");
  expect(
    within(page).getByText("Secret store").parentElement!.textContent,
  ).toBe("Secret storeNone");

  // Where the space declares a store, a member sees where it is, and does
  // not check it.
  first.close();
  open("/s/support/manage", { send });
  const store = await screen.findByRole("region", { name: "Secret store" });
  expect(within(store).getByText("support/aviary")).toBeTruthy();
  expect(within(store).queryByRole("button")).toBeNull();
  expect(within(store).queryByRole("list")).toBeNull();
  // The app asks for nothing that the server would refuse.
  expect(requests.filter((path) => path.includes("check"))).toEqual([]);
});

test("lists the model providers of a space to its editors, with whether each answers", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/manage");
  await screen.findByRole("region", { name: "platform" });
  await user.click(sidebar().getByRole("link", { name: "Model providers" }));
  const list = await screen.findByRole("region", { name: "Model providers" });
  expect(history.location.pathname).toBe("/s/platform/manage/providers");
  // In the order of their names: where each is, how its key is kept, how
  // many agents use it, and what a check of it finds.
  await waitFor(() =>
    expect(
      within(list)
        .getAllByRole("listitem")
        .map((row) => row.textContent),
    ).toEqual([
      "anthropichttps://api.anthropic.com/v1 · Stored secret9 agents3 models",
      "gatewayhttps://llm-gateway.example.com/platform/v1 · Sender's tokenNo agents3 models",
      "localhttp://localhost:8000/v1 · No key7 agents2 models",
      "openaihttps://api.openai.com/v1 · Store key openai12 agents3 models",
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
  ).toBe("Token of each turn's sender");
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

test("lists the MCP servers of a space, with how many tools each lists or that it runs in the sandbox", async () => {
  const user = userEvent.setup();
  open("/s/platform/manage/mcp-servers");
  const list = await screen.findByRole("region", { name: "MCP servers" });
  const rows = () =>
    within(list)
      .getAllByRole("listitem")
      .map((row) => row.textContent);
  expect(rows()).toHaveLength(24);
  await waitFor(() => {
    expect(rows()).toContain(
      "githubhttps://mcp.example.com/github · 1 header18 agents6 tools",
    );
    // A command is not checked.
    expect(rows()).toContain(
      "browsernpx @example/browser2 agentsRuns in the sandbox",
    );
    expect(rows()).toContain(
      "status-pagehttps://mcp.example.com/status-page · 1 headerNo agentsNot reached",
    );
    expect(rows()).toContain(
      "wikihttps://mcp.example.com/wiki · 1 headerNo agentsNo tools",
    );
  });
  // A space with many has what finds one.
  await user.type(
    within(list).getByRole("textbox", { name: "Find a server" }),
    "SEARCH",
  );
  expect(rows().map((row) => row!.split("https")[0])).toEqual([
    "docs-search",
    "search",
  ]);
});

test("shows the model providers of a space to its members, to read and not to change or check", async () => {
  const user = userEvent.setup();
  const requests: string[] = [];
  const send: typeof fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const { history } = open("/s/default/manage", { send });
  await screen.findByRole("region", { name: "default" });
  await user.click(sidebar().getByRole("link", { name: "Model providers" }));
  const list = await screen.findByRole("region", { name: "Model providers" });
  expect(
    within(list)
      .getAllByRole("listitem")
      .map((row) => row.textContent),
  ).toEqual([
    "anthropichttps://api.anthropic.com/v1 · Stored secret1 agent",
    "localhttp://localhost:8000/v1 · No key1 agent",
    "openaihttps://api.openai.com/v1 · Stored secret1 agent",
  ]);
  expect(within(list).queryByRole("link", { name: "New" })).toBeNull();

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
  const send: typeof fetch = (input, init) => {
    requests.push(new URL(String(input)).pathname);
    return exampleFetch(input, init);
  };
  const { history } = open("/s/support/manage/mcp-servers", { send });
  const list = await screen.findByRole("region", { name: "MCP servers" });
  expect(
    within(list)
      .getAllByRole("listitem")
      .map((row) => row.textContent),
  ).toEqual([
    "browsernpx @example/browser1 agentRuns in the sandbox",
    "githubhttps://mcp.example.com/github · 1 header1 agent",
    "searchhttps://mcp.example.com/search · 1 header2 agents",
    "zendeskhttps://mcp.example.com/zendesk · 1 header2 agents",
  ]);
  expect(within(list).queryByRole("link", { name: "New" })).toBeNull();

  await user.click(within(list).getByRole("link", { name: /github/ }));
  const at = await screen.findByRole("region", { name: "github" });
  const has = (within_: HTMLElement, term: string) =>
    within(within_).getByText(term).nextElementSibling!.textContent;
  expect(has(at, "Transport")).toBe("At a URL");
  expect(has(at, "URL")).toBe("https://mcp.example.com/github");
  // What authorizes its requests is told only where it is not its headers.
  expect(within(at).queryByText("Authorization")).toBeNull();
  expect(has(at, "Headers")).toBe("authorizationStore key github");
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

test("lists the sessions of the space: those that wait first, then by day", async () => {
  open("/s/platform/agents");
  const waiting = await screen.findByRole("region", { name: "Needs you" });
  expect(
    within(waiting)
      .getAllByRole("link")
      // After the mark of its agent.
      .map((link) => link.textContent?.slice(1)),
  ).toEqual([
    "웹훅 발송에 재시도와 백오프 넣기",
    "Rotate the staging DB credentials",
  ]);
  expect(
    within(waiting).getAllByRole("img", { name: "Waits for an answer" }),
  ).toHaveLength(2);
  // The newest message first.
  const groups = screen
    .getAllByRole("region")
    .map((group) => group.getAttribute("aria-label"));
  expect(groups[0]).toBe("Needs you");
  // Which days there are depends on the time of day.
  const days = ["Today", "Yesterday", "Earlier"];
  expect(groups.filter((group) => days.includes(group!))).toEqual(
    days.filter((day) => groups.includes(day)),
  );
  const sessions = screen.getAllByRole("link").map((link) => link.textContent);
  expect(
    sessions.findIndex((text) => text?.includes("incident reports")),
  ).toBeLessThan(sessions.findIndex((text) => text?.includes("타입 오류")));
  expect(screen.getByRole("img", { name: "Queued" })).toBeTruthy();
  expect(screen.getByRole("img", { name: "Failed" })).toBeTruthy();
});

test("lists the person's own sessions, or everyone's, a page at a time", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/agents", { on });
  await screen.findByRole("region", { name: "Needs you" });
  expect(screen.queryByText(/rate limiter/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Show older" })).toBeNull();
  await user.click(screen.getByRole("radio", { name: "All" }));
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
  // What another client opened has no title.
  const before = screen.getAllByText("Untitled").length;
  await user.click(screen.getByRole("button", { name: "Show older" }));
  await waitFor(() =>
    expect(screen.getAllByText("Untitled").length).toBeGreaterThan(before),
  );
  expect(screen.queryByRole("button", { name: "Show older" })).toBeNull();

  // The device keeps whose sessions the person looks at.
  close();
  open("/s/platform/agents", { on });
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
});

test("lists the sessions of the agents that the person chooses, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/agents", { on });
  // The titles of the sessions that the list has.
  const titles = () =>
    within(sidebar().getByText("Sessions").parentElement!)
      .getAllByRole("link")
      .filter((row) => row.getAttribute("aria-label") !== "Archived")
      .map((row) => row.textContent);
  await screen.findByRole("region", { name: "Needs you" });
  const all = titles().length;

  // The agents of the space, found by their names: any number of them.
  await user.click(
    sidebar().getByRole("combobox", { name: "Filter by agent" }),
  );
  await user.type(await screen.findByPlaceholderText("Find an agent"), "docs");
  expect(
    screen.getAllByRole("option").map((agent) => agent.textContent),
  ).toEqual(["ddocs-writer"]);
  await user.click(screen.getByRole("option", { name: /docs-writer/ }));
  await waitFor(() => expect(titles()).toHaveLength(4));
  expect(titles().every((title) => title?.startsWith("d"))).toBe(true);
  // How many are chosen shows where they are chosen.
  expect(
    sidebar().getByRole("combobox", { name: "Filter by agent" }).textContent,
  ).toBe("1");
  await user.clear(screen.getByPlaceholderText("Find an agent"));
  await user.click(screen.getByRole("option", { name: /translator/ }));
  await waitFor(() => expect(titles()).toHaveLength(5));
  expect(titles().at(-1)).toMatch(/^t릴리스 노트 한국어 번역/);
  await user.keyboard("{Escape}");

  // The device keeps them, for the space.
  close();
  open("/s/platform/agents", { on });
  await waitFor(() => expect(titles()).toHaveLength(5));
  expect(
    sidebar().getByRole("combobox", { name: "Filter by agent" }).textContent,
  ).toBe("2");
  // What is chosen is cleared at once where it is chosen: the sessions of
  // all the agents again.
  await user.click(
    sidebar().getByRole("combobox", { name: "Filter by agent" }),
  );
  await user.click(await screen.findByRole("button", { name: "Clear" }));
  await waitFor(() => expect(titles()).toHaveLength(all));
  expect(screen.queryAllByRole("option", { selected: true })).toEqual([]);
  // And beside how many are chosen, without opening anything.
  await user.click(screen.getByRole("option", { name: /translator/ }));
  await user.keyboard("{Escape}");
  await waitFor(() => expect(titles()).toHaveLength(1));
  await user.click(sidebar().getByRole("button", { name: "Clear the filter" }));
  await waitFor(() => expect(titles()).toHaveLength(all));
  expect(
    sidebar().queryByRole("button", { name: "Clear the filter" }),
  ).toBeNull();
});

test("lists everyone's sessions where callers do not sign in", async () => {
  open("/s/platform/agents", { send: openToAnyone });
  expect(await screen.findByText(/rate limiter/)).toBeTruthy();
  expect(screen.queryByRole("radio", { name: "All" })).toBeNull();
});

test("reads a session: what was said, with what was done folded", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(history.location.pathname).toMatch(
    /^\/s\/platform\/chat\/[0-9a-f-]+$/,
  );
  expect(within(session).getByText("backend-engineer")).toBeTruthy();
  // How its sandbox is, at its head.
  expect(within(session).getByText("Awake")).toBeTruthy();
  const turns = within(session).getAllByRole("article");
  expect(turns).toHaveLength(3);

  // The first turn: the message, the work in a line, and the answer.
  const first = within(turns[0]!);
  expect(
    first.getByText("어젯밤 결제 웹훅이 일부 누락됐어. 원인을 찾아줘."),
  ).toBeTruthy();
  expect(first.getByText("5 steps")).toBeTruthy();
  expect(first.getByRole("cell", { name: "connection reset" })).toBeTruthy();
  expect(first.getByText("webhooks/sender.go").tagName).toBe("CODE");
  expect(first.getByText("21s · 18.4k in · 920 out")).toBeTruthy();
  const work = first.getByText("5 steps").closest("details")!;
  expect(work.open).toBe(false);
  expect(within(work).getByText("cat webhooks/sender.go")).toBeTruthy();
  // Each step in a line: what the tool does, and what it was called on. A
  // line opens to what the call showed.
  await user.click(first.getByText("5 steps"));
  // What the agent thought is a line among them, which names how the
  // thought begins and opens to it: a line of it a block, the empty one
  // too.
  const thought = within(work).getByText("Thought").closest("details")!;
  expect(thought.open).toBe(false);
  expect(
    within(thought).getByText(
      "로그에서 실패한 요청을 시간대별로 모으고, 발송 코드가 실패를 어떻게 다루는지 본다.",
    ),
  ).toBeTruthy();
  expect(
    within(work).queryByText("수신 쪽 장애인지 우리 쪽 문제인지부터 가른다."),
  ).toBeNull();
  await user.click(within(thought).getByText("Thought"));
  expect(thought.open).toBe(true);
  const lines = within(thought).getByText(
    "수신 쪽 장애인지 우리 쪽 문제인지부터 가른다.",
  ).parentElement!;
  expect(
    [...lines.children].map((line) => [
      line.textContent,
      line.querySelector("br") !== null,
    ]),
  ).toEqual([
    [
      "로그에서 실패한 요청을 시간대별로 모으고, 발송 코드가 실패를 어떻게 다루는지 본다.",
      false,
    ],
    ["", true],
    ["수신 쪽 장애인지 우리 쪽 문제인지부터 가른다.", false],
  ]);
  expect(within(work).getAllByText("Run")).toHaveLength(4);
  expect(within(work).getAllByRole("img", { name: "Done" })).toHaveLength(5);
  const counted = within(work)
    .getByText("grep -c ' 5[0-9][0-9] ' logs/webhook-1207.log")
    .closest("details")!;
  expect(counted.open).toBe(false);
  await user.click(within(counted).getByText("Run"));
  expect(counted.open).toBe(true);
  expect(within(counted).getByText("37")).toBeTruthy();
  // A call that showed nothing does not open.
  expect(
    within(work).getByText("cat webhooks/sender.go").closest("details"),
  ).toBe(work);
  // A file that was read, by its path.
  const second = within(turns[1]!);
  expect(second.getByText("Read")).toBeTruthy();
  // Files that were changed, with how many lines were put in and taken
  // out, and under each line the change.
  const changed = second
    .getAllByText("Edit")
    .map((verb) => verb.closest("details")!);
  expect(
    changed.map((line) => line.querySelector("summary")!.textContent),
  ).toEqual([
    "Editwebhooks/sender.go+9 −1",
    "Editwebhooks/sender.go+1 −0",
    "Editwebhooks/sender_test.go+7 −0",
    "Editwebhooks/sender_test.go+4 −0",
  ]);
  await user.click(second.getAllByText("Edit")[0]!);
  expect(changed[0]!.open).toBe(true);
  const put = within(changed[0]!).getByText(
    /for attempt := 0; ; attempt\+\+ \{/,
  );
  expect(put.parentElement!.textContent).toMatch(/^15\+/);
  const taken = within(changed[0]!).getByText(/return s\.post\(ctx, event\)/);
  expect(taken.parentElement!.textContent).toMatch(/^15−/);

  // The turn that runs shows its plan, how far it is, what it does, and
  // that it waits.
  const last = within(turns[2]!);
  const plan = last.getByText("Plan · 1 of 3").closest("details")!;
  expect(plan.open).toBe(true);
  expect(
    within(plan)
      .getAllByRole("listitem")
      .map((entry) => [entry.textContent, entry.dataset.status]),
  ).toEqual([
    ["브랜치를 만들고 커밋", "completed"],
    ["원격에 푸시", "in_progress"],
    ["PR 열기", "pending"],
  ]);
  expect(last.getByText("3 steps").closest("details")!.open).toBe(true);
  // What it waits for: the command that it means to run, and the answers.
  const asked = last.getByRole("group", { name: "Waits for an answer" });
  expect(within(asked).getByText("Run this command?")).toBeTruthy();
  expect(within(asked).getByText("git push origin retry-backoff")).toBeTruthy();
  expect(
    within(asked)
      .getAllByRole("button")
      .map((button) => button.textContent),
  ).toEqual(["Allow once", "Always allow", "Reject"]);
});

test("shows the end of what a turn thinks now, under a line that opens to all of it", async () => {
  const user = userEvent.setup();
  open("/s/payments/chat");
  const session = await screen.findByRole("region", {
    name: "Count the rate limit for each API key",
  });
  // What the turn did so far is open, a line each: what it thought before
  // is folded as what it called is.
  const work = within(session).getByText("2 steps").closest("details")!;
  expect(work.open).toBe(true);
  expect(
    within(work)
      .getAllByText(/^(Thought|Run|Read|Thinking)$/)
      .map((line) => line.textContent),
  ).toEqual(["Thought", "Run", "Read", "Thinking"]);
  expect(
    within(work).getByText(
      "The limiter is in the gateway, so that is where the keys are read.",
    ),
  ).toBeTruthy();
  // Of what it thinks now, its last three lines are drawn.
  const thinking = within(work).getByText("Thinking").closest("details")!;
  expect(thinking.open).toBe(false);
  const end = within(work).getByText(
    "Reading the header in the limiter is the smaller change.",
  ).parentElement!;
  expect(end.children).toHaveLength(3);
  expect(within(work).queryByText(/^The limiter counts requests/)).toBeNull();
  // Its line opens to all of it.
  await user.click(within(work).getByText("Thinking"));
  expect(thinking.open).toBe(true);
  expect(
    within(thinking).getByText(/^The limiter counts requests/).parentElement!
      .children,
  ).toHaveLength(6);
  expect(
    within(work).getAllByText(
      "Reading the header in the limiter is the smaller change.",
    ),
  ).toHaveLength(1);
});

test("reads the earlier turns of a session a page at a time", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(
    await screen.findByRole("link", { name: /incident reports/ }),
  );
  expect(
    await screen.findByText("Summarize incident 34 of last week."),
  ).toBeTruthy();
  expect(screen.getAllByRole("article")).toHaveLength(20);
  expect(screen.queryByText("Summarize incident 14 of last week.")).toBeNull();
  await user.click(screen.getByRole("button", { name: "Earlier turns" }));
  expect(
    await screen.findByText("Summarize incident 1 of last week."),
  ).toBeTruthy();
  const turns = screen.getAllByRole("article");
  expect(turns).toHaveLength(34);
  // The oldest first.
  expect(turns[0]!.textContent).toContain("Summarize incident 1 of last week.");
  expect(screen.queryByRole("button", { name: "Earlier turns" })).toBeNull();
});

test("says how a turn that did not complete is", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /payment SDK/ }));
  expect(
    await screen.findByText("the model endpoint refused the request: 429"),
  ).toBeTruthy();
  // The step that failed says so.
  const failed = screen.getByText("go get example.com/payments/v4");
  expect(
    within(failed.closest("summary")!).getByRole("img", { name: "Failed" }),
  ).toBeTruthy();
  // The MCP server that the agent's harness cannot use.
  expect(
    screen.getByText("The harness cannot use the MCP server issue-tracker"),
  ).toBeTruthy();
  await user.click(screen.getByRole("link", { name: /flaky on CI/ }));
  expect(await screen.findByText("Queued")).toBeTruthy();
  // Who stopped a turn, if it was someone else.
  await user.click(screen.getByRole("link", { name: /legacy export/ }));
  expect(await screen.findByText("Stopped by Jiwoo Han")).toBeTruthy();
  // A turn that failed with others after it is not sent again from there.
  expect(screen.queryByRole("button", { name: "Send again" })).toBeNull();
});

test("tells a file that is attached in one place from one that was attached in another", async () => {
  const user = userEvent.setup();
  // Attaches a file of the text to the session that shows, opens it, and
  // returns what the app shows of it.
  const shown = async (title: string, text: string) => {
    const session = await screen.findByRole("region", { name: title });
    await user.upload(
      within(session).getByLabelText<HTMLInputElement>("Files to attach"),
      new File([text], "notes.txt", { type: "text/plain" }),
    );
    await user.click(
      await within(session).findByRole("button", { name: "Open notes.txt" }),
    );
    const viewer = await screen.findByRole("dialog", { name: "notes.txt" });
    const read = (await within(viewer).findByText(/^the notes of/)).textContent;
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    return read;
  };
  open(`/s/default/chat/${fizz.id}`);
  expect(await shown("Fizz buzz in Go", "the notes of one session")).toBe(
    "the notes of one session",
  );
  // Another session has a field of its own, with files of its own.
  await user.click(sidebar().getByRole("link", { name: /점심 메뉴 추천/ }));
  expect(await shown("점심 메뉴 추천", "the notes of another")).toBe(
    "the notes of another",
  );
});

test("shows what an agent gives that is not text: a picture, and where something is", async () => {
  inView();
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /p95 latency/ }));
  const session = await screen.findByRole("region", {
    name: "Compare p95 latency before and after the cache",
  });
  // The picture that the agent said, as a card that opens, and what it
  // only names, as a link.
  const [said] = within(session).getAllByRole("list", { name: "Files" });
  expect(said!.textContent).toBe("svgimage.svg409 B");
  expect(
    within(session)
      .getByRole("link", { name: "latency dashboard" })
      .getAttribute("href"),
  ).toBe("https://grafana.example.com/d/latency");
  await user.click(
    within(said!).getByRole("button", { name: "Open image.svg" }),
  );
  expect(await screen.findByRole("dialog", { name: "image.svg" })).toBeTruthy();
  await user.keyboard("{Escape}");
  // The picture that a tool showed is under the line of its call.
  await user.click(within(session).getByText("1 step"));
  const call = within(session).getByText("render_chart").closest("details")!;
  await user.click(within(call).getByText("Call"));
  expect(
    within(call).getByRole("button", { name: "Open image.svg" }),
  ).toBeTruthy();
});

test("turns the MCP servers of a session's next turns on and off, and gives it its agent's again", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  // How many are on, where the person writes: the agent's.
  const servers = within(session).getByRole("button", { name: "MCP servers" });
  expect(servers.textContent).toBe("3");
  // The session's panel names them.
  const named = () =>
    within(
      within(screen.getByRole("region", { name: "Session" }))
        .getByText("MCP servers")
        .closest("details")!,
    )
      .getAllByRole("listitem")
      .map((server) => server.textContent);
  expect(named()).toEqual(["github", "postgres", "sentry"]);

  // The servers of the space: those that are on, and the others.
  await user.click(servers);
  const list = await screen.findByRole("dialog", { name: "MCP servers" });
  const on = await within(list).findByRole("region", { name: "On" });
  expect(within(on).getAllByRole("switch")).toHaveLength(3);
  expect(on.textContent).toContain("githubAgent");
  expect(
    within(within(list).getByRole("region", { name: "Off" })).getAllByRole(
      "switch",
    ).length,
  ).toBeGreaterThan(10);
  expect(within(list).getByText("From the next message")).toBeTruthy();
  // Each says how many tools it lists, and is found by a tool too.
  await waitFor(() => expect(on.textContent).toContain("githubAgent6 tools"));
  const find = within(list).getByPlaceholderText("Find a server or a tool");
  await user.type(find, "sentry_2");
  await waitFor(() =>
    expect(within(list).getAllByRole("switch")).toHaveLength(1),
  );
  expect(within(list).getByRole("switch", { name: "sentry" })).toBeTruthy();
  await user.clear(find);
  // One is found by its name, and turned on. It stays where it was in the
  // list while the list is open.
  await user.type(
    within(list).getByPlaceholderText("Find a server or a tool"),
    "sla",
  );
  expect(within(list).getAllByRole("switch")).toHaveLength(1);
  await user.click(within(list).getByRole("switch", { name: "slack" }));
  await waitFor(() => expect(servers.textContent).toBe("4"));
  expect(within(list).getByRole("region", { name: "Off" })).toBeTruthy();
  expect(named()).toContain("slack");
  // One of the agent's is turned off.
  await user.clear(
    within(list).getByPlaceholderText("Find a server or a tool"),
  );
  await user.click(within(list).getByRole("switch", { name: "github" }));
  await waitFor(() => expect(named()).toEqual(["postgres", "sentry", "slack"]));
  // The agent's again, at once.
  await user.click(
    within(list).getByRole("button", { name: "Reset to the agent's" }),
  );
  await waitFor(() =>
    expect(named()).toEqual(["github", "postgres", "sentry"]),
  );
  expect(
    within(list).queryByRole("button", { name: "Reset to the agent's" }),
  ).toBeNull();
});

test("shows which MCP servers are on to those who may not change them", async () => {
  const user = userEvent.setup();
  // A space of which the person is a member.
  open(`/s/default/chat/${fizz.id}`);
  await screen.findByRole("region", { name: "Fizz buzz in Go" });
  await user.click(await sidebar().findByRole("link", { name: /점심 메뉴/ }));
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.click(
    within(session).getByRole("button", { name: "MCP servers" }),
  );
  const list = await screen.findByRole("dialog", { name: "MCP servers" });
  expect(list.textContent).toBe("searchThe editors of the space change these");
  expect(within(list).queryByRole("switch")).toBeNull();
});

test("says which turns the agent remembers no longer", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /로그 수집/ }));
  const session = await screen.findByRole("region", {
    name: "로그 수집 파이프라인 지연 원인 분석",
  });
  // Once, under the last of the turns that it forgot.
  const forgot = within(session).getByText(
    "The agent no longer remembers these 2 turns",
  );
  const turns = within(session).getAllByRole("article");
  expect(turns).toHaveLength(3);
  expect(turns[1]!.nextElementSibling).toBe(forgot);
  expect(
    within(turns[1]!).getByText("the sandbox of the session is gone"),
  ).toBeTruthy();
});

test("goes to the newest session of the person's own", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: "Chat" }));
  expect(
    await screen.findByRole("region", {
      name: "웹훅 발송에 재시도와 백오프 넣기",
    }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(/^\/s\/platform\/chat\//);
});

test("says that the space has no sessions, or no such session", async () => {
  // A space without sessions opens at a new chat, and this one has no
  // agent to begin one with.
  const { history } = open("/s/growth");
  expect(await screen.findByText("No agents")).toBeTruthy();
  expect(await screen.findByText("No sessions")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/growth/chat/new");
  cleanup();
  open("/s/platform/chat/0193a8b0-0000-7000-8000-000000000000");
  expect(await screen.findByText("No such session")).toBeTruthy();
  cleanup();
  // A session of another space's agent.
  const other = open("/s/default/chat");
  await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const session = other.history.location.pathname.split("/").at(-1);
  cleanup();
  open(`/s/platform/chat/${session}`);
  expect(await screen.findByText("No such session")).toBeTruthy();
});

test("sends a message, and reads the answer as the agent gives it", async () => {
  const user = userEvent.setup();
  pacing.ms = 4;
  open("/s/default/chat");
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const before = within(session).getAllByRole("article").length;
  await user.type(
    within(session).getByRole("textbox", { name: "Message assistant" }),
    "저녁은 뭐 먹지?{Enter}",
  );
  // The message is there at once, and the field is empty for the next.
  expect(await within(session).findByText("저녁은 뭐 먹지?")).toBeTruthy();
  expect(within(session).getByRole<HTMLTextAreaElement>("textbox").value).toBe(
    "",
  );
  // While the turn runs it shows what the agent does, and can be stopped.
  expect(await within(session).findByText("echo ok")).toBeTruthy();
  expect(within(session).getByRole("button", { name: "Stop" })).toBeTruthy();
  // The answer, and then the turn as the server recorded it.
  expect(
    await within(session).findByText(
      "You said: “저녁은 뭐 먹지?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
  await waitFor(() =>
    expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull(),
  );
  expect(within(session).getAllByRole("article")).toHaveLength(before + 1);
  expect(
    within(session).getByText("1.2k in · 60 out", { exact: false }),
  ).toBeTruthy();
  // How full the context of the session's harness is, as the harness told
  // when the turn ended.
  const context = await within(
    screen.getByRole("region", { name: "Session" }),
  ).findByText("Context");
  expect(context.parentElement!.textContent).toMatch(
    /^Context\d+(\.\d)?k \/ 200k$/,
  );
});

test("stops a turn, and takes back a message that waits", async () => {
  const user = userEvent.setup();
  pacing.ms = 15;
  open("/s/default/chat");
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole("textbox");
  await user.type(field, "하나{Enter}");
  // The session's sandbox wakes for the turn, and then the turn runs.
  expect(await within(session).findByText("Waking the sandbox")).toBeTruthy();
  await within(session).findByRole("button", { name: "Stop" });
  // A message to a session whose turn runs waits for that turn.
  await user.type(field, "둘{Enter}");
  expect(await within(session).findByText("Queued")).toBeTruthy();
  await user.click(within(session).getByRole("button", { name: "Cancel" }));
  await user.click(within(session).getByRole("button", { name: "Stop" }));
  await waitFor(() =>
    expect(within(session).getAllByText("Stopped")).toHaveLength(2),
  );
  expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull();
});

test("gives a message back that the server did not take, with why", async () => {
  const user = userEvent.setup();
  const send: typeof fetch = async (input, init) =>
    String(input).endsWith("/message:stream")
      ? Response.json(
          {
            error: {
              code: 400,
              status: "FAILED_PRECONDITION",
              message: "the session has ended",
            },
          },
          { status: 400 },
        )
      : exampleFetch(input, init);
  open("/s/default/chat", { send });
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole<HTMLTextAreaElement>("textbox");
  await user.type(field, "들리나요?{Enter}");
  expect(await within(session).findByText(/^Not sent: /)).toBeTruthy();
  expect(field.value).toBe("들리나요?");
  expect(within(session).queryByText("Sending")).toBeNull();
});

test("writes a line with Shift and Enter, and sends nothing empty", async () => {
  const user = userEvent.setup();
  open("/s/default/chat");
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  const field = within(session).getByRole<HTMLTextAreaElement>("textbox");
  const before = within(session).getAllByRole("article").length;
  expect(
    within(session).getByRole<HTMLButtonElement>("button", { name: "Send" })
      .disabled,
  ).toBe(true);
  await user.type(field, "  {Enter}");
  await user.clear(field);
  await user.type(field, "첫 줄{Shift>}{Enter}{/Shift}둘째 줄");
  expect(field.value).toBe("첫 줄\n둘째 줄");
  expect(within(session).getAllByRole("article")).toHaveLength(before);
  // A press beside the field is one on the field.
  field.blur();
  await user.click(field.closest("form")!);
  expect(document.activeElement).toBe(field);
});

test("lets only its owner write to a session", async () => {
  open("/s/payments/chat/" + "0193a8b0-0004-7000-8000-000200000001");
  const session = await screen.findByRole("region", {
    name: "Reconcile the ledger for November",
  });
  expect(within(session).queryByRole("textbox")).toBeNull();
  // Nor do others give it another title, or end it.
  expect(
    within(session).getByRole("heading", {
      name: "Reconcile the ledger for November",
    }),
  ).toBeTruthy();
  expect(
    within(session).queryByRole("button", {
      name: "Reconcile the ledger for November",
    }),
  ).toBeNull();
});

test("begins a new chat with an agent, and names the session after the message", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  const { history } = open("/s/default/agents");
  await user.click(await screen.findByRole("link", { name: "New chat" }));
  const chat = await screen.findByRole("region", { name: "New chat" });
  expect(history.location.pathname).toBe("/s/default/chat/new");
  // It begins with the agent that the person talked to last, and where
  // they write to it has the focus.
  expect(within(chat).getByRole("textbox", { name: "Message assistant" })).toBe(
    document.activeElement,
  );

  // Another agent, found by its name.
  await user.click(within(chat).getByRole("combobox", { name: "Agent" }));
  await user.type(await screen.findByPlaceholderText("Find an agent"), "cod");
  expect(screen.queryByRole("option", { name: /researcher/ })).toBeNull();
  await user.click(screen.getByRole("option", { name: /coder/ }));
  expect(within(chat).getByText("Writes and runs code")).toBeTruthy();
  expect(within(chat).getByRole("textbox", { name: "Message coder" })).toBe(
    document.activeElement,
  );

  await user.type(
    within(chat).getByRole("textbox", { name: "Message coder" }),
    "피보나치를 Go로 써 줘.{Shift>}{Enter}{/Shift}재귀 없이.{Enter}",
  );
  // The session opens, with the answer as the agent gives it, under the
  // first line of the message for a title.
  const session = await screen.findByRole("region", {
    name: "피보나치를 Go로 써 줘.",
  });
  expect(history.location.pathname).toMatch(/^\/s\/default\/chat\/[0-9a-f-]+$/);
  expect(within(session).getByText("coder")).toBeTruthy();
  // The next message is written without a press on its field.
  expect(within(session).getByRole("textbox", { name: "Message coder" })).toBe(
    document.activeElement,
  );
  expect(
    await within(session).findByText(/^You said: “피보나치를/),
  ).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /피보나치를 Go로 써 줘\./ }),
  ).toBeTruthy();
});

test("has the newest sessions with the agent of a new chat to go back to", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/chat/new");
  const chat = await screen.findByRole("region", { name: "New chat" });
  const recent = await within(chat).findByRole("region", {
    name: "Recent with backend-engineer",
  });
  expect(
    within(recent)
      .getAllByRole("link")
      .map((link) => link.textContent),
  ).toHaveLength(5);
  await user.click(within(recent).getByRole("link", { name: /타입 오류/ }));
  expect(
    await screen.findByRole("region", { name: "결제 모듈 타입 오류 정리" }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(
    /^\/s\/platform\/chat\/[0-9a-f-]+$/,
  );
});

test("opens a space without sessions at a new chat", async () => {
  const send: typeof fetch = async (input, init) =>
    new URL(String(input)).pathname.endsWith("/sessions")
      ? Response.json({ sessions: [] })
      : exampleFetch(input, init);
  const { history } = open("/s/default", { send });
  const chat = await screen.findByRole("region", { name: "New chat" });
  expect(history.location.pathname).toBe("/s/default/chat/new");
  // No session tells which agent: the first by name.
  expect(
    within(chat).getByRole("textbox", { name: "Message assistant" }),
  ).toBeTruthy();
  expect(within(chat).queryByText(/^Recent with/)).toBeNull();
});

// Someone else, who sends from another client.
const jiwoo = {
  issuer: "https://idp.example.invalid",
  subject: "0e7a4c12-5b9d-4f60-8a31-000000000000",
  name: "Jiwoo Han",
};

// A session of the person's own.
const fizz = sessions.find((other) => other.title === "Fizz buzz in Go")!;

test("keeps the list of sessions as other clients change them", async () => {
  pacing.ms = 15;
  open("/s/default/agents");
  await screen.findByRole("link", { name: /Fizz buzz in Go/ });
  // A message from elsewhere: the session comes first, and runs.
  say(fizz.id, "And in Rust?", jiwoo);
  await waitFor(() => {
    const today = screen.getByRole("region", { name: "Today" });
    const [first] = within(today).getAllByRole("link");
    expect(first!.textContent).toContain("Fizz buzz in Go");
    expect(within(first!).getByRole("img", { name: "Running" })).toBeTruthy();
  });
  const link = screen.getByRole("link", { name: /Fizz buzz in Go/ });
  await waitFor(() => expect(within(link).queryByRole("img")).toBeNull());
  // Another title.
  const retitle = (title: string) =>
    exampleFetch(`http://example.invalid/v1/sessions/${fizz.id}`, {
      method: "PUT",
      headers: { authorization: `Bearer ${accessToken}` },
      body: JSON.stringify({ title }),
    });
  await retitle("Fizz buzz in Rust");
  expect(
    await screen.findByRole("link", { name: /Fizz buzz in Rust/ }),
  ).toBeTruthy();
  await retitle("Fizz buzz in Go");
});

test("shows what another client sends to the open session, as the agent answers", async () => {
  pacing.ms = 5;
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  const before = within(session).getAllByRole("article").length;
  say(fizz.id, "And in Zig?", jiwoo);
  // The message, with who sent it, and the answer as the agent gives it.
  expect(await within(session).findByText("And in Zig?")).toBeTruthy();
  const turn = within(session).getAllByRole("article").at(-1)!;
  expect(within(turn).getByText("Jiwoo Han")).toBeTruthy();
  expect(
    await within(session).findByRole("button", { name: "Stop" }),
  ).toBeTruthy();
  expect(
    await within(session).findByText(
      "You said: “And in Zig?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
  await waitFor(() =>
    expect(within(session).queryByRole("button", { name: "Stop" })).toBeNull(),
  );
  expect(within(session).getAllByRole("article")).toHaveLength(before + 1);
});

test("follows a turn that runs already when its session opens", async () => {
  pacing.ms = 10;
  say(fizz.id, "And in Odin?", jiwoo);
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  // What the agent says comes piece by piece.
  await waitFor(() => {
    const turn = within(session).getAllByRole("article").at(-1)!;
    expect(turn.textContent).toContain("You said: “And in Odin?”.");
    expect(turn.textContent).not.toContain("all that I do.");
  });
  expect(
    await within(session).findByText(
      "You said: “And in Odin?”. This is the example installation, so that is all that I do.",
    ),
  ).toBeTruthy();
});

// A session of someone else's, with an agent of the space payments.
const ledger = "/s/payments/chat/0193a8b0-0004-7000-8000-000200000001";

test("tells of a session in a panel beside its conversation, which closes and opens", async () => {
  const user = userEvent.setup();
  open(ledger);
  const panel = await screen.findByRole("region", { name: "Session" });
  expect(within(panel).getByText("Asleep")).toBeTruthy();
  expect(within(panel).getByText("ledger-auditor")).toBeTruthy();
  expect(within(panel).getByText("codex · gpt-5.2")).toBeTruthy();
  expect(within(panel).getByText("Jiwoo Han")).toBeTruthy();
  expect(
    within(panel).getByText("0193a8b0-0004-7000-8000-000200000001"),
  ).toBeTruthy();

  await user.click(within(panel).getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("region", { name: "Session" })).toBeNull();
  const toggle = screen.getByRole("button", { name: "Session" });
  expect(toggle.getAttribute("aria-pressed")).toBe("false");
  await user.click(toggle);
  expect(await screen.findByRole("region", { name: "Session" })).toBeTruthy();
  expect(toggle.getAttribute("aria-pressed")).toBe("true");
});

test("moves a panel under the conversation and back, and the device keeps where it is", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open(ledger, { on });
  const move = async (where: string) => {
    const panel = await screen.findByRole("region", { name: "Session" });
    await user.click(within(panel).getByRole("button", { name: "Move" }));
    await user.click(await screen.findByRole("menuitem", { name: where }));
  };
  // The gap between two panels resizes them: beside one another, and then
  // one under the other.
  const gap = () =>
    screen.getByRole("separator").getAttribute("aria-orientation");
  await screen.findByRole("region", { name: "Session" });
  expect(gap()).toBe("vertical");
  await move("Move under Conversation");
  await waitFor(() => expect(gap()).toBe("horizontal"));

  // A panel that was closed opens where it was, in another window too.
  await user.click(
    within(screen.getByRole("region", { name: "Session" })).getByRole(
      "button",
      { name: "Close" },
    ),
  );
  close();
  open(ledger, { on });
  await user.click(await screen.findByRole("button", { name: "Session" }));
  await waitFor(() => expect(gap()).toBe("horizontal"));
  await move("Move to a new column");
  await waitFor(() => expect(gap()).toBe("vertical"));
});

const lunch = sessions.find((other) => other.title === "점심 메뉴 추천")!;

test("opens a terminal in the session's sandbox under the conversation, and again once its shell has ended", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch.id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  // No shell opens until the person opens a terminal.
  expect(screen.queryByRole("region", { name: "Terminal" })).toBeNull();
  const toggle = within(session).getByRole("button", { name: "Terminal" });
  await user.click(toggle);
  const terminal = await screen.findByRole("region", { name: "Terminal" });
  expect(await within(terminal).findByText("Connected")).toBeTruthy();
  expect(toggle.getAttribute("aria-pressed")).toBe("true");
  // Under the conversation, which the session's panel is beside.
  expect(
    screen
      .getAllByRole("separator")
      .map((gap) => gap.getAttribute("aria-orientation")),
  ).toContain("horizontal");
  // The socket speaks the protocol of commands, and tells the person's
  // token.
  expect(sockets).toHaveLength(1);
  expect(sockets[0]!.protocols[0]).toBe("v5.channel.k8s.io");
  expect(sockets[0]!.protocols[1]).toMatch(
    /^base64url\.bearer\.authorization\.k8s\.io\.[\w-]+$/,
  );

  // The person types on it at once, and it shows what the shell prints.
  await waitFor(() => expect(terminal.textContent).toContain("~/workspace"));
  expect(screens[0]!.focused).toBe(true);
  screens[0]!.type("pwd\r");
  await waitFor(() =>
    expect(terminal.textContent).toContain("/home/workspace"),
  );

  // What a shell that has ended printed stays, until another opens.
  screens[0]!.type("exit\r");
  expect(await within(terminal).findByText("The shell ended")).toBeTruthy();
  expect(within(terminal).queryByText("Connected")).toBeNull();
  expect(terminal.textContent).toContain("/home/workspace");
  await user.click(
    within(terminal).getByRole("button", { name: "Open again" }),
  );
  expect(await within(terminal).findByText("Connected")).toBeTruthy();
  expect(within(terminal).queryByText("The shell ended")).toBeNull();
  expect(terminal.textContent).not.toContain("/home/workspace");
  expect(sockets).toHaveLength(2);

  // The panel closes as the others do, and the shell goes on.
  await user.click(within(terminal).getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("region", { name: "Terminal" })).toBeNull();
  expect(sockets[1]!.socket.readyState).toBe(1);
  await user.click(toggle);
  expect(
    await within(
      await screen.findByRole("region", { name: "Terminal" }),
    ).findByText("Connected"),
  ).toBeTruthy();
  expect(sockets).toHaveLength(2);
});

test("keeps a session's shell while another session shows, where no terminal opens by itself", async () => {
  const user = userEvent.setup();
  const { sockets } = open(`/s/default/chat/${lunch.id}`);
  const session = await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await user.click(within(session).getByRole("button", { name: "Terminal" }));
  const terminal = () => screen.findByRole("region", { name: "Terminal" });
  expect(await within(await terminal()).findByText("Connected")).toBeTruthy();
  screens[0]!.type("echo kept\r");
  await waitFor(async () =>
    expect((await terminal()).textContent).toContain("kept\r\n"),
  );

  // Another session has no shell: the panel offers to open one.
  await user.click(sidebar().getByRole("link", { name: /Fizz buzz in Go/ }));
  await screen.findByRole("region", { name: "Fizz buzz in Go" });
  await waitFor(async () =>
    expect(
      within(await terminal()).getByRole("button", {
        name: "Open a terminal",
      }),
    ).toBeTruthy(),
  );
  expect(within(await terminal()).queryByText("Connected")).toBeNull();
  expect((await terminal()).textContent).not.toContain("kept");
  expect(sockets).toHaveLength(1);

  // Back at the first, its shell runs as it was left.
  await user.click(sidebar().getByRole("link", { name: /점심 메뉴 추천/ }));
  await screen.findByRole("region", { name: "점심 메뉴 추천" });
  await waitFor(async () =>
    expect((await terminal()).textContent).toContain("kept\r\n"),
  );
  expect(within(await terminal()).getByText("Connected")).toBeTruthy();
  expect(sockets[0]!.socket.readyState).toBe(1);

  // Signing out closes it.
  await user.click(await screen.findByRole("button", { name: "Ada Kim" }));
  await user.click(await screen.findByRole("menuitem", { name: "Sign out" }));
  expect(await screen.findByText("Signed out")).toBeTruthy();
  expect(sockets[0]!.socket.readyState).toBe(3);
});

test("opens no terminal for those who do not act in a session", async () => {
  const on = device();
  // The panel is open, as the person left it at a session of their own.
  on.settings.write(
    "aviary.settings",
    JSON.stringify({ panels: "chat,terminal|session" }),
  );
  const { sockets } = open(ledger, { on });
  const terminal = await screen.findByRole("region", { name: "Terminal" });
  expect(
    within(terminal).getByText(
      "Only the session's owner and administrators open a terminal",
    ),
  ).toBeTruthy();
  expect(within(terminal).queryByRole("button", { name: /Open/ })).toBeNull();
  expect(sockets).toHaveLength(0);
});

test("folds a section of a panel into a line, which the device keeps", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open(ledger, { on });
  const sandbox = async () =>
    within(await screen.findByRole("region", { name: "Session" }))
      .getByText("Sandbox")
      .closest("details")!;
  const section = await sandbox();
  expect(section.open).toBe(true);
  await user.click(within(section).getByText("Sandbox"));
  await waitFor(() => expect(section.open).toBe(false));
  // The line says what matters most of the section.
  expect(
    within(section.querySelector("summary")!).getByText("Asleep"),
  ).toBeTruthy();
  close();
  open(ledger, { on });
  expect((await sandbox()).open).toBe(false);
});

// A session of the person's own, which no test above looks at.
const paper = "Summarize the retrieval paper";

// Chooses from the menu of the title at the head of the conversation.
async function fromTitle(
  user: ReturnType<typeof userEvent.setup>,
  title: string,
  item: string,
) {
  const session = await screen.findByRole("region", { name: title });
  await user.click(within(session).getByRole("button", { name: title }));
  await user.click(await screen.findByRole("menuitem", { name: item }));
  return session;
}

test("gives a session another title at the head of its conversation", async () => {
  const user = userEvent.setup();
  open("/s/research/chat");
  const session = await fromTitle(user, paper, "Rename");
  // Escape leaves the title as it was.
  await user.type(
    within(session).getByRole("textbox", { name: "Title" }),
    "Never{Escape}",
  );
  // The keyboard is back on the title.
  expect(document.activeElement).toBe(
    within(session).getByRole("button", { name: paper }),
  );

  await fromTitle(user, paper, "Rename");
  const field = within(session).getByRole<HTMLInputElement>("textbox", {
    name: "Title",
  });
  expect(field.value).toBe(paper);
  await user.clear(field);
  await user.type(field, "  Retrieval, in short  {Enter}");
  // The head has it, and the list of sessions.
  expect(
    await screen.findByRole("region", { name: "Retrieval, in short" }),
  ).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /Retrieval, in short/ }),
  ).toBeTruthy();

  // Without a title, the session is untitled. Leaving the field takes
  // what it has, too.
  await fromTitle(user, "Retrieval, in short", "Rename");
  await user.clear(within(session).getByRole("textbox", { name: "Title" }));
  await user.click(within(session).getByRole("textbox", { name: /^Message/ }));
  expect(await screen.findByRole("region", { name: "Untitled" })).toBeTruthy();
  await fromTitle(user, "Untitled", "Rename");
  await user.type(
    within(session).getByRole("textbox", { name: "Title" }),
    `${paper}{Enter}`,
  );
  expect(await screen.findByRole("region", { name: paper })).toBeTruthy();
});

test("ends a session once the person has said that they mean it", async () => {
  const user = userEvent.setup();
  open("/s/research/chat");
  const session = await fromTitle(user, paper, "End session");
  const asked = await screen.findByRole("alertdialog", {
    name: "End this session?",
  });
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(within(session).getByRole("textbox")).toBeTruthy();

  await fromTitle(user, paper, "End session");
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", {
      name: "End session",
    }),
  );
  expect(await within(session).findByText("Ended")).toBeTruthy();
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  // No one writes to a session that has ended, or ends it again.
  expect(within(session).queryByRole("textbox")).toBeNull();
  await user.click(within(session).getByRole("button", { name: paper }));
  expect(await screen.findByRole("menuitem", { name: "Rename" })).toBeTruthy();
  expect(screen.queryByRole("menuitem", { name: "End session" })).toBeNull();
});

test("says why a session did not end, and ends none while a turn of it goes on", async () => {
  const user = userEvent.setup();
  const send: typeof fetch = async (input, init) =>
    init?.method === "DELETE"
      ? Response.json(
          { code: "unavailable", message: "the sandbox is not reached" },
          { status: 503 },
        )
      : exampleFetch(input, init);
  open(`/s/default/chat/${fizz.id}`, { send });
  await fromTitle(user, "Fizz buzz in Go", "End session");
  const asked = await screen.findByRole("alertdialog");
  await user.click(within(asked).getByRole("button", { name: "End session" }));
  expect(
    await within(asked).findByText("Not ended: the sandbox is not reached"),
  ).toBeTruthy();
  cleanup();

  // A turn of this session waits for an answer.
  const title = "Rotate the staging DB credentials";
  const waits = sessions.find((other) => other.title === title)!;
  open(`/s/platform/chat/${waits.id}`);
  const session = await screen.findByRole("region", { name: title });
  await user.click(within(session).getByRole("button", { name: title }));
  expect(
    (await screen.findByRole("menuitem", { name: "End session" })).getAttribute(
      "aria-disabled",
    ),
  ).toBe("true");
});

// The example installation, as one that takes a while to answer requests
// for the paths that slowly matches.
const slow =
  (slowly: RegExp): typeof fetch =>
  async (input, init) => {
    if (slowly.test(new URL(String(input)).pathname)) {
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
    return exampleFetch(input, init);
  };

test("says what it waits for while the server takes a while", async () => {
  const user = userEvent.setup();
  open("/s/default/agents", { send: slow(/\/v1\/me$/) });
  expect(await screen.findByText("Connecting to the server")).toBeTruthy();
  expect(await screen.findByText("researcher")).toBeTruthy();
  expect(screen.queryByText("Connecting to the server")).toBeNull();
  cleanup();

  open("/s/default/agents", { send: slow(/\/turns$/) });
  await user.click(
    await screen.findByRole("link", { name: /Fizz buzz in Go/ }),
  );
  expect(await screen.findByText("Loading the conversation")).toBeTruthy();
  expect(
    await screen.findByRole("region", { name: "Fizz buzz in Go" }),
  ).toBeTruthy();
  expect(screen.queryByText("Loading the conversation")).toBeNull();
  cleanup();

  // The list of sessions says so too.
  open("/s/default/agents", { send: slow(/\/sessions$/) });
  expect(await screen.findByText("Loading the sessions")).toBeTruthy();
  expect(
    await screen.findByRole("link", { name: /Fizz buzz in Go/ }),
  ).toBeTruthy();
  expect(screen.queryByText("Loading the sessions")).toBeNull();
});

test("keeps what was written with its session until it is sent", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close } = open("/s/platform/agents", { on });
  const field = async (title: string) =>
    within(
      await screen.findByRole("region", { name: title }),
    ).getByRole<HTMLTextAreaElement>("textbox");
  await user.click(await screen.findByRole("link", { name: /타입 오류/ }));
  await user.type(
    await field("결제 모듈 타입 오류 정리"),
    "아직 보내지 않은 글",
  );
  // Another session has a field of its own.
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  expect((await field("PR #482 리뷰: 캐시 무효화")).value).toBe("");
  await user.click(screen.getByRole("link", { name: /타입 오류/ }));
  expect((await field("결제 모듈 타입 오류 정리")).value).toBe(
    "아직 보내지 않은 글",
  );
  // The window keeps it while it is away, as when the person signs in again.
  close();
  open("/s/platform/agents", { on });
  await user.click(await screen.findByRole("link", { name: /타입 오류/ }));
  const written = await field("결제 모듈 타입 오류 정리");
  expect(written.value).toBe("아직 보내지 않은 글");
  await user.type(written, "{Enter}");
  await waitFor(() => expect(written.value).toBe(""));
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  await field("PR #482 리뷰: 캐시 무효화");
  await user.click(screen.getByRole("link", { name: /타입 오류/ }));
  expect((await field("결제 모듈 타입 오류 정리")).value).toBe("");
});

test("answers what a turn asks, and the turn goes on", async () => {
  const user = userEvent.setup();
  pacing.ms = 2;
  open("/s/platform/agents");
  // A turn that the person lets go on.
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const pushed = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(pushed).getByRole("button", { name: "Allow once" }));
  expect(await within(pushed).findByText("Done, as you allowed.")).toBeTruthy();
  expect(
    within(pushed).queryByRole("group", { name: "Waits for an answer" }),
  ).toBeNull();
  // What was asked is a line now, with the answer and who gave it.
  const line = within(pushed).getByText("Asked").parentElement!;
  expect(line.textContent).toBe(
    "Askedgit push origin retry-backoffAllow once · Ada Kim",
  );
  expect(within(line).getByRole("img", { name: "Allowed" })).toBeTruthy();
  await waitFor(() => expect(within(pushed).queryByText("Working")).toBeNull());
  // The session waits for the person no longer.
  const waits = () => screen.getByRole("region", { name: "Needs you" });
  await waitFor(() =>
    expect(
      within(waits()).queryByRole("link", { name: /웹훅 발송/ }),
    ).toBeNull(),
  );

  // A turn that the person does not let do what it asks.
  await user.click(within(waits()).getByRole("link", { name: /Rotate/ }));
  const rotated = await screen.findByRole("region", {
    name: "Rotate the staging DB credentials",
  });
  expect(
    within(rotated).getByText("vault kv get secret/staging/db", {
      selector: "pre",
    }),
  ).toBeTruthy();
  await user.click(within(rotated).getByRole("button", { name: "Reject" }));
  expect(
    await within(rotated).findByText("I left it, as you said."),
  ).toBeTruthy();
  expect(
    within(within(rotated).getByText("Asked").parentElement!).getByRole("img", {
      name: "Not allowed",
    }),
  ).toBeTruthy();
});

test("shows what a turn asks to those who may not answer", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("radio", { name: "All" }));
  // The session of someone else waits for them: it is with its day.
  const theirs = await screen.findByRole("link", { name: /Migrate cron jobs/ });
  expect(theirs.closest("section")!.getAttribute("aria-label")).not.toBe(
    "Needs you",
  );
  expect(
    within(theirs).getByRole("img", { name: "Waits for an answer" }),
  ).toBeTruthy();
  await user.click(theirs);
  const session = await screen.findByRole("region", {
    name: "Migrate cron jobs to the new scheduler",
  });
  const asked = within(session).getByRole("group", {
    name: "Waits for an answer",
  });
  expect(within(asked).getByText("kubectl apply -f cron/")).toBeTruthy();
  expect(within(asked).queryByRole("button")).toBeNull();
  expect(within(session).getByText("Waits for an answer")).toBeTruthy();

  // A message of another client comes after the turn that waits, so that
  // the turn is the session's newest no longer. Then its owner answers,
  // elsewhere: the turn goes on here too.
  const migrated = sessions.find(
    (other) => other.title === "Migrate cron jobs to the new scheduler",
  )!;
  const waited = turns.get(migrated.id)!.at(-1)!;
  say(migrated.id, "And then the alerts.", jiwoo);
  expect(
    await within(session).findByText(/You said: “And then the alerts\.”/),
  ).toBeTruthy();
  expect(
    within(session).getByRole("group", { name: "Waits for an answer" }),
  ).toBeTruthy();
  decide(waited.id, "allow");
  expect(
    await within(session).findByText("Done, as you allowed."),
  ).toBeTruthy();
  expect(
    within(session).queryByRole("group", { name: "Waits for an answer" }),
  ).toBeNull();
});

test("shows what the newest turn changed in a panel beside the conversation: the files, and their changes", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/agents", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(screen.queryByRole("region", { name: "Changes" })).toBeNull();
  await user.click(within(session).getByRole("button", { name: "Changes" }));
  const changes = await screen.findByRole("region", { name: "Changes" });
  // It opens beside the conversation, before the session's panel.
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat|changes|session",
  );
  // The files that the turn changed, in a list, each with how many lines
  // the turn put in and took out of it in all: not the file that a turn
  // before it wrote. The list marks the file whose change is at the top.
  const files = within(changes).getByRole("navigation", { name: "Files" });
  expect(
    within(files)
      .getAllByRole("button")
      .map((file) => [file.textContent, file.getAttribute("aria-current")]),
  ).toEqual([
    ["sender.gowebhooks+10 −1", "true"],
    ["sender_test.gowebhooks+11 −0", null],
  ]);
  // The changes of the files, one under another, each under its name. The
  // two changes of a file are one, in the order of the file, with the
  // numbers that the lines have after both.
  const [sender, tests] = within(changes).getAllByRole(
    "group",
  ) as HTMLDetailsElement[];
  const numbered = (file: HTMLElement, text: RegExp) =>
    within(file).getByText(text).parentElement!.textContent;
  expect(numbered(sender!, /"time"/)).toMatch(/^6\+/);
  expect(numbered(sender!, /for attempt := 0/)).toMatch(/^16\+/);
  expect(numbered(sender!, /return s\.post\(ctx, event\)/)).toMatch(/^15−/);
  // A file that the turn wrote and then changed, as the turn left it.
  expect(numbered(tests!, /func TestSendRetries/)).toMatch(/^5\+/);
  expect(numbered(tests!, /newSender\(failing\(2\)\)/)).toMatch(/^7\+/);

  // A change folds under the name of its file, and the list shows it
  // again.
  await user.click(within(sender!).getByText("sender.go"));
  await waitFor(() => expect(sender!.open).toBe(false));
  expect(within(sender!).queryByText(/for attempt := 0/)).toBeNull();
  await user.click(within(files).getByRole("button", { name: /sender\.go/ }));
  await waitFor(() => expect(sender!.open).toBe(true));
  // The list is put away, which the device keeps.
  await user.click(within(changes).getByRole("button", { name: "Files" }));
  expect(within(changes).queryByRole("navigation")).toBeNull();
  expect(JSON.parse(on.settings.read("aviary.settings")!).folded).toContain(
    "changes.files",
  );

  // A session that changed no file.
  await user.click(screen.getByRole("link", { name: /PR #482/ }));
  expect(
    await within(
      await screen.findByRole("region", { name: "Changes" }),
    ).findByText("No changes"),
  ).toBeTruthy();
});

// Has all that is on the page in view, where nothing is laid out.
function inView() {
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      #seen: () => void;
      constructor(seen: IntersectionObserverCallback) {
        this.#seen = () =>
          seen(
            [{ isIntersecting: true } as IntersectionObserverEntry],
            this as unknown as IntersectionObserver,
          );
      }
      observe() {
        queueMicrotask(this.#seen);
      }
      disconnect() {}
    },
  );
}

test("attaches files to a message, and shows them in the conversation", async () => {
  inView();
  const user = userEvent.setup();
  open(`/s/default/chat/${fizz.id}`);
  const session = await screen.findByRole("region", {
    name: "Fizz buzz in Go",
  });
  const picker =
    within(session).getByLabelText<HTMLInputElement>("Files to attach");
  const send = within(session).getByRole<HTMLButtonElement>("button", {
    name: "Send",
  });
  // The files of a list, each as its card says it: what kind of file it
  // is, its name, and how large it is.
  const cards = (list: string) =>
    within(within(session).getByRole("list", { name: list }))
      .getAllByRole("listitem")
      .map((file) => file.textContent);

  // A file that the server does not take says why, and is not sent.
  await user.upload(
    picker,
    new File([new Uint8Array(1024 * 1024 + 1)], "large.bin"),
  );
  await waitFor(() =>
    expect(cards("Attached")).toEqual([
      "binlarge.binthe file is larger than 1 MiB",
    ]),
  );
  expect(send.disabled).toBe(true);
  await user.click(
    within(session).getByRole("button", { name: "Remove large.bin" }),
  );
  expect(within(session).queryByRole("list", { name: "Attached" })).toBeNull();

  // Files alone are a message.
  await user.upload(picker, [
    new File(["a,b\n1,2\n"], "numbers.csv", { type: "text/csv" }),
    new File([new Uint8Array([137, 80, 78, 71])], "dot.png", {
      type: "image/png",
    }),
    new File([new Uint8Array(3)], "old.zip"),
  ]);
  await waitFor(() =>
    expect(cards("Attached")).toEqual([
      "csvnumbers.csv8 B",
      "pngdot.png4 B",
      "zipold.zip3 B",
    ]),
  );
  await waitFor(() => expect(send.disabled).toBe(false));
  // A file that the app can show opens before it is sent, too.
  await user.click(
    within(session).getByRole("button", { name: "Open numbers.csv" }),
  );
  expect(
    await within(
      await screen.findByRole("dialog", { name: "numbers.csv" }),
    ).findByText(/a,b\s+1,2/),
  ).toBeTruthy();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

  await user.click(send);
  expect(within(session).queryByRole("list", { name: "Attached" })).toBeNull();
  expect(
    await within(session).findByText(
      /with numbers\.csv and dot\.png and old\.zip\./,
    ),
  ).toBeTruthy();
  // The message has them, each a card, with how large the server says
  // each is.
  await waitFor(() =>
    expect(cards("Files")).toEqual([
      "csvnumbers.csv8 B",
      "pngdot.png4 B",
      "zipold.zip3 B",
    ]),
  );
  // One that the app can show opens over the window, among the others
  // that it can show.
  expect(
    within(session).queryByRole("button", { name: "Open old.zip" }),
  ).toBeNull();
  await user.click(
    within(session).getByRole("button", { name: "Open numbers.csv" }),
  );
  const viewer = await screen.findByRole("dialog", { name: "numbers.csv" });
  expect(await within(viewer).findByText(/a,b\s+1,2/)).toBeTruthy();
  expect(within(viewer).getByText("1 / 2")).toBeTruthy();
  await user.click(within(viewer).getByRole("button", { name: "Next" }));
  expect(
    within(await screen.findByRole("dialog", { name: "dot.png" })).getByText(
      "2 / 2",
    ),
  ).toBeTruthy();
  await user.keyboard("{ArrowRight}");
  expect(
    await screen.findByRole("dialog", { name: "numbers.csv" }),
  ).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Close" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

test("shows the files of a session's sandbox in a tree, opens a file, and saves a file or a directory", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/agents", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  expect(screen.queryByRole("region", { name: "Files" })).toBeNull();
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  // It opens under the session's panel.
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat|session,files",
  );
  // The directory where the agent works: its directories first, and each
  // kind by name.
  await within(files).findByRole("button", { name: "docs" });
  const lines = () =>
    within(files)
      .getAllByRole("button")
      .filter((line) => line.hasAttribute("title"))
      .map((line) => line.textContent);
  expect(lines()).toEqual([
    ".github",
    "cmd",
    "data",
    "docs",
    "internal",
    "logs",
    "scripts",
    "testdata",
    "webhooks",
    ".gitignore",
    "elsewhere",
    "go.mod",
    "latest",
    "Makefile",
    "missed-events.txt",
    "README.md",
  ]);
  // A link that leads out of the workspace opens nothing.
  expect(
    within(files).getByRole<HTMLButtonElement>("button", { name: "elsewhere" })
      .disabled,
  ).toBe(true);

  // A directory opens to what it holds, under it, a page at a time.
  const testdata = within(files).getByRole("button", { name: "testdata" });
  expect(testdata.getAttribute("aria-expanded")).toBe("false");
  await user.click(testdata);
  expect(testdata.getAttribute("aria-expanded")).toBe("true");
  await user.click(await within(files).findByRole("button", { name: "cases" }));
  await within(files).findByRole("button", { name: "case-0001.json" });
  expect(
    within(files).queryByRole("button", { name: "case-0201.json" }),
  ).toBeNull();
  await user.click(within(files).getByRole("button", { name: "Show more" }));
  await within(files).findByRole("button", { name: "case-0201.json" });
  await user.click(testdata);
  expect(
    within(files).queryByRole("button", { name: "case-0001.json" }),
  ).toBeNull();

  // A picture opens beside the conversation, drawn.
  await user.click(within(files).getByRole("button", { name: "docs" }));
  await user.click(
    await within(files).findByRole("button", { name: "latency.svg" }),
  );
  const file = await screen.findByRole("region", { name: "File" });
  const picture = await within(file).findByRole<HTMLImageElement>("img", {
    name: "latency.svg",
  });
  expect(picture.src).toMatch(/^blob:/);
  expect(screen.queryByRole("dialog")).toBeNull();
  // One that is a text shows as it is written too.
  await user.click(within(file).getByRole("button", { name: "Source" }));
  const source = await within(file).findByRole<HTMLTextAreaElement>("textbox", {
    name: "latency.svg",
  });
  expect(source.value).toMatch(/^<svg /);
  expect(within(file).queryByRole("img", { name: "latency.svg" })).toBeNull();
  // What is written in it is drawn before it is saved.
  await user.type(source, "<!-- more -->");
  await user.click(within(file).getByRole("button", { name: "Source" }));
  expect(
    await within(file).findByRole("img", { name: "latency.svg" }),
  ).toBeTruthy();
  expect(
    within(file).getByRole("tab", { name: "latency.svg Edited" }),
  ).toBeTruthy();
  // A PDF opens as its pages.
  await user.click(
    await within(files).findByRole("button", { name: "report.pdf" }),
  );
  await waitFor(() =>
    expect(
      file.querySelectorAll("[class*=body]:not([hidden]) canvas"),
    ).toHaveLength(2),
  );
  expect(within(file).queryByRole("button", { name: "Save" })).toBeNull();

  // A file is saved on the device as it is, and a directory as a ZIP file.
  const saved: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    saved.push(this.download);
  });
  await user.click(
    within(files).getByRole("button", { name: "More for go.mod" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Download" }));
  await waitFor(() => expect(saved).toEqual(["go.mod"]));
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await user.click(
    await screen.findByRole("menuitem", { name: "Download as ZIP" }),
  );
  await waitFor(() => expect(saved).toEqual(["go.mod", "docs.zip"]));
  await user.click(within(files).getByRole("button", { name: "Download all" }));
  await waitFor(() =>
    expect(saved).toEqual(["go.mod", "docs.zip", "workspace.zip"]),
  );
});

test("uploads files and folders to a session's sandbox, and makes, renames and deletes what is there", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const line = (name: string) => within(files).queryByRole("button", { name });

  // The files that the person chooses go to the workspace.
  const chosen = within(files).getByLabelText("Files to upload");
  await user.upload(chosen, [
    new File(["one"], "one.txt"),
    new File(["two"], "two.txt"),
  ]);
  await within(files).findByRole("button", { name: "one.txt" });
  expect(line("two.txt")).toBeTruthy();
  // One replaces what is there only once the person has said that it may.
  await user.upload(chosen, [new File(["again"], "one.txt")]);
  const replace = await screen.findByRole("alertdialog", {
    name: "Replace “one.txt”?",
  });
  await user.click(within(replace).getByRole("button", { name: "Replace" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());

  // A folder goes to the directory that it was chosen for, its files at
  // their paths in it.
  const site = [
    ["site/index.html", "<p>hello</p>"],
    ["site/css/main.css", "p {}"],
  ].map(([path, text]) => {
    const file = new File([text!], path!.slice(path!.lastIndexOf("/") + 1));
    Object.defineProperty(file, "webkitRelativePath", { value: path });
    return file;
  });
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await user.click(
    await screen.findByRole("menuitem", { name: "Upload a folder" }),
  );
  await user.upload(within(files).getByLabelText("Folder to upload"), site);
  await user.click(await within(files).findByRole("button", { name: "site" }));
  await within(files).findByRole("button", { name: "index.html" });
  await within(files).findByRole("button", { name: "css" });

  // A new directory, by the name that the person writes.
  await user.click(within(files).getByRole("button", { name: "Add" }));
  await user.click(await screen.findByRole("menuitem", { name: "New folder" }));
  await user.type(
    await within(files).findByRole("textbox", {
      name: "Name of the new folder",
    }),
    "drafts{Enter}",
  );
  await within(files).findByRole("button", { name: "drafts" });

  // An entry gets another name, unless something has it.
  const rename = async (from: string, to: string) => {
    await user.click(
      within(files).getByRole("button", { name: `More for ${from}` }),
    );
    await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
    const field = await within(files).findByRole("textbox", {
      name: `Name of ${from}`,
    });
    await user.clear(field);
    await user.type(field, `${to}{Enter}`);
  };
  await rename("two.txt", "second.txt");
  await within(files).findByRole("button", { name: "second.txt" });
  expect(line("two.txt")).toBeNull();
  await rename("second.txt", "one.txt");
  expect((await within(files).findByRole("alert")).textContent).toBe(
    "Not renamed: something is at the path already",
  );
  await user.keyboard("{Escape}");
  expect(line("second.txt")).toBeTruthy();

  // An entry is deleted once the person has said so.
  await user.click(
    within(files).getByRole("button", { name: "More for one.txt" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog", {
    name: "Delete “one.txt”?",
  });
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(line("one.txt")).toBeNull());
  expect(line("second.txt")).toBeTruthy();
});

// The example installation as its API serves it to the person who is
// signed in, for what a test does there as an agent would.
const there = new Api("http://example.invalid", (input, init) => {
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
});

test("opens a file of a session's sandbox beside the conversation, where its text is written and saved", async () => {
  const user = userEvent.setup();
  const on = device();
  open("/s/platform/agents", { on });
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  const { id } = sessions.find(
    (other) => other.title === "웹훅 발송에 재시도와 백오프 넣기",
  )!;
  const textOf = async (path: string) =>
    (await there.file(id, path)).bytes.text();
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  const line = (name: string) => within(files).getByRole("button", { name });

  // A file opens under the conversation, with its text.
  await user.click(
    await within(files).findByRole("button", { name: "go.mod" }),
  );
  await screen.findByRole("region", { name: "File" });
  // The panel is another for each file that opens in it.
  const file = () => screen.getByRole("region", { name: "File" });
  expect(JSON.parse(on.settings.read("aviary.settings")!).panels).toBe(
    "chat,file|session,files",
  );
  const written = (name: string) =>
    within(file()).findByRole<HTMLTextAreaElement>("textbox", { name });
  const was = await textOf("go.mod");
  expect((await written("go.mod")).value).toBe(was);
  expect(
    within(file()).getByRole("tab", { name: "go.mod", selected: true }),
  ).toBeTruthy();
  expect(line("go.mod").getAttribute("aria-current")).toBe("true");
  const save = () =>
    within(file()).getByRole<HTMLButtonElement>("button", { name: "Save" });
  expect(save().disabled).toBe(true);

  // What the person writes is saved when they say so.
  await user.type(await written("go.mod"), "require example.com/retry v1.2.0");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  expect(await textOf("go.mod")).toBe(was);
  await user.click(save());
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("go.mod")).toBe(`${was}require example.com/retry v1.2.0`);
  // And with the keys that save.
  await user.type(await written("go.mod"), "{Enter}");
  await user.keyboard("{Control>}s{/Control}");
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("go.mod")).toBe(
    `${was}require example.com/retry v1.2.0\n`,
  );
  // Writing the text back as it was leaves nothing to save.
  await user.type(await written("go.mod"), "x");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  await user.type(await written("go.mod"), "{Backspace}");
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();

  // A file that the agent wrote shows as it is now, once the files are
  // read again.
  const put = (path: string, text: string) =>
    there.write(id, path, new Blob([text]));
  await put("go.mod", "module example.com/payments\n");
  await user.click(within(files).getByRole("button", { name: "Refresh" }));
  await waitFor(async () =>
    expect((await written("go.mod")).value).toBe(
      "module example.com/payments\n",
    ),
  );
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();
  // They are read again when a turn of the session has ended, too.
  await put("go.mod", "module example.com/billing\n");
  await user.type(
    within(session).getByRole("textbox", { name: /^Message/ }),
    "Rename the module.{Enter}",
  );
  await waitFor(
    async () =>
      expect((await written("go.mod")).value).toBe(
        "module example.com/billing\n",
      ),
    { timeout: 3000 },
  );

  // A file that changed while the person wrote in it is not written over
  // without a word: they take it as it is now,
  await user.type(await written("go.mod"), "mine");
  await put("go.mod", "theirs\n");
  await user.click(save());
  const changed = await within(file()).findByRole("alert");
  expect(changed.textContent).toContain(
    "The file changed while you were editing",
  );
  expect(await textOf("go.mod")).toBe("theirs\n");
  await user.click(within(changed).getByRole("button", { name: "Reload" }));
  expect((await written("go.mod")).value).toBe("theirs\n");
  expect(within(file()).queryByRole("alert")).toBeNull();
  expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull();
  // or keep what they wrote.
  await user.type(await written("go.mod"), "mine");
  await put("go.mod", "theirs again\n");
  await user.click(within(files).getByRole("button", { name: "Refresh" }));
  await user.click(
    within(await within(file()).findByRole("alert")).getByRole("button", {
      name: "Overwrite",
    }),
  );
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(within(file()).queryByRole("alert")).toBeNull();
  expect(await textOf("go.mod")).toBe("theirs\nmine");

  // Another file opens in a tab of its own, and the first stays as it was
  // left, with what was written in it.
  await user.type(await written("go.mod"), " and more");
  await user.click(line("Makefile"));
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  const tab = (name: string | RegExp) =>
    within(file()).getByRole("tab", { name });
  expect(tab("Makefile").getAttribute("aria-selected")).toBe("true");
  expect(tab("go.mod Edited").getAttribute("aria-selected")).toBe("false");
  expect(line("Makefile").getAttribute("aria-current")).toBe("true");
  await user.click(tab("go.mod Edited"));
  expect((await written("go.mod")).value).toBe("theirs\nmine and more");

  // What was written and not saved is not lost without a word: not as the
  // file closes,
  await user.click(
    within(file()).getByRole("button", { name: "Close go.mod" }),
  );
  const asked = await screen.findByRole("alertdialog", {
    name: "Discard your changes?",
  });
  expect(asked.textContent).toContain(
    "What you wrote in “go.mod” is not saved.",
  );
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect((await written("go.mod")).value).toBe("theirs\nmine and more");
  // nor as the person leaves the session.
  await user.click(screen.getByRole("link", { name: /Rotate the staging DB/ }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Discard your changes?" }),
    ).getByRole("button", { name: "Cancel" }),
  );
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  // A file that closes leaves the one after it showing, or else the one
  // before it.
  await user.click(
    within(file()).getByRole("button", { name: "Close go.mod" }),
  );
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Discard your changes?" }),
    ).getByRole("button", { name: "Discard" }),
  );
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  expect(within(file()).getAllByRole("tab")).toHaveLength(1);
  expect(await textOf("go.mod")).toBe("theirs\nmine");

  // A new file opens to be written.
  await user.click(within(files).getByRole("button", { name: "Add" }));
  await user.click(await screen.findByRole("menuitem", { name: "New file" }));
  await user.type(
    await within(files).findByRole("textbox", { name: "Name of the new file" }),
    "notes.md{Enter}",
  );
  expect((await written("notes.md")).value).toBe("");
  await user.type(await written("notes.md"), "# Notes");
  await user.click(save());
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );
  expect(await textOf("notes.md")).toBe("# Notes");

  // The open file is followed where it is renamed to, and is open no
  // longer once it is deleted.
  await user.click(
    within(files).getByRole("button", { name: "More for notes.md" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Rename" }));
  const name = await within(files).findByRole("textbox", {
    name: "Name of notes.md",
  });
  await user.clear(name);
  await user.type(name, "plan.md{Enter}");
  expect((await written("plan.md")).value).toBe("# Notes");
  await user.click(
    within(files).getByRole("button", { name: "More for plan.md" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Delete “plan.md”?" }),
    ).getByRole("button", { name: "Delete" }),
  );
  await waitFor(() =>
    expect(within(file()).queryByRole("tab", { name: "plan.md" })).toBeNull(),
  );
  expect(tab("Makefile").getAttribute("aria-selected")).toBe("true");

  // A file that is no text is not shown.
  await user.click(line("data"));
  await user.click(
    await within(files).findByRole("button", { name: "events.parquet" }),
  );
  expect(
    await within(file()).findByText("Not shown: the file is not text"),
  ).toBeTruthy();
  expect(within(file()).queryByRole("button", { name: "Save" })).toBeNull();

  // Open files of the same name are told apart by their directories.
  await user.click(line("README.md"));
  await user.click(line("docs"));
  await user.click(
    (await within(files).findAllByRole("button", { name: "README.md" }))[0]!,
  );
  expect(
    await within(file()).findByRole("heading", { name: "Documents" }),
  ).toBeTruthy();
  // The menu of a tab closes the other files, or all of them.
  expect(
    within(file())
      .getAllByRole("tab")
      .map((each) => each.textContent),
  ).toEqual(["Makefile", "events.parquet", "README.md", "docs/README.md"]);
  await user.pointer({ keys: "[MouseRight]", target: tab("Makefile") });
  await user.click(
    await screen.findByRole("menuitem", { name: "Close others" }),
  );
  await waitFor(() =>
    expect(within(file()).getAllByRole("tab")).toHaveLength(1),
  );
  expect((await written("Makefile")).value).toBe("test:\n\tgo test ./...\n");
  await user.pointer({ keys: "[MouseRight]", target: tab("Makefile") });
  await user.click(await screen.findByRole("menuitem", { name: "Close all" }));
  expect(await within(file()).findByText("No file is open")).toBeTruthy();
});

test("draws a Markdown file of a session's sandbox, with its pictures and its links, and shows its source to be written", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  const line = (name: string) => within(files).findByRole("button", { name });
  await user.click(await line("docs"));
  await user.click(await line("architecture.md"));
  await screen.findByRole("region", { name: "File" });
  const file = () => screen.getByRole("region", { name: "File" });

  // The file is drawn: its headings, its table, and no field to write in.
  expect(
    await within(file()).findByRole("heading", { name: "Architecture" }),
  ).toBeTruthy();
  expect(within(file()).getByRole("table")).toBeTruthy();
  expect(within(file()).queryByRole("textbox")).toBeNull();
  // A picture that it names in the workspace is read from there.
  const picture = await within(file()).findByRole<HTMLImageElement>("img", {
    name: "Latency before and after the cache",
  });
  expect(picture.src).toMatch(/^blob:/);
  // A link to elsewhere opens apart from the app.
  expect(
    within(file()).getByRole("link", { name: "Go" }).getAttribute("target"),
  ).toBe("_blank");

  // Its source is written in, and what was written is drawn before it is
  // saved.
  const source = () => within(file()).getByRole("button", { name: "Source" });
  expect(source().getAttribute("aria-pressed")).toBe("false");
  await user.click(source());
  const written = await within(file()).findByRole<HTMLTextAreaElement>(
    "textbox",
    { name: "architecture.md" },
  );
  expect(written.value).toMatch(/^# Architecture\n/);
  await user.type(written, "{Enter}Retries end after five.");
  expect(within(file()).getByRole("img", { name: "Edited" })).toBeTruthy();
  await user.click(source());
  expect(
    await within(file()).findByText("Retries end after five."),
  ).toBeTruthy();
  expect(within(file()).queryByRole("textbox")).toBeNull();
  await user.click(within(file()).getByRole("button", { name: "Save" }));
  await waitFor(() =>
    expect(within(file()).queryByRole("img", { name: "Edited" })).toBeNull(),
  );

  // A link to another file of the workspace opens that file.
  await user.click(within(file()).getByRole("link", { name: "the sender" }));
  expect(
    (
      await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
        name: "sender.go",
      })
    ).value,
  ).toMatch(/^package webhooks/);
});

test("finds the files of a session's sandbox by name, and goes to what was found", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /웹훅 발송/ }));
  const session = await screen.findByRole("region", {
    name: "웹훅 발송에 재시도와 백오프 넣기",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const find = within(files).getByRole<HTMLInputElement>("textbox", {
    name: "Find a file",
  });

  // What has the letters in its name, each with the directory that it is
  // in, in the place of the tree.
  await user.type(find, "SENDER");
  const found = await within(files).findByRole("button", {
    name: /^sender\.go/,
  });
  expect(found.textContent).toBe("sender.gowebhooks");
  expect(
    within(files).getByRole("button", { name: /^sender_test\.go/ }),
  ).toBeTruthy();
  expect(within(files).queryByRole("button", { name: "docs" })).toBeNull();

  // A file that was found opens, and the tree shows where it is once
  // nothing is looked for.
  await user.click(found);
  await within(await screen.findByRole("region", { name: "File" })).findByRole(
    "textbox",
    { name: "sender.go" },
  );
  await user.clear(find);
  expect(
    (
      await within(files).findByRole("button", { name: "sender.go" })
    ).getAttribute("aria-current"),
  ).toBe("true");
  expect(
    within(files)
      .getByRole("button", { name: "webhooks" })
      .getAttribute("aria-expanded"),
  ).toBe("true");

  // Enter goes to the first that was found. A directory shows in the
  // tree, open.
  await user.type(find, "cases");
  await within(files).findByRole("button", { name: /^cases/ });
  await user.keyboard("{Enter}");
  expect(find.value).toBe("");
  await within(files).findByRole("button", { name: "case-0001.json" });

  // Escape leaves what is looked for.
  await user.type(find, "no such thing");
  expect(await within(files).findByText("None found")).toBeTruthy();
  await user.keyboard("{Escape}");
  expect(find.value).toBe("");
  expect(within(files).getByRole("button", { name: "docs" })).toBeTruthy();
});

test("moves what a session's sandbox has to another directory, as its line is dragged there", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(
    await screen.findByRole("link", { name: /Rotate the staging DB/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Rotate the staging DB credentials",
  });
  const { id } = sessions.find(
    (other) => other.title === "Rotate the staging DB credentials",
  )!;
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  const line = (name: string) =>
    within(files).getAllByRole("button", { name }).at(-1)!;
  const held = async (path: string) =>
    (await there.entries(id, path)).entries.map((entry) => entry.name);
  // What is dragged tells that it is an entry of the tree, and not files
  // of the device.
  const carried = {
    types: ["application/x-aviary-entry"],
    setData: () => {},
  };
  const drag = (from: HTMLElement, to: HTMLElement) => {
    fireEvent.dragStart(from, { dataTransfer: carried });
    fireEvent.dragOver(to, { dataTransfer: carried });
    fireEvent.drop(to, { dataTransfer: carried });
    fireEvent.dragEnd(from, { dataTransfer: carried });
  };

  // A file goes to the directory that it is dropped on, which opens.
  drag(line("missed-events.txt"), line("docs"));
  await within(files).findByRole("button", { name: "architecture.md" });
  expect(await held("docs")).toContain("missed-events.txt");
  expect(await held("")).not.toContain("missed-events.txt");
  expect(line("missed-events.txt")).toBeTruthy();
  // Dropped on a file, it goes to the directory that the file is in.
  drag(line("go.mod"), line("architecture.md"));
  await waitFor(async () => expect(await held("docs")).toContain("go.mod"));

  // A directory goes with what it holds, as it showed, and a file of it
  // that is open is followed there.
  await user.click(line("webhooks"));
  await user.click(
    await within(files).findByRole("button", { name: "sender.go" }),
  );
  const file = await screen.findByRole("region", { name: "File" });
  await within(file).findByRole("textbox", { name: "sender.go" });
  drag(line("webhooks"), line("internal"));
  await waitFor(async () =>
    expect(await held("internal/webhooks")).toContain("sender.go"),
  );
  expect(await held("")).not.toContain("webhooks");
  await waitFor(() =>
    expect(
      within(file)
        .getByRole("tab", { name: "sender.go" })
        .getAttribute("title"),
    ).toBe("/home/workspace/internal/webhooks/sender.go"),
  );
  expect(
    (
      await within(files).findByRole("button", { name: "sender.go" })
    ).getAttribute("aria-current"),
  ).toBe("true");

  // Nothing goes to where it is, into itself, or under itself.
  drag(line("docs"), line("architecture.md"));
  drag(line("internal"), line("sender.go"));
  drag(line("Makefile"), line("README.md"));
  // What has the name of something that is there stays where it is.
  drag(line("README.md"), line("docs"));
  expect((await within(files).findByRole("alert")).textContent).toBe(
    "Not moved: something is at the path already",
  );
  expect(await held("")).toEqual(
    expect.arrayContaining(["docs", "internal", "Makefile", "README.md"]),
  );
});

test("shows the files of a session to those who may not act in it, without what changes them", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  await user.click(await screen.findByRole("radio", { name: "All" }));
  await user.click(
    await screen.findByRole("link", { name: /Review: rate limiter/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Review: rate limiter for the public API",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  await within(files).findByRole("button", { name: "docs" });
  expect(within(files).queryByRole("button", { name: "Add" })).toBeNull();
  await user.click(
    within(files).getByRole("button", { name: "More for docs" }),
  );
  await screen.findByRole("menuitem", { name: "Download as ZIP" });
  expect(
    screen.getAllByRole("menuitem").map((item) => item.textContent),
  ).toEqual(["Download as ZIP", "Copy path"]);
  await user.keyboard("{Escape}");
  // A file opens to be read.
  await user.click(within(files).getByRole("button", { name: "Makefile" }));
  const file = () => screen.getByRole("region", { name: "File" });
  await screen.findByRole("region", { name: "File" });
  const text = await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
    name: "Makefile",
  });
  expect(text.value).toContain("go test");
  expect(text.readOnly).toBe(true);
  expect(within(file()).queryByRole("button", { name: "Save" })).toBeNull();
  // A Markdown file is drawn, and its source is to read too.
  await user.click(within(files).getByRole("button", { name: "README.md" }));
  expect(
    await within(file()).findByRole("heading", { name: "payments" }),
  ).toBeTruthy();
  await user.click(within(file()).getByRole("button", { name: "Source" }));
  expect(
    (
      await within(file()).findByRole<HTMLTextAreaElement>("textbox", {
        name: "README.md",
      })
    ).readOnly,
  ).toBe(true);
});

test("says why a session has no files to show", async () => {
  const user = userEvent.setup();
  open("/s/platform/chat/new");
  // A session that has ended has no sandbox.
  await user.click(await screen.findByRole("button", { name: "Archived" }));
  await user.click(
    await screen.findByRole("link", { name: /Move the cron jobs/ }),
  );
  const session = await screen.findByRole("region", {
    name: "Move the cron jobs off the old host",
  });
  await user.click(within(session).getByRole("button", { name: "Files" }));
  const files = await screen.findByRole("region", { name: "Files" });
  expect(within(files).getByText("The session has ended")).toBeTruthy();
  expect(within(files).queryByRole("button", { name: "Refresh" })).toBeNull();
});

test("sends the message of the newest turn again, if the turn failed", async () => {
  const user = userEvent.setup();
  open("/s/platform/agents");
  await user.click(await screen.findByRole("link", { name: /payment SDK/ }));
  const session = await screen.findByRole("region", {
    name: "Bump the payment SDK to v4",
  });
  expect(within(session).getAllByRole("article")).toHaveLength(1);
  await user.click(within(session).getByRole("button", { name: "Send again" }));
  // The same message, as the session's next turn.
  await waitFor(() =>
    expect(within(session).getAllByRole("article")).toHaveLength(2),
  );
  expect(
    within(session).getAllByText("Bump the payment SDK to v4."),
  ).toHaveLength(2);
  expect(
    await within(session).findByText(
      /You said: “Bump the payment SDK to v4\.”/,
    ),
  ).toBeTruthy();
  // The turn that failed is the newest no longer.
  expect(
    within(session).queryByRole("button", { name: "Send again" }),
  ).toBeNull();
});

test("registers a model provider after a check, changes it unless someone else did first, and deletes it", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/payments/manage/providers");
  const list = await screen.findByRole("region", { name: "Model providers" });
  await user.click(within(list).getByRole("link", { name: "New" }));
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
  const row = await within(list).findByRole("link", { name: /staging/ });
  expect(row.textContent).toContain("Stored secret");
  expect(row.textContent).toContain("No agents");
  // Its secret is stored, and not shown again.
  expect(
    within(saved).getByRole("combobox", { name: "How the key is kept" })
      .textContent,
  ).toBe("The stored secret, as it is");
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
    expect(
      within(list).getByRole("link", { name: /staging-2b/ }).textContent,
    ).toContain("2 models"),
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
  await user.click(within(list).getByRole("link", { name: "New" }));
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
    await screen.findByRole("option", { name: "Token of each turn's sender" }),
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
    expect(within(list).getByRole("link", { name: /notes/ }).textContent).toBe(
      "noteshttps://mcp.example.com/notes · Sender's tokenNo agents5 tools",
    ),
  );
  await user.click(within(saved).getByRole("button", { name: "Delete" }));
  const sure = await screen.findByRole("alertdialog");
  expect(within(sure).getByText("Delete the MCP server “notes”?")).toBeTruthy();
  expect(within(sure).getByText("No agent uses it.")).toBeTruthy();
  await user.click(within(sure).getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(within(list).queryByText("notes")).toBeNull());

  // A command, which the harness runs in the sandbox, is not checked.
  await user.click(within(list).getByRole("link", { name: "New" }));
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
  expect(
    (await within(list).findByRole("link", { name: /shell-tools/ }))
      .textContent,
  ).toBe("shell-toolsuvx mcp-shell --safeNo agentsRuns in the sandbox");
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

test("keeps the sessions that have ended out of the list, and turns the list to them, where what is kept of each is deleted", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/platform/agents");
  await screen.findByText(/incident reports/);
  const cron = "Move the cron jobs off the old host";
  const review = "Review: retry budget for the mailer";
  expect(sidebar().queryByText(cron)).toBeNull();
  // The titles of the sessions that the list has.
  const titles = () =>
    sidebar()
      .queryAllByRole("link")
      .filter((row) => /\/chat\/[0-9a-f-]{36}$/.test(row.getAttribute("href")!))
      .map((row) => row.children[1]!.textContent);

  // The list turns to those that have ended, where the window stays: the
  // person's own, those that got a message last first.
  await user.click(sidebar().getByRole("button", { name: "Archived" }));
  await waitFor(() =>
    expect(titles()).toEqual([cron, review, "10월 릴리스 노트 초안"]),
  );
  expect(history.location.pathname).toBe("/s/platform/agents");
  expect(sidebar().getByText("Archived")).toBeTruthy();
  // Everyone's: only the person's own are theirs to delete.
  await user.click(sidebar().getByRole("radio", { name: "All" }));
  await waitFor(() => expect(titles()).toHaveLength(5));
  expect(titles().slice(3)).toEqual([
    "Nightly regression, Nov 12",
    "Postmortem: checkout outage",
  ]);
  expect(sidebar().getAllByRole("button", { name: "Delete" })).toHaveLength(3);

  // What is kept of one is deleted once the person has said that they mean
  // it.
  const line = within(sidebar().getByText(cron).closest("div")!);
  await user.click(line.getByRole("button", { name: "Delete" }));
  const asked = await screen.findByRole("alertdialog", {
    name: `Delete “${cron}”?`,
  });
  await user.click(within(asked).getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(titles()).toContain(cron);
  await user.click(line.getByRole("button", { name: "Delete" }));
  await user.click(
    within(await screen.findByRole("alertdialog")).getByRole("button", {
      name: "Delete",
    }),
  );
  await waitFor(() => expect(titles()).not.toContain(cron));
  expect(sessions.some((session) => session.title === cron)).toBe(false);

  // One that ended opens to be read, and is deleted at its head too: the
  // window goes to a new chat.
  await user.click(sidebar().getByText(review));
  const session = await screen.findByRole("region", { name: review });
  expect(await within(session).findByText("Ended")).toBeTruthy();
  expect(within(session).queryByRole("textbox")).toBeNull();
  await user.click(within(session).getByRole("button", { name: review }));
  await user.click(await screen.findByRole("menuitem", { name: "Delete" }));
  await user.click(
    within(
      await screen.findByRole("alertdialog", { name: "Delete this session?" }),
    ).getByRole("button", { name: "Delete" }),
  );
  await waitFor(() =>
    expect(history.location.pathname).toBe("/s/platform/chat/new"),
  );
  await waitFor(() =>
    expect(titles()).toEqual([
      "10월 릴리스 노트 초안",
      "Nightly regression, Nov 12",
      "Postmortem: checkout outage",
    ]),
  );

  // What another client deletes goes from the list as the server tells.
  const notes = sessions.find(
    (other) => other.title === "10월 릴리스 노트 초안",
  )!;
  await exampleFetch(`http://example.invalid/v1/sessions/${notes.id}/record`, {
    method: "DELETE",
    headers: { authorization: `Bearer ${accessToken}` },
  });
  await waitFor(() => expect(titles()).toHaveLength(2));

  // The list turns back to those that have not ended.
  await user.click(sidebar().getByRole("button", { name: "Archived" }));
  await waitFor(() =>
    expect(titles()).not.toContain("Postmortem: checkout outage"),
  );
  expect(sidebar().getByText("Sessions")).toBeTruthy();
});

test("ends a session from its line in the list, unless a turn of it goes on", async () => {
  const user = userEvent.setup();
  open("/s/support/agents");
  const title = "Sort this morning's tickets";
  const line = within((await screen.findByText(title)).closest("div")!);
  await user.click(line.getByRole("button", { name: "End session" }));
  const asked = await screen.findByRole("alertdialog", {
    name: `End “${title}”?`,
  });
  expect(within(asked).getByText(/Its sandbox is deleted/)).toBeTruthy();
  await user.click(within(asked).getByRole("button", { name: "End session" }));
  // It leaves the list for the sessions that have ended.
  await waitFor(() => expect(sidebar().queryByText(title)).toBeNull());
  expect(
    sessions.find((session) => session.title === title)!.ended_at,
  ).toBeTruthy();
  await user.click(sidebar().getByRole("button", { name: "Archived" }));
  expect(await sidebar().findByText(title)).toBeTruthy();
  cleanup();

  // A session whose turn goes on has nothing that ends it there.
  const busy = sessions.find(
    (session) =>
      session.owner?.subject === me.subject &&
      !session.ended_at &&
      session.last_turn !== undefined &&
      !session.last_turn.ended_at &&
      agents.some(
        (agent) => agent.id === session.agent_id && agent.space === "platform",
      ),
  )!;
  open("/s/platform/agents");
  const going = (await screen.findByText(busy.title!)).closest("div")!;
  expect(within(going).queryByRole("button")).toBeNull();
});
