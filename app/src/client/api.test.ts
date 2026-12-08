// @vitest-environment node
import { expect, test } from "vitest";
import { Api, ApiError, titleOf } from "./api.ts";

// answering is a fetch that answers every request with the response, and
// keeps the requests that it got.
function answering(respond: () => Response) {
  const requests: Request[] = [];
  const send: typeof fetch = async (input, init) => {
    requests.push(new Request(input, init));
    return respond();
  };
  return { send, requests };
}

test("asks the API at its address", async () => {
  const { send, requests } = answering(() =>
    Response.json({ kind: "anyone", admin: true }),
  );
  const me = await new Api("https://aviary.example.com", send).me();
  expect(me).toEqual({ kind: "anyone", admin: true });
  expect(requests.map((request) => request.url)).toEqual([
    "https://aviary.example.com/v1/me",
  ]);
});

test("lists the spaces", async () => {
  const spaces = [
    { name: "default", created_at: "2026-12-01T09:00:00Z", role: "member" },
    { name: "team-a", created_at: "2026-12-01T09:00:00Z", role: "editor" },
  ];
  const { send } = answering(() => Response.json({ spaces }));
  expect(await new Api("http://api.test", send).spaces()).toEqual(spaces);
});

test("lists the agents of a space", async () => {
  const agents = [
    {
      id: "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
      space: "team a",
      name: "reviewer",
      harness: "codex",
      provider: "0193a8b0-1c2d-7e3f-8a4b-5c6d7e8f9a0b",
      model: "gpt-5.2",
      created_at: "2026-12-01T09:00:00Z",
      updated_at: "2026-12-01T09:00:00Z",
    },
  ];
  const { send, requests } = answering(() => Response.json({ agents }));
  expect(await new Api("http://api.test", send).agents("team a")).toEqual(
    agents,
  );
  expect(requests.map((request) => request.url)).toEqual([
    "http://api.test/v1/agents?space=team+a",
  ]);
});

test("lists the sessions of a space a page at a time", async () => {
  const sessions = [
    {
      id: "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
      agent_id: "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
      created_at: "2026-12-01T09:00:01Z",
      active_at: "2026-12-01T09:00:12.48Z",
    },
  ];
  const { send, requests } = answering(() => Response.json({ sessions }));
  const api = new Api("http://api.test", send);
  expect(await api.sessions("default")).toEqual(sessions);
  await api.sessions("default", { before: sessions[0], mine: true });
  expect(requests.map((request) => new URL(request.url).search)).toEqual([
    "?order=active&limit=50",
    "?order=active&limit=50&mine=true&before=2026-12-01T09%3A00%3A12.48Z%2C0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
  ]);
  expect(new URL(requests[0]!.url).pathname).toBe(
    "/v1/spaces/default/sessions",
  );
});

test("lists the turns of a session a page at a time", async () => {
  const turns = [
    {
      id: "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
      seq: 21,
      state: "completed",
      created_at: "2026-12-01T09:00:01Z",
      message: {
        messageId: "0193a8b0-5c11-7a20-b4d3-6e2f8a9c0d15",
        role: "ROLE_USER",
        parts: [{ text: "Clean the build." }],
      },
      items: [{ type: "message", text: "Done." }],
    },
  ];
  const { send, requests } = answering(() => Response.json({ turns }));
  const api = new Api("http://api.test", send);
  expect(await api.turns("a-session")).toEqual(turns);
  await api.turns("a-session", 21);
  expect(requests.map((request) => new URL(request.url).search)).toEqual([
    "?limit=20",
    "?limit=20&before=21",
  ]);
  expect(new URL(requests[0]!.url).pathname).toBe(
    "/v1/sessions/a-session/turns",
  );
});

test("gives a session the title of its first message", async () => {
  expect(titleOf("\n  \n  Clean the build.  \nAnd test it.")).toBe(
    "Clean the build.",
  );
  expect(titleOf("  ")).toBe("");
  expect([...titleOf("가".repeat(300))]).toHaveLength(200);

  const session = { id: "a-session", title: "Clean the build." };
  const { send, requests } = answering(() => Response.json(session));
  const api = new Api("http://api.test", send);
  expect(await api.retitle("a-session", "Clean the build.")).toEqual(session);
  const [request] = requests;
  expect(request!.method).toBe("PUT");
  expect(new URL(request!.url).pathname).toBe("/v1/sessions/a-session");
  expect(await request!.json()).toEqual({ title: "Clean the build." });
});

test("ends a session, or says why the API did not", async () => {
  const session = { id: "a-session", ended_at: "2026-12-01T09:10:00Z" };
  const { send, requests } = answering(() => Response.json(session));
  expect(await new Api("http://api.test", send).end("a-session")).toEqual(
    session,
  );
  expect(requests[0]!.method).toBe("DELETE");
  expect(new URL(requests[0]!.url).pathname).toBe("/v1/sessions/a-session");

  const busy = answering(() =>
    Response.json(
      { code: "session_busy", message: "a turn of the session runs" },
      { status: 409 },
    ),
  );
  await expect(
    new Api("http://api.test", busy.send).end("a-session"),
  ).rejects.toMatchObject({ status: 409, code: "session_busy" });
});

test("lists the sessions of an agent that were active last", async () => {
  const { send, requests } = answering(() => Response.json({ sessions: [] }));
  const api = new Api("http://api.test", send);
  expect(await api.recent("an-agent", true)).toEqual([]);
  const url = new URL(requests[0]!.url);
  expect(url.pathname + url.search).toBe(
    "/v1/agents/an-agent/sessions?order=active&limit=5&mine=true",
  );
});

test("throws the refusal of the API", async () => {
  const { send } = answering(() =>
    Response.json(
      { code: "unauthenticated", message: "the request needs a bearer token" },
      { status: 401 },
    ),
  );
  const refused = await new Api("http://api.test", send).me().catch((e) => e);
  expect(refused).toBeInstanceOf(ApiError);
  expect(refused).toMatchObject({
    status: 401,
    code: "unauthenticated",
    message: "the request needs a bearer token",
  });
});

test("throws the refusal of what is in front of the API", async () => {
  const { send } = answering(
    () => new Response("upstream connect error\nreset", { status: 503 }),
  );
  const refused = await new Api("http://api.test", send).me().catch((e) => e);
  expect(refused).toMatchObject({
    status: 503,
    code: "",
    message: "upstream connect error",
  });
});

test("stops a request that is no longer wanted", async () => {
  const send: typeof fetch = (_input, init) =>
    new Promise((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () =>
        reject(init.signal?.reason),
      );
    });
  const stopped = new AbortController();
  const asked = new Api("http://api.test", send).me(stopped.signal);
  stopped.abort(new Error("stopped"));
  await expect(asked).rejects.toThrow("stopped");
});
