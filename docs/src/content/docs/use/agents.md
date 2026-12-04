---
title: Agents
description: Describe an agent once, and call it over A2A.
---

An agent is a harness with a model, instructions and tools. Registering one
gives it an address, at which it speaks A2A, and an Agent Card.

## Register an agent

```bash
aviary agents create --name reviewer --harness codex --provider models --model gpt-5.2 \
  --description "Reviews changes" --instructions-file ./reviewer.md --mcp search
```

- `--harness` is one of the installation's harnesses, as
  `aviary harnesses list` names them, such as `opencode`, `codex` or
  `claude-code`. It does not change.
- `--provider` and `--model` name the model: a
  [model provider](./model-providers.md), and the provider's name for the
  model.
- `--instructions` or `--instructions-file` give the agent's instructions,
  which it gets before every turn, as its harness takes them.
- `--description` says what the agent does, on its Agent Card.
- `--mcp` names an [MCP server](./mcp-servers.md) whose tools the agent
  uses, as many times as it has servers.

Commands take an agent, a provider or a server by its ID, the beginning of
its ID, or its name, as long as these name only one. A file with the
agent's fields works too:

```bash
aviary agents create -f reviewer.yaml
```

```yaml
name: reviewer
harness: codex
provider: models
model: gpt-5.2
instructions: |
  Review the change that you are given, and say what you would change.
mcp_servers: [search]
```

## Call it

The agent's address is `/a2a/agents/<ID>` on the API, and its Agent Card is
at `/a2a/agents/<ID>/.well-known/agent-card.json`. Talk to it with
`aviary chat`, or with any A2A client: see
[Conversations](./conversations.md) and [A2A](../reference/api/a2a.md).

## Change it

```bash
aviary agents update reviewer --model gpt-5.2-mini
```

Without `-f`, the flags that you give change, and the rest stays. With
`-f`, the file replaces the agent. Running turns go on as they began, and
every session uses the change from its next turn.

## Delete it

```bash
aviary agents delete reviewer
```

Deleting an agent ends its sessions and deletes their sandboxes, with their
files. An agent whose session has a turn that has not ended cannot be
deleted: cancel the turn, or wait for it.
