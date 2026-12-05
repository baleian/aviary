---
title: Spaces
description: How an installation declares the spaces of its agents with Space resources, who uses each, and what deleting one deletes.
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
