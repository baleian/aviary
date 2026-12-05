---
title: API overview
description: The conventions of the Supervisor's API, its errors, and what it does not do.
---

The Supervisors serve the API on port 8080, which the chart's Service
`aviary-supervisor` publishes on port 80. It has two parts:

- **`/v1`** registers model providers, MCP servers and agents, and lists and
  ends sessions: see [Registry](./registry.md) and [Sessions](./sessions.md).
- **`/a2a/agents/{agent}`** serves each agent over the A2A protocol: see
  [A2A](./a2a.md).

`GET /healthz` answers `204 No Content` while the Supervisor serves.

## Conventions

- **No authentication.** The API serves whoever reaches it, except that an
  agent in a sandbox may call only agents, over A2A. See
  [Building on the core](../../operate/building-on-the-core.md#authentication)
  and [Agents that call agents](../../operate/egress.md#agents-that-call-agents).
- **JSON.** A request with a body must say that it is JSON, with
  `Content-Type: application/json`, which a page in a browser cannot send to
  another site without its leave; the API refuses others with
  `415 Unsupported Media Type`. A request to `/v1` has a body of at most
  1 MiB, and one to an agent at most `limits.maxMessageBytes`.
- **IDs.** Every resource is named by an ID that the Supervisor makes: a
  UUID, whose order follows the time of its making. A path with an ID that
  is not a UUID names no resource. Names are free text, and need not be
  unique.
- **Times** are RFC 3339 strings in UTC.
- **Unknown fields** in a request's body are refused. A response may gain
  fields.
- **Secrets are written, never read.** The key of a model provider and the
  values of headers are only ever sent to the API: a response says whether a
  provider has a key, and names its headers without their values.

## Errors

A request that the API refuses gets an error status and a body with a `code`
for programs and a `message` for people:

```json
{"code": "provider_in_use", "message": "an agent uses the provider"}
```

| Status | Code | Means |
| --- | --- | --- |
| 400 | `invalid_request` | The request is not as the API takes it. The message says why. |
| 401 | `unauthenticated` | A request from a sandbox has no valid token from the egress gateway. |
| 403 | `forbidden` | A request from a sandbox is not for an agent, or no turn runs in its session. |
| 404 | `not_found` | No such resource. |
| 409 | `session_busy` | A turn of the session, or of a session of the agent, has not ended. |
| 409 | `session_ended` | The session has ended. |
| 409 | `agent_deleted` | The agent is deleted. |
| 409 | `provider_in_use` | An agent uses the provider. |
| 413 | `too_large` | The request's body is too large. |
| 415 | `unsupported_media_type` | The request's body is not JSON, or does not say so. |
| 500 | `internal` | The Supervisor failed. Its log says why. |

Over A2A, refusals are the protocol's errors: see
[A2A errors](./a2a.md#errors).
