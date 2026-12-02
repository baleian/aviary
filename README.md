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
  <img src="docs/src/assets/diagrams/overview.svg" width="900" alt="Clients and other agents call an agent over A2A, directly or through an AI gateway. Aviary serves a card for every agent, and runs every conversation in a sandbox of its own, which sleeps while the conversation is idle.">
</p>

1. **Describe an agent.** Choose a harness and a model at one of your
   providers, and give the agent its instructions and MCP servers. It gets
   an address and an
   [Agent Card](docs/src/content/docs/reference/api/a2a.md).
2. **Call it.** The web UI talks to the agent over A2A, and so can anything
   else that speaks the protocol: your own clients, other agents and AI
   gateways.
3. **Aviary runs the conversation.** Each conversation is a session with a
   sandbox of its own, and each message in it is a turn. The sandbox runs
   the harness in gVisor and keeps the session's files. It sleeps when the
   session goes quiet, and the next turn wakes it.

[How it works](docs/src/content/docs/start/how-it-works.md) shows the parts
behind this, and follows a message from the API to the sandbox and back.

## Why Aviary

- **Every agent speaks A2A.** Creating an agent gives it an address and an
  Agent Card. The web UI talks to it over version 1.0 of the
  [A2A protocol](https://a2a-protocol.org), and so can your own clients,
  other agents and AI gateways.
- **A sandbox for every conversation.** A conversation's harness runs in
  gVisor, in a sandbox that no other conversation shares. Its home directory
  keeps the conversation and its files from one message to the next.
- **Asleep when idle.** An idle sandbox is put to sleep: a snapshot holds
  it, so it uses no CPU or memory, and the next message wakes it where it
  left off. A small pool of workers serves many conversations, and a turn
  that finds no room waits in order.
- **No keys in sandboxes.** A project registers its model providers and MCP
  servers, and no sandbox holds their secrets: each is added to a request
  on its way out.
- **Controlled egress.** An agent reaches only the hosts that the
  installation and its turn allow, and every connection that leaves a
  sandbox is logged with its turn and user.
- **A person in the loop.** An agent acts without asking. When its harness
  asks a person, for example to approve a plan, or the agent waits on a form
  that it draws in the conversation, the turn waits for the answer.
- **Made for many users.** With an identity provider, callers are
  authenticated and limited to what their role allows in each project.
- **Your harnesses, models and infrastructure.** A harness is an image that
  speaks the [Agent Client Protocol](https://agentclientprotocol.com). A
  model provider is a URL and a key: a provider's API, an AI gateway or your
  own model server. The Supervisor reaches its database and event log
  through plugins.

## Who it is for

- **People who give agents work.** Register your model providers and MCP
  servers, describe your agents, and work with them in the web UI. Aviary
  runs in a Kubernetes cluster; the quick start creates one on your machine.
- **People who build with agents.** Call an agent from your own software,
  from another agent or through an AI gateway, with an A2A client.
- **Platform engineers.** Run agents for the users of an organization on
  your own cluster: connect Aviary to your database, identity provider and
  storage, and decide what the sandboxes run and reach.
- **Contributors.** See how the parts fit together, build and test them, and
  add a harness or a plugin.

## Quick start

```sh
make cluster-up        # create a kind cluster
make substrate         # prepare the cluster for Agent Substrate
make postgres valkey   # install a database and an event log
make images            # build the images and load them into the cluster
make deploy            # install Aviary and Agent Substrate with the Helm chart
make web               # build and install the web UI
```

Then open the web UI at http://localhost:8082, create a project, add a model
provider, create an agent and send it a message. Other software reaches the
same agent over A2A, at the address that the web UI shows beside the
conversation. The
[quick start](docs/src/content/docs/start/quick-start.md) lists the tools
your machine needs and walks through each step.

## Documentation

- **Start here:**
  [What is Aviary](docs/src/content/docs/start/overview.md) ·
  [Quick start](docs/src/content/docs/start/quick-start.md) ·
  [Concepts](docs/src/content/docs/start/concepts.md) ·
  [How it works](docs/src/content/docs/start/how-it-works.md)
- **Use:**
  [The web UI](docs/src/content/docs/use/web-ui.md) ·
  [Agents](docs/src/content/docs/use/agents.md) ·
  [Sessions and turns](docs/src/content/docs/use/sessions.md) ·
  [Model providers](docs/src/content/docs/use/model-providers.md) ·
  [MCP servers](docs/src/content/docs/use/mcp-servers.md)
- **Operate:**
  [Installation](docs/src/content/docs/operate/installation.md) ·
  [Authentication](docs/src/content/docs/operate/authentication.md) ·
  [Network and egress](docs/src/content/docs/operate/egress.md) ·
  [Sessions and storage](docs/src/content/docs/operate/storage.md) ·
  [Harness images](docs/src/content/docs/operate/harness-images.md) ·
  [Plugins](docs/src/content/docs/operate/plugins.md)
- **Contribute:**
  [Contributing](docs/src/content/docs/contribute/overview.md) ·
  [Development environment](docs/src/content/docs/contribute/development.md) ·
  [Testing](docs/src/content/docs/contribute/testing.md)
- **Reference:**
  [API](docs/src/content/docs/reference/api/overview.md) ·
  [A2A](docs/src/content/docs/reference/api/a2a.md) ·
  [Configuration](docs/src/content/docs/reference/configuration.md) ·
  [Metrics](docs/src/content/docs/reference/metrics.md)

The pages are in [`docs/`](docs); `make docs-dev` serves them as a site at
http://localhost:4321.

## License

[Apache License 2.0](LICENSE)
