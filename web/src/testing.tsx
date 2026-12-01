import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { expect } from "vitest";
import { ACTIVITY } from "./api/a2a.ts";
import { backend } from "./api/fake.ts";
import type { Turn } from "./api/types.ts";
import { App } from "./App.tsx";
import { prefs } from "./lib/prefs.ts";
import { queryClient } from "./query.ts";
import { forget } from "./screens/workspace/files/state.ts";
import { signIn, signInWith, signOut } from "./session/auth.ts";
import { setTheme } from "./theme.ts";

// Helpers for the screen tests. The tests run the web UI against the mock
// backend and sign in with its accounts. Alice is an administrator. Carol
// owns the Storefront project, where Bob is a user; Bob is also an editor of
// internal-tools. Dave is in no group that may use the installation.

// fast makes the mock backend respond without delay. Call it before a
// file's tests.
export function fast() {
  prefs.set("mock.speed", "0");
}

// sized sets the window width in pixels. The default is a desktop width.
export function sized(width = 1440) {
  const page = window as unknown as {
    happyDOM: { setViewport(to: { width: number; height: number }): void };
  };
  page.happyDOM.setViewport({ width, height: 900 });
}
sized();

// open renders the web UI at path, signed in as account, and returns the
// user-event instance that drives it.
export function open(path: string, account = "") {
  signIn(account);
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <App />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return userEvent.setup();
}

// elsewhere returns what a client other than the web UI does with the mock's
// agents over A2A, as the account with the token. Each of its functions
// takes the ID of the agent first.
export async function elsewhere(token: string) {
  const mock = await backend();
  const request = (method: string, path: string, body: unknown = null) =>
    mock.request(method, path, { token, body }).body;
  const turnOf = (task: unknown) =>
    (task as { metadata: Record<string, Turn> }).metadata[ACTIVITY];
  const tell = (agent: string, message: object) => {
    const sent = { messageId: crypto.randomUUID(), role: "ROLE_USER" };
    const reply = request("POST", `/a2a/agents/${agent}/message:send`, {
      message: { ...sent, ...message },
    });
    return turnOf((reply as { task: unknown }).task);
  };
  return {
    // send sends a session a message, and returns its turn.
    send: (agent: string, session: string, text: string) =>
      tell(agent, { contextId: session, parts: [{ text }] }),
    turn: (agent: string, id: string) =>
      turnOf(request("GET", `/a2a/agents/${agent}/tasks/${id}`)),
    // turns reads up to size of a session's turns, newest first.
    turns(agent: string, session: string, size = 100) {
      const listed = request(
        "GET",
        `/a2a/agents/${agent}/tasks?contextId=${session}&pageSize=${size}&includeArtifacts=true`,
      );
      return (listed as { tasks: unknown[] }).tasks.map(turnOf);
    },
    // choose answers the oldest approval request for which the turn waits,
    // with one of its options.
    choose: (agent: string, turn: string, option: string) =>
      tell(agent, { taskId: turn, parts: [{ text: option }] }),
  };
}

// titled waits for the document title, which is set shortly after the
// screen renders.
export function titled(title: string) {
  return waitFor(() => expect(document.title).toBe(title));
}

// leave ends a test: it unmounts the web UI and resets the browser state
// and the mock data.
export async function leave() {
  cleanup();
  signOut();
  await signInWith(undefined);
  setTheme("system");
  sized();
  for (const kept of [
    "project",
    "list",
    "pane",
    "pane.details",
    "pane.tree",
    "pane.files",
    "files.tree",
    "files.width",
  ]) {
    prefs.set(kept, null);
  }
  forget();
  (await backend()).reset();
}
