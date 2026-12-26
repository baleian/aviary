// @vitest-environment node
import { expect, test, vi } from "vitest";
import { Api, ApiError, fresh, titleOf, together } from "./api.ts";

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

test("tells the tokens that were new to the model, of one or of many together", () => {
  const usage = {
    total_tokens: 1000,
    input_tokens: 80,
    output_tokens: 20,
    cached_read_tokens: 900,
  };
  expect(fresh(usage)).toBe(100);
  expect(fresh({ total_tokens: 300 })).toBe(300);
  expect(fresh({ input_tokens: 300 })).toBeUndefined();
  expect(fresh()).toBeUndefined();
  expect(together([usage, { total_tokens: 300, thought_tokens: 7 }])).toEqual({
    ...usage,
    total_tokens: 1300,
    thought_tokens: 7,
  });
  // What is not known of one is not known of all.
  expect(together([usage, undefined])).toBeUndefined();
  expect(together([usage, { input_tokens: 5 }])).toBeUndefined();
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
      title: "Clean the build.",
      created_at: "2026-12-01T09:00:01Z",
      active_at: "2026-12-01T09:00:12.48Z",
    },
  ];
  const { send, requests } = answering(() => Response.json({ sessions }));
  const api = new Api("http://api.test", send);
  expect(await api.sessions("default")).toEqual(sessions);
  await api.sessions("default", { before: sessions[0], mine: true });
  // Those of some of the space's agents alone.
  await api.sessions("default", { agents: ["an-agent", "another"] });
  expect(requests.map((request) => new URL(request.url).search)).toEqual([
    "?order=active&limit=50",
    "?order=active&limit=50&mine=true&before=2026-12-01T09%3A00%3A12.48Z%2C0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
    "?order=active&limit=50&agent=an-agent&agent=another",
  ]);
  expect(new URL(requests[0]!.url).pathname).toBe(
    "/v1/spaces/default/sessions",
  );
});

test("passes literal search text, repeated statuses and the response filter before the cursor", async () => {
  const { send, requests } = answering(() => Response.json({ sessions: [] }));
  const api = new Api("http://api.test", send);
  const before = {
    id: "last",
    active_at: "2026-12-15T11:00:00Z",
    agent_id: "review",
    title: "Review the queue",
    created_at: "2026-12-15T10:00:00Z",
  };
  await api.sessions("team a", {
    before,
    agents: ["review", "docs"],
    mine: true,
    ended: false,
    q: "한글 %_&+",
    status: ["queued", "running"],
    needsResponse: true,
  });
  const url = new URL(requests[0]!.url);
  expect(url.pathname).toBe("/v1/spaces/team%20a/sessions");
  expect(url.searchParams.getAll("status")).toEqual(["queued", "running"]);
  expect(url.searchParams.getAll("agent")).toEqual(["review", "docs"]);
  expect(url.searchParams.get("q")).toBe("한글 %_&+");
  expect(url.searchParams.get("needs_response")).toBe("true");
  expect(url.searchParams.get("order")).toBe("active");
  expect(url.searchParams.get("before")).toBe(before.active_at + ",last");

  // The longest waiting go on from since when the last of them waits.
  const waiting_since = "2026-12-14T08:00:00.123456Z";
  await api.sessions("team a", {
    before: { ...before, waiting_since },
    needsResponse: true,
    order: "waiting",
  });
  const longest = new URL(requests[1]!.url).searchParams;
  expect(longest.get("needs_response")).toBe("true");
  expect(longest.get("order")).toBe("waiting");
  expect(longest.get("before")).toBe(waiting_since + ",last");

  // Those with the most tokens go on from those that were new to the model,
  // which a session that took none has 0 of.
  await api.sessions("team a", {
    before: { ...before, usage: { total_tokens: 90, cached_read_tokens: 60 } },
    order: "tokens",
  });
  await api.sessions("team a", { before, order: "tokens" });
  await api.sessions("team a", { before, order: "inactive" });
  const pages = requests.slice(2).map(({ url }) => new URL(url).searchParams);
  expect(pages.map((page) => page.get("order"))).toEqual([
    "tokens",
    "tokens",
    "inactive",
  ]);
  expect(pages.map((page) => page.get("before"))).toEqual([
    "30,last",
    "0,last",
    before.active_at + ",last",
  ]);
});

test("counts actionable sessions in the same space, ownership and agent scope", async () => {
  const { send, requests } = answering(() =>
    Response.json({ total: { waiting: 81, needs_response: 58 } }),
  );
  const api = new Api("http://api.test", send);
  expect(
    (await api.sessionCounts("team a", true, ["review", "docs"]))
      .needs_response,
  ).toBe(58);
  const url = new URL(requests[0]!.url);
  expect(url.pathname).toBe("/v1/spaces/team%20a/sessions/stats");
  expect(url.searchParams.getAll("agent")).toEqual(["review", "docs"]);
  expect(url.searchParams.get("mine")).toBe("true");
});

test("reads what is now, what was asked in a period and the latest twenty sessions per agent separately", async () => {
  const since = "2026-12-01T00:00:00+09:00";
  const sessions = [
    {
      id: "a",
      agent_id: "reviewer",
      active_at: since,
      status: "waiting",
      needs_response: true,
    },
  ];
  const { send, requests } = answering(() =>
    Response.json({ sessions, since }),
  );
  const api = new Api("http://api.test", send);
  await api.sessionStats("team a");
  const usage = await api.usage("team a", { since, bucket: "1d" }, "reviewer");
  expect(usage.since).toBe(since);
  expect(await api.recentSessions("team a")).toEqual(sessions);
  const [stats, asked, preview] = requests.map((r) => new URL(r.url));
  expect(stats!.href).toMatch(/\/v1\/spaces\/team%20a\/sessions\/stats$/);
  expect(asked!.pathname).toBe("/v1/spaces/team%20a/sessions/stats");
  expect(Object.fromEntries(asked!.searchParams)).toEqual({
    since,
    bucket: "1d",
    time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    agent: "reviewer",
  });
  expect(preview!.pathname).toBe("/v1/spaces/team%20a/sessions/recent");
  expect(preview!.search).toBe("?limit=20");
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

test("tells the title that a session has from its first message", () => {
  const file = { filename: "plan.pdf", url: "/v1/files/a" };
  const of = (...texts: string[]) =>
    titleOf({ parts: [file, ...texts.map((text) => ({ text }))] });
  expect(of("\n  \n  Clean the build.  \nAnd test it.")).toBe(
    "Clean the build.",
  );
  expect([...of("가".repeat(300))]).toHaveLength(200);
  expect(of(" ", "Read this")).toBe("Read this");
  expect(of(" \n")).toBe("plan.pdf");
  // As TestTitleOf of the server has them.
  expect(of("\x1b\n\x1b[31mError:\tno disk\x1b[0m")).toBe(
    "[31mError: no disk[0m",
  );
  expect(of("Total\u00a0cost\t42")).toBe("Total cost 42");
});

test("gives a session a title", async () => {
  const session = { id: "a-session", title: "Clean the build." };
  const { send, requests } = answering(() => Response.json(session));
  const api = new Api("http://api.test", send);
  expect(await api.retitle("a-session", "Clean the build.")).toEqual(session);
  const [request] = requests;
  expect(request!.method).toBe("PUT");
  expect(new URL(request!.url).pathname).toBe("/v1/sessions/a-session");
  expect(await request!.json()).toEqual({ title: "Clean the build." });
});

test("lists the MCP servers of a space, and turns them on and off for a session", async () => {
  const servers = [{ id: "a-server", space: "team a", name: "search" }];
  const session = { id: "a-session", agent_id: "an-agent" };
  const answers = [
    Response.json({ mcp_servers: servers }),
    Response.json({
      ...session,
      mcp_servers: [{ id: "a-server", name: "search" }],
    }),
    Response.json(session),
  ];
  const { send, requests } = answering(() => answers.shift()!);
  const api = new Api("http://api.test", send);
  expect(await api.mcpServers("team a")).toEqual(servers);
  expect(await api.serve("a-session", "a-server", true)).toMatchObject({
    mcp_servers: [{ id: "a-server", name: "search" }],
  });
  // Its agent's again.
  expect(await api.serveAgents("a-session")).toEqual(session);
  expect(
    requests.map(({ method, url }) => [
      method,
      new URL(url).pathname + new URL(url).search,
    ]),
  ).toEqual([
    ["GET", "/v1/mcp-servers?space=team+a"],
    ["PUT", "/v1/sessions/a-session/mcp-servers/a-server"],
    ["DELETE", "/v1/sessions/a-session/mcp-servers"],
  ]);
  expect(await requests[1]!.json()).toEqual({ enabled: true });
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

test("uploads a file for a message to an agent, and reads a file back", async () => {
  const kept = {
    id: "a-file",
    url: "https://aviary.example.com/v1/files/a-file",
    name: "sales report.csv",
    media_type: "text/csv",
    size: 8,
    created_at: "2026-12-01T09:00:01Z",
  };
  // The upload is answered with the file, and then the file is read: all
  // of it, its beginning, and the beginning of a file that is empty.
  const answers = [
    Response.json(kept, { status: 201 }),
    new Response("a,b\n1,2\n"),
    new Response("a,b", {
      status: 206,
      headers: { "content-range": "bytes 0-2/8" },
    }),
    Response.json(
      { code: "invalid_range", message: "the file has nothing in the range" },
      { status: 416 },
    ),
  ];
  const { send, requests } = answering(() => answers.shift()!);
  const api = new Api("http://api.test", send);
  const file = new File(["a,b\n1,2\n"], "sales report.csv", {
    type: "text/csv",
  });
  expect(await api.upload("an-agent", file)).toEqual(kept);
  const [upload] = requests;
  expect(upload!.method).toBe("POST");
  expect(new URL(upload!.url).pathname).toBe("/v1/agents/an-agent/files");
  expect(new URL(upload!.url).searchParams.get("name")).toBe(
    "sales report.csv",
  );
  expect(upload!.headers.get("content-type")).toBe("text/csv");
  expect(await upload!.text()).toBe("a,b\n1,2\n");
  // The file is read at the API's address here, whatever the URL's is.
  const whole = await api.read(kept.url);
  expect(await whole.bytes.text()).toBe("a,b\n1,2\n");
  expect(whole.size).toBe(8);
  expect(requests[1]!.url).toBe("http://api.test/v1/files/a-file");
  expect(requests[1]!.headers.get("range")).toBeNull();
  // Its beginning, with how large all of it is.
  const begun = await api.read(kept.url, 3);
  expect(await begun.bytes.text()).toBe("a,b");
  expect(begun.size).toBe(8);
  expect(requests[2]!.headers.get("range")).toBe("bytes=0-2");
  expect(await api.read(kept.url, 3)).toMatchObject({ size: 0 });
});

test("follows the events of a session, from the last that a stream before told", async () => {
  const session = { id: "a-session", agent_id: "an-agent", sandbox: "awake" };
  const { send, requests } = answering(
    () =>
      new Response(
        [
          `event: session\ndata: ${JSON.stringify(session)}\n\n`,
          `id: 7-0\nevent: task\ndata: {"task": "a-task", "seq": 2}\n\n`,
          // What the server sends to keep the stream open.
          `: still here\n\n`,
          `id: 8-0\nevent: sandbox\ndata: {"task": "a-task", "state": "waking"}\n\n`,
          `id: 9-0\nevent: context\ndata: {"used": 18342, "size": 258400}\n\n`,
          `id: 10-0\nevent: resources\ndata: {"cpu": {"used": 0.42, "limit": 2}, "memory": {"used": 1288490188, "limit": 2147483648}}\n\n`,
          `id: 11-0\nevent: title\ndata: {"title": "Greetings"}\n\n`,
          // An event of a kind that the app does not know.
          `id: 12-0\nevent: later\ndata: {}\n\n`,
        ].join(""),
        { headers: { "content-type": "text/event-stream" } },
      ),
  );
  const api = new Api("http://api.test", send);
  const events = await api.sessionEvents(
    "a-session",
    "6-0",
    new AbortController().signal,
  );
  expect(requests[0]!.url).toBe("http://api.test/v1/sessions/a-session/events");
  expect(requests[0]!.headers.get("last-event-id")).toBe("6-0");
  const told = [];
  for await (const event of events) told.push(event);
  expect(told).toEqual([
    { type: "session", session },
    { type: "task", id: "7-0", task: "a-task", seq: 2 },
    { type: "sandbox", id: "8-0", task: "a-task", state: "waking" },
    { type: "context", id: "9-0", context: { used: 18342, size: 258400 } },
    {
      type: "resources",
      id: "10-0",
      resources: {
        cpu: { used: 0.42, limit: 2 },
        memory: { used: 1288490188, limit: 2147483648 },
      },
    },
    { type: "title", id: "11-0", title: "Greetings" },
  ]);
  // A stream that does not go on from another names no event.
  await api.sessionEvents("a-session", undefined, new AbortController().signal);
  expect(requests[1]!.headers.has("last-event-id")).toBe(false);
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
    "/v1/agents/an-agent/sessions?order=active&limit=5&ended=false&called=false&mine=true",
  );
});

test("lists the sessions that have ended, those that agents opened, and those that it names, apart", async () => {
  const { send, requests } = answering(() => Response.json({ sessions: [] }));
  const api = new Api("http://api.test", send);
  await api.sessions("platform", { ended: false });
  await api.sessions("platform", { ended: true, mine: true });
  await api.sessions("platform", { called: false });
  await api.sessions("platform");
  await api.sessionsNamed("platform", ["one", "another"]);
  expect(requests.map((request) => new URL(request.url).search)).toEqual([
    "?order=active&limit=50&ended=false",
    "?order=active&limit=50&mine=true&ended=true",
    "?order=active&limit=50&called=false",
    "?order=active&limit=50",
    "?id=one&id=another",
  ]);
});

test("deletes what the server keeps of a session that has ended", async () => {
  const { send, requests } = answering(
    () => new Response(null, { status: 204 }),
  );
  const api = new Api("http://api.test", send);
  await api.deleteRecord("a-session");
  expect(requests[0]!.method).toBe("DELETE");
  expect(new URL(requests[0]!.url).pathname).toBe(
    "/v1/sessions/a-session/record",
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

test("uploads a file again until the API takes it, or nobody wants it any more", async () => {
  vi.useFakeTimers();
  try {
    let refused: { code: string; status?: number }[] = [];
    let tried = 0;
    const api = new Api("http://api.test", async () => {
      tried++;
      const { code, status = 429 } = refused.shift() ?? {};
      return code
        ? Response.json({ code, message: "retry later" }, { status })
        : Response.json({ id: "f", url: "/v1/files/f", name: "a.png" });
    });
    const file = new File(["a"], "a.png", { type: "image/png" });

    refused = [
      { code: "request_busy" },
      { code: "storage_rate" },
      { code: "storage_rate" },
    ];
    const kept = api.upload("agent", file);
    await vi.runAllTimersAsync();
    expect(await kept).toMatchObject({ id: "f" });
    expect(tried).toBe(4);

    // More room does not come by itself.
    for (const code of ["storage_full", "file_too_large"]) {
      refused = [{ code, status: code === "storage_full" ? 429 : 413 }];
      await expect(api.upload("agent", file)).rejects.toMatchObject({ code });
    }

    tried = 0;
    refused = Array.from({ length: 100 }, () => ({ code: "request_busy" }));
    const stop = new AbortController();
    const given = api.upload("agent", file, stop.signal);
    const over = expect(given).rejects.toThrow("removed");
    await vi.advanceTimersByTimeAsync(59_000);
    expect(tried).toBe(7);
    stop.abort(new Error("removed"));
    await vi.runAllTimersAsync();
    await over;
    expect(tried).toBe(7);
  } finally {
    vi.useRealTimers();
  }
});

test("reads anything again when the API has no room, and for no other reason", async () => {
  vi.useFakeTimers();
  try {
    const ref = { turn_id: "t", item: 1, at: "/text", body: "b", end: 1 };
    // Those that a few are read at once of are read again sooner, and once more.
    const reads: [tries: number, (api: Api) => Promise<unknown>][] = [
      [4, (api) => api.spaces()],
      [4, (api) => api.provider("p")],
      [4, (api) => api.file("s", "a.txt")],
      [5, (api) => api.body("/v1/sessions/s/turns/t", ref)],
      [5, (api) => api.read("/v1/files/f")],
    ];
    for (const [tries, read] of reads) {
      for (const [status, asked] of [
        [429, tries],
        [503, 1],
      ] as const) {
        const send = vi.fn(async () =>
          Response.json({ code: "x", message: "later" }, { status }),
        );
        const refused = expect(
          read(new Api("http://api.test", send)),
        ).rejects.toMatchObject({ status });
        await vi.runAllTimersAsync();
        await refused;
        expect([String(read), send.mock.calls.length]).toEqual([
          String(read),
          asked,
        ]);
      }
    }
  } finally {
    vi.useRealTimers();
  }
});

test("reads a few files at once, and again when the API has no room", async () => {
  vi.useFakeTimers();
  try {
    let reading = 0;
    let most = 0;
    const tries = new Map<string, number>();
    const api = new Api("http://api.test", async (input) => {
      const { pathname } = new URL(String(input));
      const tried = (tries.get(pathname) ?? 0) + 1;
      tries.set(pathname, tried);
      most = Math.max(most, ++reading);
      await new Promise((resolve) => setTimeout(resolve, 50));
      reading--;
      const busy = pathname === "/full" || (pathname === "/3" && tried < 3);
      return busy
        ? Response.json(
            { code: "request_busy", message: "retry later" },
            { status: 429 },
          )
        : new Response(pathname);
    });
    const paths = Array.from({ length: 9 }, (_, at) => `/${at}`);
    const read = Promise.all(
      paths.map(async (path) => (await api.read(path)).bytes.text()),
    );
    await vi.runAllTimersAsync();
    expect(await read).toEqual(paths);
    expect(most).toBe(4);
    expect(tries.get("/3")).toBe(3);

    // It does not try for ever.
    const refused = expect(api.read("/full")).rejects.toMatchObject({
      code: "request_busy",
    });
    await vi.runAllTimersAsync();
    await refused;
    expect(tries.get("/full")).toBe(5);
  } finally {
    vi.useRealTimers();
  }
});
