// @vitest-environment node
import { expect, test } from "vitest";
import { Api, ApiError } from "./api.ts";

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
