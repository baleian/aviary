---
title: MCP servers
description: Give agents tools from MCP servers, at a URL or as a command that runs in the sandbox.
---

An agent uses the tools of the
[MCP servers](https://modelcontextprotocol.io) that it names. A server is
one of two kinds:

- **At a URL**, over Streamable HTTP. Every request to it carries the
  server's headers, which the egress gateway puts in: the sandbox never
  holds their values.
- **A command** that the harness runs in the sandbox, over stdio, such as
  `npx -y @modelcontextprotocol/server-filesystem` or `uvx mcp-server-time`.
  The images have `npx` and `uvx`.

Servers over SSE are not supported.

## A server at a URL

```bash
aviary mcp create --name search --url https://mcp.example.com/mcp --header-file authorization=./token \
  --header x-region=eu
```

`--header-file NAME=FILE` reads a header's value from the file as a secret,
such as `Bearer …` for `authorization`, and `--header NAME=VALUE` gives one
in plain text. A server has at most 20 headers. Its values are kept as a
[model provider's](./model-providers.md#keys-and-headers-stay-out-of-sandboxes)
are: secrets encrypted, and kept while the URL stays the same.
`--header-ref NAME=KEY` names a value in the space's
[secret store](../operate/spaces.md#a-spaces-secret-store).
`--user-token` has the server's requests carry the token of the turn's
sender, as a [provider's](./model-providers.md#a-provider-of-the-users-token)
can, in place of an `authorization` header of its own.

## A command

```bash
aviary mcp create --name time --command uvx --arg mcp-server-time --env TZ=Europe/Berlin
```

The command runs as the agent, in the sandbox, for as long as the harness
runs. Its arguments and environment reach the sandbox as they are, so keep
secrets out of them. Harnesses pass a server the variables of its `env`, and
differ in what else they pass: Codex passes only a few, such as `HOME` and
`PATH`.

A command that downloads its package, as `npx` and `uvx` do, needs the
installation to [allow](../operate/egress.md#allowed-hosts) the package
registry's host. A harness waits about 30 seconds for a server to start;
one that takes longer is left out until the harness starts again.

## Give an agent the server

```bash
aviary agents update helper --mcp search --mcp time
```

`--mcp` replaces all the agent's servers. The agent uses them from its next
turn. The harness names a server's tools after the server's name, in
lowercase letters, digits and hyphens. Two servers of a space whose names
come out the same are numbered in the order in which they were registered,
so that a server's tools keep their names whichever servers a turn uses.

## Turn servers on and off in a session

A session uses its agent's servers, and an editor of the space can turn
others of the space on for one session, or some of the agent's off, from
the session's next turn: see
[Sessions](../reference/api/sessions.md#mcp-servers).

## Delete a server

```bash
aviary mcp delete search
```

The agents and the sessions that use a deleted server go on without it.

[Registry](../reference/api/registry.md#mcp-servers) describes the server's
fields and rules.
