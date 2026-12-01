---
title: Agents
description: What an agent is made of, and what happens when it is changed or deleted.
---

An agent is what a session talks to. It names:

- **A harness**, the agent program that runs its turns: one of those that
  the installation offers, such as `opencode`, `codex` or `claude-code`.
- **A model**: one of the project's [model providers](./model-providers.md),
  and the provider's name for the model.
- **Instructions**, optionally, which the agent gets before every turn.
- **MCP servers**, optionally: the project's [servers](./mcp-servers.md)
  that its sessions start with.

An agent acts without asking. What its harness may still ask a person is
described in [Approvals](./approvals.md).

An agent also has a slug, unique in its project, and can have a name and a
description of what it is for. The name and the description are only for
display.

## Creating an agent

In the web UI, **New agent** asks for these. You choose the model from the
models that the provider lists. If the provider lists none, or cannot be
reached, you type the model's name. Creating and changing agents needs the
`agents.manage` permission.

![The form of a new agent](../../../assets/screens/new-agent.png)

## Changing an agent

**Edit agent**, in an agent's menu, changes everything but its slug and its
harness. The agent's sessions use the change from their next turn. If the
model, the instructions or the MCP servers changed, that turn starts a new
harness, which resumes the session.

## Deleting an agent

**Delete agent** ends all of the agent's sessions, as if their owners had
ended them: their sandboxes are deleted, and their conversations stay
readable. The slug of a deleted agent can be reused. Since it ends every
member's sessions, deleting an agent also needs the
`sessions.control_all` permission, and an agent cannot be deleted while
any of its sessions has an unfinished turn.

## Agents for other software

Every agent is an agent of the A2A protocol, which the web UI speaks, and
which other agents and AI gateways speak too. With its address, they can
send it messages as you do in a session: see
[A2A](../reference/api/a2a.md). The web UI shows the address with the
agent's details, beside a conversation.

For the API, see [Agents](../reference/api/agents.md).
