---
title: Harness images
description: How Aviary uses a harness image, what the image must provide, and how to add a harness.
---

A harness is the agent program, such as OpenCode, Codex or Claude Code,
that runs a session's turns. A harness image packages one harness, and
`harnesses` in the chart's values names the images that agents can use.
This page is for building an image for a harness that this repository does
not include.

## How a session runs the image

Each session's sandbox is made from the image of its agent's harness. The
sandbox runs the runner, `aviary-runner`, which Substrate mounts at
`/opt/aviary` from `runner.image`; the image's own entrypoint is not used.
The runner starts the harness with the image's `AVIARY_HARNESS_COMMAND`,
drives it over the [Agent Client Protocol](https://agentclientprotocol.com)
(ACP) on its standard input and output, and reports what it does.

### The environment

| | |
| --- | --- |
| User | The image's user, which cannot become root: the sandbox runs in gVisor, without capabilities. |
| Home | `/home`, also in `HOME`, which the snapshot keeps while the session sleeps. npm and pip install under `/home/.local`, whose `bin` comes first on the `PATH`. |
| Working directory | `/home/workspace`, the directory of the ACP session. |
| Files | The harness runs under bubblewrap, in user, PID, IPC and UTS namespaces of its own, with the stdio MCP servers and the tools that it starts. It changes what the image's user may, but not `/home/.aviary`, `/home/.attachments` or `/opt/aviary`, and it does not see the runner or people's commands. |
| Model | `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_MODEL`, `AVIARY_LLM_API_KEY`, and `AVIARY_LLM_HEADERS`, the provider's headers as a JSON object. The key and header values are the placeholder `aviary`, which the egress gateway replaces. |
| Agents | `AVIARY_A2A_URL`, the address of the agents over A2A, at `/<agent ID>` below it, and `AVIARY_A2A_TOKEN`, the bearer token to send there: see [Agents that call agents](./egress.md#agents-that-call-agents). |
| Network | The allowed hosts, through the egress gateway, without a proxy setting. The gateway's authority is in `/etc/aviary/trust/ca.pem` with the public ones, and `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and `PIP_CERT` name that file. A harness with a list of authorities of its own must be told to trust it. |

### The ACP session

- **Start.** The runner sends `initialize`, announcing that it takes
  notices, then `session/new` in `/home/workspace`. A harness that starts
  again, in the same sandbox or after it wakes, gets `session/resume` with
  the ID that the runner keeps in `/home/.aviary/harness-session`. If the
  harness cannot resume, the turn fails with `resume_failed`.
- **MCP servers.** `session/new` and `session/resume` carry the agent's MCP
  servers: a server at a URL as `http`, with its headers, whose values are
  the placeholder, and a command as `stdio`. Servers at a URL are left out,
  and each turn says so, if the harness does not announce `http` in the
  `mcpCapabilities` of its `initialize` response. A harness that draws
  surfaces also gets the runner's own server, `aviary`, as `stdio`: its tool
  `show` draws them, written as the skill `aviary-a2ui` says.
- **Turns.** Each turn is a `session/prompt` with the message's content, as
  [Send a message](../reference/api/a2a.md#send-a-message) describes it, and
  ends when the prompt returns. The files that the message names are in
  `/home/.attachments` before the turn, and the prompt links them. The
  harness stays for the next turn. It is started again, and resumes, when
  it has exited or failed a turn, or when the turn's model, instructions or
  MCP servers, or whether it draws surfaces, differ from those it started
  with.
- **Events.** From `session/update`, the runner reports message and thought
  chunks, tool calls and their updates, plans, the session's title, and how
  full the context is (`usage_update`). It records the token usage that
  `session/prompt` returns. Notices go to the runner's log, not to the turn.
- **Cancellation.** The runner sends `session/cancel`, and answers the
  harness's open permission requests as cancelled.
- **Approval.** The runner passes each `session/request_permission` on to a
  person with the harness's options, and answers with the option that the
  person picks.
- **Waiting.** A call of `show` may wait for a person's answer on a
  surface. The sandbox sleeps while the call waits, as it does while a
  permission request waits, and its clocks stop with it: a harness's
  timeout for tool calls counts only the time that it is awake.

## What the image must provide

1. **`AVIARY_HARNESS_COMMAND`**: the command that starts the harness as an
   ACP agent on its standard input and output.
2. **A user that is not root**, for whom the harness needs to write nowhere
   but the home and the instructions file. `images/harness-base` has the
   user `agent`, with UID 10000.
3. **The conversation in the home.** The harness keeps its record of the
   session under `/home`, including what it reported in turns that were
   cancelled or failed, so that `session/resume` continues it.
4. **The model from the environment, and no other.** The harness reads
   `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_MODEL` and `AVIARY_LLM_API_KEY`, sends
   the key as `Authorization: Bearer …`, and sends the headers of
   `AVIARY_LLM_HEADERS` with every model request. Work of its own, such as
   titling a session, uses the same model or is not done.
5. **`AVIARY_INSTRUCTIONS_FILE`**: the file from which the harness reads
   instructions for every session, such as `AGENTS.md`. The runner writes
   the agent's instructions there before it starts the harness and before
   every turn. Without it, the image runs only agents without instructions.
6. **Acting without asking.** The harness does not ask before it reads or
   changes files, runs commands or calls tools, since each request waits for
   a person. Turn off the harness's own sandbox: the session's sandbox does
   not allow the namespaces that it would create.
7. **`AVIARY_MCP_TOOL_TITLE`**, optionally: how the harness titles a call of
   an MCP server's tool, with `{server}` and `{tool}`, such as
   `{server}: {tool}`. The runner then reports the server and tool of each
   such call.
8. **`AVIARY_SKILLS_DIR`**, optionally: the directory in which the harness
   reads skills, such as `/home/.claude/skills`. For a harness that draws
   surfaces, the runner writes the skill `aviary-a2ui` there, and removes it
   for one that does not. Without it, the harness learns of the skill from
   the description of `show`.
9. **A shell and `tar`**, for people's commands in the sandbox:
   `aviary shell` opens a login shell, bash if the image has it, and
   `aviary cp` runs `tar`.

Environment variables that start with `AVIARY_` are reserved for Aviary.

## Add a harness

1. **Build the image** from `images/harness-base`, which has Node.js,
   Python, Git, `npx`, `uvx` and the user `agent`. Install the harness and
   its ACP adapter, and a script that starts it with the model of the
   environment. `images/harness-opencode`, `images/harness-codex` and
   `images/harness-claude-code` are examples.

   ```dockerfile
   FROM aviary-harness-base:dev
   USER root
   RUN npm install --global my-harness-acp
   COPY --chmod=755 my-harness-aviary /usr/local/bin/my-harness-aviary
   ENV AVIARY_HARNESS_COMMAND=my-harness-aviary \
       AVIARY_INSTRUCTIONS_FILE=/home/.my-harness/AGENTS.md
   USER 10000:10000
   ```

2. **Test it without a cluster.** `make test-harness HARNESSES=<name>`
   builds `images/harness-<name>` and runs the harness tests on it against
   the mock model server. Add the name to `HARNESSES` in the `Makefile` to
   build and test it with the others.
3. **Install it.** Push the image, and add it to `harnesses` in the chart's
   values, by digest.
