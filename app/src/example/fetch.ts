import type { Session, Uploaded } from "../client/api.ts";
import type { Fetch } from "../platform/platform.ts";
import { ended } from "../client/turn.ts";
import { converse } from "./a2a.ts";
import { changed, follow, tell, watch } from "./events.ts";
import {
  agents,
  id,
  mcpServers,
  me,
  missingKeys,
  providers,
  spaces,
} from "./installation.ts";
import { sessions, turns } from "./sessions.ts";
import { accessToken, issuer, provide } from "./provider.ts";
import { registry } from "./registry.ts";
import { browse } from "./workspace.ts";

// The files that were uploaded, and how large one may be.
const uploaded = new Map<string, { file: Uploaded; bytes: Blob }>();
const maxFileBytes = 1024 * 1024;

// The example installation as a fetch: it answers the requests of the app
// as the API would, and as the identity provider that its callers sign in
// with.
export const exampleFetch: Fetch = async (input, init) => {
  const address = input instanceof Request ? input.url : String(input);
  const url = new URL(address, "http://example.invalid");
  const provided = await provide(url, init);
  if (provided) return provided;

  const { pathname, searchParams } = url;
  const method = init?.method ?? "GET";
  if (method === "GET" && pathname === "/v1/auth") {
    return Response.json({
      issuers: [issuer],
      cli: { issuer, client_id: "aviary-cli" },
    });
  }
  const token = new Headers(init?.headers).get("authorization");
  if (token !== `Bearer ${accessToken}`) {
    return Response.json(
      { code: "unauthenticated", message: "the request needs a bearer token" },
      { status: 401 },
    );
  }
  const conversed = converse(url, init);
  if (conversed) return conversed;
  const browsed = await browse(url, init);
  if (browsed) return browsed;
  // The lists of a space's providers and MCP servers are below: the
  // registry answers the requests for one of them.
  if (
    method !== "GET" ||
    !["/v1/providers", "/v1/mcp-servers", "/v1/agents"].includes(pathname)
  ) {
    const registered = registry(url, init);
    if (registered) return registered;
  }
  if (method === "GET" && pathname === "/v1/me") return Response.json(me);
  if (method === "GET" && pathname === "/v1/spaces") {
    return Response.json({ spaces });
  }
  if (method === "GET" && pathname === "/v1/agents") {
    const space = searchParams.get("space");
    if (space === null) return Response.json({ agents });
    if (!spaces.some((other) => other.name === space)) {
      return notFound(`no space named "${space}" that you may use`);
    }
    return Response.json({
      agents: agents.filter((agent) => agent.space === space),
    });
  }
  const listed = /^\/v1\/spaces\/([^/]+)\/(sessions|events)$/.exec(pathname);
  if (method === "GET" && listed) {
    const space = decodeURIComponent(listed[1]!);
    if (!spaces.some((other) => other.name === space)) {
      return notFound(`no space named "${space}" that you may use`);
    }
    if (listed[2] === "events") return watch(space, init?.signal);
    // The sessions of the space's agents: of those that the request names,
    // if it names any.
    const asked = searchParams.getAll("agent");
    return paged(
      sessions.filter((session) =>
        agents.some(
          (agent) =>
            agent.id === session.agent_id &&
            agent.space === space &&
            (asked.length === 0 || asked.includes(agent.id)),
        ),
      ),
      searchParams,
    );
  }
  const followed = /^\/v1\/sessions\/([^/]+)\/events$/.exec(pathname);
  if (method === "GET" && followed) {
    const session = sessions.find((other) => other.id === followed[1]);
    if (!session) return notFound("no such session");
    return follow(session, init?.signal);
  }
  const kept = /^\/v1\/agents\/([^/]+)\/files$/.exec(pathname);
  if (method === "POST" && kept) {
    const bytes = init?.body as Blob;
    if (bytes.size > maxFileBytes) {
      return Response.json(
        { code: "file_too_large", message: "the file is larger than 1 MiB" },
        { status: 413 },
      );
    }
    const file: Uploaded = {
      id: id(10, 0, uploaded.size),
      url: "",
      name: searchParams.get("name") ?? "",
      media_type: new Headers(init?.headers).get("content-type") ?? undefined,
      size: bytes.size,
      created_at: new Date().toISOString(),
    };
    file.url = `${url.origin}/v1/files/${file.id}`;
    uploaded.set(file.id, { file, bytes });
    return Response.json(file, { status: 201 });
  }
  const named = /^\/v1\/files\/([^/]+)$/.exec(pathname);
  if (method === "GET" && named) {
    const had = uploaded.get(named[1]!);
    if (!had) return notFound("no such file");
    const headers = {
      "content-type": had.file.media_type ?? "application/octet-stream",
      "content-disposition": "attachment",
    };
    // All of the file, or the beginning that the request asks for.
    const first = /^bytes=0-(\d+)$/.exec(
      new Headers(init?.headers).get("range") ?? "",
    );
    if (!first) return new Response(had.bytes, { headers });
    const size = had.bytes.size;
    if (size === 0) {
      return Response.json(
        { code: "invalid_range", message: "the file has nothing in the range" },
        { status: 416, headers: { "content-range": "bytes */0" } },
      );
    }
    const last = Math.min(Number(first[1]), size - 1);
    return new Response(had.bytes.slice(0, last + 1), {
      status: 206,
      headers: { ...headers, "content-range": `bytes 0-${last}/${size}` },
    });
  }
  const of = /^\/v1\/agents\/([^/]+)\/sessions$/.exec(pathname);
  if (method === "GET" && of) {
    return paged(
      sessions.filter((session) => session.agent_id === of[1]),
      searchParams,
    );
  }
  if (method === "GET" && pathname === "/v1/providers") {
    const space = searchParams.get("space");
    return Response.json({
      providers: providers.filter((provider) => provider.space === space),
    });
  }
  const store = /^\/v1\/spaces\/([^/]+)\/secret-store\/check$/.exec(pathname);
  if (method === "POST" && store) {
    const space = spaces.find(
      (other) => other.name === decodeURIComponent(store[1]!),
    );
    if (!space) return notFound("no such space");
    if (space.role !== "editor") return forbidden();
    if (!space.secret_provider) {
      return notFound("the space declares no secret store");
    }
    // The keys that the values of the space's providers and MCP servers
    // name.
    const named = [
      ...providers.filter((provider) => provider.space === space.name),
      ...mcpServers.filter((server) => server.space === space.name),
    ].flatMap((resource) =>
      [
        ...("api_key" in resource && resource.api_key
          ? [resource.api_key]
          : []),
        ...(resource.headers ?? []),
      ].flatMap((value) =>
        "secret" in value && "key" in value.secret ? value.secret.key : [],
      ),
    );
    return Response.json({
      reached: true,
      keys: [...new Set(named)]
        .toSorted()
        .map((key) => ({ key, present: !missingKeys.includes(key) })),
    });
  }
  if (method === "GET" && pathname === "/v1/mcp-servers") {
    const space = searchParams.get("space");
    return Response.json({
      mcp_servers: mcpServers.filter((server) => server.space === space),
    });
  }
  const served = /^\/v1\/sessions\/([^/]+)\/mcp-servers(?:\/([^/]+))?$/.exec(
    pathname,
  );
  if (served && (method === "PUT" || method === "DELETE")) {
    const session = sessions.find((other) => other.id === served[1]);
    const agent = agents.find((other) => other.id === session?.agent_id);
    if (!session || !agent) return notFound("no such session");
    if (me.roles?.[agent.space] !== "editor") return forbidden();
    if (session.ended_at) {
      return Response.json(
        { code: "session_ended", message: "the session has ended" },
        { status: 409 },
      );
    }
    const named = (ids: string[]) =>
      mcpServers
        .filter((server) => ids.includes(server.id))
        .map(({ id, name }) => ({ id, name }));
    if (method === "DELETE" && !served[2]) {
      // The agent's again.
      session.mcp_servers = named(agent.mcp_servers ?? []);
    } else if (method === "PUT" && served[2]) {
      const server = mcpServers.find(
        (other) => other.id === served[2] && other.space === agent.space,
      );
      if (!server) return notFound("no such MCP server in the agent's space");
      const { enabled } = JSON.parse(String(init?.body)) as {
        enabled: boolean;
      };
      const on = (session.mcp_servers ?? []).map((other) => other.id);
      session.mcp_servers = named(
        enabled ? [...on, server.id] : on.filter((id) => id !== server.id),
      );
    } else {
      return notFound("no such resource");
    }
    if (session.mcp_servers.length === 0) delete session.mcp_servers;
    changed(session);
    return Response.json(session);
  }
  const titled = /^\/v1\/sessions\/([^/]+)$/.exec(pathname);
  if (method === "PUT" && titled) {
    const session = sessions.find((other) => other.id === titled[1]);
    if (!session) return notFound("no such session");
    const { title } = JSON.parse(String(init?.body)) as { title?: string };
    if (title) session.title = title;
    else delete session.title;
    changed(session);
    return Response.json(session);
  }
  const record = /^\/v1\/sessions\/([^/]+)\/record$/.exec(pathname);
  if (method === "DELETE" && record) {
    const at = sessions.findIndex((other) => other.id === record[1]);
    const session = sessions[at];
    if (!session) return notFound("no such session");
    if (!me.admin && session.owner?.subject !== me.subject) return forbidden();
    if (!session.ended_at) {
      return Response.json(
        { code: "session_not_ended", message: "the session has not ended" },
        { status: 409 },
      );
    }
    sessions.splice(at, 1);
    turns.delete(session.id);
    const agent = agents.find((other) => other.id === session.agent_id);
    if (agent)
      tell(agent.space, "deleted", { kind: "session", id: session.id });
    return new Response(null, { status: 204 });
  }
  if (method === "DELETE" && titled) {
    const session = sessions.find((other) => other.id === titled[1]);
    if (!session) return notFound("no such session");
    if ((turns.get(session.id) ?? []).some((turn) => !ended(turn))) {
      return Response.json(
        { code: "session_busy", message: "a turn of the session runs" },
        { status: 409 },
      );
    }
    session.ended_at ??= new Date().toISOString();
    delete session.sandbox;
    changed(session);
    return Response.json(session);
  }
  const asked = /^\/v1\/sessions\/([^/]+)(\/turns)?$/.exec(pathname);
  if (method === "GET" && asked) {
    const session = sessions.find((other) => other.id === asked[1]);
    if (!session) return notFound("no such session");
    if (!asked[2]) return Response.json(session);
    // Newest first, and a page of them before the one that the request
    // names.
    const before = Number(searchParams.get("before") ?? Infinity);
    const page = (turns.get(session.id) ?? [])
      .filter((turn) => turn.seq < before)
      .toReversed()
      .slice(0, Number(searchParams.get("limit") ?? 20));
    return Response.json({ turns: page });
  }
  return notFound("no such resource");
};

function notFound(message: string): Response {
  return Response.json({ code: "not_found", message }, { status: 404 });
}

function forbidden(): Response {
  return Response.json(
    {
      code: "forbidden",
      message: "your role in the space does not allow this",
    },
    { status: 403 },
  );
}

// Answers with a page of the sessions, those that got a message last
// first: the caller's own if the request asks for those, those that have
// ended or have not if it asks for either, and those after the session
// that it names.
function paged(of: Session[], asked: URLSearchParams): Response {
  const [at, last] = (asked.get("before") ?? "").split(",");
  const page = of
    .filter(
      (session) =>
        asked.get("mine") !== "true" || session.owner?.subject === me.subject,
    )
    .filter(
      (session) =>
        !asked.has("ended") ||
        (asked.get("ended") === "true") === (session.ended_at !== undefined),
    )
    .toSorted(
      (a, b) =>
        b.active_at.localeCompare(a.active_at) || b.id.localeCompare(a.id),
    )
    .filter(
      (session) =>
        !at ||
        session.active_at < at ||
        (session.active_at === at && session.id < last!),
    )
    .slice(0, Number(asked.get("limit") ?? 20));
  return Response.json({ sessions: page });
}
