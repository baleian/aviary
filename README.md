<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/src/assets/wordmark-dark.svg">
    <img src="docs/src/assets/wordmark.svg" alt="Aviary" height="88">
  </picture>
</h1>
<p align="center">
  AI agent harnesses on Kubernetes, each session in its own sandbox.
</p>

Aviary runs AI agent harnesses, such as OpenCode, Codex and Claude Code, on
Kubernetes. You connect your model providers, describe your agents, and give
them work in a web UI or through an API. Each conversation is a session with
its own sandbox, run by
[Agent Substrate](https://github.com/agent-substrate/substrate): the agent's
harness runs in gVisor, and its home directory keeps the conversation and
the session's files between turns.

> **Status:** Aviary is at an early stage and has only run on a local
> cluster. See the
> [limitations](docs/src/content/docs/start/overview.md#limitations).

## How it works

<p align="center">
  <img src="docs/src/assets/diagrams/architecture.svg" width="900" alt="The parts of Aviary, and what each of them talks to">
</p>

Clients call the **Supervisor**'s API. The Supervisor has Agent Substrate
run each session's sandbox, and hands the session's turns to the **runner**
inside it. A sandbox reaches the outside only through Substrate's **egress
gateway**, which gets the turn's secrets from the Supervisor and adds them
to outgoing requests.
[How it works](docs/src/content/docs/start/how-it-works.md) follows a
message from the API to the sandbox and back.

## Why Aviary

- **Sessions that last.** A session keeps its conversation and files across
  turns. An idle session is put to sleep: a snapshot holds it, so it uses no
  CPU or memory, and the next turn wakes it where it left off.
- **No keys in sandboxes.** A project registers its model providers, and no
  sandbox holds a provider's API key: the key is added to each model request
  on its way out.
- **Controlled egress.** An agent reaches only the hosts that the
  installation and its turn allow, and every connection that leaves a
  sandbox is logged with its turn and user.
- **A person in the loop.** An agent acts without asking. When its harness
  asks a person, for example to approve a plan, or the agent waits on a form
  that it draws in the conversation, the turn waits for the answer.
- **Made for many users.** With an identity provider, callers are
  authenticated and limited to what their role allows in each project.
  Turns run as workers have room, and the rest wait in order.
- **Your harnesses, models and infrastructure.** A harness is an image that
  speaks the [Agent Client Protocol](https://agentclientprotocol.com). A
  model provider is a URL and a key: a provider's API, an AI gateway or your
  own model server. The Supervisor reaches its database and event log
  through plugins.

## Who it is for

- **People who give agents work.** Register your model providers and MCP
  servers, describe your agents, and work with them in the web UI. Aviary
  runs in a Kubernetes cluster; the quick start creates one on your machine.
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
provider, create an agent and send it a message. The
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
  [Configuration](docs/src/content/docs/reference/configuration.md) ·
  [Metrics](docs/src/content/docs/reference/metrics.md)

The pages are in [`docs/`](docs); `make docs-dev` serves them as a site at
http://localhost:4321.

## License

[Apache License 2.0](LICENSE)
