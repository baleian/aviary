import { screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { afterEach, expect, test } from "vitest";
import { exampleFetch } from "./example/fetch.ts";
import { approve } from "./example/provider.ts";
import type { Fetch } from "./platform/platform.ts";
import { device, open, openToAnyone, sidebar } from "./testing.tsx";

// The settings are set on the document, which the tests share.
afterEach(() => {
  delete document.documentElement.dataset.theme;
  delete document.documentElement.dataset.font;
});

// Who the menu of the person says that they are.
async function said(user: UserEvent) {
  await user.click(sidebar().getByRole("button", { name: "Ada Kim" }));
  const who = (await screen.findByRole("menu")).querySelector("p")!.textContent;
  await user.keyboard("{Escape}");
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  return who;
}

test("opens the first space, and names who is signed in", async () => {
  const user = userEvent.setup();
  const { history } = open("/");
  await screen.findByRole("combobox", { name: /default/ });
  // The newest of the person's sessions in it.
  expect(
    await screen.findByRole("region", { name: "점심 메뉴 추천" }),
  ).toBeTruthy();
  expect(history.location.pathname).toMatch(/^\/s\/default\/chat\/[0-9a-f-]+$/);
  expect(await said(user)).toBe("Ada KimMember of default");
});

test("goes to another space: to its chats from a chat, and to the same page from another page", async () => {
  const user = userEvent.setup();
  const { history } = open("/s/default/chat");
  await user.click(await screen.findByRole("combobox", { name: /default/ }));
  await user.click(await screen.findByRole("option", { name: /platform/ }));
  await screen.findByRole("combobox", { name: /platform/ });
  expect(history.location.pathname).toMatch(/^\/s\/platform\/chat\//);
  await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
  expect(await said(user)).toBe("Ada KimEditor of platform");

  await user.click(sidebar().getByRole("link", { name: "Agents" }));
  await screen.findByRole("region", { name: "Agents" });
  await user.click(screen.getByRole("combobox", { name: /platform/ }));
  await user.click(await screen.findByRole("option", { name: /payments/ }));
  expect(await screen.findByText("ledger-auditor")).toBeTruthy();
  expect(history.location.pathname).toBe("/s/payments/agents");
});

test("puts the sessions away beside a chat, which the device keeps, and leaves the way to every page", async () => {
  const user = userEvent.setup();
  const on = device();
  const { close, history } = open("/s/platform/chat/new", { on });
  const listed = () =>
    sidebar().queryByRole("region", { name: "Your sessions" });
  await user.click(
    await screen.findByRole("button", { name: "Collapse sidebar" }),
  );
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Expand sidebar" }),
  );
  expect(listed()).toBeNull();
  expect(sidebar().getByRole("button", { name: "Ada Kim" })).toBeTruthy();
  expect(
    sidebar().getByRole("button", { name: "Find a session" }),
  ).toBeTruthy();

  // The other pages have no sessions beside them to put away.
  await user.click(sidebar().getByRole("link", { name: "Agents" }));
  await screen.findByRole("region", { name: "Agents" });
  expect(history.location.pathname).toBe("/s/platform/agents");
  expect(
    sidebar()
      .getByRole("link", { name: "Agents" })
      .getAttribute("aria-current"),
  ).toBe("page");
  expect(screen.queryByRole("button", { name: "Expand sidebar" })).toBeNull();

  close();
  open("/s/platform/chat/new", { on });
  await user.click(
    await screen.findByRole("button", { name: "Expand sidebar" }),
  );
  expect(listed()).toBeTruthy();
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Collapse sidebar" }),
  );
});

test("shows one thing at a time in a narrow window: the sessions, and in their place the one that is opened", async () => {
  const user = userEvent.setup();
  const { happyDOM } = window as unknown as {
    happyDOM: { setViewport: (size: { width: number }) => void };
  };
  const width = window.innerWidth;
  happyDOM.setViewport({ width: 390 });
  try {
    const { history } = open("/s/platform/overview");
    await screen.findByRole("region", { name: "Overview" });
    // The places of the space are along the foot. The chat leads to the
    // sessions, which have the window to themselves.
    const places = () => screen.getByRole("navigation", { name: "Main" });
    await user.click(within(places()).getByRole("link", { name: /^Chat/ }));
    const list = await screen.findByRole("region", { name: "Your sessions" });
    expect(
      within(places())
        .getByRole("link", { name: "Chat" })
        .getAttribute("aria-current"),
    ).toBe("page");
    await user.click(
      await within(list).findByRole("link", { name: /incident reports/ }),
    );
    const name = "Summarize last week's incident reports";
    const session = await screen.findByRole("region", { name });
    expect(screen.queryByRole("region", { name: "Your sessions" })).toBeNull();
    expect(screen.queryByRole("navigation", { name: "Main" })).toBeNull();
    // And back, with what goes back in the session or in the browser.
    await user.click(within(session).getByRole("button", { name: "Sessions" }));
    await screen.findByRole("region", { name: "Your sessions" });
    history.back();
    expect(await screen.findByRole("region", { name })).toBeTruthy();
  } finally {
    happyDOM.setViewport({ width });
  }
});

test("says that the address names no space of the caller's", async () => {
  open("/s/nowhere");
  expect(await screen.findByText("No such space")).toBeTruthy();
  expect(sidebar().getByRole("button", { name: "Ada Kim" })).toBeTruthy();
});

test("says that the address leads nowhere", async () => {
  open("/elsewhere");
  expect(await screen.findByText("Page not found")).toBeTruthy();
  expect(sidebar().getByRole("button", { name: "Ada Kim" })).toBeTruthy();
});

test("says that the caller has no space", async () => {
  const send: Fetch = async (input, init) =>
    String(input).endsWith("/v1/spaces")
      ? Response.json({ spaces: [] })
      : exampleFetch(input, init);
  open("/", { send });
  expect(await screen.findByText("No spaces")).toBeTruthy();
  expect(screen.queryByRole("button", { name: /Aviary/ })).toBeNull();
});

test("opens to anyone where callers do not sign in, and names no one", async () => {
  const { left } = open("/s/default/agents", { send: openToAnyone });
  await screen.findByRole("combobox", { name: /default/ });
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
  expect(sidebar().getByRole("button", { name: "Ada Kim" })).toBeTruthy();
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
  const send: Fetch = async (input, init) => {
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
  await user.click(screen.getByRole("combobox", { name: /default/ }));
  await user.click(await screen.findByRole("option", { name: /support/ }));
  expect(await screen.findByText("bug-reproducer")).toBeTruthy();
  expect(left).toHaveLength(2);
  expect(history.location.pathname).toBe("/s/support/agents");
});

test("says that the installation is not reached, and tries again", async () => {
  const user = userEvent.setup();
  let down = true;
  const send: Fetch = async (input, init) => {
    if (down) throw new TypeError("Failed to fetch");
    return exampleFetch(input, init);
  };
  open("/", { send });
  expect(await screen.findByText("Could not reach the server")).toBeTruthy();
  // Not in the words of the browser.
  expect(
    screen.getByText(/did not answer. Check your connection/),
  ).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByRole("button", { name: "Ada Kim" })).toBeTruthy();
});

test("reads again what the server had no room for, and shows any other failure at once", async () => {
  const asked: string[] = [];
  const send: Fetch = async (input, init) => {
    const { pathname } = new URL(String(input));
    const failure = { "/v1/spaces": 429, "/v1/agents": 503 }[pathname];
    if (!failure || asked.includes(pathname)) return exampleFetch(input, init);
    asked.push(pathname);
    return Response.json(
      { code: "request_busy", message: "retry later" },
      { status: failure },
    );
  };
  open("/s/default/agents", { send });
  // The page needs the spaces, which come a second later by themselves.
  expect(
    await screen.findByText("Could not load the agents", {}, { timeout: 3000 }),
  ).toBeTruthy();
  expect(asked).toEqual(["/v1/spaces", "/v1/agents"]);
});

test("sets how the app looks, which the device keeps", async () => {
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
  await user.click(screen.getByRole("radio", { name: "Night" }));
  await user.click(screen.getByRole("radio", { name: "Large" }));

  close();
  open("/settings", { on });
  const kept = await screen.findByRole("radiogroup", { name: "Theme" });
  expect(document.documentElement.dataset.theme).toBe("dark");
  const dark = within(kept).getByRole("radio", { name: "Dark" });
  expect(dark.getAttribute("aria-checked")).toBe("true");
  expect(document.documentElement.dataset).toMatchObject({
    font: "system",
    air: "night",
    size: "large",
  });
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
