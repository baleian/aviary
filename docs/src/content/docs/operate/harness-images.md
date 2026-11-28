---
title: Harness images
description: How Aviary uses a harness image, what the image must provide, and how to add a harness.
---

A harness is the agent program, such as OpenCode, Codex or Claude Code,
that runs the turns of a session. A harness image packages one harness. This
page describes how Aviary uses a harness image and what the image must
provide, so that you can build one for a harness that this repository does
not ship.

## How a session uses the image

Each session runs in a sandbox made from the harness image. The sandbox runs
the runner, `aviary-runner`, from an image of its own, `runtime.runner.image`,
which Substrate mounts at `/opt/aviary`: a harness image does not contain
it. The runner takes the session's turns, starts the harness for the first
one, and reports what the harness does.

The harness runs in this environment:

| | |
| --- | --- |
| User | `agent`, with UID 10000 and GID 10000, which cannot become root: the sandbox runs the image's user, without capabilities, in gVisor. npm and pip install into the home, under `/home/.local`, whose programs are on the `PATH`. |
| Home | `/home`, also in `HOME`. The files that messages carry are in `/home/.attachments/<turn>/`, under the number of the turn of their message. |
| Working directory | `/home/workspace` |
| Model endpoint | `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_API_KEY` and `AVIARY_LLM_MODEL`, and `AVIARY_LLM_HEADERS`, the headers of the provider as a JSON object. The URL is the provider's, and the key and the headers that have secrets are a placeholder, `aviary`, which the egress gateway replaces. |
| MCP servers | `AVIARY_MCP_SERVERS`: the names of the MCP servers that the harness gets when it starts, separated by spaces, so that the image can set the harness up for each. |
| Persistence | The home is the durable directory of the sandbox, which its snapshot keeps while the session sleeps. The harness keeps running across a sleep, and between turns until the agent's model or instructions or the session's MCP servers are changed: the next turn then gets a new harness, which resumes the session. |
| Network | The hosts that the installation allows and those of the turn, through the egress gateway of Agent Substrate, which takes the connections without a proxy setting. It reads the HTTPS of the hosts into whose requests it puts secrets, with a certificate that the sandbox trusts: `/etc/aviary/trust/ca.pem` has it with the public authorities, and `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`, `GIT_SSL_CAINFO` and `PIP_CERT` name that file. Names resolve only for those hosts. The runner listens on port 80, where Substrate reaches it. |

The runner talks to the harness over its standard input and output with the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP):

- **Start.** The runner sends `initialize`, then `session/new`, or
  `session/resume` if the session already has a harness session, from this
  sandbox, before or after a sleep. The runner keeps the harness session ID
  in the home.
- **MCP servers.** Both `session/new` and `session/resume` carry the MCP
  servers that the session has on, in `mcpServers`, as servers of `http`
  (Streamable HTTP) or `sse`. A server of a transport that the harness does
  not announce in the `mcpCapabilities` of its `initialize` response is left
  out, and each turn says so. Each server has its URL and its headers, which
  every request to it must carry, with the placeholder `aviary` in place of
  a secret. The harness names the server's tools after the server's `name`.
- **Surfaces.** `mcpServers` also has the runner's own server, `aviary`, of
  `stdio`, which the harness starts from the runner's image. Its tool `show`
  draws surfaces in the conversation, such as charts, tables and forms, and
  a call of it may wait until a person answers on one of them: the answer is
  the result of the call. The agent writes a surface in A2UI Express, which
  the runner turns into A2UI with the A2UI agent SDK, and reports what a call
  draws, and not the call. The skill `aviary-a2ui` tells the agent how. The
  runner writes it into `/home/.aviary/skills`, whose path the description
  of `show` gives, and into `AVIARY_SKILLS_DIR`.
- **Turns.** For each turn, the runner sends `session/prompt` with the
  message as text. The turn ends when the prompt returns, and the harness
  stays for the next turn. A message that is what a person did on a surface
  of an earlier turn, with a button of it, has a second text after its
  text: the action as A2UI tells an agent of one,
  `{"version": "1.0", "action": {"name": "...", "surfaceId": "...", "context": {...}}}`.
- **Files.** After the text, the prompt has a `resource_link` for each file
  that the message carries, in the order of the message: the name of the
  file, and its `file` URI in the home. A message of files alone has no
  text. A link does not say what the file is, and of its path only `%`, `#`
  and `?` are escaped.
- **Events.** From `session/update` notifications, the runner reports the
  agent's message and thought text, tool calls and their updates, plans, and
  a title that the harness gives the session. It advertises
  `session.notices`, so that a harness can send warnings and other live
  information as notices rather than in the agent's message. The runner
  writes notices to its log and does not report them.
- **Cancellation.** To cancel a turn, the runner sends `session/cancel`. A
  harness that then ends the turn answers the prompt with the stop reason
  `cancelled`. A turn cancelled before its prompt is sent never reaches the
  harness.
- **Approval.** The runner passes each `session/request_permission` on to a
  person with the options that the harness gave, and answers with the option
  that the person picks. The harness waits for as long as the turn runs. A
  request that is still open when the turn is cancelled is answered as
  cancelled. A request about a call of `show` is answered with an option
  that allows it, without a person.

## What the image must provide

1. **The command that starts the harness as an ACP agent**, in
   `AVIARY_HARNESS_COMMAND`. The runner runs it and speaks ACP on its
   standard input and output.
2. **The user `agent`** with UID 10000 and GID 10000, as the image's user.
   An image built on `images/harness-base` has it. Everything the harness
   reads or executes must be usable by that user, and the harness must not
   need to write anywhere but the home.
3. **The harness's record of the conversation, in the home.** A harness that
   is started again, in the same sandbox or after it wakes, continues its
   session from there.
4. **The model endpoint from the environment.** The image configures the
   harness to read `AVIARY_LLM_BASE_URL`, `AVIARY_LLM_API_KEY` and
   `AVIARY_LLM_MODEL`, to send the key as a bearer token
   (`Authorization: Bearer ...`), which the egress gateway replaces with the
   provider's key, and to send the headers of `AVIARY_LLM_HEADERS` with every
   model request.
5. **Support for `session/resume`.** The harness is started for the first
   turn of a session and stays for the turns after it. A harness that has
   exited, or that starts again after the sandbox wakes, resumes the harness
   session.
6. **The instructions file**, in `AVIARY_INSTRUCTIONS_FILE`: the file from
   which the harness reads instructions for every session, often named
   `AGENTS.md`. Before it starts the harness and before every turn, the
   runner writes the agent's instructions there, or empties the file if the
   agent has none, so the harness's user must be able to write it. An image
   that names no file runs only agents without instructions.
7. **Acting without asking.** The image starts the harness so that it does
   not send `session/request_permission` before it reads or changes files,
   runs commands or calls tools: each request waits for a person. What the
   harness still asks should be what only a person can decide, such as
   whether to carry out a plan.
8. **How the harness titles a call of a tool of an MCP server**, in
   `AVIARY_MCP_TOOL_TITLE`, with `{server}` and `{tool}` in place of the
   server's name and the tool's: `{server}: {tool}` for a title such as
   `tracker: search_issues`. The runner then records the server and the tool
   of each such call, and tells the calls of `show` from the others. In an
   image that does not set it, the calls of the tools of MCP servers look
   like those of the harness's own tools, and those of `show` are reported as
   tool calls.
9. **Where the harness reads skills**, in `AVIARY_SKILLS_DIR`, such as
   `/home/.claude/skills`. When it starts, the runner writes the skill
   `aviary-a2ui` there, in a directory of its name, so that the harness tells
   its model of it. In an image that does not set it, the agent reads the
   skill where the description of `show` says.

Environment variables that start with `AVIARY_` are reserved for Aviary. The
harness also sees the ones that the runner uses, such as
`AVIARY_MAX_TOOL_OUTPUT_BYTES`.

A harness may report the token usage of a turn as `usage` in its response to
`session/prompt`. Aviary records it with the turn as given. ACP marks this
field as unstable.

## What to watch for

A harness is usually written for one person at one machine, who starts it
and watches what it does. Aviary starts it for the first turn of a session,
in a home that was empty when the session began, with nobody watching. The
images in this repository handle these cases:

- **Work repeated for every new home.** With plugins on, Codex downloads its
  plugin catalog into each new session home, so the image turns plugins off.
  OpenCode fetches a list of models at startup, which the image also turns
  off.
- **Background work.** After the first turn of a session, the Codex ACP
  adapter has a model of its own choosing write a title for the session. It
  uses the default provider of the configuration, which is OpenAI if none is
  set. The image sets a default provider that reaches nothing, and gives each
  session the provider of the agent's model. Claude Code has a model write a
  title too, and names the models of other work by alias, as for some
  subagents. Its image makes each alias the agent's model.
- **Configuration written next to state.** OpenCode installs packages into
  its configuration directory, so the image keeps the configuration in the
  image, at `/etc/xdg`, not in the session home.
- **The harness's own sandbox.** Codex's sandbox creates namespaces. The
  sandbox of the session is the boundary, so the image runs Codex with full
  access.
- **Settings not read from the environment.** Codex takes the model and the
  server URL from its configuration, so the image starts it through a small
  script that puts the variables there. Claude Code reads variables of its
  own, which the script of its image sets. Claude Code adds `/v1` to the
  server URL itself, so the script takes off a `/v1` at the end of
  `AVIARY_LLM_BASE_URL`, where the URLs of providers for the OpenAI APIs end.
- **Asking for permission.** A harness asks before many actions by default,
  with nobody there to answer. OpenCode's image allows what OpenCode asks
  about otherwise: files outside the workspace, such as those that messages
  carry, files of secrets such as `.env`, and a tool called the same way again
  and again. Claude Code's image starts every session in the
  `bypassPermissions` mode, and Codex's runs Codex with full access. Claude
  Code resumes a session in the permission mode that the session last had:
  after a person approves a plan with “Yes, manually approve edits”, it asks
  before its actions for the rest of the session.
- **Links to files.** Claude Code and Codex give their model a link as a
  line of text, `[@name](uri)`, and the model reads the file with a tool if
  it wants to. Claude Code takes the name from the URI, which is why the
  runner leaves the path as it is. OpenCode reads the file as its tool for
  reading files would, and gives its model what came of that with the
  prompt: the text of a file, up to what that tool reads at a time, a
  picture, or that the file cannot be read. With a link that says what the
  file is, OpenCode gives the model the file as that, and a model that does
  not take it refuses every prompt of the session from then on. The runner
  does not say what a file is.
- **Pictures.** Claude Code and Codex give their model a picture when the
  model reads the file with their tool. OpenCode gives its model a picture
  only if its configuration says that the model takes pictures, and tells
  the model otherwise that the picture cannot be read. A model that is given
  a picture and takes none refuses the prompt, and every prompt after it,
  because the picture stays in the conversation. The APIs of a model server
  do not say what a model takes, so the image asks the model each time
  OpenCode starts: it sends a word, and the same word with a small picture,
  and waits up to 20 seconds for the answers to begin. A model that answers
  the word and refuses the picture takes no pictures. Of any other, the
  image says that it takes them, so a model that could not be asked may
  still refuse a picture. That turn fails, and OpenCode starts again for the
  next one and asks again.
- **Titles of the tools of MCP servers.** Claude Code titles a call of a
  tool of an MCP server `server: tool`, Codex `mcp.server.tool`, and OpenCode
  `server_tool`, which is also the form of its own `apply_patch`: in a
  session with a server named `apply`, that tool would count as the
  server's.
- **MCP servers that refuse.** A harness that a server refuses, as when the
  server's token is not valid, goes on without the server's tools. Codex
  reports it as a failed call, `mcp__server__startup`, with the error.
  Claude Code writes a warning to its log. OpenCode first tries to sign in
  by OAuth, as the server's answer may suggest: it asks for the server's
  metadata and tries to register as a client, and cannot finish without a
  person in a browser. Listing the server's tools
  shows the refusal.
- **Refusals.** OpenCode and Codex end the turn when a person refuses an
  action: OpenCode with the stop reason `end_turn`, Codex with `cancelled`.
  Claude Code tells the model that the action was refused, and the turn goes
  on. Aviary records the turn as the harness ends it.
- **How long "always" lasts.** An `allow_always` answer lasts as long as the
  harness remembers it. OpenCode forgets it when its process exits. Codex
  writes a rule into its directory in the session home, and reads it again
  when it is started again. Claude Code does the same with its settings in
  the workspace, `.claude/settings.local.json`.
- **Requests to other services.** Claude Code sends telemetry and error
  reports and checks for updates. Before WebFetch fetches a page, it asks
  api.anthropic.com whether the page's host is safe, and fails if it cannot.
  The image turns these off.
- **Startup time.** The harness starts with the first turn of a session, and
  again with the first turn after the session sleeps or after the agent's
  model or instructions or the session's MCP servers are changed,
  so its startup time adds to those turns.

## The images in this repository

| Image | Contents |
| --- | --- |
| `harness-base` | Node.js, git, Python with pip and venv, and the `agent` user. The base of the others. |
| `harness-opencode` | [OpenCode](https://opencode.ai), run as `opencode acp`. It uses the Chat Completions API. |
| `harness-codex` | [Codex](https://github.com/openai/codex) through its ACP adapter, `codex-acp`. It uses the Responses API. |
| `harness-claude-code` | [Claude Code](https://code.claude.com) through its ACP adapter, `claude-agent-acp`. It uses the Messages API. |

## Adding a harness

1. Write a Dockerfile that meets the eight requirements above. Building on
   `aviary-harness-base` covers the second.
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
   variables, so the tests see what a harness fetches. git, npm, pip and curl
   use those variables, and Node's `fetch` does with `NODE_USE_ENV_PROXY=1`,
   which the tests set.
3. Push the image to a registry that Agent Substrate pulls from: Substrate
   pulls it by its digest.
4. Add the harness to the chart values under a name of your choice:

   ```yaml
   runtime:
     harnesses:
       myharness:
         image: registry.example.com/aviary-harness-myharness@sha256:...
         # The size of a sandbox of the harness on its worker.
         resources:
           limits: {cpu: "2", memory: 2Gi}
   ```

5. Create an agent with that name: `{"harness": "myharness"}`.
