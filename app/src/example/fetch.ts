import type { Session, Uploaded } from "../client/api.ts";
import type { Fetch } from "../platform/platform.ts";
import { ended } from "../client/turn.ts";
import { converse } from "./a2a.ts";
import { changed, follow, watch } from "./events.ts";
import { agents, id, me, spaces } from "./installation.ts";
import { sessions, turns } from "./sessions.ts";
import { accessToken, issuer, provide } from "./provider.ts";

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

// Answers with a page of the sessions, those that got a message last
// first: the caller's own if the request asks for those, and those after
// the session that it names.
function paged(of: Session[], asked: URLSearchParams): Response {
  const [at, last] = (asked.get("before") ?? "").split(",");
  const page = of
    .filter(
      (session) =>
        asked.get("mine") !== "true" || session.owner?.subject === me.subject,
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
