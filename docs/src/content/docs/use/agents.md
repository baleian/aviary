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
- `--example` gives a message with which a person may begin. Repeat it for
  each example.
- `--mcp` names an [MCP server](./mcp-servers.md) whose tools the agent
  uses. Repeat it for each server.
- `--a2ui` lets the agent draw
  [surfaces](../reference/api/a2a.md#surfaces), such as forms, tables and
  charts, for the clients that show them.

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
examples:
  - Review the open pull request
```

Over the API, see [Agents](../reference/api/registry.md#agents) in the API
reference, which also lists every field.

## Call it

The agent's address is `/a2a/agents/<ID>` on the API, and its Agent Card is
at `/a2a/agents/<ID>/.well-known/agent-card.json`. Any A2A client can call
it, such as the official SDKs for
[Python](https://github.com/a2aproject/a2a-python) and
[JavaScript](https://github.com/a2aproject/a2a-js). With the Python SDK:

```python
import asyncio

import httpx
from a2a.client import ClientConfig, create_client
from a2a.helpers import get_stream_response_text, new_text_message
from a2a.types import Role, SendMessageRequest

AGENT = "http://localhost:8080/a2a/agents/<ID>"


async def main():
    config = ClientConfig(httpx_client=httpx.AsyncClient(timeout=None))
    async with await create_client(AGENT, config) as agent:
        message = new_text_message("Review the change in PR 42.", role=Role.ROLE_USER)
        async for event in agent.send_message(SendMessageRequest(message=message)):
            print(get_stream_response_text(event), end="", flush=True)


asyncio.run(main())
```

The first message begins a session: the task's `context_id` is its ID. Send
the next message with the same `context_id` to continue the session. Turns
can run for minutes, so give the client no timeout.

Without an SDK, generate a UUID once per new message.

```bash
MESSAGE_ID=$(python3 -c 'import uuid; print(uuid.uuid4())')
```

Send the message and read the answer in the task's artifacts. If you lose
the response, repeat only the curl command with the same identity, agent
and message ID. Keep the same `contextId` or leave it out again.

```bash
curl -X POST 'http://localhost:8080/a2a/agents/<ID>/message:send' \
  -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' \
  -d '{"message": {"messageId": "'"${MESSAGE_ID:?Set MESSAGE_ID first}"'", "role": "ROLE_USER", "parts": [{"text": "Review the change in PR 42."}]}}'
```

[A2A](../reference/api/a2a.md) describes every operation, and
[Conversations](./conversations.md) how sessions work. The `aviary chat`
command talks to an agent from a terminal.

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
