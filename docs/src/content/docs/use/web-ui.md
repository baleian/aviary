---
title: The web UI
description: The screens of the web UI, and what each of them is for.
---

The web UI is an API client that runs in the browser. It shows each
project with its members, model providers, MCP servers, secret stores and
agents, and each agent's sessions with their conversations. In a session
you send messages with attached files, open the pictures, PDFs and text
files that messages carry, follow a turn as the agent works, answer its
approval requests and surfaces, and browse the files that the agent works
on.

![The overview of a project](../../../assets/screens/overview.png)

## Signing in

If the installation has an identity provider, the web UI sends you to it to
sign in and brings you back signed in. If it has none, nobody signs in and
everyone is an administrator. The menu at the top right shows who you are
and signs you out; **Your account** in it shows what Aviary knows about
you, including your groups.

What you see and what you may change depend on your
[permissions](./projects.md#permissions) in the project.

## Finding your way

You first choose a project, and can switch to another at any time from the
menu next to the logo. A project has these tabs:

- **Overview.** The project's agents, your recent sessions, and the
  project's connections and members. A request for approval that waits for
  you shows at the top.
- **Agents.** The project's [agents](./agents.md). Open one to see its
  sessions.
- **Model providers**, **MCP servers** and **Secret stores.** What the
  project's agents connect to: see
  [Model providers](./model-providers.md),
  [MCP servers](./mcp-servers.md) and
  [Secret stores](./secret-stores.md).
- **Members.** The project's [members](./projects.md#members) and what
  each may do.

Administrators also find **Administration** at the bottom of that menu,
with what applies to every project:

- **Roles.** What each [role](./projects.md#roles) allows.

## Working with an agent

![A session whose turn waits for an answer](../../../assets/screens/session.png)

- **On the left** are the agent's sessions, each with the state of its last
  turn. If you may read other members' sessions, you can show all of them or
  only yours. A dot marks a session whose sandbox is awake, a moon one that
  sleeps, and a warning sign one whose sandbox was lost. **New session**
  starts a conversation. The button at the top left of the conversation
  hides and shows the list.
- **In the middle** is the conversation: for each turn, your message, what
  the agent says, the tools it calls, the [surfaces](./surfaces.md) it
  draws, and what its harness asks you. Below it, you write the next
  message, attach files, and stop the running turn. See
  [Sessions and turns](./sessions.md).
- **On the right**, **Files** shows the session's
  [workspace](./sessions.md#the-workspace): its file tree, and the files that
  you open, each in a tab. **Details** shows the session's owner, its
  sandbox and the tokens its turns used, the MCP servers it has on, and the
  agent, with the address at which
  [other software](./agents.md#agents-for-other-software) reaches it. Drag
  the divider to resize the conversation and the pane beside it.

## Themes

The web UI has a light and a dark theme. The button next to your name
switches between them, and **Theme** in the menu at the top right can also
follow your system's setting.
