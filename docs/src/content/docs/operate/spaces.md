---
title: Spaces
description: How an installation declares the spaces of its agents with Space resources, who uses each, its secret store, and what deleting one deletes.
---

A space holds agents, model providers and MCP servers, and the sessions of
its agents. The sandboxes of a space's sessions are in an
[Agent Substrate](https://github.com/agent-substrate/substrate) atespace of
the space's own. Every installation has the space `default`, whose
sandboxes are in the atespace that `substrate.atespace` names.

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

The Supervisors create the space, with an atespace whose name is the
space's followed by six random letters and digits, such as
`team-a-k3f9x2`, and report it in the Space's status: `atespace`, and the
condition `Ready`. The name of a space is a DNS label of at most 56
characters.

Who may declare and delete spaces is decided by the cluster's permissions
on `spaces.aviary.io` in the namespace, not by Aviary. The Supervisors may
only read the Spaces and report their status.

A Space named `default` reports the default space: it neither creates nor
deletes it, and the chart's values name the default space's editors and
members.

## Who uses a space

Where callers [sign in](./sign-in.md), a Space names who uses its space:
editors, who register its agents, model providers and MCP servers and talk
to its agents, and members, who talk to its agents. Each is a list of rules
of a claim and its values:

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

A change applies to the next request. The editors and members of the space
`default` are in the chart's values `spaces.default`. Where callers do not
sign in, the roles do nothing.

## A space's secret store

A space can keep the keys and header values of its model providers and MCP
servers in a secret store of its own: a Vault or OpenBao server, whose KV
version 2 secrets engine holds them as the keys of one secret. The Space
names the secret, and the token with which the Supervisors read it, from a
key of a Secret in the release's namespace:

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

`mount` is `secret` if it is left out, and the token can be in plain text,
as `token: {value: …}`. The space's providers and servers then name a value
by its key, as `{"secret": {"key": "openai"}}`
([Values](../reference/api/registry.md#values)), and the egress gateway puts
the value into their requests. The Supervisors read the secret when a value
is needed, and keep what they read for 30 seconds: a value that changes in
the store is used within that time. A value that cannot be read fails the
request.

The Space reports in its condition `SecretProviderReady` whether the
Supervisors read the store, with the reason if they cannot. The chart's
values `spaces.default.secretProvider` declare the store of the space
`default`.

:::caution
An editor of the space can send any value of the secret to any endpoint, by
naming its key in a provider at that endpoint. Give each space a token of
its own, which reads only the space's secret: a token that reads more lets
whoever changes the Space read more, by changing the path.
:::

The Supervisors read the Secrets of their namespace for the tokens: their
role cannot be narrowed to some Secrets, since Kubernetes names them only
one by one.

## What is in a space

Model providers, MCP servers and agents are registered in a space: the API
takes the space's name in `space`, and the `aviary` command takes it in
`--space`. Without one, they go to the space `default`. An agent's provider
and MCP servers are in the agent's space. See the
[registry](../reference/api/registry.md#spaces).

## Deleting a space

Deleting the Space deletes the space and everything in it. The Supervisors:

1. cancel the turns of the space's agents, which stop within the grace of
   a cancelled turn;
2. delete the agents, which ends their sessions, with the end reason
   `agent_deleted`, and deletes the sessions' sandboxes;
3. delete the space's model providers and MCP servers;
4. delete the space's atespace once no sandbox is left in it.

The name of a deleted space's atespace is never used again: a request that
Agent Substrate authorized for the old atespace could otherwise act on a new
one of the same name. A space declared again under the same name gets a new
atespace.

The chart keeps the definition of `Space` when it is uninstalled, so that
uninstalling does not delete the spaces.
