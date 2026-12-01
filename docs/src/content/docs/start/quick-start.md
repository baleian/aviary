---
title: Quick start
description: Run Aviary in a local cluster, and give an agent its first message.
---

This runs Aviary on your machine, in a Kubernetes cluster that
[kind](https://kind.sigs.k8s.io) creates in Docker.

## Before you begin

You need Docker, [kind](https://kind.sigs.k8s.io), kubectl, Helm, jq, make,
curl, openssl, tar and bash. Tested with kind 0.33, Helm 4.3 and Docker 29
on Linux.

You also need a model endpoint: a provider's API, an AI gateway or your own
model server.

## Start Aviary

```sh
make cluster-up        # create a kind cluster
make substrate         # prepare the cluster for Agent Substrate
make postgres valkey   # install a database and an event log
make images            # build the images and load them into the cluster
make deploy            # install Aviary and Agent Substrate with the Helm chart
make web               # build and install the web UI
```

The web UI is then at http://localhost:8082, and the API at
http://localhost:8080. If your network cannot reach the public registries,
see [Mirrors](../operate/mirrors.md).

## Connect a model

A model provider is the base URL of a model endpoint and its API key. Each
harness needs a different API: OpenCode the OpenAI Chat Completions API,
Codex the Responses API, and Claude Code the Anthropic Messages API (its base
URL may end in `/v1` or not). See
[Harness images](../operate/harness-images.md#the-images-in-this-repository).

The endpoint must be reachable from the cluster:

- **A model server on your machine.** Register it at `localhost`, as in
  `http://localhost:11434/v1`. `make deploy` gives your machine the name
  `host.aviary-system.svc.cluster.local` in the cluster, and
  `hack/kind/aviary-values.yaml` sets `sandboxes.localhost` to it (see
  [Configuration](../reference/configuration.md#sandboxes)), so the
  sandboxes and the Supervisors reach the server there. With Docker Engine
  on Linux, the server must listen on an address other than `127.0.0.1`,
  which Docker's containers cannot reach.
- **An endpoint in the cluster.** Use its full name, such as
  `models.llm.svc.cluster.local`.

## Send a message

In the web UI at http://localhost:8082:

1. Create a project.
2. Under **Model providers**, add your endpoint with its URL and key.
   **Test connection** shows whether Aviary can reach it.
3. Under **Agents**, create an agent: choose a harness and one of the
   provider's models.
4. Open the agent, start a session, and send it a message, such as "Create
   a file named hello.txt that says hello."

The conversation shows what the agent does as it works. Send the session
another message: the agent still knows the conversation and finds the file.
[The web UI](../use/web-ui.md) describes the screens.

## Or use the API

```sh
project=$(curl -s -X POST localhost:8080/v1/projects -d '{"slug": "demo"}' | jq -r .id)
provider=$(curl -s -X POST localhost:8080/v1/projects/$project/providers \
  -d '{"name": "a model server", "url": "https://model-server.example.com/v1", "api_key": {"value": "..."}}' | jq -r .id)
agent=$(curl -s -X POST localhost:8080/v1/projects/$project/agents \
  -d '{"slug": "assistant", "harness": "opencode", "model": {"provider": "'$provider'", "name": "..."}}' | jq -r .id)

curl -N -X POST localhost:8080/a2a/agents/$agent/message:stream \
  -H 'A2A-Version: 1.0' -H 'Content-Type: application/json' \
  -d '{"message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "Create a file named hello.txt that says hello."}]}}'
```

The agent is an agent of the A2A protocol, and the last command sends it a
message over the protocol. The message starts a session, and the command
prints the task of its turn and what the agent says as it happens, and
returns when the turn ends. Send another message with the task's
`contextId` as the message's `contextId`: the agent still knows the
conversation and finds the file.

[API overview](../reference/api/overview.md) lists the requests, and
[A2A](../reference/api/a2a.md) describes the conversation.

## Stop

`make cluster-down` deletes the cluster, including the sandboxes and their
snapshots. A cluster created with `DATA`
[keeps its data](../contribute/development.md#keep-the-data-of-the-cluster)
in a directory on your machine, for the next cluster.

## Next

- [Concepts](./concepts.md): the terms used here.
- [Development environment](../contribute/development.md): more of the
  local cluster, such as another database, an identity provider and
  dashboards.
- [Installation](../operate/installation.md): what your own cluster needs.
