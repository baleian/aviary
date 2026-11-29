---
title: Network and egress
description: What a sandbox can reach, how Agent Substrate's egress gateway puts the secrets of model providers and MCP servers into requests, and what is logged.
---

A sandbox reaches the outside only through the egress gateway of
[Agent Substrate](https://github.com/agent-substrate/substrate), and only the
hosts that its egress policy allows.

![What leaves a sandbox, and what the egress gateway does with it](../../../assets/diagrams/egress.svg)

For each turn, the Supervisor gives the session's sandbox a policy that
allows:

- the hosts that every sandbox may reach, `sandboxes.allowedHosts`;
- the host of the model provider of the turn's agent;
- the hosts of the MCP servers that the session has turned on.

The gateway refuses connections to any other host, and the sandbox resolves
only the names that its policy allows. A search domain that the resolver
appends to a short name makes another name, so give a Service in the cluster
its full name, such as `models.llm.svc.cluster.local`. The policy cannot
name an IP address: only a pattern that allows every host, such as
`http://*`, lets a sandbox connect to one, so reach hosts by name. For the
same reason, a model provider or an MCP server cannot be registered at an
IP address other than a loopback address.

The gateway checks each new connection, and each request that it reads,
against the sandbox's policy. A connection that it passes through unread is
checked only when it opens: it keeps going until it ends, even if a later
turn's policy no longer allows its host.

## Secrets

A sandbox never holds the secrets of model providers or MCP servers. In
place of the provider's API key, and of each header with a secret value, the
harness sends the placeholder `aviary`. The gateway reads the requests to
such a host, presenting a certificate of its own that the sandbox trusts,
asks a Supervisor for the secret, and puts it in place of the placeholder. A
Supervisor gives a secret only while a turn runs in the sandbox's session,
only one of the turn's model provider or of an MCP server that the session
has on, and only while that provider's or server's URL has the scheme, host
and port that the turn started with. A secret in a secret store is read when
the gateway asks for it, and cached for
`supervisor.secretStores.cacheSeconds`.

The gateway puts a secret into every request to its host and port that has
the secret's header, whatever the path. So a model provider and an MCP
server, or two MCP servers, at the same host and port cannot both send a
header of the same name if one of them has a secret value: such an MCP
server is left out of the turn, and the Supervisor logs a warning.

HTTPS connections to other hosts pass through the gateway unread.

## What the sandboxes may reach

- `sandboxes.allowedHosts` lists the hosts that every sandbox may reach, as
  URLs such as `https://*.example.com`, where `*` stands for exactly one
  label, or alone for any host. By default, any host on the HTTPS and HTTP
  ports.
- `sandboxes.localhost` names the host that replaces `localhost` or a
  loopback address in the URLs of model providers and MCP servers, for an
  installation on one machine.

See [Configuration](../reference/configuration.md#sandboxes) for the
values.

## The log

The gateway logs every connection that it passes through unread, with the
host name as `sni`, and every request that it reads, with its `authority`,
`method`, `path` and `status`. Each line is JSON, with the `time` at which
the connection or request started and its `duration_ms`. It also says whom
the traffic is for, as a Supervisor told the gateway when the sandbox opened
the connection or sent the request:

- `turn`, `session`, `agent` and `project`: the turn that runs in the session
  or, between turns, the last one that ran;
- with an identity provider, `user`, `username` and `subject`: who sent the
  turn's message, as the user ID that `GET /v1/me` returns, the username if
  the identity provider gives one, and the identity provider's subject.

The gateway asks about a request only once the sandbox's policy allows it. A
connection or request that no Supervisor answers for fails after three
retries. The lines go to the standard output of the `envoy` container of the
`atenet-egress` Deployment in `ate-system`.

A Supervisor logs every secret that it gives the gateway as a JSON line on
its standard output, with the same fields, `provider` or `mcp_server` for
whose secret it is, and `header`.

How long the lines are kept depends on the cluster's log collection.
