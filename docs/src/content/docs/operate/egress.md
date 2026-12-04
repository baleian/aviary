---
title: Network and egress
description: What a sandbox can reach, how the egress gateway puts the keys and headers of model providers and MCP servers into requests, and what it logs.
---

A sandbox reaches the outside only through the egress gateway of
[Agent Substrate](https://github.com/agent-substrate/substrate), and only the
hosts that its egress policy allows.

## Allowed hosts

For each turn, the Supervisor gives the session's sandbox a policy that
allows:

- the hosts that every sandbox may reach, `egress.allowedHosts`;
- the host of the model provider of the turn's agent;
- the hosts of the agent's MCP servers at a URL.

`egress.allowedHosts` lists URLs whose paths are ignored. A host name may
be `*` for any host, or start with `*.` for one more label: `*.example.com`
matches `api.example.com`, but neither `example.com` nor
`a.api.example.com`. A URL without a port means its scheme's default port.
The default, `https://*` and `http://*`, allows any host. An installation
whose agents install packages, as MCP servers started with `npx` or `uvx`
do, allows the hosts of the package registries.

The gateway refuses connections to any other host, and the sandbox resolves
only the names that its policy allows. A search domain that the resolver
appends to a short name makes another name, so give a Service in the
cluster its full name, such as `models.llm.svc.cluster.local`. The policy
cannot name an IP address: only a pattern that allows every host lets a
sandbox connect to one, so reach hosts by name. For the same reason, a model
provider or an MCP server cannot be registered at an IP address other than a
loopback address.

The gateway checks each new connection, and each request that it reads,
against the sandbox's policy. A connection that it passes through unread is
checked only when it opens: it keeps going until it ends, even if a later
turn's policy no longer allows its host.

## Keys and headers

A sandbox never holds the key of a model provider or the header values of a
provider or an MCP server. In their places the harness sends the
placeholder `aviary`, and the gateway, which reads the requests to those
hosts presenting a certificate of its own that the sandbox trusts, puts the
values in:

- **A provider's key and headers** go into every request to the provider's
  host. The gateway asks a Supervisor for each value, and a Supervisor gives
  one only while a turn of the provider's agent runs in the sandbox's
  session, and only for the provider's scheme, host and port.
- **An MCP server's headers** go into every request that names the server
  with the header `x-aviary-mcp`, which the harness is given with the
  server. The gateway asks a Supervisor for the server's headers on each
  request, which it gives only while a turn of an agent that uses the server
  runs in the session, and only to the server's host. Servers can share a
  host, and a path.

HTTPS to other hosts passes through the gateway unread.

## Localhost

`egress.localhost` names the host that sandboxes reach in place of
`localhost` or a loopback address in the URL of a model provider or an MCP
server, for an installation on one machine. Without it, the API refuses such
URLs.

## The log

The gateway logs every connection that it passes through unread, with the
host name as `sni`, and every request that it reads, with its `authority`,
`method`, `path` and `status`. Each line is JSON, with the `time` at which
the connection or request started and its `duration_ms`, and says whom the
traffic is for, as a Supervisor told the gateway when the sandbox opened the
connection or sent the request:

- `turn`: the turn that runs in the session or, between turns, the last
  one that ran;
- `session` and `agent`: the turn's session and agent.

The gateway asks only about traffic that the sandbox's policy allows. A
connection or request that no Supervisor answers for fails after three
retries. The lines go to the standard output of the `envoy` container of the
`atenet-egress` Deployment in `ate-system`. How long they are kept depends
on the cluster's log collection; [Observability](./observability.md#the-egress-log)
shows them in Grafana.

A Supervisor logs every value that it gives the gateway as a JSON line on
its standard output, with the same fields, and the provider or MCP server
and the header that it is for.

## The Supervisors

The Supervisors take connections on three ports: the API on 8080, the
egress gateway's questions on 50051, which only the gateway reaches and
which checks the gateway's certificate, and the metrics on 9092. The chart's
network policy admits only Substrate's gateway to 50051. Of the release's
namespace, only the Supervisors reach Substrate's API.
