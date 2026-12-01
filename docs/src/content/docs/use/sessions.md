---
title: Sessions and turns
description: How a conversation with an agent runs, with its messages, files, workspace and queue, and how a session sleeps and ends.
---

A session is one conversation with an agent. It belongs to the user who
created it, and only that user or an administrator can send it messages.
Each message is a turn.

![A session in the web UI](../../../assets/screens/session.png)

## Starting a session

**New session**, next to an agent's sessions, starts one. A session starts
with its agent's MCP servers. Its title is only for display and can be
changed at any time, even after the session has ended.

## Sending a message

A message is text, files, or both. A session runs one turn at a time: it
accepts the next message once its last turn has ended.

A turn runs as soon as a worker has room for the session's sandbox, right
away if the sandbox is awake. Until then it is queued, and queued turns run
in the order they were sent: the turn's
[events](../reference/api/events.md) report its place in the queue. A turn
that waits too long expires, and when too many turns are queued, new
messages are refused for a while. The limits are
`runtime.maxQueueWaitSeconds` and `runtime.maxQueuedTurns` in the
[configuration](../reference/configuration.md#runtime).

## Files

You can attach files to a message, drop them on it or paste them into it:
by default up to 10 files of up to 64 MiB each.

- **The agent finds them in its home directory.** Before the turn starts,
  the files are written into the session's sandbox at
  `/home/.attachments/<seq>/<name>`, where `seq` is the turn's number, and
  they stay there for the turns that follow. The harness gets the text
  followed by a link to each file, in the order of the message, so the agent
  knows which files came with the message and in what order.
- **What an agent makes of a file depends on its harness and its model.**
  One harness gives its model the file with the message, another a link
  that the model follows with a tool, and a picture needs a model that
  accepts pictures. See
  [Harness images](../operate/harness-images.md#what-to-watch-for).
- **The files are kept until the session ends.** Until then, anyone who may
  read the session can download them. The web UI opens the pictures, PDFs
  and text files among them in an overlay.

## The workspace

A session's agent works in `/home/workspace` in its sandbox, and what it
leaves there stays for the turns that follow. **Files** in the web UI shows
that directory beside the conversation, and updates as the agent works.

- **Browsing.** The tree opens directories in place and finds files by name.
  A file opens in a tab: text as it is written, and Markdown, web pages,
  pictures and PDFs rendered. A long text file shows only its first mebibyte.
- **Web pages.** A page that the agent wrote runs its scripts, for example a
  report with a chart. It runs isolated from the web UI, with no access to
  your data. It can load resources by full URL, such as a library, but not
  the files beside it in the workspace.
- **Downloading.** A file downloads as it is, and a directory, or the whole
  workspace, as a ZIP file.
- **Uploading.** Anyone who may send the session messages can upload files
  and folders, from the tree's menu or by dropping them on it: by default up
  to 256 MiB each, set by `runtime.maxFileBytes` in the
  [configuration](../reference/configuration.md#runtime). An upload replaces
  a file of the same name only after you confirm.
- **While the session sleeps.** Opening its files wakes its sandbox, as a
  message does, if a worker has room for it.
- **When the session ends**, its files are deleted with its sandbox.

The API offers the same: see
[Workspace](../reference/api/sessions.md#workspace).

## Following a turn

While a turn runs, the conversation shows what the agent says and thinks,
the tools it calls with their input and output, its plan, and what its
harness asks you. When the turn has ended, it shows the tokens that the
harness reported for it, which Aviary does not measure.

**Stop turn**, or **Cancel turn** while the turn is queued, cancels the
turn. A queued turn ends at once. A running turn is told to stop, and ends
when its harness has stopped.

A turn ends as completed, failed, cancelled or expired. A turn that did not
complete keeps what happened until it ended.
[Turn records](../reference/api/turns.md#turn-records) describes how a turn
ended, and [Failure reasons](../reference/api/events.md#failure-reasons)
why it failed.

## The sandbox of a session

Each session works in its own sandbox, whose state the session's details
show:

| Sandbox | Meaning |
| --- | --- |
| Not started | The session has no sandbox yet: its first turn, or the first file written into its workspace, creates it. |
| Awake | The session's sandbox runs on a worker. |
| Asleep | A snapshot holds the session's sandbox with the agent's files. The next message, or opening the session's files, wakes it. |
| Lost | The sandbox is gone although the session has not ended, for example because it was deleted in Agent Substrate. Everything the agent had in it is gone, and the next turn gets a new sandbox. |
| Deleted | The session has ended, and its sandbox was deleted. |

The first turn after a sleep may take longer, since the sandbox wakes first.
See [Sessions and storage](../operate/storage.md) for when a session sleeps
and what its snapshot keeps.

## MCP servers of a session

The session's details list the MCP servers that it has on, and turn any of
the project's servers on or off for it. A change applies from the next
message. See [MCP servers](./mcp-servers.md).

## Ending a session

**End the session…**, in a session's menu, deletes its sandbox with its snapshot
and everything the agent had in it. The conversation stays readable, and
the session accepts no more messages. A session cannot be ended while it
has an unfinished turn.

A session also ends when its agent is deleted and, if the installation is
configured to, a set time after its last message.

For the API, see [Sessions](../reference/api/sessions.md) and
[A2A](../reference/api/a2a.md).
