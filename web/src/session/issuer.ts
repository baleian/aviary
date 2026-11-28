import { UserManager } from "oidc-client-ts";
import type { Oidc } from "./settings.ts";

// An Issuer signs callers in with an OpenID Connect issuer, using the
// authorization code flow with PKCE. Requests carry the ID token, whose
// audience is the web UI's client. Tokens are kept for the tab and are gone
// when it is closed.
export interface Issuer {
  // caller returns the token of a caller who signed in before, or "".
  caller(): Promise<string>;
  // begin sends the browser to the issuer, which sends it back to the web UI
  // to end up at the path back.
  begin(back: string): Promise<void>;
  // finish completes a sign-in after the issuer sent the browser back. It
  // returns the caller's token and the path to go to, and throws if the
  // issuer did not sign the caller in.
  finish(): Promise<{ token: string; back: string }>;
  // renew returns a new token for the caller, or "" if the issuer gives none
  // and the caller has to sign in again.
  renew(): Promise<string>;
  // forget removes the caller's tokens.
  forget(): Promise<void>;
}

// openIssuer returns an Issuer for settings. After a sign-in, the issuer
// sends the browser back to after, which must be registered as a redirect
// URI of the client.
export function openIssuer(settings: Oidc, after: string): Issuer {
  const manager = new UserManager({
    authority: settings.issuer,
    client_id: settings.clientId,
    redirect_uri: after,
    scope: settings.scopes || "openid profile email",
    // Renew a token only when the API rejects it.
    automaticSilentRenew: false,
  });
  return {
    async caller() {
      return (await manager.getUser())?.id_token ?? "";
    },

    begin(back) {
      return manager.signinRedirect({ state: { back } });
    },

    async finish() {
      const user = await manager.signinRedirectCallback();
      if (!user.id_token) throw new Error("the issuer sent no ID token");
      const { back } = (user.state ?? {}) as { back?: unknown };
      const path = typeof back === "string" && /^\/(?!\/)/.test(back);
      return { token: user.id_token, back: path ? back : "/" };
    },

    async renew() {
      try {
        const user = await manager.getUser();
        // Only a refresh token renews without the caller's interaction.
        if (!user?.refresh_token) return "";
        const next = await manager.signinSilent();
        // An issuer that does not renew ID tokens returns the previous one.
        return next?.id_token && next.id_token !== user.id_token
          ? next.id_token
          : "";
      } catch {
        return "";
      }
    },

    forget() {
      return manager.removeUser();
    },
  };
}
