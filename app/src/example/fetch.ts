import type { Fetch } from "../platform/platform.ts";
import { converse } from "./a2a.ts";
import { type Handler, notFound, refused } from "./answer.ts";
import { listen } from "./events.ts";
import { introduce } from "./installation.ts";
import { accessToken, issuer, provide } from "./provider.ts";
import { register } from "./registry.ts";
import { attend } from "./sessions.ts";
import { upload } from "./uploads.ts";
import { browse } from "./workspace.ts";

// The areas of the API that the example installation answers, asked in
// turn.
const areas: Handler[] = [
  introduce,
  register,
  listen,
  attend,
  converse,
  upload,
  browse,
];

// The example installation as a fetch: it answers the requests of the app
// as the API would, and as the identity provider that its callers sign in
// with.
export const exampleFetch: Fetch = async (input, init) => {
  init?.signal?.throwIfAborted();
  const address = input instanceof Request ? input.url : String(input);
  const url = new URL(address, "http://example.invalid");
  const provided = await provide(url, init);
  if (provided) return provided;
  if ((init?.method ?? "GET") === "GET" && url.pathname === "/v1/auth") {
    return Response.json({
      issuers: [issuer],
      cli: { issuer, client_id: "aviary-cli" },
    });
  }
  const token = new Headers(init?.headers).get("authorization");
  if (token !== `Bearer ${accessToken}`) {
    return refused(401, "unauthenticated", "the request needs a bearer token");
  }
  for (const answer of areas) {
    const answered = await answer(url, init);
    if (answered) return answered;
  }
  return notFound("no such resource");
};
