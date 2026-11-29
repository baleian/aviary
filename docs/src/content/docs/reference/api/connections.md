---
title: Connections
description: The requests for a project's model providers, MCP servers and secret stores.
---

[Model providers](../../use/model-providers.md), [MCP servers](../../use/mcp-servers.md) and
[Secret stores](../../use/secret-stores.md) describe how each of them behaves.

## Model providers

### Create a model provider

```http
POST /v1/projects/{id}/providers
```

Creates a model provider in the project and returns 201 with it. Body: `{"name": "...", "url": "...", "api_key": {"value": "..."}}`. `url` is the base URL of a model endpoint, and the key is sent to it as a bearer token. Its host must be a name: a `url` with an IP address in place of the name returns 400, unless the address is a loopback address, which stands for `localhost`. A `url` at `localhost` or a loopback address returns 400 unless [`sandboxes.localhost`](../configuration.md#sandboxes) names a host in its place. For a key in one of the project's secret stores, give its location instead: `"api_key": {"store": "...", "path": "...", "key": "..."}`. Leave out `api_key` for an endpoint that takes no key. Other headers that the endpoint needs go in `headers`: `[{"name": "...", "value": "..."}]`, or with a `secret`, given as a key is, in place of the value: `{"name": "...", "secret": {"value": "..."}}`. `authorization` is not one of them: the key goes in `api_key`. A header's name may have only letters, digits, `-`, `.`, `_` and `~`. Responses never contain a secret: a stored one shows as `{"stored": true}`, and one in a secret store as its location. See [Model providers](../../use/model-providers.md).

### List model providers

```http
GET /v1/projects/{id}/providers
```

Lists the project's model providers, oldest first: `{"providers": [...]}`.

### Read a model provider

```http
GET /v1/providers/{id}
```

Returns the provider.

### Replace a model provider

```http
PUT /v1/providers/{id}
```

Replaces a provider's name, URL, headers and key together: a provider given no headers or no key has none afterwards. While the URL stays the same, `{"stored": true}` in place of a secret keeps the stored one.

### List the models of an endpoint

```http
POST /v1/projects/{id}/providers/models
```

Lists the models of a model endpoint that does not have to be registered. Body: the `url`, `headers` and `api_key` of a provider, which is not stored, and optionally `provider`, the ID of the provider that these would replace: `{"stored": true}` then keeps that provider's secret, as in `PUT`. Aviary sends the endpoint `GET models` under its URL, with the headers and the key, as a turn's model requests carry them. Returns `{"reached": true, "status": 200, "models": ["..."], "duration_ms": 12}`: `status` is the status of the endpoint's response, and `models` the IDs of its models if the response is a list of models in the form of the OpenAI API. For an endpoint that did not answer, it returns `{"reached": false, "reason": "...", "duration_ms": 5003}`.

### List the models of a provider

```http
GET /v1/providers/{id}/models
```

Lists the models of a provider in the same way, with the provider's URL, headers and key.

## MCP servers

### Register an MCP server

```http
POST /v1/projects/{id}/mcp-servers
```

Registers an MCP server in the project and returns 201 with it. Body: `{"slug": "...", "name": "...", "url": "...", "transport": "http"}`, with `"transport": "sse"` for a server that is reached over SSE. The host of `url` must be a name, as for a provider. Headers that the server needs go in `headers`, as for a provider, and may include `authorization`. Aviary asks the server for its tools, and a server that lists them has `tools`; one that does not is registered without them. The slug `aviary` is reserved for the runner's own MCP server. Returns 409 if another server in the project has the slug. See [MCP servers](../../use/mcp-servers.md).

### List MCP servers

```http
GET /v1/projects/{id}/mcp-servers
```

Lists the project's MCP servers, oldest first: `{"mcp_servers": [...]}`.

### Read an MCP server

```http
GET /v1/mcp-servers/{id}
```

Returns the server.

### Replace an MCP server

```http
PUT /v1/mcp-servers/{id}
```

Replaces all of an MCP server but its slug, and asks the server for its tools again. While the URL stays the same, `{"stored": true}` in place of a secret keeps the stored one.

### Delete an MCP server

```http
DELETE /v1/mcp-servers/{id}
```

Deletes an MCP server. Returns 204.

### List the tools of a server

```http
POST /v1/projects/{id}/mcp-servers/tools
```

Lists the tools of an MCP server that does not have to be registered. Body: the `url`, `transport` and `headers` of a server, which is not stored, and optionally `server`, the ID of the server that these would replace: `{"stored": true}` then keeps that server's secret, as in `PUT`. Returns `{"reached": true, "status": 200, "tools": [{"name": "...", "description": "..."}], "duration_ms": 230}`. A server that answered but did not list its tools has no `tools`, and `status` is the first error status that it answered with, or 200 with a `reason`. For a server that did not answer, it returns `{"reached": false, "reason": "...", "duration_ms": 5003}`.

### Refresh the tools of a server

```http
POST /v1/mcp-servers/{id}/tools
```

Lists the tools of a registered MCP server in the same way, and stores them if the server lists them.

## Secret stores

### Register a secret store

```http
POST /v1/projects/{id}/secret-stores
```

Registers a secret store in the project and returns 201 with it. Body: `{"name": "...", "kind": "...", "settings": {...}, "credential": {"value": "..."}}`. Aviary checks the store before it accepts it. Responses show the credential only as `{"stored": true}`. See [Secret stores](../../use/secret-stores.md).

### List secret stores

```http
GET /v1/projects/{id}/secret-stores
```

Lists the project's secret stores, oldest first: `{"secret_stores": [...]}`.

### Read a secret store

```http
GET /v1/secret-stores/{id}
```

Returns the store.

### Replace a secret store

```http
PUT /v1/secret-stores/{id}
```

Replaces a secret store's name, kind, settings and credential together. The credential must be given again.
