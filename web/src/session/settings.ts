// Settings are the installation's settings for the web UI, read from
// /config.json at the web UI's origin before the screens render.
export interface Settings {
  // The API's URL if it is at another origin, such as
  // https://api.example.com. The API must allow the web UI's origin.
  api?: string;
  // The OpenID Connect issuer that signs callers in, and the web UI's client
  // there. Without them, nobody signs in.
  oidc?: Oidc;
}

export interface Oidc {
  issuer: string;
  clientId: string;
  // The scopes to request from the issuer, separated by spaces.
  scopes?: string;
}

// readSettings returns the installation's settings, or empty settings if
// none are served.
export async function readSettings(): Promise<Settings> {
  try {
    const response = await fetch("/config.json", { cache: "no-store" });
    const { api, oidc } = ((await response.json()) ?? {}) as Settings;
    const settings: Settings = {};
    if (api) settings.api = api.replace(/\/+$/, "");
    if (oidc?.issuer && oidc.clientId) settings.oidc = oidc;
    return settings;
  } catch {
    // No response, or one that is not JSON, such as the page that a server
    // sends for every unknown path.
    return {};
  }
}
