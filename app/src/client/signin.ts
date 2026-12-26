import type * as OAuth from "oauth4webapi";
import type { Fetch, Platform, Socket } from "../platform/platform.ts";
import { Api, type Auth } from "./api.ts";

// Signs a person in to the server with an OpenID Connect identity provider:
// the authorization code flow with PKCE, as a public client. The server's
// GET /v1/auth tells whether callers sign in, and with which provider.

// The person signed out, and did not sign in again.
export class SignedOut extends Error {
  constructor() {
    super("signed out");
    this.name = "SignedOut";
  }
}

// The server gave no answer: it is down, or the device is offline.
export class Unreached extends Error {
  constructor(cause: unknown) {
    super("The server did not answer. Check your connection.", { cause });
    this.name = "Unreached";
  }
}

// Signing in failed, with why.
export class SignInError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "SignInError";
  }
}

// What the identity provider gave for a sign-in.
interface Tokens {
  access: string;
  refresh?: string;
  // When the access token expires, in milliseconds since 1970, if the
  // provider told, and when two thirds of its time are over.
  expires?: number;
  due?: number;
  // Whether the server took the access token, or one before it.
  taken: boolean;
}

// A sign-in that the person has left for the provider's page to complete.
interface Begun {
  state: string;
  verifier: string;
  // The address in the app that the person was going to.
  back: string;
}

// The OpenID Connect library. The app reads it when a sign-in needs it, and
// does without it where callers do not sign in.
type Library = typeof OAuth;
const library = (): Promise<Library> => import("oauth4webapi");

// The provider, the app as its client, and what the app asks of it.
interface Provider {
  oauth: Library;
  server: OAuth.AuthorizationServer;
  client: OAuth.Client;
  scope: string;
  // How requests reach the provider: by the platform, and without TLS only
  // to a provider that the server itself reaches so.
  options: {
    [OAuth.customFetch]: Fetch;
    [OAuth.allowInsecureRequests]: boolean;
  };
}

// The names under which the platform holds a sign-in.
const TOKENS = "aviary.tokens";
const BEGUN = "aviary.signin";
const SIGNED_OUT = "aviary.signed-out";
const REFUSED = "aviary.refused";

export class SignIn {
  readonly #platform: Platform;
  readonly #lost: () => void;
  #asked?: Promise<Auth>;
  #found?: Promise<Provider>;
  #finishing?: Promise<string>;
  #renewing?: Promise<boolean>;
  // When the app asks next whether the person has work, and whether it does so
  // now.
  #attending?: ReturnType<typeof setTimeout>;
  #asking = false;

  // lost is called when the server refuses the person's token and it cannot
  // be renewed: the person is then no longer signed in.
  constructor(platform: Platform, lost: () => void) {
    this.#platform = platform;
    this.#lost = lost;
  }

  // Whether a person is signed in.
  get signedIn(): boolean {
    return this.#tokens() !== null;
  }

  // Resolves once requests reach the server as the caller: at once where
  // callers do not sign in, or where the person has signed in. Otherwise the
  // person signs in at the identity provider, to come back to the address
  // back in the app: the app leaves for the provider's page, and this does
  // not resolve. After a person signed out it rejects with SignedOut, until
  // begin has them sign in again.
  async ready(back: string): Promise<void> {
    const auth = await this.#ask();
    if (auth.issuers.length === 0) return;
    const tokens = this.#tokens();
    if (tokens && !expired(tokens)) {
      // A window that was loaded again has the token from before.
      if (this.#attending === undefined) this.#attend();
      return;
    }
    if (tokens && (await this.#renew())) return;
    const secrets = this.#platform.secrets;
    if (secrets.read(REFUSED)) {
      secrets.write(REFUSED, null);
      throw new SignInError(
        "The server did not take the token of the identity provider.",
      );
    }
    if (secrets.read(SIGNED_OUT)) throw new SignedOut();
    return this.begin(back);
  }

  // Has the person sign in at the identity provider, again even if the
  // provider still knows them, to come back to the address back in the app.
  // The app leaves for the provider's page, so this does not resolve.
  async begin(back: string, again = false): Promise<never> {
    const { oauth, server, client, scope } = await this.#find();
    if (!server.authorization_endpoint) {
      throw new SignInError("The identity provider has no page to sign in at.");
    }
    const begun: Begun = {
      state: oauth.generateRandomState(),
      verifier: oauth.generateRandomCodeVerifier(),
      back,
    };
    const url = new URL(server.authorization_endpoint);
    url.searchParams.set("response_type", "code");
    url.searchParams.set("client_id", client.client_id);
    url.searchParams.set("redirect_uri", this.#platform.redirectUri);
    url.searchParams.set("scope", scope);
    url.searchParams.set("state", begun.state);
    url.searchParams.set("code_challenge_method", "S256");
    url.searchParams.set(
      "code_challenge",
      await oauth.calculatePKCECodeChallenge(begun.verifier),
    );
    if (again) url.searchParams.set("prompt", "login");
    const secrets = this.#platform.secrets;
    secrets.write(BEGUN, JSON.stringify(begun));
    secrets.write(SIGNED_OUT, null);
    this.#platform.leave(url);
    return new Promise<never>(() => {});
  }

  // Completes the sign-in with what the identity provider sent the person
  // back with, and resolves with the address in the app that they were
  // going to. Those who ask while it completes get the one answer: the
  // provider takes a code once.
  finish(returned: URLSearchParams): Promise<string> {
    return (this.#finishing ??= this.#finish(returned).finally(() => {
      this.#finishing = undefined;
    }));
  }

  async #finish(returned: URLSearchParams): Promise<string> {
    const secrets = this.#platform.secrets;
    const begun = parse<Begun>(secrets.read(BEGUN));
    if (typeof begun?.state !== "string") {
      throw new SignInError("No sign-in was begun in this window.");
    }
    secrets.write(BEGUN, null);
    const { oauth, server, client, options } = await this.#find();
    try {
      const response = await oauth.authorizationCodeGrantRequest(
        server,
        client,
        oauth.None(),
        oauth.validateAuthResponse(server, client, returned, begun.state),
        this.#platform.redirectUri,
        begun.verifier,
        options,
      );
      this.#keep(
        await oauth.processAuthorizationCodeResponse(server, client, response),
        { taken: false },
      );
    } catch (error) {
      throw refusal(oauth, error);
    }
    // Only to an address in the app.
    return /^\/(?!\/)/.test(begun.back) ? begun.back : "/";
  }

  // Forgets the sign-in.
  signOut() {
    this.#platform.secrets.write(TOKENS, null);
    this.#platform.secrets.write(SIGNED_OUT, "1");
  }

  // Sends a request to the server as the person who signed in: with their
  // token, which it renews when it expired or the server refuses it. Where
  // no one is signed in it sends the request as it is.
  readonly fetch: Fetch = async (input, init) => {
    let tokens = await this.#fresh();
    if (!tokens) return this.#reach(input, init);
    let response = await this.#send(input, init, tokens);
    if (response.status === 401 && (await this.#renew())) {
      tokens = this.#tokens() ?? tokens;
      response = await this.#send(input, init, tokens);
    }
    const secrets = this.#platform.secrets;
    if (response.status === 401) {
      // A token that the server never took would be refused again after
      // another sign-in: ready says so in place of signing in again.
      secrets.write(TOKENS, null);
      if (!tokens.taken) secrets.write(REFUSED, "1");
      this.#lost();
    } else if (!tokens.taken) {
      // Those of now: they can have been renewed meanwhile, or forgotten.
      const now = this.#tokens();
      if (now) {
        secrets.write(TOKENS, JSON.stringify({ ...now, taken: true }));
      }
    }
    // What a person does can begin work.
    if (init?.method && init.method !== "GET") this.#attend();
    return response;
  };

  // Opens a socket to the server as the person who signed in. A socket
  // has no header for their token, so the token is among the protocols
  // that the socket offers, as Kubernetes' clients offer theirs. Where no
  // one is signed in the socket offers only the protocols.
  readonly socket = async (
    address: string,
    protocols: string[],
  ): Promise<Socket> => {
    const tokens = await this.#fresh();
    return this.#platform.socket(
      address,
      tokens
        ? [...protocols, bearerProtocol + base64url(tokens.access)]
        : protocols,
    );
  };

  #send(
    input: RequestInfo | URL,
    init: RequestInit | undefined,
    tokens: Tokens,
  ) {
    const headers = new Headers(init?.headers);
    headers.set("authorization", `Bearer ${tokens.access}`);
    return this.#reach(input, { ...init, headers });
  }

  // What fetch itself says of a server that it does not reach is for no
  // person, and is another thing in each browser.
  readonly #reach: Fetch = async (input, init) => {
    try {
      return await this.#platform.fetch(input, init);
    } catch (error) {
      throw error instanceof TypeError ? new Unreached(error) : error;
    }
  };

  // The person's tokens, renewed first if they have expired, or null if no
  // one is signed in.
  async #fresh(): Promise<Tokens | null> {
    const tokens = this.#tokens();
    if (!tokens || !expired(tokens)) return tokens;
    return (await this.#renew()) ? this.#tokens() : null;
  }

  // Work goes on as the person for as long as the server has a token of
  // theirs, but a window that no one sees sends no requests, and one that is
  // seen may send none for minutes. So once two thirds of the token's time are
  // over, the app asks the server whether the person has work, and renews the
  // token ahead only then: a provider can take that for a sign that the person
  // is there. A browser lets a window that no one sees act once a minute,
  // which is soon enough for a token that lasts five.
  #attend(ms?: number) {
    clearTimeout(this.#attending);
    const due = this.#tokens()?.due;
    if (due === undefined) return;
    this.#attending = setTimeout(
      () => void this.#renewForWork(),
      // The most that a timer takes. The app then asks too early.
      Math.min(Math.max(ms ?? due - Date.now(), 1000), 2 ** 31 - 1),
    );
  }

  async #renewForWork() {
    if (!this.signedIn) return;
    const server = new Api(this.#platform.server, this.fetch);
    this.#asking = true;
    try {
      const { working } = await server.me();
      // It asks again once the person does something, or a request of theirs
      // renews the token.
      if (!working) return;
      if (Date.now() >= (this.#tokens()?.due ?? Infinity)) {
        if (!(await this.#renew())) return;
        // This brings the server the new one.
        await server.me();
      }
      this.#attend();
    } catch {
      this.#attend(30_000);
    } finally {
      this.#asking = false;
    }
  }

  #tokens(): Tokens | null {
    const tokens = parse<Tokens>(this.#platform.secrets.read(TOKENS));
    return typeof tokens?.access === "string" ? tokens : null;
  }

  #keep(
    granted: OAuth.TokenEndpointResponse,
    { taken, refresh }: { taken: boolean; refresh?: string },
  ) {
    const tokens: Tokens = {
      access: granted.access_token,
      refresh: granted.refresh_token ?? refresh,
      taken,
    };
    if (granted.expires_in !== undefined) {
      const lasts = granted.expires_in * 1000;
      tokens.expires = Date.now() + lasts;
      if (tokens.refresh) tokens.due = Date.now() + (lasts * 2) / 3;
    }
    this.#platform.secrets.write(TOKENS, JSON.stringify(tokens));
    // What is asked now tells whether to ask again.
    if (!this.#asking) this.#attend();
  }

  // How callers sign in, as the server tells. A failure is asked again.
  #ask(): Promise<Auth> {
    return (this.#asked ??= new Api(this.#platform.server, this.#reach)
      .auth()
      .catch((error: unknown) => {
        this.#asked = undefined;
        throw error;
      }));
  }

  #find(): Promise<Provider> {
    return (this.#found ??= this.#discover().catch((error: unknown) => {
      this.#found = undefined;
      throw error;
    }));
  }

  // The provider is that of the client which the server names for
  // command-line tools, or the first that it takes tokens of. The app asks
  // for the scopes of that client, but not for a token that outlives the
  // person's session with the provider.
  async #discover(): Promise<Provider> {
    const auth = await this.#ask();
    const named = await this.#platform.client();
    const issuer = auth.cli?.issuer ?? auth.issuers[0];
    const id = named?.client_id ?? auth.cli?.client_id;
    if (!issuer || !id) {
      throw new SignInError("The server names no client to sign in with.");
    }
    const url = new URL(issuer);
    const oauth = await library();
    const options = {
      [oauth.customFetch]: this.#platform.fetch,
      [oauth.allowInsecureRequests]: url.protocol === "http:",
    };
    try {
      const response = await oauth.discoveryRequest(url, options);
      return {
        oauth,
        server: await oauth.processDiscoveryResponse(url, response),
        client: { client_id: id },
        scope: (auth.cli?.scopes ?? ["openid"])
          .filter((scope) => scope !== "offline_access")
          .join(" "),
        options,
      };
    } catch (error) {
      throw refusal(oauth, error);
    }
  }

  // Renews the access token with the refresh token, and tells whether it
  // did. Requests that find the token expired at once renew it once.
  #renew(): Promise<boolean> {
    return (this.#renewing ??= this.#refresh().finally(() => {
      this.#renewing = undefined;
    }));
  }

  async #refresh(): Promise<boolean> {
    const tokens = this.#tokens();
    if (tokens?.refresh) {
      const { oauth, server, client, options } = await this.#find();
      try {
        const response = await oauth.refreshTokenGrantRequest(
          server,
          client,
          oauth.None(),
          tokens.refresh,
          options,
        );
        const granted = await oauth.processRefreshTokenResponse(
          server,
          client,
          response,
        );
        // The person can have signed out meanwhile.
        const now = this.#tokens();
        if (now?.access === tokens.access) this.#keep(granted, now);
        return this.signedIn;
      } catch (error) {
        // The provider not being reached, or being too busy, leaves the
        // sign-in as it is.
        if (
          !(error instanceof oauth.ResponseBodyError) ||
          error.status === 429
        ) {
          throw refusal(oauth, error);
        }
      }
    }
    // What is left of a token can still be used.
    if (!tokens || expired(tokens)) {
      this.#platform.secrets.write(TOKENS, null);
    }
    return false;
  }
}

// What begins the protocol that a socket offers to tell its token.
const bearerProtocol = "base64url.bearer.authorization.k8s.io.";

// The text in base64url, without padding.
function base64url(text: string): string {
  const bytes = new TextEncoder().encode(text);
  return btoa(String.fromCodePoint(...bytes))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}

// A little before the token expires, for the time that a request takes.
function expired(tokens: Tokens): boolean {
  return tokens.expires !== undefined && Date.now() > tokens.expires - 30_000;
}

function parse<T>(text: string | null): T | null {
  if (text === null) return null;
  try {
    return JSON.parse(text) as T;
  } catch {
    return null;
  }
}

// Why the identity provider did not sign the person in, for them to read.
function refusal(oauth: Library, error: unknown): SignInError {
  if (error instanceof SignInError) return error;
  if (
    error instanceof oauth.AuthorizationResponseError ||
    error instanceof oauth.ResponseBodyError
  ) {
    const said = error.error_description ?? error.error;
    return new SignInError(`The identity provider refused: ${said}`);
  }
  const why = error instanceof Error ? error.message : String(error);
  return new SignInError(`The identity provider was not reached: ${why}`);
}
