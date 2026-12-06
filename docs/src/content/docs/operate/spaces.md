---
title: Spaces
description: How an installation declares the spaces of its agents with Space resources, who uses each, its secret store, and what deleting one deletes.
---

A space holds agents, model providers and MCP servers, and the sessions of
its agents. Each space's sandboxes run in an
[Agent Substrate](https://github.com/agent-substrate/substrate) atespace of
its own. Every installation has the space `default`.

## Declaring a space

A `Space` resource in the release's namespace declares a space of its name:

```yaml
apiVersion: aviary.io/v1alpha1
kind: Space
metadata:
  name: team-a
  namespace: aviary-system
spec: {}
```

```bash
kubectl apply -f team-a.yaml
kubectl get spaces -n aviary-system
```

The Supervisors create the space and its atespace, and set the Space's
condition `Ready`. A space's name is a DNS label of at most 56 characters.

Kubernetes RBAC on `spaces.aviary.io` decides who may declare and delete
spaces, not Aviary.

## Who uses a space

Where callers [sign in](./sign-in.md), a Space names its editors and
members as rules that match claims:

```yaml
apiVersion: aviary.io/v1alpha1
kind: Space
metadata:
  name: team-a
  namespace: aviary-system
spec:
  editors:
    - claim: groups
      values: [team-a-leads]
  members:
    - claim: groups
      values: [team-a]
```

Changes apply to the next request. The space `default` takes its editors and
members from the chart's values `spaces.default`.

## A space's secret store

A space can keep the keys and header values of its providers and MCP
servers in a Vault or OpenBao server of its own, as the keys of one secret
in a KV version 2 secrets engine. The Space names the secret, and a
Kubernetes Secret in the release's namespace that holds the token for
reading it:

```yaml
spec:
  secretProvider:
    vault:
      address: https://vault.example.com
      mount: secret
      path: team-a/aviary
      token:
        secretRef: {name: team-a-vault, key: token}
```

`mount` defaults to `secret`, and the token can also be given in plain text
as `token: {value: …}`. The space's providers and servers then name a value
by its key, such as
`--api-key-ref openai`. The Supervisors cache what they read for 30 seconds,
so a changed value takes effect within that time. The Space's condition
`SecretProviderReady` tells whether the store can be read, and the space's
editors can [check](../reference/api/registry.md#check-a-spaces-secret-store)
which of the keys that its values name the store has. The chart's
values `spaces.default.secretProvider` declare the store of the space
`default`.

:::caution
An editor of the space can send any value of the secret to any endpoint, by
naming its key in a provider at that endpoint. Give each space a token that
reads only the space's secret: a broader token lets whoever can change the
Space read more by changing the path.
:::

## What is in a space

Providers, MCP servers and agents are registered in a space: `space` in the
API, `--space` in the `aviary` command, and `default` without either. An
agent's provider and MCP servers must be in the agent's space.

## Deleting a space

Deleting the Space deletes everything in it: the Supervisors cancel the
running turns, end the sessions and delete their sandboxes, delete the
agents, providers and MCP servers, and then delete the atespace. This cannot
be undone.

Uninstalling the chart keeps the `Space` definition, so uninstalling does not
delete spaces.
