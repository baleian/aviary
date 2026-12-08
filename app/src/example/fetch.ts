import { me, spaces } from "./installation.ts";

// The example installation as a fetch: it answers the requests of the app
// as the API would.
export const exampleFetch: typeof fetch = async (input, init) => {
  const address = input instanceof Request ? input.url : String(input);
  const { pathname } = new URL(address, "http://example.invalid");
  const method = init?.method ?? "GET";
  if (method === "GET" && pathname === "/v1/me") return Response.json(me);
  if (method === "GET" && pathname === "/v1/spaces") {
    return Response.json({ spaces });
  }
  return Response.json(
    { code: "not_found", message: "no such resource" },
    { status: 404 },
  );
};
