---
title: Secret stores
description: How a project keeps its keys in its own store, and gives Aviary their locations.
---

A project that keeps its secrets in its own store can register the store,
and then give a secret's location in the store instead of the secret
itself. This works for a model provider's key and for the secret of a
provider's or an MCP server's header.

```sh
store=$(curl -s -X POST localhost:8080/v1/projects/$project/secret-stores \
  -d '{"name": "team store", "kind": "kv-v2", "credential": {"value": "..."},
       "settings": {"address": "https://secrets.example.com:8200", "mount": "secret", "role_id": "..."}}' | jq -r .id)
provider=$(curl -s -X POST localhost:8080/v1/projects/$project/providers \
  -d '{"name": "a model server", "url": "https://api.example.com/v1",
       "api_key": {"store": "'$store'", "path": "team/model", "key": "api_key"}}' | jq -r .id)
```

In the web UI, **Register store** under **Secret stores** asks for the same
settings. The forms for model providers and MCP servers then accept a
secret's location in the store.

## How stores behave

- **The kind says how the store is accessed.** `kv-v2` is a store that
  serves the KV version 2 HTTP API and accepts AppRole logins, such as
  OpenBao. Its settings are its address, the mount of its secrets and the
  role ID, and its credential is the role's secret ID. A secret is at a path
  below the mount and holds values under keys. Other kinds of store need a
  [plugin](../operate/plugins.md).
- **The installation decides where stores may be.** The Supervisor connects
  to the stores itself, so a project can register a store only at a host
  that `supervisor.secretStores.allowedHosts` lists. By default it lists
  none.
- **Errors show at once.** The Supervisor logs in to a store before it
  accepts the store, and reads a secret from its location before it accepts
  the provider or MCP server that uses it.
- **Values are read when they are used.** A Supervisor caches a value for
  `supervisor.secretStores.cacheSeconds`, 60 by default, and never longer:
  a secret that changes or is removed in the store is picked up by the
  requests that use it within that time. The cache is bounded in size, and a value
  larger than 8 KiB is not accepted as a secret.
- **A secret that cannot be read fails the request.** The egress gateway
  answers the request with a 503 and logs the reason in its `ext-proc`
  container, and turns that use other providers continue.
- **The credential is stored encrypted**, like a provider's key. A store is
  returned with `"credential": {"stored": true}`.
- **Give the role no more access than Aviary needs.** Anyone who can create
  a provider in the project can have any value that the role can read sent
  to an endpoint of their choice.

## Try it locally

`make openbao` installs OpenBao in dev mode in the local cluster, which
keeps its data in memory. It is at `http://openbao.aviary-data:8200`, so
add `openbao.aviary-data:8200` to `supervisor.secretStores.allowedHosts`.
Its root token is in the Secret `openbao-root` in the namespace
`aviary-data`. `make vault` installs Vault the same way, at
`http://vault.aviary-data:8200`, with its root token in `vault-root`.
