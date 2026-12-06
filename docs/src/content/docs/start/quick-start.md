---
title: Quick start
description: Run Aviary in a Kubernetes cluster on your machine, register an agent and talk to it.
---

The quick start builds Aviary from source and installs it, with Agent
Substrate, in a [kind](https://kind.sigs.k8s.io) cluster on your machine.

## Before you start

You need [Docker](https://docs.docker.com/get-docker/), kind, `kubectl`,
[Helm](https://helm.sh) 4, `make`, `curl`, `jq` and `openssl`. Go and Rust
are not needed: the builds and the Go tools run in containers. The cluster
has three nodes and uses about 8 GiB of memory with a few conversations.

You also need a model: an OpenAI-compatible endpoint and its key, such as
OpenAI's API, an AI gateway, or a model server on your machine such as
[Ollama](https://ollama.com).

## Install Aviary

```bash
git clone https://github.com/baleian/aviary
```

```bash
cd aviary
```

```bash
make cluster-up images deploy cli
```

- `make cluster-up` creates the kind cluster `aviary`.
- `make images` builds the images and loads them into the cluster.
- `make deploy` installs Aviary with Agent Substrate. The API is then at
  http://localhost:8080.
- `make cli` builds the `aviary` command as `.out/aviary`.

The first run takes several minutes, most of it to build the harness images.

## Register an agent

Tell Aviary where your model is. The key is read from a file, so that it
stays out of your shell history:

```bash
.out/aviary providers create --name models --url https://api.openai.com/v1 --api-key-file ~/openai.key
```

A model server on your machine works too, at its usual address:

```bash
.out/aviary providers create --name local --url http://localhost:11434/v1
```

Describe the agent: a harness, a model of the provider, and its
instructions.

```bash
.out/aviary harnesses list
```

```bash
.out/aviary agents create --name helper --harness opencode --provider models --model gpt-5.2 --instructions "Answer briefly."
```

## Talk to it

```bash
.out/aviary chat helper
```

Each line that you write is a message, and the answer streams back. The
first message begins a session in a sandbox of its own and prints its ID;
`--session` continues it later, even after its sandbox has slept. Ctrl-C
stops the agent's turn, and Ctrl-D ends the conversation.

The `aviary` command reaches the API through your current kubeconfig
context, as `kubectl port-forward` does.

## Call it from your code

Your applications and other agents call the agent over A2A, at
`http://localhost:8080/a2a/agents/<ID>`, with any A2A client or SDK.
[Call it](../use/agents.md#call-it) has examples in Python and `curl`.

## Clean up

```bash
make cluster-down
```

## Next

- [How it works](./how-it-works.md): the parts behind a conversation.
- [MCP servers](../use/mcp-servers.md): give the agent tools.
- [Installation](../operate/installation.md): install Aviary on a cluster of
  your own.
