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

test("lists the MCP servers of a space", async () => {
  const servers = [{ id: "a-server", space: "team a", name: "search" }];
  const { send, requests } = answering(() =>
    Response.json({ mcp_servers: servers }),
  );
  expect(await new Api("http://api.test", send).mcpServers("team a")).toEqual(
    servers,
  );
  expect(requests[0]!.url).toBe("http://api.test/v1/mcp-servers?space=team+a");
});

test("lists the model providers of a space, and checks its secret store", async () => {
  const providers = [
    {
      id: "0193a8b0-1c2d-7e3f-8a4b-5c6d7e8f9a0b",
      space: "team a",
      name: "models",
      url: "https://api.openai.com/v1",
      headers: [{ name: "x-team", value: "a" }],
      api_key: { secret: { key: "openai" } },
      created_at: "2026-12-01T09:00:00Z",
      updated_at: "2026-12-01T09:00:00Z",
    },
  ];
  const listing = answering(() => Response.json({ providers }));
  expect(
    await new Api("http://api.test", listing.send).providers("team a"),
  ).toEqual(providers);
  expect(listing.requests[0]!.url).toBe(
    "http://api.test/v1/providers?space=team+a",
  );

  const check = { reached: true, keys: [{ key: "openai", present: false }] };
  const checking = answering(() => Response.json(check));
  expect(
    await new Api("http://api.test", checking.send).checkStore("team a"),
  ).toEqual(check);
  const [request] = checking.requests;
  expect(request!.method).toBe("POST");
  expect(request!.url).toBe(
    "http://api.test/v1/spaces/team%20a/secret-store/check",
  );
});

test("reads a provider with its version, and replaces it only if no one has since", async () => {
  const provider = {
    id: "0193a8b0-1c2d-7e3f-8a4b-5c6d7e8f9a0b",
    space: "default",
    name: "models",
    url: "https://api.openai.com/v1",
    created_at: "2026-12-01T09:00:00Z",
    updated_at: "2026-12-01T09:00:00Z",
  };
  const reading = answering(() =>
    Response.json(provider, { headers: { etag: '"1796115600000000"' } }),
  );
  const read = await new Api("http://api.test", reading.send).provider(
    provider.id,
  );
  expect(read).toEqual({ value: provider, version: '"1796115600000000"' });

  const draft = { name: "models", url: "https://api.openai.com/v1" };
  const replacing = answering(() => Response.json(provider));
  await new Api("http://api.test", replacing.send).replaceProvider(
    provider.id,
    draft,
    read.version,
  );
  const [replaced] = replacing.requests;
  expect(replaced!.method).toBe("PUT");
  expect(replaced!.url).toBe(`http://api.test/v1/providers/${provider.id}`);
  expect(replaced!.headers.get("if-match")).toBe('"1796115600000000"');
  expect(await replaced!.json()).toEqual(draft);

  const refusing = answering(() =>
    Response.json(
      { code: "changed", message: "the provider was changed" },
      { status: 412 },
    ),
  );
  await expect(
    new Api("http://api.test", refusing.send).replaceProvider(
      provider.id,
      draft,
      '"1"',
    ),
  ).rejects.toMatchObject({ status: 412, code: "changed" });
});

test("registers, checks and deletes a provider", async () => {
  const draft = {
    space: "team-a",
    name: "models",
    url: "https://api.openai.com/v1",
    api_key: { secret: { value: "sk-1" } },
  };
  const registering = answering(() =>
    Response.json({ id: "p", ...draft }, { status: 201 }),
  );
  await new Api("http://api.test", registering.send).registerProvider(draft);
  expect(registering.requests[0]!.method).toBe("POST");
  expect(registering.requests[0]!.url).toBe("http://api.test/v1/providers");
  expect(await registering.requests[0]!.json()).toEqual(draft);

  const check = { reached: true, status: 200, models: ["gpt-5.2"] };
  const checking = answering(() => Response.json(check));
  expect(
    await new Api("http://api.test", checking.send).checkProvider({
      ...draft,
      id: "p",
    }),
  ).toEqual(check);
  expect(checking.requests[0]!.url).toBe("http://api.test/v1/providers/check");
  expect(await checking.requests[0]!.json()).toMatchObject({ id: "p" });

  // An answer without content.
  const deleting = answering(() => new Response(null, { status: 204 }));
  expect(
    await new Api("http://api.test", deleting.send).deleteProvider("p"),
  ).toBeUndefined();
  expect(deleting.requests[0]!.method).toBe("DELETE");
});

test("reads, registers, replaces, checks and deletes an MCP server", async () => {
  const server = {
    id: "0193a8b0-2d3e-7f40-9b5c-6d7e8f9a0b1c",
    space: "default",
    name: "search",
    transport: "http",
    url: "https://mcp.example.com/mcp",
  };
  const reading = answering(() =>
    Response.json(server, { headers: { etag: '"7"' } }),
  );
  expect(
    await new Api("http://api.test", reading.send).mcpServer(server.id),
  ).toEqual({ value: server, version: '"7"' });
  expect(reading.requests[0]!.url).toBe(
    `http://api.test/v1/mcp-servers/${server.id}`,
  );

  const draft = { name: "shell", transport: "stdio", command: "uvx" };
  const sending = answering(() => Response.json({ id: "s", ...draft }));
  const api = new Api("http://api.test", sending.send);
  await api.registerMcpServer(draft);
  await api.replaceMcpServer("s", draft, '"7"');
  await api.checkMcpServer({ ...server, id: server.id });
  expect(
    sending.requests.map(
      ({ method, url }) => `${method} ${new URL(url).pathname}`,
    ),
  ).toEqual([
    "POST /v1/mcp-servers",
    "PUT /v1/mcp-servers/s",
    "POST /v1/mcp-servers/check",
  ]);
  expect(sending.requests[1]!.headers.get("if-match")).toBe('"7"');

  const deleting = answering(() => new Response(null, { status: 204 }));
  await new Api("http://api.test", deleting.send).deleteMcpServer("s");
  expect(deleting.requests[0]!.method).toBe("DELETE");
});

test("lists the harnesses, and reads, registers, replaces and deletes an agent", async () => {
  const listing = answering(() =>
    Response.json({ harnesses: [{ name: "codex" }, { name: "opencode" }] }),
  );
  expect(await new Api("http://api.test", listing.send).harnesses()).toEqual([
    "codex",
    "opencode",
  ]);

  const agent = {
    id: "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
    space: "default",
    name: "reviewer",
    harness: "codex",
    provider: "p",
    model: "gpt-5.2",
    usage: { total_tokens: 51200 },
    created_at: "2026-12-01T09:00:00Z",
    updated_at: "2026-12-01T09:00:00Z",
  };
  const reading = answering(() =>
    Response.json(agent, { headers: { etag: '"9"' } }),
  );
  expect(
    await new Api("http://api.test", reading.send).agent(agent.id),
  ).toEqual({ value: agent, version: '"9"' });

  const draft = { name: "reviewer", provider: "p", model: "gpt-5.2" };
  const sending = answering(() => Response.json(agent));
  const api = new Api("http://api.test", sending.send);
  await api.registerAgent({ ...draft, space: "default", harness: "codex" });
  await api.replaceAgent(agent.id, draft, '"9"');
  expect(
    sending.requests.map(
      ({ method, url }) => `${method} ${new URL(url).pathname}`,
    ),
  ).toEqual(["POST /v1/agents", `PUT /v1/agents/${agent.id}`]);
  expect(sending.requests[1]!.headers.get("if-match")).toBe('"9"');
  expect(await sending.requests[1]!.json()).toEqual(draft);

  const deleting = answering(() => new Response(null, { status: 204 }));
  await new Api("http://api.test", deleting.send).deleteAgent(agent.id);
  expect(deleting.requests[0]!.method).toBe("DELETE");
  // Where the agent is called over A2A.
  expect(api.agentAddress(agent.id)).toBe(
    `http://api.test/a2a/agents/${agent.id}`,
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
