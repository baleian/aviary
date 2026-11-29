---
title: Agents
description: The requests for agents, and for the harnesses that they can use.
---

## Agents

### Create an agent

```http
POST /v1/projects/{id}/agents
```

Creates an agent and returns 201 with it. Body: `{"slug": "...", "name": "...", "description": "...", "harness": "...", "model": {"provider": "...", "name": "..."}, "instructions": "...", "mcp_servers": ["..."]}`. The optional description says what the agent is for and, like the name, is only for display. `harness` is one of the harnesses that `GET /v1/harnesses` lists. `model` names a provider of the project by ID, and the provider's name for the model. The optional instructions are given to the agent before every turn. The agent acts without asking (see [Approvals](../../use/approvals.md)). The optional `mcp_servers` are the IDs of the project's MCP servers that the agent's sessions begin with (see [MCP servers](../../use/mcp-servers.md)). Returns 409 if another agent in the project has the slug.

### List agents

```http
GET /v1/projects/{id}/agents
```

Lists the project's agents that are not deleted, oldest first: `{"agents": [...]}`.

### Read an agent

```http
GET /v1/agents/{id}
```

Returns the agent, also after it is deleted.

### Replace an agent

```http
PUT /v1/agents/{id}
```

Replaces an agent's name, description, model, instructions and MCP servers together: a field that the body leaves out is empty afterwards, and `model` is required. The slug and the harness cannot be changed, and the body may leave them out. The agent's sessions run their next turn with the change. Returns 200 with the agent.

### Delete an agent

```http
DELETE /v1/agents/{id}
```

Deletes an agent. Returns 200 with the agent, which then has `deleted_at`. Its sessions end as if a caller had ended them, with the `end_reason` `agent_deleted`: their sandboxes are deleted, and their conversations stay readable. A deleted agent is no longer listed, and changing it or creating a session for it returns 409. `GET /v1/agents/{id}` still returns it, and its slug is free for another agent. Since the sessions of every member end, the caller needs `sessions.control_all` as well as `agents.manage`. Returns 409 if a turn of one of its sessions has not ended.

## Harnesses

### List harnesses

```http
GET /v1/harnesses
```

Lists the harnesses that agents can use, by name: `{"harnesses": [{"name": "codex"}, {"name": "opencode"}]}`. They are the installation's `runtime.harnesses`.
