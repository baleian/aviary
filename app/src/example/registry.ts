// The registry of the example installation: its model providers, as the
// API registers, replaces, deletes and checks them for a space's editors.
import type {
  Check,
  Header,
  Provider,
  ProviderDraft,
  Value,
} from "../client/api.ts";
import { tell } from "./events.ts";
import { agents, id, me, providers, spaces } from "./installation.ts";

// Answers a request of the registry, or returns nothing if the request is
// for something else.
export function registry(url: URL, init?: RequestInit): Response | null {
  const method = init?.method ?? "GET";
  const asked = /^\/v1\/providers(?:\/([^/]+))?$/.exec(url.pathname);
  if (!asked) return null;
  const body = () => JSON.parse(String(init?.body)) as ProviderDraft;
  if (method === "POST" && asked[1] === "check") {
    const draft = body() as ProviderDraft & { id?: string };
    const space = providers.find((other) => other.id === draft.id)?.space;
    if (!edits(draft.space ?? space ?? "default")) return forbidden();
    return Response.json(checked(draft.url));
  }
  if (method === "POST" && !asked[1]) {
    const draft = body();
    const space = draft.space ?? "default";
    if (!spaces.some((other) => other.name === space)) {
      return refused(404, "not_found", `no space named "${space}"`);
    }
    if (!edits(space)) return forbidden();
    const invalid = refusedFor(draft, space);
    if (invalid) return invalid;
    const now = new Date().toISOString();
    const provider: Provider = {
      id: id(
        2,
        spaces.findIndex((other) => other.name === space),
        next++,
      ),
      space,
      ...kept(draft),
      created_at: now,
      updated_at: now,
    };
    providers.push(provider);
    tell(space, "provider", provider);
    return Response.json(provider, { status: 201 });
  }
  const at = providers.findIndex((other) => other.id === asked[1]);
  const provider = providers[at];
  if (!provider) return refused(404, "not_found", "no such provider");
  if (!edits(provider.space)) return forbidden();
  if (method === "GET") {
    return Response.json(provider, { headers: { etag: version(provider) } });
  }
  if (method === "PUT") {
    const match = new Headers(init?.headers).get("if-match");
    if (match && match !== "*" && match !== version(provider)) {
      return refused(
        412,
        "changed",
        "the provider was changed since it was read",
      );
    }
    const draft = body();
    const invalid = refusedFor(draft, provider.space, provider);
    if (invalid) return invalid;
    const { id, space, created_at } = provider;
    const replaced: Provider = {
      id,
      space,
      ...kept(draft),
      created_at,
      updated_at: new Date().toISOString(),
    };
    providers[at] = replaced;
    tell(space, "provider", replaced);
    return Response.json(replaced, { headers: { etag: version(replaced) } });
  }
  if (method === "DELETE") {
    if (agents.some((agent) => agent.provider === provider.id)) {
      return refused(409, "provider_in_use", "an agent uses the provider");
    }
    providers.splice(at, 1);
    tell(provider.space, "deleted", { kind: "provider", id: provider.id });
    return new Response(null, { status: 204 });
  }
  return null;
}

// Numbers the providers that are registered after those that the
// installation has.
let next = 100;

// The version of a provider, as the API tells it: when it was updated, in
// microseconds.
function version(provider: Provider): string {
  return `"${Date.parse(provider.updated_at) * 1000}"`;
}

function edits(space: string): boolean {
  return me.admin || me.roles?.[space] === "editor";
}

// The refusal of a provider that the API would not take, if it would not.
function refusedFor(
  draft: ProviderDraft,
  space: string,
  was?: Provider,
): Response | null {
  const invalid = (message: string) => refused(400, "invalid", message);
  if (!draft.name?.trim()) return invalid("a provider needs a name");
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
  const store = spaces.find((other) => other.name === space)?.secret_provider;
  for (const value of [draft.api_key, ...(draft.headers ?? [])]) {
    if (!value || !("secret" in value)) continue;
    if ("key" in value.secret && !store) {
      return invalid("the space declares no secret store");
    }
    // A stored secret goes to no other endpoint than the one that it was
    // stored for.
    if ("stored" in value.secret && was?.url !== draft.url) {
      return invalid(
        "the URL changed: give the value of each stored secret again",
      );
    }
  }
  return null;
}

// What the API keeps of a provider: its secrets are stored, and not shown
// again.
function kept(
  draft: ProviderDraft,
): Pick<Provider, "name" | "url" | "headers" | "api_key" | "auth"> {
  const stored = <Kind extends Value>(value: Kind): Kind =>
    "secret" in value && "value" in value.secret
      ? { ...value, secret: { stored: true } }
      : value;
  return {
    name: draft.name.trim(),
    url: draft.url,
    ...(draft.headers?.length && {
      headers: draft.headers.map((header): Header => stored(header)),
    }),
    ...(draft.api_key && { api_key: stored(draft.api_key) }),
    ...(draft.auth && { auth: draft.auth }),
  };
}

// What a check of the endpoint at the address finds: the example's
// endpoints list their models, one refuses to, and one is not reached.
export function checked(address: string): Check {
  let host = "";
  try {
    host = new URL(address).hostname;
  } catch {
    // Not reached.
  }
  const models: Record<string, string[]> = {
    "api.openai.com": ["gpt-5.2", "gpt-5.2-mini", "o5"],
    "api.anthropic.com": [
      "claude-haiku-5-5",
      "claude-opus-5-5",
      "claude-sonnet-5-5",
    ],
    localhost: ["coder-small", "qwen3-coder"],
    "llm-gateway.example.com": ["gpt-5.2", "claude-sonnet-5-5", "qwen3-coder"],
  };
  if (host in models) {
    return { reached: true, status: 200, models: models[host] };
  }
  if (host === "denied.example.com") {
    return {
      reached: true,
      status: 401,
      reason: "the endpoint did not list its models",
      message: "Incorrect API key provided",
    };
  }
  return {
    reached: false,
    reason: "the endpoint did not answer within 10 seconds",
  };
}

function refused(status: number, code: string, message: string): Response {
  return Response.json({ code, message }, { status });
}

function forbidden(): Response {
  return refused(
    403,
    "forbidden",
    "your role in the space does not allow this",
  );
}
