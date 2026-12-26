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
// of its number, which it takes in place of the one before and only once. The
// server takes the tokens that takes says it does.
function world({
  auth = { issuers: [issuer], cli: { issuer, client_id: "aviary-cli" } },
  takes = () => true,
  lifetime = 3600,
  works = () => false,
  first = () => undefined,
  gives = () => ({}),
}: {
  auth?: object;
  takes?: (token: string) => boolean;
  lifetime?: number;
  // Whether the person has work that goes on.
  works?: () => boolean;
  // What comes before the answer from an address: it can take a while, not
  // come at all, or be another one.
  first?: (url: string) => Promise<unknown> | Response | undefined;
  // What the provider answers otherwise, the first time and later.
  gives?: (n: number) => { expires_in?: undefined; refresh_token?: undefined };
} = {}) {
  let given = 0;
  let refresh: unknown;
  const grants: URLSearchParams[] = [];
  const sent: (string | null)[] = [];
  const sockets: string[][] = [];
  const left: URL[] = [];
  let lost = 0;
  const grant = () => {
    const answer = {
      access_token: `access-${++given}`,
      token_type: "Bearer",
      expires_in: lifetime,
      refresh_token: `refresh-${given}`,
      ...gives(given),
    };
    refresh = answer.refresh_token ?? refresh;
    return Response.json(answer);
  };
  const fetch: typeof globalThis.fetch = async (input, init) => {
    const url = String(input);
    const instead = await first(url);
    if (instead instanceof Response) return instead;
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
      return asked.get("grant_type") === "refresh_token" &&
        asked.get("refresh_token") !== refresh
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
      ? Response.json({ kind: "person", admin: false, working: works() })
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
  const renewed = () =>
    grants.filter((asked) => asked.get("grant_type") === "refresh_token")
      .length;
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
    renewed,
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

// Has time go by for a window that no one uses.
const real = globalThis.setTimeout;
async function pass(seconds: number) {
  await vi.advanceTimersByTimeAsync(seconds * 1000);
  // What came with it ends by itself.
  for (let n = 0; n < 20; n++) await new Promise((done) => real(done));
}
const held = () =>
  vi.useFakeTimers({ toFake: ["Date", "setTimeout", "clearTimeout"] });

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

test("renews the token ahead while work of the person's goes on, and brings it to the server", async () => {
  held();
  const w = world({ lifetime: 300, works: () => true });
  await signedIn(w);
  await pass(199);
  expect(w.sent).toEqual([]);
  await pass(2);
  // The server is asked, and then has the new token.
  expect(w.sent).toEqual(["Bearer access-1", "Bearer access-2"]);
  await pass(200);
  expect(w.sent.slice(2)).toEqual(["Bearer access-2", "Bearer access-3"]);
  expect(w.grants.map((asked) => asked.get("refresh_token"))).toEqual([
    null,
    "refresh-1",
    "refresh-2",
  ]);
});

test("goes on with the refresh token when the provider gives no new one", async () => {
  held();
  const w = world({
    lifetime: 300,
    works: () => true,
    gives: (n) => (n > 1 ? { refresh_token: undefined } : {}),
  });
  await signedIn(w);
  await pass(402);
  expect(w.grants.map((asked) => asked.get("refresh_token"))).toEqual([
    null,
    "refresh-1",
    "refresh-1",
  ]);
  expect(w.sent.at(-1)).toBe("Bearer access-3");
});

test("does not renew ahead what the provider gives no way or no time to renew", async () => {
  held();
  for (const without of ["expires_in", "refresh_token"]) {
    const w = world({
      lifetime: 300,
      works: () => true,
      gives: () => ({ [without]: undefined }),
    });
    const signIn = await signedIn(w);
    await pass(260);
    expect(w.sent).toEqual([]);
    await signIn.fetch(`${server}/v1/spaces`);
    expect(w.sent).toEqual(["Bearer access-1"]);
  }
});

test("does not renew the token ahead for a person without work", async () => {
  held();
  const w = world({ lifetime: 300 });
  const signIn = await signedIn(w);
  await pass(3600);
  expect(w.sent).toEqual(["Bearer access-1"]);
  expect(w.renewed()).toBe(0);
  // A person who is back goes on as ever.
  await signIn.fetch(`${server}/v1/spaces`);
  expect(w.sent.slice(1)).toEqual(["Bearer access-2"]);
});

test("asks again whether there is work once the person does something", async () => {
  held();
  let works = false;
  const w = world({ lifetime: 300, works: () => works });
  const signIn = await signedIn(w);
  await pass(250);
  expect(w.sent).toEqual(["Bearer access-1"]);
  works = true;
  await signIn.fetch(`${server}/a2a/agents/a/message:stream`, {
    method: "POST",
  });
  await pass(2);
  expect(w.sent.slice(1)).toEqual([
    "Bearer access-1",
    "Bearer access-1",
    "Bearer access-2",
  ]);
});

test("asks as soon as the computer is awake again, but only once without work", async () => {
  held();
  let works = false;
  const w = world({ lifetime: 300, works: () => works });
  const signIn = await signedIn(w);
  await pass(100);
  // Asleep, no timer goes on.
  vi.setSystemTime(Date.now() + 3600_000);
  await pass(3600);
  expect(w.sent).toEqual(["Bearer access-2"]);
  expect(w.renewed()).toBe(1);
  // What the person begins now goes on beyond their token.
  await signIn.fetch(`${server}/v1/spaces`);
  works = true;
  await signIn.fetch(`${server}/a2a/agents/a/message:stream`, {
    method: "POST",
  });
  w.sent.length = 0;
  await pass(201);
  expect(w.sent).toEqual(["Bearer access-3", "Bearer access-4"]);
});

test("renews once when the computer is awake again and the work went on", async () => {
  held();
  const w = world({ lifetime: 300, works: () => true });
  await signedIn(w);
  await pass(100);
  vi.setSystemTime(Date.now() + 3600_000);
  await pass(101);
  expect(w.sent).toEqual(["Bearer access-2"]);
  await pass(201);
  expect(w.sent.slice(1)).toEqual(["Bearer access-2", "Bearer access-3"]);
});

test("tries again to renew ahead when the server or the provider was not reached", async () => {
  held();
  let down = `${server}/v1/me`;
  const w = world({
    lifetime: 300,
    works: () => true,
    first: (url) =>
      url === down ? Promise.reject(new TypeError("no network")) : undefined,
  });
  await signedIn(w);
  await pass(201);
  expect(w.sent).toEqual([]);
  down = `${issuer}/token`;
  await pass(30);
  expect(w.sent).toEqual(["Bearer access-1"]);
  expect(w.renewed()).toBe(0);
  down = "";
  await pass(30);
  expect(w.sent).toEqual([
    "Bearer access-1",
    "Bearer access-1",
    "Bearer access-2",
  ]);
  // The new one counts from when it came.
  await pass(198);
  expect(w.renewed()).toBe(1);
  await pass(2);
  expect(w.renewed()).toBe(2);
});

test("tries again to renew ahead when the provider is too busy for it", async () => {
  held();
  let busy = true;
  const w = world({
    lifetime: 300,
    works: () => true,
    first: (url) =>
      busy && url === `${issuer}/token`
        ? Response.json({ error: "temporarily_unavailable" }, { status: 429 })
        : undefined,
  });
  busy = false;
  const signIn = await signedIn(w);
  busy = true;
  await pass(201);
  expect(w.sent).toEqual(["Bearer access-1"]);
  busy = false;
  await pass(30);
  expect(w.sent.slice(1)).toEqual(["Bearer access-1", "Bearer access-2"]);
  // Nor does a person whose token has expired sign in again for that.
  busy = true;
  await expect(async () => {
    await pass(3600);
    await signIn.fetch(`${server}/v1/spaces`);
  }).rejects.toThrow("The identity provider refused");
  expect(signIn.signedIn).toBe(true);
  busy = false;
  expect((await signIn.fetch(`${server}/v1/spaces`)).status).toBe(200);
});

test("asks at its time for a token that lasts for months or for no time at all", async () => {
  held();
  const long = world({ lifetime: 60 * 86400, works: () => true });
  await signedIn(long);
  await pass(3600);
  expect(long.sent).toEqual([]);
  vi.clearAllTimers();

  const none = world({ lifetime: 0, works: () => true });
  await signedIn(none);
  await pass(10);
  expect(none.sent.length).toBeGreaterThan(0);
  expect(none.sent.length).toBeLessThanOrEqual(20);
});

test("goes on with what is left of a token that the provider does not renew", async () => {
  held();
  const w = world({ lifetime: 300, works: () => true });
  const signIn = await signedIn(w);
  const tokens = w.platform.secrets.read("aviary.tokens")!;
  w.platform.secrets.write(
    "aviary.tokens",
    tokens.replace("refresh-1", "revoked"),
  );
  await pass(260);
  expect(w.renewed()).toBe(1);
  await signIn.fetch(`${server}/v1/spaces`);
  expect(w.sent).toEqual(["Bearer access-1", "Bearer access-1"]);
  expect(w.lost()).toBe(0);
  // The person signs in again once it has expired.
  await pass(60);
  void signIn.ready("/s/default/agents");
  await vi.waitFor(() => expect(w.left).toHaveLength(2));
  expect(signIn.signedIn).toBe(false);
});

test("stays signed out when what was asked before comes in later", async () => {
  held();
  for (const slow of [`${issuer}/token`, `${server}/v1/me`]) {
    let answered = Promise.resolve();
    const w = world({
      lifetime: 300,
      works: () => true,
      first: (url) => (url === slow ? answered : undefined),
    });
    const signIn = await signedIn(w);
    let answer = () => {};
    answered = new Promise((done) => (answer = done));
    // The app renews the token, or has the server take it for the first time.
    await pass(201);
    signIn.signOut();
    answer();
    await pass(3600);
    expect(signIn.signedIn).toBe(false);
    expect(w.sent.length).toBeLessThanOrEqual(1);
  }
});

test("goes on with the newer token when the first request ends after it was renewed", async () => {
  held();
  let answered = Promise.resolve();
  const w = world({
    lifetime: 60,
    first: (url) => (url === `${server}/v1/slow` ? answered : undefined),
  });
  const signIn = await signedIn(w);
  let answer = () => {};
  answered = new Promise((done) => (answer = done));
  const slow = signIn.fetch(`${server}/v1/slow`);
  await pass(35);
  await signIn.fetch(`${server}/v1/spaces`);
  answer();
  await slow;
  await signIn.fetch(`${server}/v1/spaces`);
  expect(w.sent).toEqual([
    "Bearer access-2",
    "Bearer access-1",
    "Bearer access-2",
  ]);
});

test("asks nothing for a person who signed out", async () => {
  held();
  const w = world({ lifetime: 300, works: () => true });
  (await signedIn(w)).signOut();
  await pass(3600);
  expect(w.sent).toEqual([]);
});

test("renews the token ahead in a window that was loaded again", async () => {
  held();
  const w = world({ lifetime: 300, works: () => true });
  await signedIn(w);
  // The timers of the page before end with it.
  vi.clearAllTimers();
  await pass(100);
  const loaded = w.signIn();
  await loaded.ready("/s/default/agents");
  await loaded.ready("/s/default/sessions");
  await pass(99);
  expect(w.sent).toEqual([]);
  await pass(2);
  expect(w.sent).toEqual(["Bearer access-1", "Bearer access-2"]);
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
