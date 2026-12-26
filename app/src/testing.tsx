import { createMemoryHistory } from "@tanstack/react-router";
import { render, screen, within } from "@testing-library/react";
import type { UserEvent } from "@testing-library/user-event";
import { vi } from "vitest";
import { App } from "./App.tsx";
import { exampleFetch } from "./example/fetch.ts";
import { accessToken, approve } from "./example/provider.ts";
import { exampleShell } from "./example/shell.ts";
import type { Fetch, Platform, Socket, Store } from "./platform/platform.ts";

// What the tests of the app share.

export function hold() {
  let release!: () => void;
  const pending = new Promise<void>((resolve) => {
    release = resolve;
  });
  return { pending, release };
}

export function store(): Store {
  const kept = new Map<string, string>();
  return {
    read: (name) => kept.get(name) ?? null,
    write: (name, text) =>
      void (text === null ? kept.delete(name) : kept.set(name, text)),
  };
}

// A device that keeps the app's settings, a sign-in, and what was written
// and not sent, for as long as the test runs.
export function device() {
  return { settings: store(), secrets: store(), drafts: store() };
}

// Nothing is laid out in a test, so nothing comes near of itself. This has the
// places of pictures come near, and nothing else.
export function nearPictures() {
  vi.stubGlobal(
    "IntersectionObserver",
    class {
      readonly #seen: IntersectionObserverCallback;
      constructor(seen: IntersectionObserverCallback) {
        this.#seen = seen;
      }
      observe(element: Element) {
        const isIntersecting = element.matches("[aria-label=Pictures] span");
        const entry = { isIntersecting } as IntersectionObserverEntry;
        this.#seen([entry], this as unknown as IntersectionObserver);
      }
      disconnect() {}
    },
  );
}

// open renders the app at the path, on the example installation unless send
// is another, and on a device of its own unless on is one. A person who
// leaves to sign in comes back at once, signed in, unless sent tells where
// the provider sends them back to instead: left has the pages that they
// left for, and sockets the sockets that were opened, each with the
// protocols that it offered.
export function open(
  path: string,
  {
    send = exampleFetch,
    on = device(),
    sent = approve,
  }: {
    send?: Fetch;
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
export const sidebar = () => within(screen.getByRole("complementary"));

// What narrows the list of the sessions, once it is open.
export async function filters(user: UserEvent) {
  await user.click(sidebar().getByRole("button", { name: "Filter sessions" }));
  return within(await screen.findByRole("dialog", { name: "Filter sessions" }));
}

// Lists everyone's sessions, or the person's own again.
export async function listWhose(user: UserEvent, whose: "All" | "Mine") {
  const open = await filters(user);
  await user.click(open.getByRole("radio", { name: whose }));
  await user.keyboard("{Escape}");
}

// Lists the sessions that have ended, or those that are open again.
export async function listWhich(user: UserEvent, which: "Open" | "Ended") {
  const open = await filters(user);
  await user.click(open.getByRole("radio", { name: which }));
  await user.keyboard("{Escape}");
}

// The rows of the table of a page, without the names of its columns.
export const rows = (page: HTMLElement) =>
  within(within(page).getByRole("table")).getAllByRole("row").slice(1);

// What the cells of a row have, one after another.
export const cells = (row: HTMLElement) =>
  within(row)
    .getAllByRole("cell")
    .map((cell) => cell.textContent);

// The example installation, as one whose callers do not sign in.
export const openToAnyone: Fetch = async (input, init) => {
  const { pathname } = new URL(String(input));
  if (pathname === "/v1/auth") return Response.json({ issuers: [] });
  if (pathname === "/v1/me") {
    return Response.json({ kind: "anyone", admin: true });
  }
  const headers = new Headers(init?.headers);
  headers.set("authorization", `Bearer ${accessToken}`);
  return exampleFetch(input, { ...init, headers });
};
