---
title: Network and egress
description: What a sandbox can reach, how the egress gateway puts the keys and headers of model providers and MCP servers into requests, and what it logs.
---

A sandbox reaches the outside only through the egress gateway of
[Agent Substrate](https://github.com/agent-substrate/substrate), and only the
hosts that its egress policy allows.

![What the egress gateway does with each kind of traffic from a sandbox](../../../assets/diagrams/egress.svg)

## Allowed hosts

Sandboxes reach only the hosts in `egress.allowedHosts`, model providers and
MCP servers included, and the host that `egress.localhost` names, at any
port.

`egress.allowedHosts` lists URLs; their paths are ignored. A host may be `*`
for any host, or start with `*.` for exactly one more label:
`*.example.com` matches `api.example.com`, but neither `example.com` nor
`a.api.example.com`. A URL without a port means its scheme's default port.
The default, `https://*` and `http://*`, allows any host. If agents install
packages, as MCP servers started with `npx` or `uvx` do, allow the package
registries.

To let agents call services at any port, such as those on your own machine
in a local installation, set `egress.allowAnyHttpPort` to `true`. Sandboxes
then reach every host over plain HTTP, whatever `egress.allowedHosts` says.
This includes the HTTP services of the cluster and the networks around it.
HTTPS still needs an entry for each port other than 443, such as
`https://*:8443`.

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
Supervisor hands a value to the gateway only while the agent is working in
the session, and only for the host of the value's provider or MCP server. It
hands a server's values only while the server is on in the session.

The agent is working during a turn, while its subagents continue after the
turn, and while it replies to background work on its own. A background
command that still runs gives no access by itself.

HTTPS to other hosts passes through the gateway unread.

## Agents that call agents

An agent can call other agents over [A2A](../reference/api/a2a.md) at the
address in `AVIARY_A2A_URL`, which every sandbox can reach. It sends the
placeholder in `AVIARY_A2A_TOKEN` as its bearer token, and the gateway
replaces it with a token that names the sandbox and its session.

From a sandbox, the API accepts only calls to agents, and only while the
agent is working in the session. Where callers
[sign in](./sign-in.md#clients), the agent calls as the sender of its turn.
A chain of agents calling each other holds at most `limits.maxAgentDepth`
agents below the session that a client opened; with `0`, no agent can open a
session with another.

An agent can start a task with another only while Aviary can tell which turn
calls. It cannot in a [follow-up](../reference/api/sessions.md#follow-ups),
nor while a background command or the work of another turn goes on.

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

- `session` and `agent`;
- `space`: the agent's [space](./spaces.md);
- `turn`: the turn, if only one can have caused the traffic;
- `user` and `issuer`: the session's owner, where callers
  [sign in](./sign-in.md#sessions).

Traffic of [background work](../reference/api/sessions.md#background-work)
can have a user and no turn. When no turn or background work goes on, and
while a person's command such as a
[shell](../use/conversations.md#open-a-shell-in-the-sandbox) runs in the
sandbox and briefly after, lines name neither: the traffic may not be the
agent's.

If no Supervisor can say whom traffic is for, the connection fails. The
lines go to the standard output of the `envoy` container of the
`atenet-egress` Deployment in `ate-system`;
[Observability](./observability.md#the-egress-log) shows them in Grafana.

Supervisors also log every value that they hand the gateway, with the same
fields and the provider or MCP server and header that it is for.

A person's command reaches out only through the runner's proxy, and the
Supervisor that runs it logs each of its requests as
`request of a command in a sandbox`, with:

- `session`, `agent`, `space` and `sandbox`;
- `user` and `issuer`: the person who runs the command, where callers
  [sign in](./sign-in.md#sessions);
- `method`, `host` and `port`, and the `path` of a plain HTTP request;
- `address`: where the runner connected;
- `status`, `sent`, `received` and `duration_ms`, and `error` for a request
  that the proxy refused or could not pass on.

## The Supervisors

The Supervisors listen on three ports: the API on 8080, the egress gateway's
questions on 50051, and metrics on 9092. The chart's network policy admits
only Substrate's gateway to 50051, and lets only the Supervisors reach
Substrate's API.
