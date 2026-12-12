// @vitest-environment node
import { afterEach, expect, test, vi } from "vitest";
import type { Platform, Socket, Store } from "../platform/platform.ts";
import { SignedOut, SignIn, SignInError } from "./signin.ts";

const issuer = "https://idp.test/realms/company";
const server = "https://aviary.test";

function store(): Store {
  const kept = new Map<string, string>();
  return {
    read: (name) => kept.get(name) ?? null,
    write: (name, text) =>
      void (text === null ? kept.delete(name) : kept.set(name, text)),
  };
}

// A server whose callers sign in with a provider, and the provider: it
// gives the tokens access-1, access-2 and so on, each with a refresh token
// of its number, and the server takes the tokens that takes says it does.
function world({
  auth = { issuers: [issuer], cli: { issuer, client_id: "aviary-cli" } },
  takes = () => true,
  lifetime = 3600,
}: {
  auth?: object;
  takes?: (token: string) => boolean;
  lifetime?: number;
} = {}) {
  let given = 0;
  const grants: URLSearchParams[] = [];
  const sent: (string | null)[] = [];
  const sockets: string[][] = [];
  const left: URL[] = [];
  let lost = 0;
  const grant = () =>
    Response.json({
      access_token: `access-${++given}`,
      token_type: "Bearer",
      expires_in: lifetime,
      refresh_token: `refresh-${given}`,
    });
  const fetch: typeof globalThis.fetch = async (input, init) => {
    const url = String(input);
    if (url === `${issuer}/.well-known/openid-configuration`) {
      return Response.json({
        issuer,
        authorization_endpoint: `${issuer}/auth`,
        token_endpoint: `${issuer}/token`,
        response_types_supported: ["code"],
      });
    }
    if (url === `${issuer}/token`) {
      const asked = new URLSearchParams(init?.body as URLSearchParams);
      grants.push(asked);
      return asked.get("refresh_token") === "revoked"
        ? Response.json({ error: "invalid_grant" }, { status: 400 })
        : grant();
    }
    if (url === `${server}/v1/auth`) return Response.json(auth);
    const token = new Headers(init?.headers).get("authorization");
    sent.push(token);
    const taken =
      auth && "issuers" in auth && (auth.issuers as string[]).length === 0
        ? true
        : token !== null && takes(token.replace("Bearer ", ""));
    return taken
      ? Response.json({ ok: true })
      : Response.json(
          { code: "unauthenticated", message: "no token" },
          { status: 401 },
        );
  };
  const platform: Platform = {
    server,
    fetch,
    // The protocols that each socket offered.
    socket: (_address, protocols) => {
      sockets.push(protocols);
      return {} as Socket;
    },
    settings: store(),
    secrets: store(),
    drafts: store(),
    client: async () => null,
    redirectUri: "https://app.test/callback",
    leave: (url) => void left.push(url),
  };
  const signIn = () => new SignIn(platform, () => void lost++);
  // The provider sends back the person who left last, with a code.
  const returned = () =>
    new URLSearchParams({
      code: "the-code",
      state: left.at(-1)!.searchParams.get("state")!,
    });
  return {
    platform,
    signIn,
    grants,
    sent,
    sockets,
    left,
    returned,
    lost: () => lost,
  };
}

// Signs the person in, as the app does across the provider's page.
async function signedIn(w: ReturnType<typeof world>) {
  void w.signIn().ready("/s/default/agents");
  await vi.waitFor(() => expect(w.left).toHaveLength(1));
  const signIn = w.signIn();
  expect(await signIn.finish(w.returned())).toBe("/s/default/agents");
  return signIn;
}

afterEach(() => void vi.useRealTimers());

test("sends requests as they are where callers do not sign in", async () => {
  const w = world({ auth: { issuers: [] } });
  const signIn = w.signIn();
  await signIn.ready("/");
  expect(signIn.signedIn).toBe(false);
  await signIn.fetch(`${server}/v1/me`);
  expect(w.sent).toEqual([null]);
  expect(w.left).toEqual([]);
});

test("has the person sign in with the client that the server names", async () => {
  const w = world();
  const signIn = await signedIn(w);
  const page = w.left[0]!;
  expect(page.origin + page.pathname).toBe(`${issuer}/auth`);
  expect(Object.fromEntries(page.searchParams)).toMatchObject({
    response_type: "code",
    client_id: "aviary-cli",
    redirect_uri: "https://app.test/callback",
    scope: "openid",
    code_challenge_method: "S256",
  });
  expect(page.searchParams.has("prompt")).toBe(false);

  // The code is redeemed with the verifier of the challenge.
  const redeemed = w.grants[0]!;
  expect(Object.fromEntries(redeemed)).toMatchObject({
    grant_type: "authorization_code",
    code: "the-code",
    client_id: "aviary-cli",
    redirect_uri: "https://app.test/callback",
  });
  const verifier = new TextEncoder().encode(redeemed.get("code_verifier")!);
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", verifier));
  const challenge = btoa(String.fromCharCode(...hash))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replaceAll("=", "");
  expect(challenge).toBe(page.searchParams.get("code_challenge"));

  expect(signIn.signedIn).toBe(true);
  await signIn.ready("/");
  await signIn.fetch(`${server}/v1/me`, { headers: { accept: "text/plain" } });
  expect(w.sent).toEqual(["Bearer access-1"]);
  expect(w.left).toHaveLength(1);
});

test("signs in with the client that the platform names, and the scopes of the server's", async () => {
  const w = world({
    auth: {
      issuers: [issuer],
      cli: {
        issuer,
        client_id: "aviary-cli",
        scopes: ["openid", "api://aviary/.default", "offline_access"],
      },
    },
  });
  w.platform.client = async () => ({ client_id: "aviary-app" });
  await signedIn(w);
  expect(Object.fromEntries(w.left[0]!.searchParams)).toMatchObject({
    client_id: "aviary-app",
    scope: "openid api://aviary/.default",
  });
});

test("renews a token that has expired", async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  const w = world({ lifetime: 60 });
  const signIn = await signedIn(w);
  vi.advanceTimersByTime(45_000);
  // Requests that find it expired at once renew it once.
  await Promise.all([
    signIn.fetch(`${server}/v1/me`),
    signIn.fetch(`${server}/v1/spaces`),
  ]);
  expect(w.sent).toEqual(["Bearer access-2", "Bearer access-2"]);
  expect(w.grants.map((grant) => grant.get("grant_type"))).toEqual([
    "authorization_code",
    "refresh_token",
  ]);
  expect(w.grants[1]!.get("refresh_token")).toBe("refresh-1");
});

test("offers the person's token among the protocols of a socket, which has no header for it", async () => {
  vi.useFakeTimers({ toFake: ["Date"] });
  const w = world({ lifetime: 60 });
  const signIn = await signedIn(w);
  const address = "wss://aviary.test/v1/sessions/s/exec";
  await signIn.socket(address, ["v5.channel.k8s.io"]);
  // In base64url without padding, as Kubernetes' clients offer theirs.
  const offered = (token: string) =>
    `base64url.bearer.authorization.k8s.io.${btoa(token).replace(/=+$/, "")}`;
  expect(w.sockets).toEqual([["v5.channel.k8s.io", offered("access-1")]]);
  // A token that has expired is renewed first.
  vi.advanceTimersByTime(45_000);
  await signIn.socket(address, ["v5.channel.k8s.io"]);
  expect(w.sockets[1]).toEqual(["v5.channel.k8s.io", offered("access-2")]);

  // Where no one signs in, a socket offers its protocols alone.
  const open = world({ auth: { issuers: [] } });
  await open.signIn().socket(address, ["v5.channel.k8s.io"]);
  expect(open.sockets).toEqual([["v5.channel.k8s.io"]]);
});

test("renews a token that the server refuses", async () => {
  const w = world({ takes: (token) => token !== "access-1" });
  const signIn = await signedIn(w);
  const response = await signIn.fetch(`${server}/v1/me`);
  expect(response.status).toBe(200);
  expect(w.sent).toEqual(["Bearer access-1", "Bearer access-2"]);
  expect(w.lost()).toBe(0);
});

test("has the person sign in again when the server takes their token no longer", async () => {
  let revoked = false;
  const w = world({ takes: () => !revoked });
  const signIn = await signedIn(w);
  expect((await signIn.fetch(`${server}/v1/me`)).status).toBe(200);
  revoked = true;
  expect((await signIn.fetch(`${server}/v1/me`)).status).toBe(401);
  expect(w.lost()).toBe(1);
  expect(signIn.signedIn).toBe(false);
  void signIn.ready("/s/default/agents");
  await vi.waitFor(() => expect(w.left).toHaveLength(2));
});

test("does not sign in over and over with a token that the server never takes", async () => {
  const w = world({ takes: () => false });
  const signIn = await signedIn(w);
  expect((await signIn.fetch(`${server}/v1/me`)).status).toBe(401);
  expect(w.lost()).toBe(1);
  await expect(signIn.ready("/")).rejects.toThrow(SignInError);
  expect(w.left).toHaveLength(1);
  // The person may try again.
  void signIn.ready("/");
  await vi.waitFor(() => expect(w.left).toHaveLength(2));
});

test("stays signed out until the person signs in again", async () => {
  const w = world();
  const signIn = await signedIn(w);
  signIn.signOut();
  expect(signIn.signedIn).toBe(false);
  await expect(signIn.ready("/")).rejects.toThrow(SignedOut);
  await expect(w.signIn().ready("/")).rejects.toThrow(SignedOut);
  expect(w.left).toHaveLength(1);
  // The provider asks who they are, even if it still knows.
  void signIn.begin("/", true);
  await vi.waitFor(() => expect(w.left).toHaveLength(2));
  expect(w.left[1]!.searchParams.get("prompt")).toBe("login");
  expect(await w.signIn().finish(w.returned())).toBe("/");
});

test("says why the provider did not sign the person in", async () => {
  const w = world();
  void w.signIn().ready("/");
  await vi.waitFor(() => expect(w.left).toHaveLength(1));
  const refused = new URLSearchParams({
    error: "access_denied",
    error_description: "the person is not allowed here",
    state: w.left[0]!.searchParams.get("state")!,
  });
  await expect(w.signIn().finish(refused)).rejects.toThrow(
    "The identity provider refused: the person is not allowed here",
  );
  // What the provider sends back completes one sign-in.
  await expect(w.signIn().finish(w.returned())).rejects.toThrow(
    "No sign-in was begun in this window.",
  );
});

test("says that the server names no client to sign in with", async () => {
  const w = world({ auth: { issuers: [issuer] } });
  await expect(w.signIn().ready("/")).rejects.toThrow(
    "The server names no client to sign in with.",
  );
});
