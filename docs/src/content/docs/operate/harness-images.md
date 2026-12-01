---
title: Harness images
description: How Aviary uses a harness image, what the image must provide, and how to add a harness.
---

A harness is the agent program, such as OpenCode, Codex or Claude Code,
that runs a session's turns. A harness image packages one harness. This page
describes how Aviary uses a harness image and what the image must provide,
so that you can build one for a harness that this repository does not
include.

## How a session uses the image

Each session runs in a sandbox made from the harness image. The sandbox runs
the runner, `aviary-runner`, from its own image, `runtime.runner.image`,
which Substrate mounts at `/opt/aviary`: a harness image does not contain
it. The runner takes the session's turns, starts the harness for the first
one, and reports what the harness does.

The harness runs in this environment:

| | |
| --- | --- |
| User | `agent`, with UID 10000 and GID 10000, which cannot become root: the sandbox runs as the image's user, without capabilities, in gVisor. npm and pip install into the home, under `/home/.local`, whose programs are on the `PATH`. |
| Home | `/home`, also in `HOME`. The files that messages carry are in `/home/.attachments/<turn>/`, under the number of their message's turn. |
| Working directory | `/home/workspace` |
| Model endpoint | `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_API_KEY`, `AVIARY_LLM_MODEL`, and `AVIARY_LLM_HEADERS`, the provider's headers as a JSON object. The URL is the provider's. The key, and each header with a secret value, is the placeholder `aviary`, which the egress gateway replaces. |
| MCP servers | `AVIARY_MCP_SERVERS`: the names of the session's MCP servers when the harness starts, separated by spaces and without `aviary`, so that the image can set the harness up for each. |
| Persistence | The home is the sandbox's durable directory, which its snapshot keeps while the session sleeps. The harness keeps running between turns, and across a sleep if the [snapshot](./storage.md#the-snapshot) keeps the sandbox's memory. A turn gets a new harness, which resumes the session, when the last one exited or failed a turn, or when the model, its provider's URL or headers, the agent's instructions or the session's MCP servers changed. |
| Network | The hosts that the installation allows and those of the turn, through Agent Substrate's egress gateway, which takes the connections without a proxy setting. For the hosts whose requests get secrets, the gateway reads the HTTPS traffic with a certificate that the sandbox trusts: `/etc/aviary/trust/ca.pem` holds it with the public certificate authorities, and `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and `PIP_CERT` name that file. Names resolve only for the allowed hosts. The runner listens on port 80, where Substrate reaches it. |

The runner talks to the harness over its standard input and output with the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP):

- **Start.** The runner sends `initialize`, then `session/new`, or
  `session/resume` if the session already has a harness session in this
  sandbox, from before or after a sleep. The runner keeps the harness
  session ID in the home.
- **MCP servers.** Both `session/new` and `session/resume` carry the MCP
  servers that the session has turned on, in `mcpServers`, with the
  transport `http` (Streamable HTTP) or `sse`. A server whose transport the
  harness does not announce in the `mcpCapabilities` of its `initialize`
  response is left out, and each turn says so. Each server has its URL and
  the headers that every request to it must carry, with the placeholder
  `aviary` in place of a secret. The harness names the server's tools after
  the server's `name`.
- **Surfaces.** `mcpServers` also includes the runner's own `stdio` server,
  `aviary`, which the harness starts from the runner's image. Its tool
  `show` draws surfaces in the conversation, such as charts, tables and
  forms, and a call to it can wait until a person answers on one of them:
  the answer is the call's result. The agent writes a surface in A2UI
  Express, which the runner turns into A2UI with the A2UI agent SDK. The
  runner reports what a call draws, and the call itself only if it fails or
  the image does not set `AVIARY_MCP_TOOL_TITLE`. The skill
  `aviary-a2ui` tells the agent how; the runner writes it into
  `/home/.aviary/skills`, whose path the description of `show` gives, and
  into `AVIARY_SKILLS_DIR`. A harness that starts for a message whose
  sender shows no surfaces gets neither the server nor the skill in
  `AVIARY_SKILLS_DIR`. A harness keeps what it started with: a turn whose
  sender shows surfaces after one whose sender showed none, or the
  reverse, starts a new harness, which resumes the session.
- **Turns.** For each turn, the runner sends `session/prompt` with the
  message as text. The turn ends when the prompt returns, and the harness
  stays for the next turn. When a message carries an action that a person
  took on a surface of an earlier turn, such as pressing one of its buttons,
  the prompt has a second text after the message's text: the action, in the
  form that A2UI uses to tell an agent about one,
  `{"version": "1.0", "action": {"name": "...", "surfaceId": "...", "context": {...}}}`.
- **Files.** After the text, the prompt has a `resource_link` for each file
  that the message carries, in the message's order: the file's name, and its
  `file` URI in the home. A message with only files has no text. A link does
  not say what type the file is, and only `%`, `#` and `?` are escaped in its
  path. After these come the files elsewhere that the message names, each
  as a `resource_link` with the file's address as the sender gave it, and
  its name, or else the end of the address's path.
- **Events.** From `session/update` notifications, the runner reports the
  agent's message and thought text, tool calls and their updates, plans, and
  a title that the harness gives the session. It advertises
  `session.notices`, so that a harness can send warnings and other live
  information as notices rather than in the agent's message. The runner
  writes notices to its log and does not report them.
- **Cancellation.** To cancel a turn, the runner sends `session/cancel`. A
  harness that then ends the turn answers the prompt with the stop reason
  `cancelled`. A turn that is cancelled before its prompt is sent never
  reaches the harness.
- **Approval.** The runner passes each `session/request_permission` on to a
  person with the options that the harness gave, and answers with the option
  that the person picks. The harness waits for as long as the turn runs. A
  request that is still open when the turn is cancelled is answered as
  cancelled. In an image that sets `AVIARY_MCP_TOOL_TITLE`, a request about
  a call of `show` is answered with an option that allows it, without asking
  a person.

## What the image must provide

1. **The command that starts the harness as an ACP agent**, in
   `AVIARY_HARNESS_COMMAND`. The runner runs it and speaks ACP on its
   standard input and output.
2. **The user `agent`**, with UID 10000 and GID 10000, as the image's user.
   An image built on `images/harness-base` has it. Everything that the
   harness reads or runs must be usable by that user, and the harness must
   not need to write anywhere but the home.
3. **The harness's record of the conversation, in the home.** A harness that
   starts again, in the same sandbox or after the sandbox wakes, continues
   its session from there.
4. **The model endpoint from the environment.** The image configures the
   harness to read `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_API_KEY` and
   `AVIARY_LLM_MODEL`, to send the key as a bearer token
   (`Authorization: Bearer ...`), which the egress gateway replaces with the
   provider's key, and to send the headers in `AVIARY_LLM_HEADERS` with every
   model request.
5. **Support for `session/resume`.** The harness starts for a session's first
   turn and stays for the turns after it. A harness that has exited, or that
   starts again after the sandbox wakes, resumes the harness session.
6. **The instructions file**, in `AVIARY_INSTRUCTIONS_FILE`: the file from
   which the harness reads instructions for every session, often named
   `AGENTS.md`. Before the runner starts the harness, and before every turn,
   it writes the agent's instructions there, or empties the file if the
   agent has none, so the harness's user must be able to write the file. An
   image that names no file can run only agents without instructions.
7. **Acting without asking.** The image starts the harness so that it does
   not send `session/request_permission` before it reads or changes files,
   runs commands or calls tools: each request waits for a person. The harness
   should ask only what a person must decide, such as whether to carry out a
   plan.
8. **How the harness titles a call of an MCP server's tool**, in
   `AVIARY_MCP_TOOL_TITLE`, with `{server}` and `{tool}` in place of the
   server's and the tool's names: `{server}: {tool}` for a title such as
   `tracker: search_issues`. The runner then records the server and the
   tool of each such call, and tells calls of `show` from the others. In an
   image that does not set it, calls of MCP servers' tools look like calls
   of the harness's own tools, and calls of `show` are reported as tool
   calls.
9. **Where the harness reads skills**, in `AVIARY_SKILLS_DIR`, such as
   `/home/.claude/skills`. When a harness starts, the runner writes the
   skill `aviary-a2ui` there, in a directory of that name, so that the
   harness tells its model about it, or deletes it there for a sender that
   shows no surfaces. In an image that does not set it, the agent reads the
   skill where the description of `show` says.

Environment variables that start with `AVIARY_` are reserved for Aviary. The
harness also sees the ones that the runner uses, such as
`AVIARY_MAX_TOOL_OUTPUT_BYTES`.

A harness may report a turn's token usage as `usage` in its response to
`session/prompt`. Aviary records it with the turn as given. ACP marks this
field as unstable.

## What to watch for

A harness is usually written for one person at one machine, who starts it
and watches what it does. Aviary starts it for a session's first turn, in a
home that was empty when the session began, with nobody watching. The
images in this repository handle these cases:

- **Work repeated for every new home.** With plugins on, Codex downloads its
  plugin catalog into each new session home, so the image turns plugins off.
  OpenCode fetches a list of models at startup, which the image also turns
  off.
- **Background work.** After a session's first turn, the Codex ACP adapter
  has a model of its own choosing write a title for the session. It uses the
  configuration's default provider, which is OpenAI if none is set. The
  image sets a default provider that reaches nothing, and gives each session
  the provider of the agent's model. Claude Code also has a model write a
  title, and names the models for other work, such as some subagents, by
  alias. Its image makes each alias the agent's model.
- **Configuration written next to state.** OpenCode installs packages into
  its configuration directory, so the image keeps the configuration in the
  image, at `/etc/xdg`, not in the session home.
- **The harness's own sandbox.** Codex's sandbox creates namespaces. The
  session's sandbox is the boundary, so the image runs Codex with full
  access.
- **Settings not read from the environment.** Codex reads the model and the
  server URL from its configuration, so the image starts it through a small
  script that puts the variables there. Claude Code reads variables of its
  own, which its image's script sets. Claude Code adds `/v1` to the server
  URL itself, so the script removes a trailing `/v1` from
  `AVIARY_LLM_BASE_URL`; provider URLs for the OpenAI APIs end in `/v1`.
- **Asking for permission.** By default a harness asks before many actions,
  with nobody there to answer. OpenCode's image allows what OpenCode would
  otherwise ask about: files outside the workspace, such as those that
  messages carry, secret files such as `.env`, and the same tool call
  repeated again and again. Claude Code's image starts every session in the
  `bypassPermissions` mode, and Codex's image runs Codex with full access.
  Claude Code resumes a session in the permission mode that the session last
  had: after a person approves a plan with “Yes, manually approve edits”, it
  asks before its actions for the rest of the session.
- **Links to files.** Claude Code and Codex give their model a link as a line
  of text, `[@name](uri)`, and the model reads the file with a tool if it
  wants to. Claude Code takes the name from the URI, which is why the runner
  escapes so little of the path. OpenCode reads the file as its tool for
  reading files would, and gives its model the result with the prompt: the
  file's text, up to what that tool reads at a time, a picture, or a note
  that the file cannot be read. If a link says what type the file is,
  OpenCode gives the model the file as that type, and a model that does not
  take that type refuses every later prompt of the session. So the runner
  does not say what type a file is.
- **Pictures.** Claude Code and Codex give their model a picture when the
  model reads the file with their tool. OpenCode gives its model a picture
  only if its configuration says that the model takes pictures, and
  otherwise tells the model that the picture cannot be read. A model that is
  given a picture but takes none refuses the prompt, and every prompt after
  it, because the picture stays in the conversation. A model server's API
  does not say what a model takes, so OpenCode's image asks the model each
  time OpenCode starts: it sends a word, and the same word with a small
  picture, and waits up to 20 seconds for the answers to begin. A model that
  answers the word but refuses the picture takes no pictures. Any other model
  is assumed to take them, so a model that could not be asked may still
  refuse a picture. That turn fails, and OpenCode starts again for the next
  turn and asks again.
- **Titles of MCP tool calls.** Claude Code titles a call of an MCP server's
  tool `server: tool`, Codex `mcp.server.tool`, and OpenCode `server_tool`,
  which is also the form of its own `apply_patch`: in a session with a
  server named `apply`, that tool would count as the server's.
- **MCP servers that refuse.** When a server refuses a harness, as when the
  server's token is not valid, the harness goes on without the server's
  tools. Codex reports a failed call, `mcp__server__startup`, with the
  error. Claude Code writes a warning to its log. OpenCode first tries to
  sign in with OAuth, as the server's answer may suggest: it asks for the
  server's metadata and tries to register as a client, which cannot finish
  without a person in a browser. Listing the server's tools shows the
  refusal.
- **Refusals.** OpenCode and Codex end the turn when a person refuses an
  action: OpenCode with the stop reason `end_turn`, Codex with `cancelled`.
  Claude Code tells the model that the action was refused, and the turn goes
  on, but a refused plan ends the turn with `cancelled`. Aviary records the
  turn as the harness ends it.
- **How long "always" lasts.** An `allow_always` answer lasts as long as the
  harness remembers it. OpenCode forgets it when its process exits. Codex
  writes a rule into its directory in the session home, and reads it again
  when it starts again. Claude Code does the same with its settings in the
  workspace, `.claude/settings.local.json`.
- **Requests to other services.** Claude Code sends telemetry and error
  reports and checks for updates. Before WebFetch fetches a page, it asks
  api.anthropic.com whether the page's host is safe, and fails if it cannot.
  The image turns these off.
- **Startup time.** The harness starts with a session's first turn, and
  again with each turn that gets a new harness, so its startup time adds to
  those turns.

## The images in this repository

| Image | Contents |
| --- | --- |
| `harness-base` | Node.js, git, Python with pip and venv, and the `agent` user. The base of the others. |
| `harness-opencode` | [OpenCode](https://opencode.ai), run as `opencode acp`. It uses the Chat Completions API. |
| `harness-codex` | [Codex](https://github.com/openai/codex) through its ACP adapter, `codex-acp`. It uses the Responses API. |
| `harness-claude-code` | [Claude Code](https://code.claude.com) through its ACP adapter, `claude-agent-acp`. It uses the Messages API. |

## Adding a harness

1. Write a Dockerfile that meets the requirements above. Building on
   `aviary-harness-base` gives the image the `agent` user.
2. Build the image and test it:

   ```sh
   make test-harness HARNESS_IMAGES=registry.example.com/aviary-harness-myharness:1.0
   ```

   The tests need no cluster. They run sessions in containers of the image,
   set up like the sandboxes: as the agent's user, without capabilities,
   with a volume as the home. They send turns to the runner in the container
   and use a mock model server that speaks the Chat Completions, Responses
   and Messages APIs. The tests have the agent run shell commands, so the
   harness must offer the model a tool with a `command` or `cmd` parameter.
   They fail a harness that fetches anything for itself at startup, or that
   asks before it runs a command or reads a file. The containers reach
   nothing but the mock server, which is also their proxy in the standard
   proxy variables, so the tests see what a harness fetches. git, npm, pip
   and curl use those variables, and so does Node's `fetch` with
   `NODE_USE_ENV_PROXY=1`, which the tests set.
3. Push the image to a registry that Agent Substrate pulls from. Substrate
   pulls it by digest.
4. Add the harness to the chart values under a name of your choice:

   ```yaml
   runtime:
     harnesses:
       myharness:
         image: registry.example.com/aviary-harness-myharness@sha256:...
         # The size of each of the harness's sandboxes on its worker.
         resources:
           limits: {cpu: "2", memory: 2Gi}
   ```

5. Create an agent with that name: `{"harness": "myharness"}`.
