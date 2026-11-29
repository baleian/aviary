---
title: Model providers
description: How a project connects its agents to model endpoints, and what happens to the keys.
---

A model provider is the base URL of a model endpoint and its API key: a
provider's API, an AI gateway or your own model server. A project registers
its providers, and each agent uses a model at one of them. An agent's turns
send their model requests to its provider's endpoint, for the agent's model.

## Adding a provider

In the web UI, **Add provider** under **Model providers** asks for a name,
the URL and the key. The key can be stored in Aviary, read from one of the
project's [secret stores](./secret-stores.md), or left out for an endpoint
that takes none. Other headers that the endpoint needs are under
**Advanced**. **Test connection** lists the endpoint's models before you
save the provider. For the API, see
[Model providers](../reference/api/connections.md#model-providers).

![The form of a new model provider](../../../assets/screens/add-provider.png)

Which API the endpoint must serve depends on the harness of the agents that
use it: see
[the harness images](../operate/harness-images.md#the-images-in-this-repository).

## How providers behave

- **Secrets are write-only.** A key, or a header's secret, is stored
  encrypted with a key of the installation that the database does not hold.
  A provider is returned with `{"stored": true}` in its place, as
  `"api_key": {"stored": true}`.
- **A stored secret stays with its URL.** When you replace a provider, a
  secret given as `{"stored": true}` is kept only if the URL stays the same,
  so a stored secret does not follow the provider to another endpoint.
- **A secret can stay in one of the project's secret stores.** Aviary then
  stores the secret's location, not the secret, and reads it from the store
  when a model request needs it. See [Secret stores](./secret-stores.md).
- **A key goes only to its host.** A turn's harness sends its model requests
  to the provider's URL with a placeholder key, and the egress gateway
  replaces it with the real key in every request to the URL's host and
  port. A request to another host carries no key, and a provider without a
  key gets the placeholder itself, as `Authorization: Bearer aviary`. See
  [Network and egress](../operate/egress.md#secrets).
- **An endpoint can need headers besides its key**, such as a gateway that
  routes requests by a header. A provider has up to 20 of them, as
  `"headers": [{"name": "x-gateway-route", "value": "team-a"}]`, and the
  harness sends them with its model requests. Headers that control where or
  how a request is sent, such as `host`, are not allowed, and neither is
  `authorization`, which carries the key. A secret value is given like a
  key, as `{"name": "x-team-token", "secret": {"value": "..."}}` or by its
  location in a secret store, and the egress gateway adds it. Other values
  are not secret, and a provider is returned with them.
- **A provider can be replaced while turns use it.** Their next model
  request gets the new key and secrets if the URL keeps its scheme, host and
  port, and no secrets otherwise. The next turn gets the new URL and
  headers.
- **A provider's models can be listed**, before it is registered and after.
  The Supervisor asks the endpoint directly, with its key and headers, so an
  endpoint that it cannot reach, or a key that the endpoint refuses, shows
  at once instead of as a failed turn. An endpoint that has no list of
  models answers 404, which still shows that it was reached. The Supervisor
  does not connect to loopback or link-local addresses, or to the addresses
  of cloud metadata servers.
- **A provider's host must be a name**, which the sandboxes of its turns may
  reach whatever `sandboxes.allowedHosts` says. A URL with an IP address in
  its place is refused, except a loopback address. A Service in the cluster
  needs its full name, such as `models.llm.svc.cluster.local`.
- **A provider can be at `localhost` or a loopback address** only if
  `sandboxes.localhost` names a host that stands in for it; otherwise its URL
  is refused. The sandboxes and the Supervisor reach that host, on the port
  of the provider's URL.
