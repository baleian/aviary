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

An identity provider is named by its issuer: the URL that its tokens name in
`iss`, under which it publishes its OpenID Connect discovery document at
`/.well-known/openid-configuration`. The Supervisors read the document and
the keys that it points to when the first token of the issuer arrives.

A token is taken if one of the issuers signed it, it has not expired, and it
has a subject, `sub`. The API knows the caller by the issuer and the
subject, since each issuer numbers its subjects on its own.

| Field | Means |
| --- | --- |
| `url` | The issuer, exactly as its tokens name it. |
| `audiences` | If set, a token must name one of them in `aud`. |
| `caBundle` | If set, the certificates in PEM that sign the issuer's, in place of the public authorities. |

Without `audiences`, the API takes a token that the issuer gave for any
application. A person can then call Aviary with the token that they got for
another service, such as an AI gateway in front of both. It also means that
whoever gets hold of a token for another service can call Aviary as its
owner. Set `audiences` if the issuer's tokens for other services must not
reach Aviary.

The request for a token is the identity provider's, not Aviary's: a person
signs in to it in a browser, and a service gets a token with its own
credentials, such as the client credentials grant. To try sign-in on a local
cluster, see [Development](../contribute/development.md#sign-in-with-the-local-keycloak).

## Roles

What a caller may do follows rules that match the claims of its token. A
caller matches a rule if its token has, in the rule's claim, one of the
rule's values. A claim is a string or a list of strings, named as in the
token, or by its dotted path if it is nested in an object, such as
`realm_access.roles` in Keycloak's tokens. To name one person, use the claim
`sub`.

- **Administrators** match `auth.admins`, and may do everything.
- **Editors** of a space register its agents, model providers and MCP
  servers, and talk to its agents.
- **Members** of a space talk to its agents.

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

A caller without a role in a space does not see it: what is in it is not
found for that caller, with `404 not_found`, and a request that names the
space is refused as naming no space. A member's request that only an editor
may make is refused with `403 forbidden`.

| Request | Who may |
| --- | --- |
| `GET /v1/me`, `GET /v1/harnesses` | Anyone who signs in. |
| `GET /v1/spaces` | Anyone who signs in, for the spaces in which they have a role. |
| Model providers and MCP servers | The space's editors. |
| Agents: reading and listing | The space's editors and members. |
| Agents: registering, changing and deleting | The space's editors. |
| An agent's card, and a message that begins a session | The space's editors and members. |
| A session: reading it, its tasks, and following them | The session's owner, and administrators. |
| A session: sending to it, answering for it, cancelling its tasks, and ending it | The session's owner. Administrators end any session, and send to one without an owner. |

### Sessions

A session belongs to whoever opened it: the person or service whose token
sent its first message, by the token's issuer and subject. Others do not see
it, but administrators, who read every session and end any. Only the owner
sends to a session: an administrator who sends to another's is refused with
the A2A error `forbidden`. A session that was opened before callers signed
in has no owner, and only administrators see it and send to it.

`GET /v1/agents/{agent}/sessions` lists the caller's own sessions, and every
session to an administrator.

### Who calls

[`GET /v1/me`](../reference/api/overview.md#who-calls) answers who the API
takes the caller for, and its roles by space, which helps to check a rule
that does not match as you meant.

## Users' tokens

A model provider or an MCP server can take the token of the session's owner
in place of a key of its own, such as an AI gateway that knows your users:
its requests carry the owner's token as `Authorization: Bearer`. Register it
with `"auth": "user_token"`, or `--user-token`. Only a provider or server at
a host that `auth.userTokenHosts` names can be registered so, and only where
callers sign in:

```yaml
auth:
  userTokenHosts:
    - https://ai-gateway.example.com
```

The egress gateway puts the token into the requests, as it puts keys in: the
sandbox never holds it, so the agent cannot read it or send it elsewhere.
The token is the one that the owner's latest message to any of the owner's
sessions carried. The Supervisors keep it in the event log until it expires,
sealed with the installation's
[encryption key](./installation.md#encryption-keys), and never in the
database. An installation without an encryption key keeps none: its
providers and servers cannot take the users' tokens, and its agents call no
agents.

A turn that outlasts the token fails: the provider is not sent an expired
token. The owner's next message brings a new one. Where tokens are short,
the identity provider's token lifetime bounds a turn.

## Clients

**The `aviary` command** sends the token in the file at `--token-file` or
`$AVIARY_TOKEN_FILE`, and reads the file for each request, so that a tool
that renews the token can rewrite it. It does not get tokens itself.
`aviary whoami` shows who the API takes you for:

```bash
aviary --token-file ~/.aviary-token whoami
```

**A2A clients** learn how to sign in from an agent's Agent Card, which
names each issuer in `securitySchemes`, as an OpenID Connect scheme by its
discovery document, and asks for one of them in `securityRequirements`.
Reading the card takes a token too.

**Agents** in sandboxes call agents as the owner of their session, with the
owner's roles: also agents of other spaces in which the owner has a role,
and none that the owner does not see. A session that an agent opens is the
owner's, and its endpoints get the owner's token. The Supervisors check the
owner's latest token for each call: once it expires, the agent's calls are
refused with `403 forbidden` until the owner's next message. An agent of a
session without an owner calls no one, and an agent calls nothing but
agents.

`GET /healthz` and the metrics port take no token.

## Logs

The Supervisors log each request, but `GET /healthz`, once it is answered:
its method, path, status and duration, the kind of its caller, and the
caller's `user` and `issuer`, its subject and identity provider, and for an
agent its `session` and the `root` session of its chain. A token that the API refuses is logged with the
reason, without the token.

The egress gateway's log names the owner of the session from which each
connection and request comes, as `user` and `issuer`: see
[The log](./egress.md#the-log).
