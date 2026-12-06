---
title: Harness images
description: How Aviary uses a harness image, what the image must provide, and how to add a harness.
---

A harness is the agent program, such as OpenCode, Codex or Claude Code,
that runs a session's turns. A harness image packages one harness, and
`harnesses` in the chart's values names the images that agents can use.
This page describes what an image must provide, so that you can build one
for a harness that this repository does not include.

## How a session uses the image

Each session runs in a sandbox made from the image of its agent's harness.
The sandbox runs the runner, `aviary-runner`, from its own image,
`runner.image`, which Substrate mounts at `/opt/aviary`: a harness image does
not contain it. The runner takes the session's turns, starts the harness,
and reports what the harness does.

The harness runs in this environment:

| | |
| --- | --- |
| User | The image's user, which cannot become root: the sandbox runs without capabilities, in gVisor. npm and pip install under `/home/.local`, whose programs come first on the `PATH`. |
| Home | `/home`, also in `HOME`: the sandbox's durable directory, which its snapshot keeps while the session sleeps. |
| Model | `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_MODEL`, `AVIARY_LLM_API_KEY`, and `AVIARY_LLM_HEADERS`, the provider's headers as a JSON object. The key and the header values are the placeholder `aviary`, which the egress gateway replaces. |
| Agents | `AVIARY_A2A_URL`, the address below which each agent is served over A2A at `/<agent ID>`, and `AVIARY_A2A_TOKEN`, the placeholder to send there as a bearer token, which the egress gateway replaces with the sandbox's token. See [Agents that call agents](./egress.md#agents-that-call-agents). |
| Network | The hosts that the installation and the turn allow, through Agent Substrate's egress gateway, which takes the connections without a proxy setting. The gateway reads the HTTPS to the hosts whose requests get keys or headers with a certificate that the sandbox trusts: `/etc/aviary/trust/ca.pem` holds it with the public authorities, and `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and `PIP_CERT` name that file. Names resolve only for the allowed hosts. |

The runner talks to the harness over its standard input and output with the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP):

- **Start.** The runner sends `initialize`, then `session/new`, or
  `session/resume` if the session already has a harness session, from
  before or after a sleep. The runner keeps the harness session's ID in
  `/home/.aviary/harness-session`.
- **MCP servers.** `session/new` and `session/resume` carry the agent's MCP
  servers in `mcpServers`: a server at a URL as `http`, with its headers,
  whose values are the placeholder `aviary`, and a command as `stdio`, with
  its arguments and environment. A server at a URL is left out if the
  harness does not announce `http` in the `mcpCapabilities` of its
  `initialize` response, and each turn says so.
- **Turns.** For each turn, the runner sends `session/prompt` with the
  message's content, as the [A2A API](../reference/api/a2a.md#send-a-message)
  describes it. The turn ends when the prompt returns, and the harness
  stays for the next turn. The harness starts again, and resumes the
  session, when it has exited or failed a turn, or when the turn's model,
  instructions or MCP servers differ from those that it started with. What
  the agent finished in a turn, the harness keeps for the next turns as its
  updates told it, also when the turn was cancelled or its model failed.
- **Events.** From `session/update`, the runner reports the agent's message
  and thought text, tool calls and their updates, plans, a title that the
  harness gives the session, and how full its context is, from
  `usage_update`, or, for a turn without one, from the usage that
  `session/prompt` returns. It advertises `session.notices`, so that a
  harness can send warnings as notices rather than in the agent's message.
- **Cancellation.** To cancel a turn, the runner sends `session/cancel`.
- **Approval.** The runner passes each `session/request_permission` on to a
  person with the options that the harness gave, and answers with the option
  that the person picks. A request that is still open when the turn is
  cancelled is answered as cancelled.

## What the image must provide

1. **The command that starts the harness as an ACP agent**, in
   `AVIARY_HARNESS_COMMAND`.
2. **A user that is not root**, as the image's user, for whom the harness
   needs to write nowhere but the home. An image built on
   `images/harness-base` has the user `agent`, with UID 10000.
3. **The harness's record of the conversation, in the home.** A harness that
   starts again, in the same sandbox or after it wakes, continues its
   session from there, with `session/resume`.
4. **The model from the environment, and no other.** The image configures
   the harness to read `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_MODEL` and
   `AVIARY_LLM_API_KEY`, to send the key as a bearer token,
   `Authorization: Bearer …`, and to send the headers of `AVIARY_LLM_HEADERS`
   with every model request. The harness asks the provider for no other
   model, which it may not serve: work of the harness's own, such as a
   session's title, uses the agent's model or is not done.
5. **The instructions file**, in `AVIARY_INSTRUCTIONS_FILE`: the file from
   which the harness reads instructions for every session, such as
   `AGENTS.md`. Before the runner starts the harness, and before every turn,
   it writes the agent's instructions there. An image that names no file
   runs only agents without instructions.
6. **Acting without asking.** The image starts the harness so that it does
   not ask before it reads or changes files, runs commands or calls tools:
   each request waits for a person.
7. **How the harness titles a call of an MCP server's tool**, optionally, in
   `AVIARY_MCP_TOOL_TITLE`, with `{server}` and `{tool}` in place of the
   names: `{server}: {tool}` for a title such as `search: query`. The runner
   then reports the server and the tool of each such call.

Environment variables that start with `AVIARY_` are reserved for Aviary.

A harness may report a turn's token usage as `usage` in its response to
`session/prompt`. Aviary records it with the turn as given.

## Add a harness

1. Build an image `FROM` the base image, `images/harness-base`, as the
   images of `images/harness-opencode`, `images/harness-codex` and
   `images/harness-claude-code` do: install the harness and its ACP adapter,
   write a script that starts it with the model of the environment, and set
   the variables above.
2. Test it without a cluster: `make test-harness HARNESSES=<name>` runs the
   harness tests on `aviary-harness-<name>:dev` against the mock model
   server. Add the name to `HARNESSES` in the `Makefile` to build it with the
   others.
3. Push it, and add it to `harnesses` in the chart's values, by digest.
