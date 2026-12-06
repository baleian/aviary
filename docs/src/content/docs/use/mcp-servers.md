---
title: MCP servers
description: Give agents tools from MCP servers, at a URL or as a command that runs in the sandbox.
---

An agent uses the tools of the
[MCP servers](https://modelcontextprotocol.io) that it names. A server is
one of two kinds:

- **At a URL**, over Streamable HTTP. The egress gateway adds the server's
  headers to its requests, so the sandbox never holds their values. SSE is
  not supported.
- **A command** that the harness runs in the sandbox over stdio, such as
  `npx -y @modelcontextprotocol/server-filesystem` or `uvx mcp-server-time`.
  The harness images include `npx` and `uvx`.

Over the API, see [MCP servers](../reference/api/registry.md#mcp-servers) in
the API reference, which also lists every field.

## A server at a URL

```bash
aviary mcp create --name search --url https://mcp.example.com/mcp --header-file authorization=./token \
  --header x-region=eu
```

Headers work as a [model provider's](./model-providers.md#keys-and-headers-stay-out-of-sandboxes)
do: `--header-file` for a secret, `--header` for plain text, and
`--header-ref` for a key in the space's secret store. `--user-token` sends
the token of the person who sent the turn, as a
[provider](./model-providers.md#the-users-token-in-place-of-a-key) can.

## A command

```bash
aviary mcp create --name time --command uvx --arg mcp-server-time --env TZ=Europe/Berlin
```

The command runs in the sandbox for as long as the harness runs. Its
arguments and environment reach the sandbox as they are, so keep secrets
out of them. Give the command every variable that it needs with `--env`:
harnesses differ in what else they pass on.

A command that downloads its package, as `npx` and `uvx` do, needs the
installation to [allow](../operate/egress.md#allowed-hosts) the package
registry. A server that takes too long to start is left out of the turn.

## Give an agent the server

```bash
aviary agents update helper --mcp search --mcp time
```

`--mcp` replaces all of the agent's servers. The agent uses them from its
next turn.

An editor of the space can also turn servers on or off for a session of
their own, over the [API](../reference/api/sessions.md#mcp-servers) or with
[`/mcp`](./terminal-ui.md#talk-to-an-agent) in the terminal UI.

## Delete a server

```bash
aviary mcp delete search
```

Agents and sessions that use the server go on without it.
