---
title: Web UI
description: How to install the web UI next to the API, and how it signs callers in.
---

The web UI is a client of the API that runs in the browser.
[The web UI](../use/web-ui.md) describes its screens.

The chart does not install it. Its image, built from `images/web`, is a web
server with the web UI's files, configured through these environment
variables:

| Variable | Description |
| --- | --- |
| `AVIARY_API` | The API to which the server passes requests under `/v1` and `/a2a`, such as `http://aviary-supervisor.aviary-system`. Empty by default: the server then serves only the web UI. |
| `AVIARY_PUBLIC_API` | The address at which the browser calls the API, if it is not the web UI's address, such as `https://api.example.com`. Empty by default. |
| `AVIARY_OIDC_ISSUER`, `AVIARY_OIDC_CLIENT_ID` | The OpenID Connect issuer and client with which the web UI signs callers in. Empty by default, for an API without an identity provider: nobody signs in. |
| `AVIARY_OIDC_SCOPES` | The scopes that the web UI requests from the issuer, separated by spaces. Default `openid profile email`. |
| `AVIARY_REMOTE_IMAGES` | Whether the web UI loads the images that agents show from other sites, over HTTPS: `true` or `false`. Default `true`. Such a site sees who reads the conversation, and an image's address can carry whatever an agent puts into it. With `false`, the web UI shows only images from its own address and from messages, and shows the others as missing. |

The browser can reach the API in three ways:

- **Through the web server.** Set `AVIARY_API` and expose the web server:
  the API is under `/v1` and `/a2a` at the web UI's address. The server
  tells the API the host that each request named, so an agent's
  [card](../reference/api/a2a.md#read-the-card-of-an-agent) names the web
  UI's address unless `supervisor.url` is set. `make web` installs the
  web UI this way in the local cluster, from `hack/kind/web.yaml`.
- **Through a proxy in front of both.** Leave `AVIARY_API` empty, and have a
  proxy or an ingress route `/v1/` and `/a2a/` to the Supervisor and every other path to
  the web server, at one address. The proxy must meet the requirements in
  [Exposing the API](./installation.md#exposing-the-api).
- **At two addresses.** Set `AVIARY_PUBLIC_API` to the API's address, and
  list the web UI's origin in `supervisor.allowedOrigins` (see
  [Configuration](../reference/configuration.md#supervisor)), so that
  browsers let its pages call the API there.

The web UI shows a web page that an agent wrote in a frame of
`/sandbox.html`. The server sends that path with its own
`Content-Security-Policy` in place of the web UI's,
`sandbox allow-scripts; frame-ancestors 'self'`: the page has no origin, and
only the web UI can frame it. Whatever is in front of the server must leave
that path's headers unchanged, or agents' pages do not show.

The server listens on port 8080 as a non-root user. At startup it writes its
configuration to `/etc/nginx/conf.d` and uses `/tmp`, so with a read-only
root file system both need a volume, as in `hack/kind/web.yaml`.

The image includes the licenses of the packages that the web UI bundles, in
`licenses.md`, which the server serves at `/licenses.md`.

## Signing in

With an identity provider of the kind `oidc`, the web UI signs callers in at
the issuer with the authorization code flow and PKCE, and sends the ID token
with its requests. Register a public client for it at the issuer:

- Its client ID is the `audience` of the provider's settings.
- Its redirect URI is the web UI's address followed by `/signin`.
- The issuer accepts requests from the web UI's origin (CORS).
- Its ID tokens carry the claims that the settings name, such as the groups.

Browsers sign in only at an address served over HTTPS, or at `localhost`. An
expired token is renewed with the refresh token, if the issuer gives one;
some issuers give one only for the scope `offline_access`. Without a refresh
token, the caller signs in again. Signing out removes the tokens from the
browser, and does not end the session at the issuer.

In the local cluster, the web UI of `make web` signs in with the Keycloak of
`make keycloak`, at http://keycloak.localhost:8081, once Aviary is installed
with it (see [Try it locally](./authentication.md#try-it-locally)).
