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
aviary providers create --name models --url https://api.openai.com/v1 --api-key-file ./openai.key \
  --header openai-organization=org-acme
```

- `--url` is the endpoint's base URL, to which a harness adds the path of
  its API, such as `/chat/completions`. It begins with `https://` or
  `http://`, and has no user name, query or fragment.
- `--api-key-file` reads the key from a file, or from the standard input
  with `-`, as a secret. Every request to the endpoint carries it as
  `Authorization: Bearer <key>`. A provider without a key, such as a local
  model server, has none.
- `--header NAME=VALUE` adds a header to every request, in plain text, such
  as a tenant or a gateway's routing header, and `--header-file NAME=FILE` one
  whose value is a secret, in the file. A provider has at most 15 headers.

The same, over the API:

```bash
curl -X POST http://localhost:8080/v1/providers -H 'Content-Type: application/json' \
  -d '{"name": "models", "url": "https://api.openai.com/v1", "api_key": {"secret": {"value": "sk-…"}},
       "headers": [{"name": "openai-organization", "value": "org-acme"}]}'
```

## Keys and headers stay out of sandboxes

A sandbox never holds a provider's key or the values of its headers. The
harness is given the provider's URL and placeholders in their places, and
the [egress gateway](../operate/egress.md) puts the real values into each
request to the provider's host.

A key or a header's value is in plain text or a secret:

- **A secret** is stored encrypted with the installation's
  [key](../operate/installation.md#encryption-keys), and the API shows only
  that it is stored. The `aviary` command sends the values of
  `--api-key-file` and `--header-file` as secrets.
- **Plain text** is stored as it is, and the API shows it to those who may
  read the provider: keep it for what is not secret, such as a tenant. Over
  the API, or with `-f`, a key can be in plain text too.
- **A key of the space's secret store**, where the space
  [declares one](../operate/spaces.md#a-spaces-secret-store), names the value
  in place of giving it: `--api-key-ref openai`, or
  `--header-ref NAME=KEY` for a header.

The API takes secrets only if the installation has an encryption key. See
[Values](../reference/api/registry.md#values).

## A provider of the user's token

Where callers [sign in](../operate/sign-in.md#users-tokens), a provider can
take the token of the session's owner in place of a key, such as an AI
gateway that checks your users' tokens:

```bash
aviary providers create --name gateway --url https://ai-gateway.example.com/v1 --user-token
```

The installation names the hosts of such providers in
`auth.userTokenHosts`.

## Change a provider

```bash
aviary providers update models --url https://gateway.example.com/v1
```

A provider keeps its secrets while its URL stays the same. When the URL
changes, give them again, so that they go to no other endpoint: the API
refuses the change otherwise. Agents use the change from their next turn.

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
