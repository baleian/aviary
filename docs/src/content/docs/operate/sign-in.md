---
title: Sign-in
description: How callers sign in to the API with the tokens of OpenID Connect identity providers, and who administers the installation.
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
credentials, such as the client credentials grant.

## Administrators

`auth.admins` lists rules that match the installation's administrators. A
caller is an administrator if its token has, in the claim of one of the
rules, one of the rule's values. A claim is a string or a list of strings,
named as in the token, or by its dotted path if it is nested in an object,
such as `realm_access.roles` in Keycloak's tokens. To name one person, use
the claim `sub`.

Administrators may do everything. Other callers may only ask who they are,
with [`GET /v1/me`](../reference/api/overview.md#who-calls); the API refuses
anything else with `403 forbidden`.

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

**Agents** in sandboxes do not call agents where callers sign in: the API
refuses their requests with `403 forbidden`.

`GET /healthz` and the metrics port take no token.

## Logs

The Supervisors log each request, but `GET /healthz`, once it is answered:
its method, path, status and duration, the kind of its caller, and the
caller's `issuer` and `subject`, or the `session` of an agent. A token that
the API refuses is logged with the reason, without the token.
