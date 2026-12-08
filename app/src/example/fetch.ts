import { agents, me, spaces } from "./installation.ts";
import { accessToken, issuer, provide } from "./provider.ts";

// The example installation as a fetch: it answers the requests of the app
// as the API would, and as the identity provider that its callers sign in
// with.
export const exampleFetch: typeof fetch = async (input, init) => {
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
  return notFound("no such resource");
};

function notFound(message: string): Response {
  return Response.json({ code: "not_found", message }, { status: 404 });
}
