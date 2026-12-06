---
title: Network and egress
description: What a sandbox can reach, how the egress gateway puts the keys and headers of model providers and MCP servers into requests, and what it logs.
---

A sandbox reaches the outside only through the egress gateway of
[Agent Substrate](https://github.com/agent-substrate/substrate), and only the
hosts that its egress policy allows.

![What the egress gateway does with each kind of traffic from a sandbox](../../../assets/diagrams/egress.svg)

## Allowed hosts

The Supervisor gives each session's sandbox a policy that allows:

- the hosts in `egress.allowedHosts`, which every sandbox may reach;
- the host of the agent's model provider;
- the hosts of the MCP servers at a URL in the agent's space, whether the
  session has them on or not.

Each turn updates the policy if the provider or the space's servers have
changed, and the sandbox takes the change within seconds.

`egress.allowedHosts` lists URLs; their paths are ignored. A host may be `*`
for any host, or start with `*.` for exactly one more label:
`*.example.com` matches `api.example.com`, but neither `example.com` nor
`a.api.example.com`. A URL without a port means its scheme's default port.
The default, `https://*` and `http://*`, allows any host. If agents install
packages, as MCP servers started with `npx` or `uvx` do, allow the package
registries.

Sandboxes resolve only the names that their policy allows, and reach hosts
by name only:

- Give a Service in the cluster its full name, such as
  `models.llm.svc.cluster.local`: a resolver's search domain would turn a
  short name into another name.
- A policy cannot name an IP address, so model providers and MCP servers
  cannot be registered at one, except at a loopback address.

A connection that the gateway does not read is checked only when it opens,
and keeps going even if a later turn's policy no longer allows its host.

## Keys and headers

A sandbox never holds a provider's key or the header values of a provider
or an MCP server. The harness sends the placeholder `aviary` in their place.
The gateway reads the requests to the provider and to the MCP servers, with
a certificate that the sandbox trusts, and puts the real values in. A
Supervisor hands a value to the gateway only while a turn runs in the
session, and only for the host of the value's provider or MCP server. It
hands a server's values only while the server is on in the session.

HTTPS to other hosts passes through the gateway unread.

## Agents that call agents

An agent can call other agents over [A2A](../reference/api/a2a.md) at the
address in `AVIARY_A2A_URL`, which every sandbox can reach. It sends the
placeholder in `AVIARY_A2A_TOKEN` as its bearer token, and the gateway
replaces it with a token that names the sandbox and its session.

From a sandbox, the API accepts only calls to agents, and only while a turn
runs in the session. Where callers [sign in](./sign-in.md#clients), the
agent calls as the sender of its turn. A chain of agents calling each other
holds at most `limits.maxAgentDepth` agents below the session that a client
opened; with `0`, no agent can open a session with another.

If the API is also exposed outside the cluster over HTTPS, a sandbox that
calls that address is treated as any other caller: authenticate callers
there.

## Localhost

`egress.localhost` names the host that sandboxes reach in place of
`localhost` or a loopback address in the URL of a model provider or an MCP
server, for an installation on one machine. Without it, the API refuses such
URLs.

## The log

The gateway logs every connection that it does not read, with its host name
as `sni`, and every request that it reads, with its `authority`, `method`,
`path` and `status`. Each line is JSON, with `time` and `duration_ms`, and
names whom the traffic is for:

- `turn`: the running turn or, between turns, the last one;
- `session` and `agent`;
- `space`: the agent's [space](./spaces.md);
- `user` and `issuer`: the turn's sender, where callers
  [sign in](./sign-in.md#sessions).

If no Supervisor can say whom traffic is for, the connection fails. The
lines go to the standard output of the `envoy` container of the
`atenet-egress` Deployment in `ate-system`;
[Observability](./observability.md#the-egress-log) shows them in Grafana.

Supervisors also log every value that they hand the gateway, with the same
fields and the provider or MCP server and header that it is for.

## The Supervisors

The Supervisors listen on three ports: the API on 8080, the egress gateway's
questions on 50051, and metrics on 9092. The chart's network policy admits
only Substrate's gateway to 50051, and lets only the Supervisors reach
Substrate's API.
