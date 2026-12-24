// The registry of the example installation: what its spaces have, as the
// API lists, registers, replaces, deletes and checks it for a space's
// editors, and the secret stores of the spaces.
import type {
  AgentDraft,
  Check,
  Header,
  McpServerDraft,
  ProviderDraft,
  Value,
} from "../client/api.ts";
import { ended } from "../client/turn.ts";
import { forbidden, type Handler, notFound, refused } from "./answer.ts";
import { tell } from "./events.ts";
import {
  agents,
  id,
  mcpServers,
  me,
  missingKeys,
  providers,
  sequence,
  spaces,
} from "./installation.ts";
import { sessions, turns } from "./sessions.ts";

// What the registry keeps of a kind, under a path of the API.
interface Kept {
  id: string;
  space: string;
  name: string;
  url?: string;
  headers?: Header[];
  api_key?: Value;
  created_at?: string;
  updated_at?: string;
}

// How the registry keeps a kind: where, by which name it tells of one, and
// what is the kind's own.
interface Kind<Draft> {
  all: Kept[];
  // The name of its events, and of what it is in a refusal.
  event: string;
  named: string;
  // The number in the IDs of the kind.
  number: number;
  // What the API keeps of a draft, or its refusal of the draft.
  taken: (draft: Draft, space: string) => Omit<Kept, "id" | "space"> | Response;
  // The refusal to delete one, if the API refuses, or else what deleting
  // it does besides.
  gone: (kept: Kept) => Response | void;
  checked: (draft: Draft) => Check | Response;
}

const kinds: Record<
  string,
  Kind<ProviderDraft> | Kind<McpServerDraft> | Kind<AgentDraft>
> = {
  providers: {
    all: providers,
    event: "provider",
    named: "provider",
    number: 2,
    taken: (draft: ProviderDraft) =>
      taken(draft) ?? {
        name: draft.name.trim(),
        url: draft.url,
        ...values(draft),
        ...(draft.auth && { auth: draft.auth }),
      },
    gone: (provider) => {
      if (agents.some((agent) => agent.provider === provider.id)) {
        return refused(409, "provider_in_use", "an agent uses the provider");
      }
    },
    checked: (draft: ProviderDraft) => models(draft.url),
  } satisfies Kind<ProviderDraft>,
  "mcp-servers": {
    all: mcpServers,
    event: "mcp_server",
    named: "MCP server",
    number: 3,
    taken: (draft: McpServerDraft) => {
      if (draft.transport === "stdio") {
        if (!draft.command?.trim()) {
          return refused(400, "invalid", "a server over stdio needs a command");
        }
        const { name, command, args, env } = draft;
        return {
          name: name.trim(),
          transport: "stdio",
          command,
          ...(args?.length && { args }),
          ...(env && Object.keys(env).length > 0 && { env }),
        };
      }
      return (
        taken({ ...draft, url: draft.url ?? "" }) ?? {
          name: draft.name.trim(),
          transport: "http",
          url: draft.url,
          ...values(draft),
          ...(draft.auth && { auth: draft.auth }),
        }
      );
    },
    // The agents that use a server lose it.
    gone: (server) => {
      for (const agent of agents) {
        const at = agent.mcp_servers?.indexOf(server.id) ?? -1;
        if (at < 0) continue;
        agent.mcp_servers!.splice(at, 1);
        agent.mcp_server_names!.splice(at, 1);
        tell(agent.space, "agent", agent);
      }
    },
    checked: (draft: McpServerDraft) =>
      draft.transport === "stdio"
        ? refused(400, "invalid_request", "a server over stdio is not checked")
        : tools(draft.url ?? ""),
  } satisfies Kind<McpServerDraft>,
};

// The harnesses of the example installation.
export const harnesses = ["claude-code", "codex", "opencode"];

kinds.agents = {
  all: agents,
  event: "agent",
  named: "agent",
  number: 1,
  taken: (draft: AgentDraft, space: string) => {
    const invalid = (message: string) => refused(400, "invalid", message);
    if (!draft.name?.trim()) return invalid("an agent needs a name");
    if (draft.harness && !harnesses.includes(draft.harness)) {
      return invalid(`no harness named "${draft.harness}"`);
    }
    if (!draft.model?.trim()) return invalid("an agent needs a model");
    if (
      !providers.some(
        (other) => other.id === draft.provider && other.space === space,
      )
    ) {
      return invalid("the provider is not one of the agent's space");
    }
    const used = (draft.mcp_servers ?? []).map((id) =>
      mcpServers.find((other) => other.id === id && other.space === space),
    );
    if (used.includes(undefined)) {
      return invalid("an MCP server is not one of the agent's space");
    }
    const { examples = [], look = "" } = draft;
    if (
      examples.length > 6 ||
      examples.some((one) => !one.trim() || one.length > 500)
    ) {
      return invalid("an agent has at most 6 examples of 500 characters");
    }
    if (look.length > 64) return invalid("look must have at most 64 bytes");
    return {
      name: draft.name.trim(),
      ...(draft.description && { description: draft.description }),
      harness: draft.harness,
      ...(draft.instructions && { instructions: draft.instructions }),
      provider: draft.provider,
      model: draft.model.trim(),
      ...(used.length > 0 && {
        mcp_servers: draft.mcp_servers,
        mcp_server_names: used.map((server) => server!.name),
      }),
      ...(draft.a2ui && { a2ui: true }),
      ...(examples.length > 0 && { examples }),
      ...(look && { look }),
    };
  },
  // Its sessions end with it, unless a turn of one goes on.
  gone: (agent: Kept) => {
    const its = sessions.filter((session) => session.agent_id === agent.id);
    if (
      its.some((session) =>
        (turns.get(session.id) ?? []).some((turn) => !ended(turn)),
      )
    ) {
      return refused(
        409,
        "session_busy",
        "a turn of one of the agent's sessions has not ended",
      );
    }
    for (const session of its) {
      session.ended_at ??= new Date().toISOString();
      delete session.sandbox;
    }
  },
  checked: () => notFound("no such resource"),
} as unknown as Kind<ProviderDraft>;

// Derive the counts from the same records that the session lists use.
function withSessions<T extends Kept>(agent: T) {
  const open = sessions.filter(
    (session) => session.agent_id === agent.id && !session.ended_at,
  ).length;
  return open ? { ...agent, open_sessions: open } : agent;
}

// Answers the requests that read, register, replace, delete and check what
// the spaces have, and that check their secret stores.
export const register: Handler = (url, init) => {
  const method = init?.method ?? "GET";
  if (method === "GET" && url.pathname === "/v1/harnesses") {
    return Response.json({
      harnesses: harnesses.map((name) => ({ name })),
    });
  }
  if (method === "GET" && url.pathname === "/v1/agents") {
    const space = url.searchParams.get("space") ?? "";
    if (!spaces.some((other) => other.name === space)) {
      return notFound(`no space named "${space}" that you may use`);
    }
    return Response.json({
      agents: agents.filter((agent) => agent.space === space).map(withSessions),
    });
  }
  if (method === "GET" && url.pathname === "/v1/providers") {
    const space = url.searchParams.get("space");
    return Response.json({
      providers: providers.filter((provider) => provider.space === space),
    });
  }
  if (method === "GET" && url.pathname === "/v1/mcp-servers") {
    const space = url.searchParams.get("space");
    return Response.json({
      mcp_servers: mcpServers.filter((server) => server.space === space),
    });
  }
  const store = /^\/v1\/spaces\/([^/]+)\/secret-store\/check$/.exec(
    url.pathname,
  );
  if (method === "POST" && store) return checkStore(store[1]!);
  const asked = /^\/v1\/(providers|mcp-servers|agents)(?:\/([^/]+))?$/.exec(
    url.pathname,
  );
  if (!asked || (method === "GET" && !asked[2])) return null;
  const agent = asked[1] === "agents";
  const kind = kinds[asked[1]!] as Kind<ProviderDraft & McpServerDraft>;
  const body = () =>
    JSON.parse(String(init?.body)) as ProviderDraft &
      McpServerDraft & { id?: string; harness?: string };
  if (method === "POST" && asked[2] === "check" && !agent) {
    const draft = body();
    const space = kind.all.find((other) => other.id === draft.id)?.space;
    if (!edits(draft.space ?? space ?? "default")) return forbidden();
    const found = kind.checked(draft);
    return found instanceof Response ? found : Response.json(found);
  }
  if (method === "POST" && !asked[2]) {
    const draft = body();
    const space = draft.space ?? "default";
    if (!spaces.some((other) => other.name === space)) {
      return notFound(`no space named "${space}"`);
    }
    if (!edits(space)) return forbidden();
    const kept = kind.taken(draft, space);
    if (kept instanceof Response) return kept;
    const now = new Date().toISOString();
    const made: Kept = {
      id: id(
        kind.number,
        spaces.findIndex((other) => other.name === space),
        sequence.registered++,
      ),
      space,
      ...kept,
      created_at: now,
      updated_at: now,
    };
    kind.all.push(made);
    tell(space, kind.event, made);
    return Response.json(made, { status: 201 });
  }
  const at = kind.all.findIndex((other) => other.id === asked[2]);
  const had = kind.all[at];
  if (!had) return notFound(`no such ${kind.named}`);
  // Whoever has a role in a space reads what it has registered.
  if (method === "GET") {
    // What an agent's sessions used, summed.
    const total = agent
      ? sessions
          .filter((session) => session.agent_id === had.id)
          .reduce((sum, session) => sum + (session.usage?.total_tokens ?? 0), 0)
      : 0;
    return Response.json(
      {
        ...(agent ? withSessions(had) : had),
        ...(total > 0 && { usage: { total_tokens: total } }),
      },
      { headers: { etag: version(had) } },
    );
  }
  if (!edits(had.space)) return forbidden();
  if (method === "PUT") {
    const match = new Headers(init?.headers).get("if-match");
    if (match && match !== "*" && match !== version(had)) {
      return refused(
        412,
        "changed",
        `the ${kind.named} was changed since it was read`,
      );
    }
    const draft = body();
    // A stored secret goes to no other endpoint than the one that it was
    // stored for.
    const stored = [draft.api_key, ...(draft.headers ?? [])].some(
      (value) => value && "secret" in value && "stored" in value.secret,
    );
    if (stored && had.url !== draft.url) {
      return refused(
        400,
        "invalid",
        "the URL changed: give the value of each stored secret again",
      );
    }
    const kept = kind.taken(draft, had.space);
    if (kept instanceof Response) return kept;
    const kept_ = had as Kept & { harness?: string };
    if (agent && draft.harness && draft.harness !== kept_.harness) {
      return refused(400, "invalid", "an agent's harness does not change");
    }
    const replaced: Kept = {
      id: had.id,
      space: had.space,
      ...kept,
      ...(agent && { harness: kept_.harness }),
      created_at: had.created_at,
      updated_at: new Date().toISOString(),
    };
    kind.all[at] = replaced;
    tell(had.space, kind.event, replaced);
    return Response.json(agent ? withSessions(replaced) : replaced);
  }
  if (method === "DELETE") {
    const refusal = kind.gone(had);
    if (refusal) return refusal;
    kind.all.splice(at, 1);
    tell(had.space, "deleted", { kind: kind.event, id: had.id });
    return new Response(null, { status: 204 });
  }
  return null;
};

// What a check of the space's secret store finds: whether it has the keys
// that the values of the space's providers and MCP servers name.
function checkStore(name: string): Response {
  const space = spaces.find((other) => other.name === decodeURIComponent(name));
  if (!space) return notFound("no such space");
  if (!edits(space.name)) return forbidden();
  if (!space.secret_provider) {
    return notFound("the space declares no secret store");
  }
  const named = [
    ...providers.filter((provider) => provider.space === space.name),
    ...mcpServers.filter((server) => server.space === space.name),
  ].flatMap((resource) =>
    [
      ...("api_key" in resource && resource.api_key ? [resource.api_key] : []),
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

// The version of something that is kept, as the API tells it: when it was
// updated, in microseconds.
function version(kept: Kept): string {
  return `"${Date.parse(kept.updated_at ?? "") * 1000}"`;
}

function edits(space: string): boolean {
  return me.admin || me.roles?.[space] === "editor";
}

// The refusal of what an endpoint at a URL lacks, if the API would not
// take it.
function taken(
  draft: Pick<ProviderDraft, "name" | "url" | "headers" | "api_key"> & {
    space?: string;
  },
): Response | undefined {
  const invalid = (message: string) => refused(400, "invalid", message);
  if (!draft.name?.trim()) return invalid("a name is needed");
  let url: URL;
  try {
    url = new URL(draft.url);
  } catch {
    return invalid("url must be a URL");
  }
  if (!["https:", "http:"].includes(url.protocol)) {
    return invalid("url must begin with https:// or http://");
  }
  if (url.hostname.endsWith(".forbidden.example.com")) {
    return refused(
      400,
      "host_not_allowed",
      `the installation does not allow the host ${url.hostname}`,
    );
  }
  return undefined;
}

// The key and the headers that the API keeps of a draft: its secrets are
// stored, and not shown again.
function values(draft: {
  headers?: Header[];
  api_key?: Value;
}): Pick<Kept, "headers" | "api_key"> {
  const stored = <Kind extends Value>(value: Kind): Kind =>
    "secret" in value && "value" in value.secret
      ? { ...value, secret: { stored: true } }
      : value;
  return {
    ...(draft.headers?.length && {
      headers: draft.headers.map((header): Header => stored(header)),
    }),
    ...(draft.api_key && { api_key: stored(draft.api_key) }),
  };
}

function hostOf(address: string): string {
  try {
    return new URL(address).hostname;
  } catch {
    return "";
  }
}

const unanswered: Check = {
  reached: false,
  reason: "the endpoint did not answer within 10 seconds",
};

// What a check of the provider at the address finds: the example's
// endpoints list their models, one refuses to, and one is not reached.
function models(address: string): Check {
  const listed: Record<string, string[]> = {
    "api.openai.com": ["gpt-5.2", "gpt-5.2-mini", "o5"],
    "api.anthropic.com": [
      "claude-haiku-5-5",
      "claude-opus-5-5",
      "claude-sonnet-5-5",
    ],
    localhost: ["coder-small", "qwen3-coder"],
    "llm-gateway.example.com": ["gpt-5.2", "claude-sonnet-5-5", "qwen3-coder"],
  };
  const host = hostOf(address);
  if (host in listed) {
    return { reached: true, status: 200, models: listed[host] };
  }
  if (host === "denied.example.com") {
    return {
      reached: true,
      status: 401,
      reason: "the endpoint did not list its models",
      message: "Incorrect API key provided",
    };
  }
  return unanswered;
}

// What a check of the MCP server at the address finds: the example's
// gateway serves a server under each path, with as many tools as the path
// has letters, but one that it does not reach and one that refuses.
function tools(address: string): Check {
  if (hostOf(address) !== "mcp.example.com") return unanswered;
  const name = new URL(address).pathname.slice(1);
  if (name === "status-page") return unanswered;
  if (name === "wiki") {
    return {
      reached: true,
      status: 200,
      reason: "the server listed no tools",
      message: "the server behind the gateway is down",
    };
  }
  return {
    reached: true,
    status: 200,
    tools: Array.from(name, (_, nth) => `${name}_${nth + 1}`),
  };
}
