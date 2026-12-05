<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/src/assets/wordmark-dark.svg">
    <img src="docs/src/assets/wordmark.svg" alt="Aviary" height="88">
  </picture>
</h1>
<p align="center">
  AI agent harnesses on Kubernetes, as A2A agents with a sandbox for every
  conversation.
</p>

Aviary turns AI agent harnesses, such as OpenCode, Codex and Claude Code,
into agents that people and other software can call. You describe an agent
once: a harness, a model, and the instructions and tools that it works with.
Aviary serves it over the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org), and runs each
conversation in a sandbox of its own on Kubernetes.
[Agent Substrate](https://github.com/agent-substrate/substrate) runs the
sandboxes: a sandbox sleeps while its conversation is idle, and wakes with
its files for the next message.

> **Status:** Aviary is at an early stage and has only run on a local
> cluster. See the
> [limitations](docs/src/content/docs/start/overview.md#limitations).

## How it works

<p align="center">
  <img src="docs/src/assets/diagrams/overview.svg" width="900" alt="The aviary command, your apps and other agents call an agent over A2A, directly or through an AI gateway. Aviary serves a card for every agent, and runs every conversation in a sandbox of its own, which sleeps while the conversation is idle.">
</p>

1. **Describe an agent.** Register your model providers and MCP servers,
   and describe the agent: a harness, a model, its instructions and its MCP
   servers. It gets an address and an
   [Agent Card](docs/src/content/docs/reference/api/a2a.md).
2. **Call it.** The `aviary` command talks to the agent over A2A, and so can
   anything else that speaks the protocol: your own clients, other agents
   and AI gateways.
3. **Aviary runs the conversation.** Each conversation is a session with a
   sandbox of its own, and each message in it is a turn. The sandbox runs
   the harness in gVisor and keeps the session's files. It sleeps when the
   session goes quiet, and the next message wakes it.

[How it works](docs/src/content/docs/start/how-it-works.md) shows the parts
behind this, and follows a message from a client to the sandbox and back.

## Why Aviary

- **Every agent speaks A2A.** Registering an agent gives it an address and
  an Agent Card, at which any client of version 1.0 of the protocol talks
  to it.
- **A sandbox for every conversation.** A conversation's harness runs in
  gVisor, in a sandbox that no other conversation shares. Its home directory
  keeps the conversation and its files from one message to the next.
- **Asleep when idle.** An idle sandbox is put to sleep: a snapshot holds
  it, so it uses no CPU or memory, and the next message wakes it where it
  left off. A small pool of workers serves many conversations, and a turn
  that finds no room waits in order.
- **No keys in sandboxes.** No sandbox holds the keys of the model
  providers and MCP servers that it uses, nor your users' tokens: each is
  added to a request on its way out. Keys can be stored encrypted, or kept in
  a Vault of their space.
- **Controlled egress.** An agent reaches only the hosts that the
  installation and its turn allow, and every connection that leaves a
  sandbox is logged with the turn, session, agent, space and user that it is
  for.
- **A person in the loop.** An agent acts without asking. When its harness
  asks a person anyway, the turn waits for the answer while its sandbox
  sleeps.
- **Spaces and sign-in.** Agents, providers and MCP servers live in
  [spaces](docs/src/content/docs/operate/spaces.md) that the installation
  declares as Kubernetes resources. Where callers
  [sign in](docs/src/content/docs/operate/sign-in.md) with the tokens of
  your identity provider, their claims make them administrators, or editors
  and members of spaces, each session is its owner's, and each turn runs,
  and its agent calls other agents, as the person who sent it.
- **A core to build on.** Aviary keeps the conversations and the names of
  those who send them, but no accounts or teams: an application adds them
  around its API. See
  [Building on the core](docs/src/content/docs/operate/building-on-the-core.md).

## Quick start

```sh
make cluster-up images deploy cli
.out/aviary providers create --name models --url https://api.openai.com/v1 --api-key-file ~/openai.key
.out/aviary agents create --name helper --harness opencode --provider models --model gpt-5.2
.out/aviary chat helper
```

`make` creates a kind cluster on your machine, builds the images, installs
Aviary with Agent Substrate, and builds the `aviary` command. The
[quick start](docs/src/content/docs/start/quick-start.md) lists the tools
your machine needs and walks through each step.

## Documentation

- **Start here:**
  [What is Aviary](docs/src/content/docs/start/overview.md) ·
  [Quick start](docs/src/content/docs/start/quick-start.md) ·
  [How it works](docs/src/content/docs/start/how-it-works.md)
- **Use:**
  [Model providers](docs/src/content/docs/use/model-providers.md) ·
  [MCP servers](docs/src/content/docs/use/mcp-servers.md) ·
  [Agents](docs/src/content/docs/use/agents.md) ·
  [Conversations](docs/src/content/docs/use/conversations.md) ·
  [Approvals](docs/src/content/docs/use/approvals.md)
- **Operate:**
  [Installation](docs/src/content/docs/operate/installation.md) ·
  [Network and egress](docs/src/content/docs/operate/egress.md) ·
  [Storage](docs/src/content/docs/operate/storage.md) ·
  [Harness images](docs/src/content/docs/operate/harness-images.md) ·
  [Building on the core](docs/src/content/docs/operate/building-on-the-core.md)
- **Contribute:**
  [Contributing](docs/src/content/docs/contribute/overview.md) ·
  [Development environment](docs/src/content/docs/contribute/development.md) ·
  [Testing](docs/src/content/docs/contribute/testing.md)
- **Reference:**
  [API](docs/src/content/docs/reference/api/overview.md) ·
  [A2A](docs/src/content/docs/reference/api/a2a.md) ·
  [CLI](docs/src/content/docs/reference/cli.md) ·
  [Configuration](docs/src/content/docs/reference/configuration.md) ·
  [Metrics](docs/src/content/docs/reference/metrics.md)

The pages are in [`docs/`](docs); `make docs-dev` serves them as a site at
http://localhost:4321.

## License

[Apache License 2.0](LICENSE)
