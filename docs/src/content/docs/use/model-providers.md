---
title: Model providers
description: Register the endpoints of the models that agents use, with their keys and headers, which never reach a sandbox.
---

A model provider is an endpoint of models, such as OpenAI's API, an AI
gateway or a model server of your own, with the key and headers that every
request to it carries. Each agent uses one model of one provider.

## Register a provider

```bash
aviary providers create --name models --url https://api.openai.com/v1 --api-key-file ./openai.key \
  --header openai-organization=org-acme
```

- `--url` is the base URL, to which a harness adds the path of its API, such
  as `/chat/completions`.
- `--api-key-file` reads the key from a file, or from standard input with
  `-`. Requests carry it as `Authorization: Bearer <key>`. A local model
  server may need no key.
- `--header NAME=VALUE` adds a header in plain text, such as a tenant or a
  gateway's routing header. `--header-file NAME=FILE` adds one whose value
  is a secret.

The same, over the API:

```bash
curl -X POST http://localhost:8080/v1/providers -H 'Content-Type: application/json' \
  -d '{"name": "models", "url": "https://api.openai.com/v1", "api_key": {"secret": {"value": "sk-…"}},
       "headers": [{"name": "openai-organization", "value": "org-acme"}]}'
```

## Keys and headers stay out of sandboxes

A sandbox never holds a provider's key or header values. The harness gets
placeholders, and the [egress gateway](../operate/egress.md) puts the real
values into each request to the provider.

Each key or header value is stored in one of three ways:

- **A secret**, encrypted with the installation's
  [key](../operate/installation.md#encryption-keys). The API never shows it
  again. `--api-key-file` and `--header-file` send secrets. The API takes
  secrets only if the installation has an encryption key.
- **Plain text**, which the API shows to anyone who can read the provider.
  Use it only for values that are not secret.
- **A key in the space's secret store**, where the space
  [declares one](../operate/spaces.md#a-spaces-secret-store):
  `--api-key-ref openai`, or `--header-ref NAME=KEY` for a header.

## The user's token in place of a key

Where callers [sign in](../operate/sign-in.md#users-tokens), a provider can
use the token of the person who sent the turn in place of a key, such as an
AI gateway that checks your users' tokens:

```bash
aviary providers create --name gateway --url https://ai-gateway.example.com/v1 --user-token
```

The installation must list the provider's host in `auth.userTokenHosts`.

## Change a provider

```bash
aviary providers update models --url https://gateway.example.com/v1
```

When the URL changes, give the secrets again, so that they never go to an
endpoint they were not meant for. Agents use the change from their next
turn.

## A model on the local machine

The local cluster of the [quick start](../start/quick-start.md) reaches the
machine it runs on at `localhost`, so a model server there is registered at
its usual address, such as `http://localhost:11434/v1`. Other installations
need [`egress.localhost`](../operate/egress.md#localhost) for this.

## Delete a provider

```bash
aviary providers delete models
```

[Registry](../reference/api/registry.md#model-providers) lists all the
provider's fields.
