---
title: Sessions
description: The requests that list, read and end the sessions of agents, list their turns and background work, run commands in their sandboxes, and read and change the files there.
---

A session is a conversation with an agent, which runs in a sandbox of its
own. It begins with the first message that a client sends the agent without
a context over [A2A](./a2a.md), and its ID is that context's.

| Request | Does |
| --- | --- |
| `GET /v1/agents/{agent}/sessions` | Lists the agent's sessions, newest first: `{"sessions": […]}`. |
| `GET /v1/spaces/{space}/sessions` | Lists the sessions of the space's agents, as the list of an agent's sessions does. |
| `GET /v1/spaces/{space}/sessions/recent` | Lists [recent sessions per agent](#recent-sessions-per-agent) in one request. |
| `GET /v1/spaces/{space}/sessions/stats` | Returns [session statistics](#session-statistics) for the space and each selected agent. |
| `GET /v1/sessions/{session}` | Returns the session. |
| `PUT /v1/sessions/{session}` | Gives the session the body's `title`, which is not blank and has at most 200 characters, and returns the session. The body is a session, of which only `title` counts. |
| `GET /v1/sessions/{session}/calls` | Lists the [calls](#calls) of the session's agent to other agents, newest first. |
| `GET /v1/sessions/{session}/turns` | Lists [turns](#turns) newest first in a `turns` array. |
| `GET /v1/sessions/{session}/turns/{turn}/items` | [Continues the items](#reading-more-of-a-turn) in a turn. |
| `GET /v1/sessions/{session}/turns/{turn}/bodies/{body}` | Reads a [long value](#long-values) of a turn, or the part that a `Range` header names. |
| `GET /v1/sessions/{session}/turns/{turn}/follow-ups` | Lists the [follow-ups](#follow-ups) of a turn. |
| `GET /v1/sessions/{session}/turns/{turn}/queue` | Tells what a [queued turn](#queued-turns) waits for. |
| `GET /v1/sessions/{session}/work` | Lists the session's [background work](#background-work) and its open approval requests. |
| `GET /v1/sessions/{session}/work/{work}/events` | Lists the [events](#events-of-background-work) of one piece of background work, such as what a command printed. |
| `GET /v1/sessions/{session}/work/{work}/bodies/{body}` | Reads a [long value](#events-of-background-work) of those events, as one of a turn. |
| `POST /v1/sessions/{session}/work/{work}/cancel` | [Stops one piece of background work](#stopping-background-work), and returns it. |
| `POST /v1/sessions/{session}/approvals/{approval}` | Answers an [approval request of background work](#approvals-of-background-work) with the body `{"option_id": "allow"}`, and returns the request. |
| `GET /v1/sessions/{session}/approvals/{approval}/bodies/{body}` | Reads a [long value](#approvals-of-background-work) of such a request, as one of a turn. |
| `GET /v1/sessions/{session}/events` | Streams the session's [events](#events) as server-sent events: the session and its background work as they change, its turns as they are queued, how full its harness's context is, the title that its harness gives the conversation, how its sandbox is readied for a turn, and how much of the sandbox's CPU and memory is in use. |
| `PUT /v1/sessions/{session}/mcp-servers/{server}` | Turns an [MCP server](#mcp-servers) of the agent's space on, with the body `{"enabled": true}`, or off, with `{"enabled": false}`, for the session's next turns, and returns the session. |
| `DELETE /v1/sessions/{session}/mcp-servers` | Gives the session's next turns the agent's [MCP servers](#mcp-servers) again, and returns the session. |
| `GET /v1/sessions/{session}/exec` | Runs a [command](#commands) in the session's sandbox over a WebSocket, such as a shell in a terminal. |
| `GET /v1/sessions/{session}/workspace` | Lists a directory of the session's [workspace](#workspace). |
| `GET /v1/sessions/{session}/workspace/search` | Finds the entries of the workspace whose names contain a text. |
| `GET /v1/sessions/{session}/workspace/content` | Sends a file of the workspace as a download, or the part that a `Range` header names. |
| `PUT /v1/sessions/{session}/workspace/content` | Writes the request's body to a file of the workspace, and returns its entry. |
| `PUT /v1/sessions/{session}/workspace/directory` | Makes a directory of the workspace, and returns its entry. |
| `POST /v1/sessions/{session}/workspace/move` | Moves a file or a directory of the workspace, and returns its entry. |
| `DELETE /v1/sessions/{session}/workspace` | Deletes a file of the workspace, or a directory with everything in it. |
| `GET /v1/sessions/{session}/workspace/archive` | Sends a directory of the workspace as a ZIP file. |
| `DELETE /v1/sessions/{session}` | Ends the session and returns it. This stops all background work and deletes the session's sandbox, at once or as soon as the sandbox can be deleted. `409 session_busy` means a turn is still in progress. A [quarantined](../../operate/troubleshooting.md#a-session-is-quarantined) turn is no obstacle: it ends with the sandbox. |
| `DELETE /v1/sessions/{session}/record` | Deletes the record of an ended session. At `204 No Content` the session, its turns and files are inaccessible through the API. [Storage cleanup](../../operate/storage.md#when-sessions-end) can finish later. A session that has not ended returns `409 session_not_ended`. |

Where callers sign in, a session is its owner's, whose token sent its first
message, and each turn runs as its sender. The editors and members of the
agent's space read every session: see
[Sessions](../../operate/sign-in.md#sessions).

The lists take the query parameters `limit`, from 1 to 100, 20 by default,
and `before`, the ID of a session: the page lists the sessions older than
that one. To read the next page, pass the ID of the last session of this
one. Where callers sign in, `mine=true` lists only the caller's own.
`ended=false` lists only the sessions that have not ended, and `ended=true`
only those that have. `called=false` lists only the sessions that clients
opened, and `called=true` only those that agents opened over A2A, even if the
session of the calling agent was deleted since. The list of a space's sessions
also takes `agent`, the ID of one of the space's agents, and lists only that
agent's sessions. Repeat it for more agents.

Both lists apply these filters together before taking a page.

| Query parameter | Which sessions it lists |
| --- | --- |
| `q` | The title, agent name or owner's display name contains the text, or the session ID ends with it. A full ID works too. The search ignores case and surrounding whitespace, treats `%` and `_` literally and leaves messages and tool output out of the search. |
| `status` | Open sessions with this status. Repeat the parameter to include any of the named statuses. With `ended=true` the list is empty. |
| `needs_response=true` | Open sessions waiting for an answer that the caller can give. |

A session is `waiting` while a turn or its background work waits for an
answer, even if another message has since joined the queue. Otherwise the
newest turn gives the session its status of `running`, `queued` or
`failed`. All other open sessions are `background` while
[background work](#background-work) of theirs goes on, and `idle` once
nothing does.

For example, `?status=running&status=queued&q=release` finds running or
queued sessions matching “release”. Use `?needs_response=true&order=waiting`
to start with the session that has waited longest for the caller's answer.
Keep the same filters and order when passing `before` for the next page.

With `order=active`, the lists have the sessions that were active last
first, by their `active_at`, and `before` takes the `active_at` and the `id`
of the last session of a page, joined by a comma, as in
`before=2026-12-01T09:00:12.48Z,0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4`. A
session that gets a message while a client reads the pages moves to the
first page. `order=inactive` is the other way around, with the session that
has been inactive longest first.

With `order=waiting`, the sessions that have waited longest for an answer
come first, by their `waiting_since`, which `before` takes in the same way.
This order needs `needs_response=true`, or `status=waiting` as the only
status.

With `order=tokens`, the sessions that took the most tokens come first, by
the `total_tokens` of their `usage` less its `cached_read_tokens`, which is
0 for a session without `usage`. `before` takes that number and the `id` of
the last session of a page, joined by a comma.

To read sessions whose IDs you know, pass each as `id` to the list of a
space's sessions: up to 100 of them, and no other parameter. The response has
those that are in the space, newest first, including the sessions of deleted
agents, which the other lists leave out.

```json
{
  "id": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
  "agent_id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
  "title": "Review the release notes",
  "created_at": "2026-12-01T09:00:01Z",
  "active_at": "2026-12-01T09:00:01Z",
  "owner": {"issuer": "https://idp.example.com/realms/company", "subject": "5d6b1f0e-8c3a-4e7b-9a21-0f4c6d8e2b13", "name": "ada"},
  "sandbox": "asleep",
  "last_turn": {
    "id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
    "seq": 1,
    "state": "completed",
    "created_at": "2026-12-01T09:00:01Z",
    "ended_at": "2026-12-01T09:00:12Z"
  },
  "mcp_servers": [{"id": "0193a8b0-2d3e-7f40-9b5c-6d7e8f9a0b1c", "name": "search"}],
  "usage": {"total_tokens": 18, "input_tokens": 11, "output_tokens": 7}
}
```

| Field | |
| --- | --- |
| `title` | The title that a client gave the session. Until one does, it comes from the session's first message: the first line of its text that is not blank, or else the name of its first file, or else its first part as JSON, cut to 200 characters. The title that the harness gives the conversation comes in a [`title` event](#events). |
| `owner` | Where callers [sign in](../../operate/sign-in.md#sessions), who opened the session: the `issuer` of its token, its `subject` there, and its `name`, as a turn's [`sender`](#turns) has them. |
| `active_at` | When the session last received a message. |
| `ended_at` | When the session ended, if it has. |
| `end_reason` | `expired` for a session that ended because it took no message for `sandbox.retentionSeconds`, and `agent_deleted` for one whose agent was deleted, as the agents of a deleted space are. Empty for a session that a client ended. |
| `sandbox` | The state of the session's sandbox: `awake`, `asleep`, or `lost`, for a sandbox that is gone while the session goes on: its next turn gets a new one. Empty while the session has none. |
| `parent_session`, `root_session` | For a session that an agent opened over A2A: the session from which the agent called, and the first session of the chain, which a client opened. |
| `last_turn` | The session's newest [turn](#turns), without `sender`, `parent_session`, `message`, `items`, failure data or what the agent forgot. Read the turn for the full failure message. |
| `waiting_turn_id` | The ID of the turn that waits for an answer, if any. This can differ from `last_turn.id` when another message has joined the queue. |
| `waiting_since` | When the session began to wait for an answer, if it is waiting. Further requests leave it unchanged. |
| `waiting_for` | What the session asks first, if it is waiting. `kind` is `surface` for an answer on a [surface](a2a.md#surfaces), or `approval` for leave to call a tool, with the `tool_kind`, such as `execute` or `edit`, the harness's `title` of the call, such as the command, and the `description` that the agent gives of what the call is for, each cut to 200 characters and only if told. Read the turn or the [background work](#approvals-of-background-work) for the whole request before answering it. |
| `background` | What goes on [beside the session's turns](#background-work), if anything does. |
| `mcp_servers` | The [MCP servers](#mcp-servers) on for the session's next turns, each with its `id` and `name`. None once the session has ended. |
| `usage` | The [usage](#turns) of the session's turns and [follow-ups](#follow-ups) that have ended, summed, with `thought_tokens`, `cached_read_tokens` and `cached_write_tokens` once one reported them. |

## Recent sessions per agent

`GET /v1/spaces/{space}/sessions/recent` returns a `sessions` array grouped
by agent ID. Each group contains up to `limit` sessions (1 to 20, default
20), newest activity first. The `agent` and `mine` parameters work as for
the space's session list. An agent with no sessions has no entries.

Each entry gives the `id`, `agent_id`, optional `title`, `active_at`,
`status` and `needs_response`. The status is one of the open session
statuses above, `ended` for an archived session or `unknown` if the status
is unavailable. Only a waiting session the caller can answer has
`needs_response` set to true.

## Session statistics

`GET /v1/spaces/{space}/sessions/stats` takes the same `agent` and `mine`
parameters as the space's session list. It returns the totals for that
selection and a row for each selected agent, even those with no sessions.
It reads all counts at `observed_at` in one database snapshot. There is no
page limit.

```json
{
  "observed_at": "2026-12-01T12:00:00Z",
  "total": {
    "open": 8, "waiting": 3, "needs_response": 2,
    "running": 1, "queued": 1, "failed": 1, "background": 1, "idle": 1,
    "last_active_at": "2026-12-01T11:58:00Z"
  },
  "agents": [
    {
      "agent_id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
      "open": 8, "waiting": 3, "needs_response": 2,
      "running": 1, "queued": 1, "failed": 1, "background": 1, "idle": 1,
      "last_active_at": "2026-12-01T11:58:00Z"
    }
  ]
}
```

Each open session counts toward one status. Of those in `waiting`,
`needs_response` counts the ones the caller can answer. A client can use
this number with the `needs_response=true` list without reading every page.
`last_active_at` is the latest activity across open and archived sessions
and is absent for an empty selection.

Pass `since` and optionally `until` as RFC 3339 timestamps to include
`period` in the total and each agent's row. The response gives both bounds.
The interval includes `since` and excludes `until`, which defaults to
`observed_at`. For example, pass `?since=2026-12-01T00:00:00Z` to count
work since midnight UTC. The interval leaves the current status counts
unchanged.

| Field in `period` | What it counts |
| --- | --- |
| `ended_sessions` | Sessions that ended during the interval. |
| `requests` | Original turns received during the interval. Three messages in the same session count as three requests. An answer that resumes a turn adds no request. |
| `distinct_sessions` | Sessions that received at least one of those requests. |
| `failed_requests`, `waiting_requests` | Those requests that have failed or are still awaiting an answer at observation time. |
| `reported_requests` | Those requests that have ended with reported token usage, including a reported zero. |
| `usage` | Sums of `total_tokens`, `input_tokens`, `output_tokens` and `cached_read_tokens` for the reported requests and for the [follow-ups](#follow-ups) that began during the interval. Absent when none reported usage. |

To see how these change over the period, pass a `bucket` of `1m`, `15m`,
`1h`, `1d` or `1w` with it. `time_zone`, UTC by default, names the time zone
by whose clocks the buckets start: at each full quarter of an hour, for
example, at midnight, or for weeks at that of Monday. For example,
`?since=2026-11-30T15:00:00Z&bucket=1d&time_zone=Asia/Seoul` adds:

```json
{
  "buckets": [
    {
      "start": "2026-12-01T00:00:00+09:00",
      "requests": 12,
      "distinct_sessions": 5,
      "failed_requests": 1,
      "usage": {"total_tokens": 184200, "input_tokens": 182900, "output_tokens": 1300, "cached_read_tokens": 171000}
    },
    {"start": "2026-12-02T00:00:00+09:00", "requests": 0, "distinct_sessions": 0, "failed_requests": 0}
  ]
}
```

The first bucket starts with the period, whenever that is. A period can have
up to 1000 of them. Their requests and usage add up to the `period` of the
total. To see one agent's, pass its ID as `agent`. A request counts in the
bucket in which it came, even if it fails or reports its usage later.

Deleting a session's record removes its turns from these counts.
Console and other A2A clients contribute to the same counts.

## MCP servers

A session's turns use its agent's MCP servers. A session can turn on others
of the agent's space, and turn off some of the agent's, for itself alone.
The change applies from the session's next turn: a turn that runs keeps the
servers that it began with, but the egress gateway puts the values of a
server's headers into no request once the server is off. A server that the
session did not turn on or off follows the agent as the agent's servers
change.

With sign-in enabled, changing servers requires both session ownership
and edit access to the agent's space. Other readers can see which servers
are on. Attempts to change them return `403 forbidden`. A server outside
the agent's space returns `404 not_found`. An ended session returns
`409 session_ended`.

## Turns

A turn and its [A2A task](./a2a.md#tasks) share an ID. To read one turn,
set `turn` to that ID. For example, use the session's `waiting_turn_id` to
find a question even when many newer messages are queued.

To page through turns, omit `turn`. Set `limit` to 1 through 100 turns
(default 20). Pass the last `seq` as `before` until you reach 1 or get an
empty page. Each turn includes the first items, and tells where the rest of
its [long values](#long-values) is. For live output, subscribe to the task.

```json
{
  "id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
  "seq": 1,
  "state": "completed",
  "created_at": "2026-12-01T09:00:01Z",
  "started_at": "2026-12-01T09:00:03Z",
  "ended_at": "2026-12-01T09:00:12Z",
  "stop_reason": "end_turn",
  "usage": {"total_tokens": 18, "input_tokens": 11, "output_tokens": 7},
  "message": {
    "messageId": "0193a8b0-5c11-7a20-b4d3-6e2f8a9c0d15",
    "role": "ROLE_USER",
    "parts": [{"text": "Clean the build."}]
  },
  "items": [
    {"type": "thought", "text": "The build first."},
    {"type": "tool_call", "id": "t1", "title": "rm -r build", "kind": "execute", "status": "completed", "started_at": "2026-12-01T09:00:07.310Z", "ended_at": "2026-12-01T09:00:09.842Z"},
    {"type": "message", "text": "Done."}
  ]
}
```

| Field | |
| --- | --- |
| `seq` | The turn's number in its session, from 1. |
| `state` | `queued`, `running`, `completed`, `failed`, `cancelled`, or `expired`, for a turn that waited in the queue for too long. |
| `execution` | [Execution status](#execution) for a turn that is stopping or ended unsuccessfully. |
| `waiting` | Whether the turn can accept an answer. Only unanswered requests need input. |
| `surfaces` | Until the turn ends, the [surfaces](./a2a.md#surfaces) on which calls of the turn wait for a person's answer, by `id`. |
| `surface_requests` | Each pending [surface reply](./a2a.md#surfaces) on this page has the surface `id` and the current `request` ID. The first pending request can also appear here. |
| `created_at`, `started_at`, `ended_at` | When the message came, when the harness was ready for it, and when the turn ended. |
| `stop_reason` | Why the harness ended the turn, such as `end_turn`. |
| `failure` | The cause of failure or the decision to stop. A `reason`, as the [activity extension](../extensions/activity/v1.md#the-turn-of-a-task) lists them, a `message`, and the `data` that the harness gave with its error, if it gave any. |
| `usage` | The token usage that the harness reported: `total_tokens`, `input_tokens`, `output_tokens`, and `thought_tokens`, `cached_read_tokens` and `cached_write_tokens` if it gave them. Harnesses count differently. `total_tokens` is the harness's sum of all kinds, since some harnesses count cached tokens in `input_tokens` and others apart from it. |
| `parent_turn`, `parent_session` | For a message that an agent sent over A2A, the turn from which it [called](#calls) and that turn's session. `parent_session` is absent once that session's record is deleted. |
| `sender` | Where callers [sign in](../../operate/sign-in.md#sessions), who sent the turn's message: the `issuer` of its token, its `subject` there, and its `name`, as the claim that `auth.nameClaim` names had it in the sender's latest message, if it had one. |
| `cancelled_by` | Where callers sign in, who cancelled a `cancelled` turn, as `sender` has it. A turn that stopped because its space was deleted has none. |
| `message` | The A2A message that began the turn, or only its beginning if `excerpts` lists `/message`. |
| `items` | What the agent said and did in the turn, in the order in which each began, as the [activity extension](../extensions/activity/v1.md#the-turn-of-a-task) describes them: what it said and thought, its tool calls, its plan and the approval requests of its harness, with who answered each. |
| `sources` | How much of each message and thought is saved, as [long values](#long-values) at `/text`. Live text can go on after the `end`. |
| `next_item`, `revision` | Continue reading this turn after `next_item` at the same `revision`. |
| `waiting_item` | The item number of the first request that needs an answer. |
| `last_message_item` | The last agent message’s item number when a finished turn has more than one page and at least one message. |
| `excerpts` | The [long values](#long-values) that the turn has only in part, and where the rest is. |
| `follow_ups`, `earlier_follow_ups` | The last [follow-ups](#follow-ups) of the turn, in order, and whether there are earlier ones. |
| `incomplete` | `true` when the saved history has a gap. Any available `items` are kept. This field is independent of `execution`. |
| `forgotten_at`, `forgotten_after` | When Aviary learned that the agent no longer [remembers](#what-the-agent-forgets) the turn, and, if the agent remembers a part of it, the `id` of the approval request up to which it does. |

### Queued turns

`GET …/turns/{turn}/queue` tells what a queued turn waits for. Ask again
while you show it: no event reports a change. The response is empty once
the turn has left the queue.

```json
{
  "waits_for": "sender",
  "limit": 10,
  "sessions": [
    {
      "id": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
      "agent_id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
      "space": "default",
      "title": "Clean the build.",
      "at": ["background", "workspace"]
    }
  ]
}
```

| `waits_for` | |
| --- | --- |
| `turn` | An earlier turn of the session. |
| `sender` | One of the sender's sessions at work, which are as many as the [limit](../configuration.md#per-sender-limits) allows. The sender also gets the `sessions`, each with what keeps it at work: a `turn`, `background` work, or `workspace` for a terminal, a command or a file transfer. |
| `worker` | A worker with room for the session's sandbox. |

### Reading more of a turn

Each page holds up to 32 items. If `next_item` is present, request
`GET …/turns/{turn}/items` with `after` set to `next_item` and `revision`
set to the turn's revision. The response includes `items`, `revision` and
any `next_item`, `sources`, `excerpts` and pending surface requests for that
page. To jump to a question or the last agent message, set `after` to one
less than `waiting_item` or `last_message_item`, respectively.
Omit `after` for the first item. On `412 changed`, read the turn again.

### Long values

Of a long value, such as the output of a tool or the bytes of a picture, a
turn has the beginning at most. `excerpts` lists these values, and where to
read them:

```json
{
  "items": [
    {
      "type": "tool_call",
      "id": "t1",
      "title": "Draw a chart",
      "status": "completed",
      "content": [{"type": "image", "mimeType": "image/png", "data": ""}]
    }
  ],
  "excerpts": [
    {
      "turn_id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
      "item": 1,
      "at": "/content/0/data",
      "body": "42",
      "end": 481516,
      "sha256": "95f2d0534170542be6b698607fb913e9d5287591f6919b2687ff32f128bb588b"
    }
  ]
}
```

| Field | |
| --- | --- |
| `turn_id`, `item` | The item that has the value, counting from 1 in the turn. Item 0 is the turn itself, for its `message` and its `failure`. |
| `at` | The place of the value in the item, as a [JSON Pointer](https://www.rfc-editor.org/rfc/rfc6901). |
| `body`, `end` | The value is the first `end` bytes of the UTF-8 text at `GET …/turns/{turn}/bodies/{body}?end={end}`. |
| `sha256` | The SHA-256 of those bytes, in hexadecimal, if Aviary knows it. |
| `appends` | `true` if the text goes on from the one that the item has, such as the head of a `data:` address. Otherwise it takes its place. |
| `json` | `true` if the text is the JSON of the value, which is `null` in the item. |
| `media` | `true` if a long `message` has files, which its beginning does not show. |

Put the values in their places in the order of the list. One inside another
comes after it.

For a picture, audio or an embedded file, add `decode=base64` to get its
bytes in place of their base64.

The values that you have read stay as they are while the turn goes on. A
request can take a single `Range`, such as `bytes=65536-` to resume, which
can split a character. `410 body_gone` means that the item has another value
by now: read the turn again. Access to a value requires access to the session
throughout the transfer. The [attachment rules](./files.md#in-a-message)
still apply.

Read all of a request before you ask a person to approve it, and all of a
message before you send it again. When the beginning of a message names an
earlier task in `referenceTaskIds`, the whole message has edits to that task's
surfaces. Read it before showing those surfaces again, and apply edits in turn
order.

### Execution

| `execution` | Meaning |
| --- | --- |
| `not_granted` | Aviary never authorized execution. |
| `granted` | Aviary authorized execution. External actions may have run. |
| `unknown` | Aviary could not confirm the outcome, even if the turn was cancelled. |
| `stopping` | A stop is pending. |
| `quarantined` | The stop is unconfirmed and the [session is blocked](../../operate/troubleshooting.md#a-session-is-quarantined). |

For an unknown outcome, [check external effects](../../operate/troubleshooting.md#before-retrying-a-turn)
before retrying.

### How a turn stops

A person can [cancel](./a2a.md#cancel-a-task) a turn, and a
[limit](../configuration.md#limits) can stop it. Either way, Aviary first
asks the harness to stop. If it has not after 15 seconds, Aviary ends the
harness, with the [background work](#background-work) that runs in it. The
sandbox keeps the agent's files, and the next message starts a harness that
continues the conversation. If Aviary cannot reach the sandbox for 30
seconds, the session is
[quarantined](../../operate/troubleshooting.md#a-session-is-quarantined).

The sandbox of a turn that waits for an answer can be asleep, and nothing
runs in it then. Aviary wakes it for the harness to stop. If no worker has
room for it, the turn ends without that, and Aviary stops the harness in the
same way once something else wakes the sandbox, such as a message or a
terminal. The outcome is `unknown` only if the turn may have done more than
wait, as when another tool call had not ended.

### Turns without progress

A turn stops and fails with `stalled` once its harness has reported nothing
for [`limits.maxStallSeconds`](../configuration.md#limits). Messages,
thoughts, tool calls, subagents, background work and the output of commands
are progress. Titles and context usage are not. The time does not count while

- a person is asked, by the turn or by a subagent
- the sandbox sleeps
- another agent that the turn [called](#calls) is at work, unless that agent
  waits for a person or for an earlier turn of its session

A command that prints nothing for that long is stopped with its turn. Have it
print its progress, or raise the limit.

### When the sandbox is out of reach

A turn goes on while Aviary cannot reach its sandbox, as when the network
fails, and Aviary keeps trying. After 30 minutes Aviary stops the turn, which
fails with `runner_error`. The same applies when a sandbox does not wake up, or
confirm what it was told, within 30 minutes of a person's answer.
[Background work](#background-work) that Aviary cannot follow for 30 minutes
ends as `unknown`. If the sandbox comes back without the turn or the work, they
end without waiting that long.

### What the agent forgets

An agent remembers its session in the sandbox. When the sandbox goes back to
an earlier snapshot, as when a turn fails with `out_of_memory` or
`sandbox_lost`, the agent no longer remembers what came after the snapshot,
and in a new sandbox it remembers none of the session's earlier turns.
Aviary learns this when the session's next turn starts, and each turn that
the agent forgot has `forgotten_at`.

A turn that waits for an answer can be in the snapshot. If the sandbox goes
back to it, the agent remembers the turn up to the approval request, whose
`id` the turn has in `forgotten_after`: it forgot the answer and what came
after it.

## Calls

When a session's agent [calls another agent](../../operate/egress.md#agents-that-call-agents),
its message begins a turn, in a new session or in one that is open. The
session's calls are those turns, newest first:

```json
{
  "calls": [
    {
      "turn": {
        "id": "0193a8b1-7c3d-7e52-a04b-3c7d9f2e5b81",
        "seq": 1,
        "state": "running",
        "created_at": "2026-12-01T09:01:05Z",
        "started_at": "2026-12-01T09:01:07Z",
        "parent_turn": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70"
      },
      "session": {
        "id": "0193a8b1-7c3b-7d10-8f6e-5a4b3c2d1e0f",
        "agent_id": "0193a8b0-3e51-7a64-9b2f-1d0c4e6a8f73",
        "title": "Summarize the failed jobs",
        "created_at": "2026-12-01T09:01:05Z",
        "active_at": "2026-12-01T09:01:05Z",
        "sandbox": "awake",
        "parent_session": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
        "root_session": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4"
      }
    }
  ]
}
```

| Field | |
| --- | --- |
| `turn` | The turn that the message began, as a session's `last_turn` has it. `parent_turn` is the turn from which the agent called. |
| `session` | The session of that turn. |

`limit` is from 1 to 100, 20 by default. To read the next page, pass the ID
of the last `turn` as `before`. Calls to deleted agents, and to agents of
spaces that the caller cannot read, are left out. An agent that calls the same
session again adds another call.

## Background work

A command or a subagent can outlive the turn that started it, while the
session goes on with other turns. The agent can also go on by itself after a
turn, such as when a command that it waited for ends. The sandbox stays
awake until all of this has ended.

Background work is lost when the sandbox crashes or stays
[out of reach](#when-the-sandbox-is-out-of-reach), when a turn
[does not stop](#how-a-turn-stops) by itself, or when the work reports more
than its [allowance](../configuration.md#turn-output). A command that only prints a
lot goes on without its later output. The session's next turn after a loss
restarts the harness, which continues the conversation, and stops any
command that still runs.

A turn after a change of the agent's model, instructions or MCP servers needs
a new harness, and so does one from a client that shows
[surfaces](./a2a.md#surfaces) after one that does not, or the other way. It
waits until the background work has ended, and fails with `startup_timed_out`
after `limits.maxStartupSeconds`.

A session's `background` counts what goes on:

| Field in `background` | What it tells |
| --- | --- |
| `running` | How many commands and subagents have not ended. |
| `waiting` | How many of their approval requests have no answer. |
| `responding` | `true` while the agent writes a [follow-up](#follow-ups). |

`GET /v1/sessions/{session}/work` lists the commands and subagents that have
not ended, oldest first, and the open
[approval requests](#approvals-of-background-work). With `ended=true` it
lists those that have ended in their place, the last to end first, and tells
in `total` how many there are, unless there are none. That list takes `limit`,
from 1 to 100, 20 by default, and `before`, the ID of the last entry of the
page before.

```json
{
  "work": [
    {
      "id": "0193a8b0-6a10-7d3e-8b52-4c7f9e1a2d30",
      "kind": "terminal",
      "title": "npm run dev",
      "state": "running",
      "turn_id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
      "turn_seq": 1,
      "started_at": "2026-12-01T09:00:05Z",
      "cancellable": true
    }
  ],
  "approvals": [],
  "tracked": true
}
```

`tracked` is `false` if the agent's harness does not report its background
work, and absent before the session's first turn starts.

| Field | |
| --- | --- |
| `kind` | `terminal` for a command, `subagent`, or `response` for a [follow-up](#follow-ups), which this list leaves out. |
| `title`, `description` | The command, or the harness's title and description of a subagent, cut to 300 characters each. |
| `state` | `running`, `waiting` while a subagent waits for an answer, `ended`, or `unknown`. Unknown work with an `ended_at` was lost with its harness or its sandbox. |
| `stop_reason` | Why a subagent or a follow-up ended, such as `end_turn` or `cancelled`, if the harness says. Of any work that was lost, `out_of_memory` if the sandbox [ran out of memory](../../operate/troubleshooting.md#turns-fail-with-out_of_memory), and `output_limit` if the harness told [more than fits](../configuration.md#turn-output). |
| `turn_id`, `turn_seq` | The turn that started the work, if the harness says, or the turn that a follow-up comes after. |
| `subagent_id` | The harness's ID of a subagent, by which its messages and the [turn that gave it work](../extensions/activity/v1.md#the-events-of-a-stream) name it. |
| `terminal_id` | The harness's ID of a command, by which the `content` of the tool call that ran it names it. |
| `started_at`, `ended_at` | When the harness reported the start and the end of the work. |
| `cancellable` | Whether the work can be [stopped](#stopping-background-work) by itself. |
| `output_truncated` | `true` once later output of a command was not kept, for lack of [room](../configuration.md#turn-output). |
| `continues` | `true` for a follow-up that goes on with the turn it comes after: that turn, or a follow-up to it, started the work that ended right before. Absent if an earlier turn started it, or if that is not known. |
| `usage` | The [usage](#turns) of a follow-up that has ended, if the harness reported it. |
| `cancel` | The last request to stop the work. |

### Events of background work

`GET …/work/{work}/events` returns the last events of the work, in order.
`limit` is from 1 to 1000, 500 by default. A page holds up to 1 MiB, or a
single event if that is larger. To read on, pass `last` as `after`. To read
back, pass `first` as `before`. `more` tells that there are more events in
that direction.

```json
{
  "events": [
    {"seq": 41, "type": "terminal.update", "at": "2026-12-01T09:00:05Z", "data": {"terminalId": "term-1", "command": "npm run dev"}},
    {"seq": 44, "type": "terminal.output", "at": "2026-12-01T09:00:06Z", "data": {"terminalId": "term-1", "data": "VklURSByZWFkeQo="}}
  ],
  "first": 41,
  "last": 44
}
```

Subagents and follow-ups have the events of a turn, such as `message.delta`
and `tool.call`, as the
[activity extension](../extensions/activity/v1.md#the-events-of-a-stream)
describes them. A tool call can begin with a `tool.update`: take the first
event with a new `id` as its start. A call's times are the `at` of its events
in place of `started_at` and `ended_at`. Pieces of text with the same
`message_id` belong to one message.

The `bodies` of an event list the [long values](#long-values) that its `data`
has only in part, as the `excerpts` of a turn do. `at` is the place in
`data`. Read them at `GET …/work/{work}/bodies/{body}?end={end}`:

```json
{
  "seq": 52,
  "type": "tool.update",
  "at": "2026-12-01T09:00:09Z",
  "data": {
    "id": "t1",
    "status": "completed",
    "content": [
      {"type": "text", "text": "Saved to chart.png"},
      {"type": "image", "mimeType": "image/png", "data": ""}
    ]
  },
  "bodies": [
    {"at": "/content/1/data", "body": "50", "end": 481516, "sha256": "95f2d0534170542be6b698607fb913e9d5287591f6919b2687ff32f128bb588b"}
  ]
}
```

Once there is no more [room](../configuration.md#turn-output), long values
are not kept. They have `"dropped": true` and cannot be read.

Other events have the data of the harness's ACP message:

| Event | Data |
| --- | --- |
| `terminal.update` | What changed of a command, such as its `command` or `cwd`, and once it has ended, `exitStatus` with an `exitCode` or a `signal`. `output` replaces all that the command printed before, with its `data` in base64, or clears it if `null`. |
| `terminal.output` | `data`: what the command printed next, in base64. |
| `subagent.update` | What changed of a subagent, such as its `state`. |
| `session.message` | A message to or from a subagent: its `messageId`, `senderSessionId`, `recipientSessionId` and `content`. Another event with the same `messageId` changes the fields that it has. |
| `session.message_chunk` | `content`: the next piece of the message that `messageId` names. |

### Stopping background work

`POST …/work/{work}/cancel` asks the harness to stop one piece of work.
Turns and other work go on. The response has the request in `cancel`: when
it came (`at`), who sent it where callers sign in (`by`), and until when the
harness has to end the work (`confirm_by`).

The work has stopped once it has an `ended_at`. If it goes on after
`confirm_by`, send the request again. `409 cancel_unsupported` means that
the harness cannot stop this work by itself. A follow-up that is still being
written when a turn starts stops only with that turn.

### Approvals of background work

A subagent can ask for permission outside of a turn. The session's owner
answers with `POST …/approvals/{approval}`.

| Field | |
| --- | --- |
| `work_id` | The work that asks, if the harness says. |
| `asked_at` | When the request came. |
| `tool_call`, `options` | What the subagent is about to do and the possible answers, as an [`approval.requested`](../extensions/activity/v1.md#the-events-of-a-stream) event has them. |
| `bodies` | The [long values](#long-values) of the `tool_call`, with `at` from the request. Read them at `GET …/approvals/{approval}/bodies/{body}?end={end}` before you show the request. |
| `option_id`, `answered_at` | The owner's answer and when it came. |
| `confirm_by` | Until when the harness has to take the answer. After that, the same answer can be sent again. |
| `outcome` | How a closed request ended: `selected` if the harness took the answer, `cancelled` if it withdrew the request or the work was stopped, or `unknown` if the request was lost with the harness or its sandbox. |

`412 changed` means that the request is closed, has another answer, or is of
work that is being stopped.

### Follow-ups

What the agent says and does by itself after a turn replies to no message,
so no turn or task has it. The turn that it comes after lists it in
`follow_ups`: work of the kind `response`, with a page of its last
[events](#events-of-background-work). A list of turns has room for 1 MiB of
these events. Read those of a follow-up without `events` as you read those
of other work.

A turn has its last 10 follow-ups. If it has `earlier_follow_ups`, pass the
ID of the first one as `before` to `GET …/turns/{turn}/follow-ups`. The
response has the `follow_ups` before that one, up to `limit` (1 to 100, 10
by default), and `earlier` if there are more.

## Events

`GET /v1/sessions/{session}/events` tells, as server-sent events, the
session and its background work as they are and as they change, each turn of
the session as it is queued, those that others send too, how full the
context of the session's harness is, the title that the harness gives the
conversation, how the session's sandbox is readied for a turn, and how much
of the sandbox's CPU and memory is in use. A client follows a turn that it
did not send with A2A's `SubscribeToTask`, whose task has the turn's message
in its `history`.

```http
event: session
data: {"id": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4", "agent_id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d", "created_at": "2026-12-01T09:00:01Z", "sandbox": "awake", "last_turn": {"id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70", "seq": 1, "state": "completed", "created_at": "2026-12-01T09:00:01Z", "ended_at": "2026-12-01T09:00:12Z"}}

event: background
data: {"work": [], "approvals": [], "tracked": true}

id: 1733400000000-0
event: task
data: {"task": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70", "seq": 2, "sender": {"issuer": "https://idp.example.com/realms/company", "subject": "5d6b1f0e-8c3a-4e7b-9a21-0f4c6d8e2b13", "name": "ada"}}

id: 1733400001000-0
event: sandbox
data: {"task": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70", "state": "waking"}

id: 1733400004000-0
event: context
data: {"used": 18342, "size": 258400}

id: 1733400005000-0
event: title
data: {"title": "Review the release notes"}

id: 1733400006000-0
event: resources
data: {"cpu": {"used": 0.42, "limit": 2}, "memory": {"used": 1288490188, "limit": 2147483648}}
```

A `session` event comes first, with the session as
`GET /v1/sessions/{session}` returns it, and again whenever something of it
changes, by any client or by Aviary: its title, its sandbox as it wakes and
sleeps, its MCP servers, its newest turn, and its end, after which the
stream ends. A client takes the newest.

A `background` event follows with the session's
[background work](#background-work), as `GET /v1/sessions/{session}/work`
returns it. Its `response` is the [follow-up](#follow-ups) that the agent
writes, or else the last one after the newest turn. Then the stream tells
the changes:

| Event | |
| --- | --- |
| `work` | A command, a subagent or a follow-up as it starts, changes or ends. |
| `approval` | An approval request of background work as it comes, gets its answer or closes. |
| `output` | There are more [events of background work](#events-of-background-work). The event does not say whose: read on in the work that you show. |

A `task` event has:

| Field | |
| --- | --- |
| `task` | The ID of the turn's task. |
| `seq` | The turn's number in the session. The turns run in this order, which the events can miss when messages come at nearly the same time. |
| `sender` | Where callers [sign in](../../operate/sign-in.md#sessions), who sent the turn's message: the `issuer` of its token, its `subject` there, and its `name`, from the claim that `auth.nameClaim` names, if the token has one. |

A `context` event tells how full the context of the session's harness is,
as the harness tells it while a turn runs: the tokens in the context,
`used`, of the `size` of the model's context window. Where a harness tells
none in a turn, the event comes as the turn ends, with the tokens of the
turn's usage and no `size`: that is the context where the harness reports
the usage of its last model request alone. Aviary keeps none of it but in
the event log, from which a new client gets the newest after the first
`session` event.

A `title` event has the `title` that the session's harness gives the
conversation, in a turn or after it. The session does not take it: a client
that wants it gives it to the session with `PUT /v1/sessions/{session}`. The
app does so while the session still has the title of its first message. Like
the context, a new client gets the newest `title` event after the first
`session` event.

A `sandbox` event tells how the session's sandbox is readied for the turn
whose `task` it names. Its `state` is `starting` as a new sandbox starts for
the turn, and `waking` as the sandbox wakes from its snapshot. Each turn
then has `ready` once its harness is ready for the message, or `ended` if
the turn ends before. Like the context, a new client gets the newest
`sandbox` event after the first `session` event.

A `resources` event tells how much of the sandbox's CPU and memory is in
use. The sandbox reports every two seconds while a turn runs. Reports
pause while an approval or a surface awaits an answer. `cpu` gives the
number of CPUs in use (`used`) and the maximum (`limit`). A value of
`0.5` means half a CPU. `memory` gives both in bytes. A new client gets
the latest `resources` event after the first `session` event.

To reconnect, send the last event ID in `Last-Event-ID`. The stream
starts with the current session and its background work, then returns
later `task`, `context`, `title`, `sandbox` and `resources` events still
in the [event log](../configuration.md#event-log). Of each kind but `task`,
the log may keep only the newest. If events are missing, check `last_turn`
and read the session's [turns](#turns) again.

The stream sends comments during quiet periods. Reconnect when it closes.
It closes after about five minutes to recheck the caller's token, or
sooner if the client falls behind, the Supervisor misses changes or it
shuts down.

## Workspace

A session's workspace is `/home/workspace` in its sandbox, where its agent
works. The query parameter `path` names a file or a directory in it,
relative to it, with slashes: `src/main.go`. Without `path`, a request is
about the workspace itself.

```json
{
  "name": "main.go",
  "type": "file",
  "size": 1482,
  "modified_at": "2026-12-01T09:00:01.25Z",
  "version": "1796115601250-1482"
}
```

| Field | |
| --- | --- |
| `type` | `file`, `directory`, or `other` for what is neither. A link has the type of what it names, or `symlink` if that is missing or outside the workspace. |
| `size` | The size of a file, in bytes. |
| `version` | Of a file: a text that changes when the file does. |
| `target` | Of a link: the path that it names. |
| `path` | In the answer to a search: the entry's path in the workspace. |

- **Listing.** `GET …/workspace` returns `{"entries": […]}`: the
  directories first, then the rest, each by name. `limit` is the most
  entries to return, 200 unless it says, and at most 1000. If the directory
  has more, the answer has `next`, and a request with it as `after` returns
  the entries that follow.
- **Search.** `GET …/workspace/search?query=…` returns the entries whose
  names contain the query, ignoring case, each with its `path`:
  `{"entries": […], "truncated": false}`. `limit` is as for a listing, 100
  unless it says. `truncated` tells that the workspace has, or may have,
  more.
- **Reading.** A file is sent as a download, with its version in `ETag`.
- **Writing.** `PUT …/workspace/content` replaces the file at the path and
  makes the directories above it that are missing: `201 Created` for a new
  file, `200 OK` otherwise. The request gives its length, and the file is at
  most `limits.maxFileBytes`. With a version in `If-Match`, the file is
  written only if it still has that version, so that a client does not
  replace what the agent wrote since it read the file. With
  `If-None-Match: *`, it is written only if no file is there.
- **Directories.** `PUT …/workspace/directory` makes the directory and
  those above it: `201 Created`, or `200 OK` if it was there.
- **Moving.** `POST …/workspace/move` takes
  `{"from": "notes.md", "to": "docs/notes.md"}`. It makes the directories
  above `to` that are missing, and moves nothing to where something is.
- **Deleting.** `DELETE …/workspace` answers `204 No Content`. A link is
  deleted, and not what it names.
- **Archive.** The paths in the ZIP file begin with the directory's name,
  or with `workspace` for the whole workspace. A response that is cut off
  is not a whole archive.

A link is followed only to what is in the workspace. A request wakes a
sandbox that sleeps, and the sandbox does not sleep while the request
lasts. Agent Substrate gives a sandbox five minutes to answer a request, so
a download that takes longer is cut off: read a large file in ranges. An
upload may take longer.

| Status | Code | Means |
| --- | --- | --- |
| 400 | `is_a_directory` | The path names a directory, and the request is for a file. |
| 400 | `not_a_directory` | The path, or a part of it, names what is not a directory. |
| 403 | `not_permitted` | The sandbox may not read or write the file. |
| 409 | `exists` | Something is at the path already. |
| 409 | `no_sandbox` | The session has no sandbox: its first message starts one. |
| 411 | `length_required` | The request does not give the length of the file. |
| 412 | `file_changed` | The file is not at the version that `If-Match` names. |
| 413 | `file_too_large` | The file is larger than `limits.maxFileBytes`. |
| 416 | `invalid_range` | The file has nothing in the range. |
| 503 | `no_room` | No worker has room for the sandbox. |
| 503 | `sender_worker_full` | Your other sessions at work use all the places that [one sender](../configuration.md#per-sender-limits) may have. |
| 503 | `sandbox_busy` | The sandbox cannot be woken now. |
| 507 | `storage_full` | The sandbox has no room for the file. |

## Commands

`GET /v1/sessions/{session}/exec` opens a WebSocket that runs a command in
the session's sandbox, as the agent's user, in `/home/workspace`. It speaks
Kubernetes' exec protocol, `v5.channel.k8s.io`, which the request names in
`Sec-WebSocket-Protocol`. A browser sends its token there too: see
[Conventions](./overview.md#conventions).

The command runs under bubblewrap, in user, PID, IPC and UTS namespaces of
its own. It changes what the agent's user may, but not `/home/.aviary`,
`/home/.attachments` or `/opt/aviary`. Its `/tmp` is its own. It does not
see the runner or the harness, and it cannot make mounts or namespaces.

The command also has a network of its own, with only loopback, where the
runner listens as an HTTP proxy at `127.0.0.1:3128`. `HTTP_PROXY` and
`HTTPS_PROXY` name it, in capitals and in lowercase, `NO_PROXY` leaves out
loopback, and `NODE_USE_ENV_PROXY` makes Node.js use it. The proxy takes
`CONNECT` and plain requests for `http://` URLs, and connects from the
sandbox as the agent does, but not to the sandbox itself. A tool that does
not use the proxy does not reach out.

| Query parameter | |
| --- | --- |
| `command` | The program, and then each of its arguments, one parameter each. Without it, a login shell. |
| `tty` | `true` to run the command in a terminal. |
| `stdin` | `true` to send the command input. |

Each binary message begins with its channel: `0` is the command's input, `1`
its output, `2` its error output, `3` the status with which it ended, as
Kubernetes' `Status`, `4` a new size of its terminal, as
`{"Width": 120, "Height": 40}`, and `255` closes a channel, as `[255, 0]`
closes the input. In a terminal, the error output is on `1` too. The
WebSocket closes once the command has ended.

Through the proxy, the command reaches what the agent can: while the agent
is working, also its model provider and MCP servers, with their keys. A sleeping
sandbox wakes up for the command, and does not sleep while the command
runs. A command that has no input or output for
`sandbox.idleSeconds` is closed. A WebSocket that closes before the
command's status says why in its close frame: with `1000` after that time,
and with `1001` when the connection to the sandbox is lost or the Supervisor
stops. When the client closes the WebSocket, the
command and every process that it started end. The request is refused with `409 no_sandbox` if the
session has no sandbox, and with `503 no_room` or `503 sender_worker_full`
if there is [no place](#workspace) for it.
