import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { App } from "./App.tsx";
import { Api } from "./client/api.ts";
import { exampleFetch } from "./example/fetch.ts";
import type { Platform } from "./platform/platform.ts";

// A device that keeps what the app writes for as long as the test runs.
function device(): Platform {
  const kept = new Map<string, string>();
  return {
    read: (name) => kept.get(name) ?? null,
    write: (name, text) => void kept.set(name, text),
  };
}

// open renders the app at the path, on the example installation unless send
// is another, and on a device of its own unless platform is one.
function open(
  path: string,
  send: typeof fetch = exampleFetch,
  platform: Platform = device(),
) {
  const history = createMemoryHistory({ initialEntries: [path] });
  const app = render(
    <App
      api={new Api("http://example.invalid", send)}
      platform={platform}
      history={history}
    />,
  );
  return { history, close: app.unmount };
}

test("opens the first space, and names who is signed in", async () => {
  const { history } = open("/");
  await screen.findByRole("button", { name: /default/ });
  expect(history.location.pathname).toBe("/s/default/agents");
  expect(screen.getByText("Ada Kim")).toBeTruthy();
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
  expect(history.location.pathname).toBe("/s/platform/agents");
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  expect(screen.getByText("Editor")).toBeTruthy();
});

test("collapses the sidebar into a rail, which the device keeps", async () => {
  const user = userEvent.setup();
  const platform = device();
  const { close } = open("/s/platform/agents", undefined, platform);
  await user.click(
    await screen.findByRole("button", { name: "Collapse sidebar" }),
  );
  expect(document.activeElement).toBe(
    screen.getByRole("button", { name: "Expand sidebar" }),
  );
  expect(screen.queryByText("Ada Kim")).toBeNull();
  expect(screen.getByRole("img", { name: "Ada Kim" })).toBeTruthy();
  const link = screen.getByRole("link", { name: "Agents" });
  expect(link.textContent).toBe("");
  expect(link.getAttribute("aria-current")).toBe("page");

  // The rail still goes to another space.
  await user.click(screen.getByRole("button", { name: "platform" }));
  await user.click(
    await screen.findByRole("menuitemradio", { name: /support/ }),
  );
  await screen.findByRole("button", { name: "support" });
  expect(await screen.findByText("ticket-triager")).toBeTruthy();

  close();
  open("/s/platform/agents", undefined, platform);
  await user.click(
    await screen.findByRole("button", { name: "Expand sidebar" }),
  );
  expect(screen.getByText("Ada Kim")).toBeTruthy();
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
  open("/s/default/agents", send);
  expect(await screen.findByText("Could not load the agents")).toBeTruthy();
  expect(screen.getByText("the store is not reached")).toBeTruthy();
  expect(screen.getByText("Ada Kim")).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("researcher")).toBeTruthy();
});

test("says that the address names no space of the caller's", async () => {
  open("/s/nowhere");
  expect(await screen.findByText("No such space")).toBeTruthy();
  expect(screen.getByText("Ada Kim")).toBeTruthy();
});

test("says that the address leads nowhere", async () => {
  open("/elsewhere");
  expect(await screen.findByText("Page not found")).toBeTruthy();
  expect(screen.getByText("Ada Kim")).toBeTruthy();
});

test("says that the caller has no space", async () => {
  const send: typeof fetch = async (input, init) =>
    String(input).endsWith("/v1/spaces")
      ? Response.json({ spaces: [] })
      : exampleFetch(input, init);
  open("/", send);
  expect(await screen.findByText("No spaces")).toBeTruthy();
  expect(screen.queryByRole("button", { name: /Aviary/ })).toBeNull();
});

test("names no one where callers do not sign in", async () => {
  const send: typeof fetch = async (input, init) =>
    String(input).endsWith("/v1/me")
      ? Response.json({ kind: "anyone", admin: true })
      : exampleFetch(input, init);
  open("/s/default/agents", send);
  await screen.findByRole("button", { name: /default/ });
  expect(screen.queryByText("Administrator")).toBeNull();
});

test("says that the installation is not reached, and tries again", async () => {
  const user = userEvent.setup();
  let down = true;
  const send: typeof fetch = async (input, init) => {
    if (down) throw new TypeError("Failed to fetch");
    return exampleFetch(input, init);
  };
  open("/", send);
  expect(await screen.findByText("Could not reach the server")).toBeTruthy();
  expect(screen.getByText("Failed to fetch")).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("Ada Kim")).toBeTruthy();
});
