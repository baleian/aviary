---
title: API overview
description: The conventions of the Supervisor's API, its errors, and what it does not do.
---

The Supervisors serve the API on port 8080, which the chart's Service
`aviary-supervisor` publishes on port 80. It has two parts:

- **`/v1`** registers model providers, MCP servers and agents, and lists,
  follows and ends sessions: see [Registry](./registry.md) and
  [Sessions](./sessions.md).
- **`/a2a/agents/{agent}`** serves each agent over the A2A protocol: see
  [A2A](./a2a.md).

`GET /healthz` answers `204 No Content` while the HTTP server is alive.
Use `GET /readyz` to route traffic. It answers `204` after initial
synchronization while turn processing and event log checks make progress.
It answers `503 Service Unavailable` during startup, a sustained stall
or shutdown.

## Conventions

- **Sign-in.** Where callers [sign in](../../operate/sign-in.md), a request
  carries a token of one of the installation's identity providers in
  `Authorization: Bearer`, and the caller's
  [roles](../../operate/sign-in.md#roles) decide what it may do. What is in
  a space in which the caller has no role is not found for it. Otherwise the
  API serves whoever reaches it. Either way, an agent in a sandbox may call
  only agents, over A2A: see
  [Agents that call agents](../../operate/egress.md#agents-that-call-agents).
  A page in a browser cannot set the header of a WebSocket. A request that
  opens one may carry the token in `Sec-WebSocket-Protocol` instead, as
  Kubernetes' clients do: `base64url.bearer.authorization.k8s.io.` and then
  the token in base64url without padding, beside the protocol that the
  WebSocket speaks.
- **JSON.** A request with a body must say that it is JSON, with
  `Content-Type: application/json`, which a page in a browser cannot send to
  another site without its leave; the API refuses others with
  `415 Unsupported Media Type`. A request to `/v1` has a body of at most
  1 MiB, and one to an agent at most `limits.maxMessageBytes`. An
  [upload of a file](./files.md) is the exception: its body is the file.
- **IDs.** Every resource is named by an ID that the Supervisor makes: a
  UUID, whose order follows the time of its making. A path with an ID that
  is not a UUID names no resource. Names are free text, and need not be
  unique.
- **Times** are RFC 3339 strings in UTC.
- **Unknown fields** in a request's body are refused. A response may gain
  fields.
- **Secrets are never read back.** The key of a model provider and the
  values of headers are in plain text, which responses show, or
  [secrets](./registry.md#values), which the installation stores encrypted
  and responses show only as stored.

## Who calls

`GET /v1/auth` tells anyone, without a token, how callers sign in: the
`issuers` whose tokens the API takes, none where callers do not sign in,
and the client of one of them with which command-line tools sign people in,
if the installation names one in `auth.cli`.

```json
{
  "issuers": ["https://idp.example.com/realms/company"],
  "cli": {"issuer": "https://idp.example.com/realms/company", "client_id": "aviary-cli", "scopes": ["openid", "offline_access"]}
}
```

`GET /v1/me` answers who the API takes the caller for:

```json
{
  "kind": "person",
  "issuer": "https://idp.example.com/realms/company",
  "subject": "f3b1c2d4",
  "name": "ada",
  "admin": false,
  "roles": {"default": "member", "team-a": "editor"},
  "working": true
}
```

| Field | |
| --- | --- |
| `kind` | `person` for a caller with a token of one of the identity providers, a person or a service. `anyone` where callers do not sign in. |
| `issuer`, `subject` | The caller's identity provider, and its ID there. |
| `name` | The caller's name, from the claim that `auth.nameClaim` names, if the token has one. |
| `admin` | True for administrators and when sign-in is disabled. |
| `roles` | The caller's roles, `editor` or `member`, by the names of the spaces in which it has one. |
| `working` | True while the caller has a turn that has not ended, queued turns included, or background work. A client that renews its token meanwhile and sends a request with it keeps that work [authorized](../../operate/sign-in.md#users-tokens). |

## Who may call what

Where callers [sign in](../../operate/sign-in.md#roles), each request needs
a role:

| Request | Who may |
| --- | --- |
| `GET /v1/auth` | Anyone, without a token. |
| `GET /v1/me`, `GET /v1/harnesses`, `GET /v1/spaces` | Anyone who signs in. `GET /v1/spaces` lists the spaces in which the caller has a role. |
| Agents, model providers and MCP servers: reading and listing | The space's editors and members. |
| Agents, model providers and MCP servers: registering, changing and deleting | The space's editors. |
| Checking a model provider, an MCP server or the space's secret store | The space's editors. |
| `GET /v1/spaces/{space}/events` | The space's editors and members. |
| An agent's card, a message that begins a session, and uploading a file for a message | The space's editors and members. |
| `GET /v1/files/{file}` | Who may read the session that named the file, and before a message names it, who uploaded it. |
| Sessions: listing and reading them, their turns, tasks and background work, and following them and reading their workspace files | The space's editors and members. |
| Sending messages, answering approval or Surface requests, changing the title, running commands and changing workspace files | The session's owner. |
| Turning MCP servers on or off for a session | The session's owner with edit access to the space. |
| Cancelling tasks, stopping background work, ending a session and deleting its record | The session's owner or an administrator. |

Administrators have editor access in every space. An agent acting for an
administrator cannot cancel another owner's tasks. Callers without access
to the space receive `404 not_found`. Callers who can read a resource but
lack permission to change it receive `403 forbidden`.

## Concurrent requests

Each Supervisor works on up to 64 requests at once, and up to 32 per
signed-in caller. An agent calling on someone's behalf shares that
caller's limit. Further requests wait a few seconds for their turn and are
then refused with `429 request_busy`. A2A cancellations do not wait in this
line, and neither do answers of up to 64 KiB.

Requests that stay open count apart from those: event streams, terminals,
file transfers, A2A calls that wait for their task, and requests that wait
for a sandbox to wake up. Each Supervisor holds up to 1,024, and up to 512
per signed-in caller. Beyond that it refuses them without a wait.

Each range request counts as a separate download. Large request bodies,
history pages and downloads can reach their own limits sooner.

## Errors

A request that the API refuses gets an error status and a body with a `code`
for programs and a `message` for people:

```json
{"code": "provider_in_use", "message": "an agent uses the provider"}
```

| Status | Code | Means |
| --- | --- | --- |
| 400 | `invalid_request` | The request is not as the API takes it. The message says why. |
| 400 | `host_not_allowed` | A model provider's or an MCP server's URL is at a host that `egress.allowedHosts` does not allow, so sandboxes would not reach it. |
| 401 | `unauthenticated` | Where callers sign in, the request has no token that the API takes. The response's `WWW-Authenticate` asks for a bearer token. A request from a sandbox has no valid token from the egress gateway. |
| 403 | `forbidden` | The caller may not do this: only an editor of the space or the session's owner may, or the request is from a sandbox and is not for an agent, the agent is not working in its session, or the token of the person for whom the agent works has expired. |
| 404 | `not_found` | No such resource, or none that the caller sees. |
| 409 | `session_busy` | A turn of the session, or of a session of the agent, has not ended. |
| 409 | `session_ended` | The session has ended. |
| 409 | `cancel_unsupported` | The harness cannot stop this [background work](./sessions.md#stopping-background-work) by itself. |
| 409 | `session_not_ended` | The session has not ended: only the record of one that has is deleted. |
| 409 | `agent_deleted` | The agent is deleted. |
| 409 | `provider_in_use` | An agent uses the provider. |
| 410 | `body_gone` | The [long value](./sessions.md#long-values) has changed. Read the turn again. |
| 412 | `changed` | The resource changed since the caller read it: see [Changes by others](./registry.md#changes-by-others). |
| 413 | `too_large` | The request's body is too large. |
| 415 | `unsupported_media_type` | The request's body is not JSON, or does not say so. |
| 416 | `invalid_range` | Request one byte range within the file or the long value. |
| 422 | `not_base64` | The [long value](./sessions.md#long-values) is no file in base64. Read it without `decode`. |
| 429 | `request_busy` | The request did not start. Reduce concurrency and retry later. |
| 429 | `storage_rate` | The upload exceeds the sender's [creation rate](../configuration.md#storage-per-sender). Retry later. |
| 429 | `storage_full` | The upload exceeds the sender's [storage allowance](../configuration.md#storage-per-sender). Free space before retrying. |
| 500 | `internal` | The Supervisor failed. Its log says why. |

For HTTP and protocol errors on agent requests, see [A2A errors](./a2a.md#errors).
