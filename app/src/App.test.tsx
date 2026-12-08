import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, test } from "vitest";
import { App } from "./App.tsx";
import { Api } from "./client/api.ts";
import { exampleFetch } from "./example/fetch.ts";

// open renders the app at the path, on the example installation unless send
// is another.
function open(path: string, send: typeof fetch = exampleFetch) {
  const history = createMemoryHistory({ initialEntries: [path] });
  render(
    <App api={new Api("http://example.invalid", send)} history={history} />,
  );
  return history;
}

test("opens the first space, and names who is signed in", async () => {
  const history = open("/");
  await screen.findByRole("button", { name: /default/ });
  expect(history.location.pathname).toBe("/s/default");
  expect(screen.getByText("Ada Kim")).toBeTruthy();
  expect(screen.getByText("Member")).toBeTruthy();
});

test("goes to another space", async () => {
  const user = userEvent.setup();
  const history = open("/s/default");
  await user.click(await screen.findByRole("button", { name: /default/ }));
  await user.click(
    await screen.findByRole("menuitemradio", { name: /platform/ }),
  );
  await screen.findByRole("button", { name: /platform/ });
  expect(history.location.pathname).toBe("/s/platform");
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  expect(screen.getByText("Editor")).toBeTruthy();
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
  expect(screen.queryByRole("button")).toBeNull();
});

test("names no one where callers do not sign in", async () => {
  const send: typeof fetch = async (input, init) =>
    String(input).endsWith("/v1/me")
      ? Response.json({ kind: "anyone", admin: true })
      : exampleFetch(input, init);
  open("/s/default", send);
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
  expect(
    await screen.findByText("Could not reach the installation"),
  ).toBeTruthy();
  expect(screen.getByText("Failed to fetch")).toBeTruthy();
  down = false;
  await user.click(screen.getByRole("button", { name: "Try again" }));
  expect(await screen.findByText("Ada Kim")).toBeTruthy();
});
