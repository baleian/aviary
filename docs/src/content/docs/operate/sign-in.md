---
title: Sign-in
description: How callers sign in to the API with the tokens of OpenID Connect identity providers, and what each may do in each space.
---

Without sign-in, the API serves whoever reaches it. With `auth.issuers`,
each request must carry a token of one of the installation's identity
providers, and the Supervisors check it.

```yaml
auth:
  issuers:
    - url: https://idp.example.com/realms/company
  admins:
    - claim: groups
      values: [aviary-admins]
```

A caller sends its token as a bearer token:

```http
GET /v1/me HTTP/1.1
Authorization: Bearer eyJhbGciOiJSUzI1NiIs...
```

## Identity providers

An identity provider is named by its issuer URL, exactly as its tokens name
it in `iss`. The Supervisors find its keys through its OpenID Connect
discovery document. A token is accepted if one of the issuers signed it, it
has not expired, and it has a subject (`sub`).

| Field | Means |
| --- | --- |
| `url` | The issuer, exactly as its tokens name it. |
| `audiences` | If set, a token must name one of them in `aud`. |
| `caBundle` | If set, the PEM certificates that sign the issuer's, in place of the public authorities. |

Without `audiences`, the API accepts a token that the issuer gave for any
application. That lets a person reuse a token from another service, such as
an AI gateway in front of both, but it also lets anyone who holds such a
token call Aviary as its owner. Set `audiences` if that is not what you
want.

Aviary does not issue tokens: a person signs in to the identity provider in
a browser, as [`aviary login`](#the-aviary-command) has them do, and a
service uses its own credentials, such as the client credentials grant. To
try sign-in on a local cluster, see
[Development](../contribute/development.md#sign-in-with-the-local-keycloak).

## Roles

Each caller gets its roles from rules that match claims of its token. A
caller matches a rule if the rule's claim holds one of the rule's values.
Nested claims are named by their dotted path, such as `realm_access.roles`
in Keycloak's tokens. To name one person, use the claim `sub`.

| Role | Given by | Can |
| --- | --- | --- |
| Administrator | `auth.admins` | Edit every space, cancel tasks and end or delete sessions. |
| Editor of a space | The Space's `editors` | Register, change and delete the space's agents, model providers and MCP servers, talk to its agents, and read all their sessions. |
| Member of a space | The Space's `members` | See the space's agents, model providers and MCP servers, talk to the agents, and read all their sessions. |

A caller without a role in a space does not see it or anything in it. The
API reference lists which requests each role may make: see
[Who may call what](../reference/api/overview.md#who-may-call-what).

A [Space](./spaces.md#who-uses-a-space) names its editors and members, and
the chart's values `spaces.default` name those of the space `default`:

```yaml
spaces:
  default:
    editors:
      - claim: groups
        values: [platform]
    members:
      - claim: groups
        values: [engineering]
```

[`GET /v1/me`](../reference/api/overview.md#who-calls), or
`aviary whoami`, shows who the API takes the caller for and its roles, which
helps to check that a rule matches as you meant.

## Sessions

Only the session owner can send messages, answer requests, run commands
and change workspace files. Administrators can also cancel tasks, stop
background work, end sessions and delete their records.

Space members and editors can read and follow all sessions in the space.
This includes files and output that an agent fetched with the owner's
token. A turn's record identifies who answered or cancelled it.

Changing sign-in settings leaves session ownership intact. If you enable
sign-in, start new sessions for work that began without it. If you disable
sign-in, callers can read and administer existing sessions but cannot act
as their owners. The gateway stops forwarding user tokens.

## Users' tokens

A model provider or an MCP server can use the token of the turn's sender in
place of a key of its own, such as an AI gateway that knows your users.
Register it with `--user-token`, or `"auth": "user_token"` over the API.
Its host must be listed in `auth.userTokenHosts`:

```yaml
auth:
  userTokenHosts:
    - https://ai-gateway.example.com
```

The egress gateway adds the token to the requests, so the sandbox never
holds it. The Supervisors keep one token of each caller in the event log
until it expires, sealed with the installation's
[encryption key](./installation.md#encryption-keys). Of the tokens that a
caller's requests bring, it is the one that was issued last. If people use
several clients, the hosts must take the tokens of each. Without an
encryption key, providers and servers cannot use users' tokens, and agents
cannot call other agents.

A turn can outlast its sender's token as long as one of their clients sends
requests with newer ones. The app does so while it is open, even in a hidden
tab: it renews its token ahead of time while the person has unfinished turns
or background work. For this, the identity provider must give the app a
refresh token, and its access tokens should last at least five minutes,
since browsers slow down hidden tabs.

When the last token expires, requests that need it are refused until the
person opens the app again or sends a message. For agents that work
unattended, such as overnight, give the provider or the server a key of its
own instead.

## Clients

**A2A clients** find the identity providers in each Agent Card's
`securitySchemes`. Reading the card takes a token too.

**Agents** in sandboxes call other agents as the sender of their turn, with
the sender's space roles. An administrator's agent cannot cancel another
owner's tasks. Those calls need the sender's [token](#users-tokens) too.

`GET /healthz`, `GET /readyz`, `GET /v1/auth` and the metrics port take no token.

### The aviary command

`aviary login` signs a person in through a public client of one of the
identity providers, which `auth.cli` names:

```yaml
auth:
  cli:
    issuer: https://idp.example.com/realms/company
    clientId: aviary-cli
```

Register the client as a public client that allows the device
authorization grant. The command then shows a page and a code to enter
there, in a browser on any device, which also works over SSH. Without that
grant, the client must allow the authorization code flow with PKCE,
redirecting to `http://127.0.0.1` at any port, and the person opens the
page in a browser on the same machine. If `audiences` is set, the client's
tokens must name one of them. The command asks for the scopes `openid` and
`offline_access`, for a refresh token that outlasts the sign-in session:
set `auth.cli.scopes` if the identity provider needs others.

```bash
aviary login
```

The token goes to `~/.config/aviary/token`, or to the file at
`--token-file` or `$AVIARY_TOKEN_FILE`, with its refresh token next to it,
both readable only by you. The command renews the token before it expires.
`aviary logout` deletes both. A tool that gets tokens in another way can
write the file instead: the command reads it for each request.

## Logs

The Supervisors log each request with its caller's `user` (subject) and
`issuer`. A refused token is logged with the reason, but never the token
itself. The egress gateway's [log](./egress.md#the-log) names the sender of
each turn in the same way.
