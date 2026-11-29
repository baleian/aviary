---
title: MCP servers
description: How a project registers MCP servers, and how agents and sessions use their tools.
---

A project registers MCP servers by their URL.

## Adding a server

In the web UI, **Add MCP server** under **MCP servers** asks for a slug, an
optional name, the URL, the transport and the headers that the server
needs. **Test connection** lists the server's tools before you save it. The
list of servers shows each server's tools and the agents that use it. For
the API, see [MCP servers](../reference/api/connections.md#mcp-servers).

![The MCP servers of a project](../../../assets/screens/mcp-servers.png)

An agent gets its servers when it is created or changed, and a session
turns servers on and off in its details, from its next message on.

## How servers behave

- **A server is reached over Streamable HTTP or SSE.** A server that runs
  as a local process over stdio cannot be registered.
- **Its slug is the name that a harness gives it**, and the harness names
  the server's tools after it, so the slug cannot be changed. `aviary` is
  taken by the runner's own server.
- **Its headers work like a provider's**, except that `authorization` is
  allowed, since servers take their tokens there. A secret value is stored
  encrypted or read from a secret store, and is kept only while the URL
  stays the same. MCP's own headers, such as `mcp-session-id`, cannot be
  set.
- **Its tools are listed when it is registered or replaced**, and on
  request. The Supervisor asks the server directly, with the server's
  headers, so a server that it cannot reach, or a token that the server
  refuses, shows at once. A server that does not answer is registered
  anyway, and keeps the tools that it last listed while its URL stays the
  same.
- **The host of a server is a name**, as for a model provider: the
  sandboxes of the sessions that have the server on may reach it.
- **An agent names the servers that its sessions start with**, and a
  session can turn any of the project's servers on or off. A session stores
  only how it differs from its agent, and follows the agent otherwise.
  Deleting a server removes it from the agents and sessions that had it.
- **A turn's harness reaches the servers that its session has on** at their
  URLs, with their headers. It sends a placeholder in place of each secret,
  and the egress gateway adds the secret while the session has the server
  on and the server's URL keeps its scheme, host and port. So a server that
  is turned off, or moved to another host, during a turn gets no secret from
  then on. A harness keeps the servers that it started with: the turn after a
  change starts a new harness, which resumes the session. A harness is not
  given servers whose transport it does not support, and each of its turns
  lists them in an `mcp.unsupported` event.
- **A server whose header clashes at its host is left out of a turn.** A
  server at the same host and port as the model provider, or as another of
  the session's servers, cannot send a header of the same name as theirs,
  such as `authorization` with the provider's key, when either has a
  secret: see [Network and egress](../operate/egress.md#secrets).
