---
title: Registry
description: The requests that register model providers, MCP servers and agents, and list the harnesses and the spaces.
---

Every model provider, MCP server and agent is in a space, and is named by
its ID. The requests and responses are the Go types of the package
`aviary/api/v1`.

## Harnesses

`GET /v1/harnesses` lists the harnesses that agents can use, as the
installation's values name them:

```json
{"harnesses": [{"name": "codex"}, {"name": "opencode"}]}
```

## Spaces

The installation declares its [spaces](../../operate/spaces.md) with Space
resources. `GET /v1/spaces` lists them, in the order of their names: where
callers [sign in](../../operate/sign-in.md#roles), those in which the caller
has a `role`, `editor` or `member`, and every space for an administrator.
A space that declares a
[secret store](../../operate/spaces.md#a-spaces-secret-store) has it in
`secret_provider`: the server's `address`, the `mount` of its secrets engine
and the `path` of the secret.

```json
{"spaces": [
  {"name": "default", "created_at": "2026-12-01T09:00:00Z", "role": "member"},
  {"name": "team-a", "created_at": "2026-12-01T09:00:00Z", "role": "editor", "secret_provider": {"vault": {
    "address": "https://vault.example.com", "mount": "secret", "path": "team-a/aviary"
  }}}
]}
```

### Check a space's secret store

`POST /v1/spaces/{space}/secret-store/check` reads the space's secret store
as the egress gateway does, and tells which of the keys that the space's
providers and MCP servers name it has. It returns no values. Only the
space's editors may check it, and a space without a store is
`404 not_found`.

```json
{"reached": true, "keys": [{"key": "github", "present": true}, {"key": "openai", "present": false}]}
```

| Field | |
| --- | --- |
| `reached` | Whether the store could be read. |
| `reason` | Why it could not, if it could not. |
| `keys` | The keys that the values of the space's providers and MCP servers name, sorted, each with whether the store has a value under it: `present` is `false` for each key if the store could not be read. |

### Events of a space

`GET /v1/spaces/{space}/events` tells, as server-sent events, what changes
in the space, by any client or by Aviary, each as it is now:

```http
event: agent
data: {"id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d", "space": "default", "name": "reviewer", "harness": "opencode", "provider": "0193a8b0-1c2d-7e3f-8a9b-0c1d2e3f4a5b", "model": "gpt-4o", "created_at": "2026-12-01T09:00:00Z", "updated_at": "2026-12-01T09:05:00Z"}

event: deleted
data: {"kind": "mcp_server", "id": "0193a8b0-2d3e-7f40-9b5c-6d7e8f9a0b1c"}
```

| Event | |
| --- | --- |
| `space` | The space as `GET /v1/spaces` lists it to the caller, as its declaration changes. |
| `agent` | An agent as `GET /v1/agents/{agent}` returns it but without `open_sessions` and `usage`, as it is registered or changes, also when one of its MCP servers is renamed. |
| `provider`, `mcp_server` | A provider or an MCP server as the requests that read them return it. |
| `session` | A session of the space's agents, as `GET /v1/sessions/{session}` returns it, as it begins or changes: its title, its sandbox, its MCP servers, its newest turn and its end. |
| `deleted` | What is gone: its `kind`, `space`, `agent`, `provider`, `mcp_server` or `session`, and its `id`. A session is gone once its [record](./sessions.md) is deleted. The stream ends after the space is gone. |

The stream tells only what changes after it opens: a client reads what it
shows after the stream opens, and again whenever it opens another, and takes
the newest of each. Changes that come at once can come in any order. The
stream sends a comment when it has been silent for a while, and ends after
about five minutes, so that the next one checks the caller's token and roles
again, when the caller loses its role in the space, when the client falls
behind, when the Supervisor may have missed changes and when it stops:
connect again.

### Resources in spaces

A request that registers a provider, an MCP server or an agent may name its
`space`, and without one registers it in the space `default`. A resource
keeps its space: a request that replaces it may leave `space` out, and
cannot change it. An agent's provider and MCP servers are in the agent's
space. The lists take `?space=` for the resources of one space, and list
those of every space without it. Where callers sign in, a list has the
resources of the spaces in which the caller has a role. A request that names
a space which does not exist, or in which the caller has no role, is refused
with `404 not_found`.

### Changes by others

`GET` of one provider, MCP server or agent sends its version in the `ETag`
header, which changes with its `updated_at`. A `PUT` that sends the version
back in `If-Match` replaces the resource only if no one replaced it since,
and is refused with `412 changed` otherwise: read the resource again and
redo the change. A `PUT` without `If-Match`, or with `If-Match: *`, replaces
the resource whatever its version.

## Model providers

| Request | Does |
| --- | --- |
| `POST /v1/providers` | Registers a provider. `201 Created` with the provider. |
| `POST /v1/providers/check` | [Checks](#check-a-provider) a provider, without keeping it. |
| `GET /v1/providers` | Lists the providers, oldest first: `{"providers": […]}`. |
| `GET /v1/providers/{provider}` | Returns the provider. |
| `PUT /v1/providers/{provider}` | Replaces the provider's name, URL, headers and key. |
| `DELETE /v1/providers/{provider}` | Deletes the provider. `204 No Content`, or `409 provider_in_use` while an agent uses it. |

```json
{
  "id": "0193a8b0-1c2d-7e3f-8a4b-5c6d7e8f9a0b",
  "space": "default",
  "name": "models",
  "url": "https://api.openai.com/v1",
  "headers": [{"name": "openai-organization", "value": "org-acme"}],
  "api_key": {"secret": {"stored": true}},
  "created_at": "2026-12-01T09:00:00Z",
  "updated_at": "2026-12-01T09:00:00Z"
}
```

| Field | |
| --- | --- |
| `name` | Required. Free text. |
| `url` | Required. The base URL of the model endpoint: `https://` or `http://`, without a user name, query or fragment, at a host name rather than an IP address. A URL at `localhost` or a loopback address is taken only if the installation names its place in `egress.localhost`. Its host must be one that `egress.allowedHosts` allows, or the host of `egress.localhost`: `400 host_not_allowed` otherwise. |
| `headers` | Headers that every request to the endpoint carries besides the key, at most 15, each a `name` with a [value](#values). A name has only lowercase letters, digits, `-`, `.`, `_` and `~`, and is not `authorization`, a header that says where a request goes or how it is carried, or one that begins with `x-aviary-`, `x-envoy-` or `mcp-`. Names and values have at most 8192 bytes together. |
| `api_key` | The key, if the endpoint takes one, as a [value](#values). Every request to the endpoint carries it as `Authorization: Bearer <key>`. |
| `auth` | `user_token` for a provider whose requests carry the token of the turn's sender as `Authorization: Bearer`, in place of a key, where callers [sign in](../../operate/sign-in.md#users-tokens), the installation has an encryption key, and `auth.userTokenHosts` names the URL's host. Left out for a key, or none. |

`PUT` replaces the provider: a header or a key that the request leaves out
is gone. What a response shows can be sent back as it is, and keeps the
stored secrets, while the URL stays the same.

### Values

A key or a header's value is in plain text, or a secret:

| Form | Stored | Shown |
| --- | --- | --- |
| `{"value": "…"}` | As it is. | As it is, to everyone who can read the resource: the space's editors and members. |
| `{"secret": {"value": "…"}}` | Encrypted with the installation's [key](../../operate/installation.md#encryption-keys). The API refuses it if the installation has none. | As `{"secret": {"stored": true}}`. |
| `{"secret": {"stored": true}}` | The secret that is stored, unchanged. Only while the URL stays the same: when the URL changes, the secret's value must be given again, so that it goes to no other endpoint. | |
| `{"secret": {"key": "…"}}` | The name of a key in the [secret store](../../operate/spaces.md#a-spaces-secret-store) of the resource's space, which the egress gateway reads when it needs the value. The space must declare a store that has the key. | As it is. |

A header has its form beside its name, as in
`{"name": "x-tenant", "value": "acme"}`. Either way, the egress gateway puts
the value into the requests, and sandboxes never get it.

### Check a provider

`POST /v1/providers/check` checks a provider without keeping it. The body is
a provider as `POST /v1/providers` takes it, or, with the `id` of a kept
one, as `PUT /v1/providers/{provider}` does, to check it with the values
that it keeps. The Supervisor asks the endpoint for its models, at
`GET {url}/models`, with the provider's key and headers as the turns' model
requests carry them, or with the caller's token for a provider that takes
the users' tokens, and tells what it found:

```json
{"reached": true, "status": 200, "models": ["gpt-4o", "gpt-4o-mini"]}
```

| Field | |
| --- | --- |
| `reached` | Whether the endpoint answered, whatever it answered: some endpoints do not list their models to everyone. |
| `status` | The HTTP status of the endpoint's answer, if it answered. |
| `reason` | Why the endpoint was not reached, such as that it did not answer within 10 seconds or refused the connection, or why it listed no models. |
| `message` | What the endpoint said as it refused to list: the message of its error, in the JSON forms of the APIs of models, their gateways and MCP servers, or else the first line of its text. |
| `models` | The names of the models that the endpoint listed in the OpenAI API's form, `{"data": [{"id": "…"}]}`, sorted, if it listed them. |

The Supervisor asks the endpoint itself, rather than a sandbox. It does not
reach the loopback and link-local addresses of its own host, nor the
metadata servers of clouds, and it follows no redirect.

## MCP servers

| Request | Does |
| --- | --- |
| `POST /v1/mcp-servers` | Registers a server. `201 Created` with the server. |
| `POST /v1/mcp-servers/check` | [Checks](#check-an-mcp-server) a server at a URL, without keeping it. |
| `GET /v1/mcp-servers` | Lists the servers, oldest first: `{"mcp_servers": […]}`. |
| `GET /v1/mcp-servers/{server}` | Returns the server. |
| `PUT /v1/mcp-servers/{server}` | Replaces the server. |
| `DELETE /v1/mcp-servers/{server}` | Deletes the server, and takes it from the agents that use it. `204 No Content`. |

```json
{
  "id": "0193a8b0-2d3e-7f40-9b5c-6d7e8f9a0b1c",
  "space": "default",
  "name": "search",
  "transport": "http",
  "url": "https://mcp.example.com/mcp",
  "headers": [{"name": "authorization", "secret": {"stored": true}}],
  "created_at": "2026-12-01T09:00:00Z",
  "updated_at": "2026-12-01T09:00:00Z"
}
```

| Field | |
| --- | --- |
| `name` | Required. Free text, from which the harness names the server's tools. |
| `transport` | Required. `http` for a server at a URL, over Streamable HTTP, or `stdio` for a command that the harness runs in the sandbox. |
| `url`, `headers`, `auth` | With `http` only. As a provider's, with at most 20 headers, which may include `authorization` unless `auth` is `user_token`, and with [values](#values) of the same forms. |
| `command`, `args`, `env` | With `stdio` only. The command, required, its arguments, and its environment variables, as an object of names and values. They reach the sandbox as they are. Names have letters, digits and `_`, and do not begin with a digit; no text has a NUL character. |

### Check an MCP server

`POST /v1/mcp-servers/check` checks a server at a URL as
[`POST /v1/providers/check`](#check-a-provider) checks a provider: the body
is a server as `POST /v1/mcp-servers` takes it, or with the `id` of a kept
one. The Supervisor connects to the server as a harness does, with its
headers, and asks for its tools: `tools` are their names, sorted, if it
listed them. Where the server answered with a JSON-RPC error in their place,
as a gateway may when the servers behind it fail, `message` is the error's.
A server over `stdio` is not checked, since the harness runs it in the
sandbox: `400 invalid_request`.

## Agents

| Request | Does |
| --- | --- |
| `POST /v1/agents` | Registers an agent. `201 Created` with the agent. |
| `GET /v1/agents` | Lists the agents, oldest first: `{"agents": […]}`. |
| `GET /v1/agents/{agent}` | Returns the agent. |
| `PUT /v1/agents/{agent}` | Replaces the agent, but not its harness. |
| `DELETE /v1/agents/{agent}` | Deletes the agent, ends its sessions and deletes their sandboxes. `204 No Content`, or `409 session_busy` while a turn of one of its sessions has not ended, as when [ending the session](./sessions.md). A deleted agent is not found. |

```json
{
  "id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
  "space": "default",
  "name": "reviewer",
  "description": "Reviews changes",
  "harness": "codex",
  "instructions": "Review the change that you are given.",
  "provider": "0193a8b0-1c2d-7e3f-8a4b-5c6d7e8f9a0b",
  "model": "gpt-5.2",
  "mcp_servers": ["0193a8b0-2d3e-7f40-9b5c-6d7e8f9a0b1c"],
  "mcp_server_names": ["search"],
  "a2ui": true,
  "examples": ["Review the open pull request", "What changed in the API this week?"],
  "look": "kingfisher",
  "open_sessions": 3,
  "usage": {"total_tokens": 51200, "input_tokens": 48100, "output_tokens": 3100},
  "created_at": "2026-12-01T09:00:00Z",
  "updated_at": "2026-12-01T09:00:00Z"
}
```

| Field | |
| --- | --- |
| `name` | Required. Free text, on the agent's card. |
| `description` | What the agent does, on its card. |
| `harness` | Required. One of the installation's harnesses. It does not change: `PUT` takes the same harness or none. |
| `instructions` | Given to the agent before every turn. |
| `provider`, `model` | Required. The ID of the model's provider, and the provider's name for the model. |
| `mcp_servers` | The IDs of the MCP servers that the agent uses, each once. |
| `mcp_server_names` | The names of the agent's MCP servers, in the order of `mcp_servers`. |
| `a2ui` | `true` to let the agent draw [surfaces](./a2a.md#surfaces), such as charts, tables and forms, for clients that show them. `false` if left out. |
| `examples` | Up to 6 messages with which a person may begin, each of at most 500 characters. Clients offer them, and the agent's card has them. |
| `look` | How clients draw the agent, in at most 64 bytes. The API keeps it as given. |
| `open_sessions` | How many of the agent's sessions have not ended. Only the list and `GET /v1/agents/{agent}` have it. |
| `usage` | The `usage` of the agent's [sessions](./sessions.md), summed. Only `GET /v1/agents/{agent}` has it. |

Changes apply to each session from its next turn. The agent's address over
A2A is `/a2a/agents/{agent}`: see [A2A](./a2a.md).
