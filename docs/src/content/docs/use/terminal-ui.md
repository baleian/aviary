---
title: Terminal UI
description: Go through the spaces of an installation, what they hold, and their agents in a terminal UI.
---

`aviary tui` opens a terminal UI over the installation that the
[CLI](../reference/cli.md) reaches, with the same flags: `--server`,
`--token-file` and the kubeconfig's.

```bash
aviary tui
aviary tui --space team-a
```

## Spaces

The first screen says who the API takes you for, and lists the spaces that
you see, with your role in each. A space shows what it holds, its agents,
model providers and MCP servers and its secret store, and opens a view of
each: `a`, `p`, `m` and `s`. `--space` or `$AVIARY_SPACE` opens a space at
once.

A view lists what the space holds, with the details of the one under the
cursor. A value that is kept as a secret is not shown, and a provider's key
in plain text shows its last four characters. Only the space's editors see
its model providers and MCP servers.

The secret store is as the space's declaration sets it: where it is, and
which of its keys the space's providers and MCP servers name. It does not
change here.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `enter` | Move, and open. |
| `esc` | Go back to the screen before. |
| `r` | Load again. |
| `q`, `ctrl+c` | Quit. |

When the API refuses a request, the line above the keys says why.
