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

- `--harness` is one of the harnesses that `aviary harnesses list` shows,
  such as `opencode`, `codex` or `claude-code`. It cannot be changed later.
- `--provider` and `--model` name a [model provider](./model-providers.md)
  and the provider's name for the model.
- `--instructions` or `--instructions-file` give the instructions that the
  agent gets before every turn.
- `--description` says what the agent does, on its Agent Card.
- `--mcp` names an [MCP server](./mcp-servers.md) whose tools the agent
  uses. Repeat it for each server.

The same fields can come from a file:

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

Over the API, see [Agents](../reference/api/registry.md#agents) in the API
reference, which also lists every field.

## Call it

The agent's address is `/a2a/agents/<ID>` on the API, and its Agent Card is
at `/a2a/agents/<ID>/.well-known/agent-card.json`. Talk to it with
`aviary chat`, or with any A2A client: see
[Conversations](./conversations.md) and [A2A](../reference/api/a2a.md).

## Change it

```bash
aviary agents update reviewer --model gpt-5.2-mini
```

Flags change only what they name; `-f` replaces the whole agent. Sessions
use the change from their next turn.

## Delete it

```bash
aviary agents delete reviewer
```

Deleting an agent ends all its sessions and deletes their sandboxes and
files.
