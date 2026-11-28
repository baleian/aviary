---
title: Authentication
description: How to configure the identity provider, and who may use the API.
---

Aviary does not sign users in or store passwords. The installation names an
identity provider in `supervisor.auth.provider`, and callers send a token
from that provider with every request. A request without a valid token that
the provider issued for this installation returns 401. A caller becomes a
user of the installation with its first request. `GET /v1/me` returns the
caller's user ID, what the installation read from the token, and whether the
caller is an administrator: `{"id": "...", "subject": "...", "username":
"...", "display_name": "...", "groups": [...], "admin": false}`.

The groups that the provider reports for a caller decide what the caller may
do. Aviary has no built-in groups: you name groups of your provider in the
chart values. Members of the groups in `supervisor.auth.admins` are
administrators. Members of the groups in `supervisor.auth.users` may use the
API as well; if that list is empty, every user that the provider
authenticates may. Other callers get 403, but can still call `GET /v1/me`.
Without an identity provider, every caller is an administrator.

Each project decides what its members may do in it: see
[Projects and members](../use/projects.md).

## Identity providers

A provider of the kind `oidc` is an OpenID Connect issuer:

```yaml
supervisor:
  auth:
    provider:
      kind: oidc
      settings:
        issuer: https://login.example.com/realms/main
        audience: aviary
        claims: {subject: sub, username: email, displayName: name, groups: groups}
```

- **`issuer`** is the URL under which the provider publishes its
  configuration and signing keys. A Supervisor reads the configuration when
  it starts, and does not start if it cannot.
- **`audience`** is the audience that tokens must be issued for. A token is
  a JWT, either an ID token or an access token, that the issuer signed for
  this audience and that has not expired.
- **`claims`** names the token claims that identify the caller. `subject` is
  the caller's permanent ID at the provider, `sub` by default. `username` is
  a human-readable name, unique among the users; callers have one only if you
  name its claim. `displayName` defaults to `name`, and `groups` to `groups`.
  Name a nested claim by its dotted path, such as `realm_access.roles`. If
  `username` is `email`, the address is used only if the token has
  `"email_verified": true`.

The web UI signs callers in at the same issuer: see
[Signing in](./web-ui.md#signing-in).

## Try it locally

`make keycloak` installs Keycloak in dev mode in the local cluster, with the
realm in `hack/kind/keycloak.yaml`. The realm has four users, each with the
username as the password: `alice` is an administrator, `bob` and `carol` may
use the API, `carol` is also in the group `team-a`, and `dave` is in no
group. To use this provider, install Aviary with
`make deploy VALUES=hack/kind/aviary-keycloak-values.yaml`. Keycloak is at
http://localhost:8081. Get a token from it and send it with a request:

```sh
token=$(curl -s localhost:8081/realms/aviary/protocol/openid-connect/token \
  -d grant_type=password -d client_id=aviary -d username=alice -d password=alice | jq -r .access_token)
curl -s -H "Authorization: Bearer $token" localhost:8080/v1/me
```
