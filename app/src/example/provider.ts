// The identity provider of the example installation. It has no page to
// sign in at: whoever comes is the example's person.

export const issuer = "https://idp.example.com/realms/company";

export const accessToken = "example-access-token";
const refreshToken = "example-refresh-token";

const metadata = {
  issuer,
  authorization_endpoint: `${issuer}/protocol/openid-connect/auth`,
  token_endpoint: `${issuer}/protocol/openid-connect/token`,
  response_types_supported: ["code"],
  code_challenge_methods_supported: ["S256"],
};

// What a code stands for: the sign-in that it was given for.
interface Granted {
  client_id: string | null;
  redirect_uri: string | null;
  code_challenge: string | null;
}

// The address to which the provider sends back a person who came to the
// page, with a code for the client that sent them.
export function approve(page: URL): URL {
  const asked = page.searchParams;
  const granted: Granted = {
    client_id: asked.get("client_id"),
    redirect_uri: asked.get("redirect_uri"),
    code_challenge: asked.get("code_challenge"),
  };
  const back = new URL(granted.redirect_uri ?? "");
  back.searchParams.set("code", btoa(JSON.stringify(granted)));
  back.searchParams.set("state", asked.get("state") ?? "");
  return back;
}

// Answers a request to the provider as an OpenID Connect provider would,
// or with null if the request is to another address.
export async function provide(
  url: URL,
  init?: RequestInit,
): Promise<Response | null> {
  if (!url.href.startsWith(issuer)) return null;
  if (url.href === `${issuer}/.well-known/openid-configuration`) {
    return Response.json(metadata);
  }
  if (url.href !== metadata.token_endpoint || init?.method !== "POST") {
    return new Response(null, { status: 404 });
  }
  const sent = new URLSearchParams(init.body as string | URLSearchParams);
  const valid =
    sent.get("grant_type") === "refresh_token"
      ? sent.get("refresh_token") === refreshToken
      : await redeems(sent);
  if (!valid) {
    return Response.json({ error: "invalid_grant" }, { status: 400 });
  }
  return Response.json({
    access_token: accessToken,
    token_type: "Bearer",
    expires_in: 3600,
    refresh_token: refreshToken,
  });
}

// Whether the request redeems a code as the client that it was given to,
// with the verifier of its challenge.
async function redeems(sent: URLSearchParams): Promise<boolean> {
  let granted: Granted;
  try {
    granted = JSON.parse(atob(sent.get("code") ?? "")) as Granted;
  } catch {
    return false;
  }
  const verifier = new TextEncoder().encode(sent.get("code_verifier") ?? "");
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", verifier));
  const challenge = btoa(String.fromCharCode(...hash))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replaceAll("=", "");
  return (
    sent.get("grant_type") === "authorization_code" &&
    sent.get("client_id") === granted.client_id &&
    sent.get("redirect_uri") === granted.redirect_uri &&
    challenge === granted.code_challenge
  );
}
