---
title: Sessions and messages
description: The requests for sessions, their MCP servers, messages, the files that messages carry and the files of session workspaces.
---

## Sessions

### Create a session

```http
POST /v1/agents/{id}/sessions
```

Creates a session, which belongs to the caller. The body is optional: `{"title": "...", "mcp_servers": ["..."]}`. The title is optional and only for display; a session created without one has an empty title. A session begins with its agent's MCP servers, or with those that the body names. Returns 201 with the session, as [The session](#the-session) describes it.

### List sessions

```http
GET /v1/agents/{id}/sessions
```

Lists the agent's sessions that the caller may read, newest first: `{"sessions": [...]}`. These are the caller's own with `sessions.run`, and everyone's with `sessions.view_all`. `?limit=` sets the page size: 20 by default, at most 100. `?before=` takes a session's ID and returns the sessions before it; use it to read the next page.

### Read a session

```http
GET /v1/sessions/{id}
```

Returns the session.

### Change the title of a session

```http
PATCH /v1/sessions/{id}
```

Changes a session's title, also after the session has ended. Body: `{"title": "..."}`; an empty title leaves the session without one. Returns 200 with the session.

### End a session

```http
DELETE /v1/sessions/{id}
```

Ends a session. Returns 200 with the session, which then has `ended_at`. The session's sandbox is deleted, with its snapshot and everything that the agent had in it. The conversation stays readable, and the session accepts no more messages. Returns 409 if a turn of the session has not ended.

## The session

A session, as these requests return it, has:

- **`mcp_servers`.** Until the session ends, the IDs of the MCP servers that
  it has on.
- **`created_by`.** With an identity provider, the user ID of the caller who
  created it.
- **`sandbox`.** `awake`, or `asleep` while the session sleeps and a
  snapshot keeps its sandbox. It is `lost` if the sandbox is gone although
  the session has not ended, as when it was deleted in Agent Substrate:
  everything that the agent had in it is gone, and the next turn gets a new
  sandbox. A change made to a sandbox outside Aviary shows after a short
  delay. A session has no `sandbox` before its first turn, unless a file was
  written into its [workspace](#workspace), and after it has ended.
- **`last_turn`.** The newest turn, if the session has turns: the turn as in
  [Turn records](./turns.md#turn-records), without its `text` and `items`.
- **`end_reason`.** `expired` for a session that ended because it was not
  used for longer than `sandboxes.retentionSeconds` (see
  [Configuration](../configuration.md#sandboxes)), and `agent_deleted` for
  one that ended because its agent was deleted. A session that a caller
  ended has none.

## MCP servers of a session

### Turn an MCP server on or off

```http
PUT /v1/sessions/{id}/mcp-servers/{server}
```

Turns one of the project's MCP servers on or off for a session. Body: `{"enabled": true}`. Returns 200 with the session, or 409 if the session has ended. Apart from administrators, only the session's creator may do this.

### Reset the MCP servers of a session

```http
DELETE /v1/sessions/{id}/mcp-servers
```

Gives a session its agent's MCP servers again. Returns 200 with the session.

## Messages

### Send a message

```http
POST /v1/sessions/{id}/messages
```

Sends a message. Body: `{"text": "...", "attachments": ["..."], "action": {...}}`. `attachments` are the IDs of files uploaded for the session; with them, the text may be left out. When a person presses a button on a surface of an ended turn of the session, the message has `action`: `{"turn": "...", "surface": "...", "name": "...", "context": {...}, "data": {...}}`, which names the turn and the surface, gives the button's action with its context, and has the surface's data if the person changed it. The new turn keeps the action, so that the surface can be drawn as the person left it, and the runner gets it.

Returns 202 with the turn, whose `created_by` is set as for a session. Returns 409 if a turn of the session has not ended or the session has ended; 429 with `Retry-After` if too many turns are queued; 400 `too_many_attachments` if the message names more files than `runtime.maxAttachments`; and 400 `unknown_attachment` if one of them is not a file of the session that no message carries yet.

Before the turn starts, the files are written into the session's sandbox at `/home/.attachments/<seq>/<name>`, where `seq` is the turn's, and they stay there for the turns that follow. The harness gets the text followed by a link to each file, in the message's order, so that the agent knows which files came with the message and in what order.

## Attachments

### Upload a file

```http
POST /v1/sessions/{id}/attachments?name=...
```

Uploads a file for a message of the session to carry. The body is the file, `name` its name, `Content-Type` its media type and `Content-Length` its size. Returns 201 with the attachment: `{"id": "...", "name": "...", "media_type": "...", "size": 0}`. The name is kept without its directories, control characters and leading dots, and is shortened if it is too long. Apart from administrators, only the session's creator may upload. Returns 411 `length_required` without the file's size, 413 `attachment_too_large` if the file is larger than `runtime.maxAttachmentBytes`, 507 `storage_full` if the [object storage](../../operate/storage.md#the-object-storage) has no room for it, 403 `attachments_disabled` if the installation takes no attachments, and 409 if the session has ended. A file that no message carries within an hour is deleted.

### Download a file

```http
GET /v1/attachments/{id}
```

Returns an attachment's file, as a download, to callers who may read its session. Returns 404 once the session has ended: the files are kept until then.

### Read the limits

```http
GET /v1/limits
```

Returns the installation's limits for the files that messages carry and for a file written into a [workspace](#workspace): `{"max_attachment_bytes": 67108864, "max_attachments": 10, "max_file_bytes": 268435456}`, from `runtime.maxAttachmentBytes`, `runtime.maxAttachments` and `runtime.maxFileBytes`. The first two are 0 if the installation takes no attachments.

## Workspace

A session's workspace is the directory in which its agent works:
`/home/workspace` in its sandbox. These requests read and write its files
until the session ends, whether a turn is running or not.

- **Paths.** A `path` is relative to the workspace, with `/` between its
  names and without `.` and `..`, such as `src/main.go`. An empty path is
  the workspace itself. A link is followed as long as it leads to something
  in the workspace.
- **The sandbox.** A request wakes a sleeping sandbox, which counts as in
  use while its files are read or written: see `sandboxes.idleSeconds` in
  [Configuration](../configuration.md#sandboxes). A session without a
  sandbox, as before its first turn or after its sandbox was lost, lists
  nothing, and the first file written into it creates a sandbox.
- **Who.** Callers who may read the session may read its files. Apart from
  administrators, only the session's creator may write them.
- **Long answers.** Agent Substrate gives a sandbox five minutes to answer a
  request, so a download of a file or an archive that takes longer is cut
  off. Over a slow connection, read a large file in ranges. An upload may
  take longer.

Each of these requests returns 400 `invalid_request` for a path that is not below the workspace, 409 `session_ended` if the session has ended, 503 `no_room` with `Retry-After` if no worker has room for the sandbox, and 503 `sandbox_unavailable` with `Retry-After` if the sandbox cannot be woken right now, such as while it is being put to sleep, or after it crashed and before it is restored.

### List a directory

```http
GET /v1/sessions/{id}/files?path=...
```

Lists a directory, directories first and each kind by name: `{"entries": [{"name": "main.go", "type": "file", "size": 1024, "modified_at": "..."}], "next": "..."}`. `?limit=` sets the page size: 200 by default, at most 1000. A listing has `next` if the directory has more entries; pass it as `?after=` to get the entries that follow. An entry's `type` is `file`, `directory`, or `other` for anything else, and only a file has a `size`, in bytes. A link has its `target`, and the type and size of what it names; its type is `symlink` if it names nothing in the workspace. Returns 404 if there is no such directory, and 400 `not_a_directory` if the path names something else.

### Search the workspace

```http
GET /v1/sessions/{id}/files/search?query=...
```

Finds the files and directories whose names contain `query`, ignoring case: `{"entries": [...], "truncated": false}`, where each entry is as in a listing and also has its `path` in the workspace. Names that begin with the query come first, and then those nearest to the top of the workspace. `?limit=` sets the most entries to return: 100 by default, at most 1000. `truncated` means that the workspace has, or may have, more matches. Directories that links point to are not searched.

### Read a file

```http
GET /v1/sessions/{id}/files/content?path=...
```

Returns the file, as a download. With a `Range` header that names one range, it returns that part of the file with 206, or 416 `range_not_satisfiable` if the file has no such part. Returns 404 if there is no such file, 400 `is_a_directory` if the path names a directory, and 403 `not_permitted` if the sandbox may not read the file, or if the path names something that is neither a file nor a directory, such as a pipe.

### Write a file

```http
PUT /v1/sessions/{id}/files/content?path=...
```

Writes the body as the file at the path, with `Content-Length` its size, replacing any file that is there and creating the missing directories above it. The agent sees the file only once all of it is written. Returns 201 with the file's entry, as in a listing, or 200 if the file replaced one. Returns 411 `length_required` without the file's size, 413 `file_too_large` if the file is larger than `runtime.maxFileBytes`, 507 `storage_full` if the sandbox has no room for it, 400 `is_a_directory` if the path names a directory, 400 `not_a_directory` if a name above the file is not a directory, and 403 `not_permitted` if the sandbox may not write there.

### Download a directory

```http
GET /v1/sessions/{id}/files/archive?path=...
```

Returns the directory as a ZIP file, as a download. The file is written while it is sent, so a response that is cut off is incomplete. The paths in it begin with the directory's name, or with `workspace` for the workspace itself. A link is stored as a link, and what the sandbox cannot read is left out. Returns 404 if there is no such directory, and 400 `not_a_directory` if the path names something else.
