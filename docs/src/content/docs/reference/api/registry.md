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

```json
{"spaces": [{"name": "default", "created_at": "2026-12-01T09:00:00Z", "role": "member"}]}
```

A request that registers a provider, an MCP server or an agent may name its
`space`, and without one registers it in the space `default`. A resource
keeps its space: a request that replaces it may leave `space` out, and
cannot change it. An agent's provider and MCP servers are in the agent's
space. The lists take `?space=` for the resources of one space, and list
those of every space without it. Where callers sign in, a list has what the
caller may see: the providers and MCP servers of the spaces in which it is
an editor, and the agents of those in which it has a role.

## Model providers

| Request | Does |
| --- | --- |
| `POST /v1/providers` | Registers a provider. `201 Created` with the provider. |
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
  "headers": [{"name": "openai-organization"}],
  "has_api_key": true,
  "created_at": "2026-12-01T09:00:00Z",
  "updated_at": "2026-12-01T09:00:00Z"
}
```

| Field | |
| --- | --- |
| `name` | Required. Free text. |
| `url` | Required. The base URL of the model endpoint: `https://` or `http://`, without a user name, query or fragment, at a host name rather than an IP address. A URL at `localhost` or a loopback address is taken only if the installation names its place in `egress.localhost`. |
| `headers` | Headers that every request to the endpoint carries besides the key, as `{"name": …, "value": …}`, at most 15. A name has only lowercase letters, digits, `-`, `.`, `_` and `~`, and is not `authorization`, a header that says where a request goes or how it is carried, or one that begins with `x-aviary-`, `x-envoy-` or `mcp-`. Names and values have at most 8192 bytes together. Responses name the headers without their values. |
| `api_key` | In requests only: the key, which every request to the endpoint carries as `Authorization: Bearer <key>`. |
| `has_api_key` | In responses only: whether the provider has a key. |

`PUT` replaces the provider, and keeps two things that a request leaves
out, while the URL stays the same: the key, if the request has no `api_key`,
and the value of a header whose `value` is empty. When the URL changes, a
request that leaves them out is refused, so that they go to no other
endpoint. `"api_key": ""` removes the key.

## MCP servers

| Request | Does |
| --- | --- |
| `POST /v1/mcp-servers` | Registers a server. `201 Created` with the server. |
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
  "headers": [{"name": "authorization"}],
  "created_at": "2026-12-01T09:00:00Z",
  "updated_at": "2026-12-01T09:00:00Z"
}
```

| Field | |
| --- | --- |
| `name` | Required. Free text, from which the harness names the server's tools. |
| `transport` | Required. `http` for a server at a URL, over Streamable HTTP, or `stdio` for a command that the harness runs in the sandbox. |
| `url`, `headers` | With `http` only. As a provider's, with at most 20 headers, which may include `authorization`. `PUT` keeps the values of headers as a provider's does. |
| `command`, `args`, `env` | With `stdio` only. The command, required, its arguments, and its environment variables, as an object of names and values. They reach the sandbox as they are. Names have letters, digits and `_`, and do not begin with a digit; no text has a NUL character. |

## Agents

| Request | Does |
| --- | --- |
| `POST /v1/agents` | Registers an agent. `201 Created` with the agent. |
| `GET /v1/agents` | Lists the agents, oldest first: `{"agents": […]}`. |
| `GET /v1/agents/{agent}` | Returns the agent. |
| `PUT /v1/agents/{agent}` | Replaces the agent, but not its harness. |
| `DELETE /v1/agents/{agent}` | Deletes the agent, ends its sessions and deletes their sandboxes. `204 No Content`, or `409 session_busy` while a turn of one of its sessions has not ended. A deleted agent is not found. |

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

Changes apply to each session from its next turn. The agent's address over
A2A is `/a2a/agents/{agent}`: see [A2A](./a2a.md).
