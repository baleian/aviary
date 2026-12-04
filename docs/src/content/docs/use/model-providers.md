---
title: Model providers
description: Register the endpoints of the models that agents use, with their keys and headers, which never reach a sandbox.
---

A model provider is an endpoint of models, such as OpenAI's API, an AI
gateway or a model server of your own, and what every request to it
carries: a key, and other headers. Each agent uses one model of one
provider.

## Register a provider

```bash
aviary providers create --name models --url https://api.openai.com/v1 --api-key-file ./openai.key
```

- `--url` is the endpoint's base URL, to which a harness adds the path of
  its API, such as `/chat/completions`. It begins with `https://` or
  `http://`, and has no user name, query or fragment.
- `--api-key-file` reads the key from a file, or from the standard input
  with `-`. Every request to the endpoint carries it as
  `Authorization: Bearer <key>`. A provider without a key, such as a local
  model server, has none.
- `--header-file NAME=FILE` adds a header to every request, with the value
  in the file, such as a tenant or a gateway's routing header. A provider has
  at most 15 headers.

The same, over the API:

```bash
curl -X POST http://localhost:8080/v1/providers -H 'Content-Type: application/json' \
  -d '{"name": "models", "url": "https://api.openai.com/v1", "api_key": "sk-…"}'
```

## Keys and headers stay out of sandboxes

A sandbox never holds a provider's key or the values of its headers. The
harness is given the provider's URL and placeholders in their places, and
the [egress gateway](../operate/egress.md) puts the real values into each
request to the provider's host. The API never returns them either: it shows
whether a provider has a key, and the names of its headers.

:::caution
The keys and header values are stored in the database as they are given.
Restrict who can read the database and its backups.
:::

## Change a provider

```bash
aviary providers update models --url https://gateway.example.com/v1
```

A provider keeps its key and the values of its headers while its URL stays
the same. When the URL changes, give them again, so that they go to no
other endpoint: the API refuses the change otherwise. Agents use the change
from their next turn.

## A model on the local machine

A provider's URL may be at `localhost` or a loopback address only if the
installation names the host that sandboxes reach in its place, with
`egress.localhost`. The local cluster of the
[quick start](../start/quick-start.md) names the machine it runs on, so a
model server there is registered at its usual address, such as
`http://localhost:11434/v1`.

## Delete a provider

```bash
aviary providers delete models
```

A provider that an agent uses cannot be deleted: change or delete the agent
first.

[Registry](../reference/api/registry.md#model-providers) describes the
provider's fields and rules.
