---
title: Sessions
description: The requests that list, read and end the sessions of agents.
---

A session is a conversation with an agent, which runs in a sandbox of its
own. It begins with the first message that a client sends the agent without
a context over [A2A](./a2a.md), and its ID is that context's.

| Request | Does |
| --- | --- |
| `GET /v1/agents/{agent}/sessions` | Lists the agent's sessions, newest first: `{"sessions": […]}`. Where callers sign in, the caller's own, and every session to an administrator. |
| `GET /v1/sessions/{session}` | Returns the session. |
| `GET /v1/sessions/{session}/events` | Streams the session's [events](#events) as server-sent events, as its turns are queued. |
| `DELETE /v1/sessions/{session}` | Ends the session, deletes its sandbox, and returns it. `409 session_busy` while a turn of it has not ended. Ending a session that has ended deletes its sandbox if that failed before. |

Where callers sign in, a session is its owner's, whose token sent its first
message, and each turn runs as its sender: see
[Sessions](../../operate/sign-in.md#sessions).

The list takes the query parameters `limit`, from 1 to 100, 20 by default,
and `before`, the ID of a session: the page lists the sessions older than
that one. To read the next page, pass the ID of the last session of this
one.

```json
{
  "id": "0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4",
  "agent_id": "0193a8b0-3e4f-7051-8c6d-7e8f9a0b1c2d",
  "title": "Review the release notes",
  "created_at": "2026-12-01T09:00:01Z",
  "sandbox": "asleep",
  "last_turn": {
    "id": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70",
    "state": "completed",
    "created_at": "2026-12-01T09:00:01Z",
    "ended_at": "2026-12-01T09:00:12Z"
  }
}
```

| Field | |
| --- | --- |
| `title` | The title that the harness gave the conversation, if it gave one. |
| `ended_at` | When the session ended, if it has. |
| `end_reason` | `expired` for a session that ended because it took no message for `sandbox.retentionSeconds`, and `agent_deleted` for one whose agent was deleted, as the agents of a deleted space are. Empty for a session that a client ended. |
| `sandbox` | The state of the session's sandbox: `awake`, `asleep`, or `lost`, for a sandbox that is gone while the session goes on: its next turn gets a new one. Empty while the session has none. |
| `parent_session`, `root_session` | For a session that an agent opened over A2A: the session from which the agent called, and the first session of the chain, which a client opened. |
| `last_turn` | The session's newest turn. |

A turn is the task of the same ID over A2A, which has what is said in it:

| Field | |
| --- | --- |
| `state` | `queued`, `running`, `completed`, `failed`, `cancelled`, or `expired`, for a turn that waited in the queue for too long. |
| `waiting` | Whether the turn waits for a person's answer to a request of its harness. |
| `created_at`, `ended_at` | When the message came, and when the turn ended. |

## Events

`GET /v1/sessions/{session}/events` tells, as server-sent events, each turn
of the session as it is queued: those that others send too. A client
follows a turn that it did not send with A2A's `SubscribeToTask`, whose task
has the turn's message in its `history`.

```http
id: 1733400000000-0
event: task
data: {"task": "0193a8b0-5d2e-7c41-9f3a-2b6c8e1d4a70", "sender": {"issuer": "https://idp.example.com/realms/company", "subject": "5d6b1f0e-8c3a-4e7b-9a21-0f4c6d8e2b13", "name": "ada"}}
```

| Field | |
| --- | --- |
| `task` | The ID of the turn's task. |
| `sender` | Where callers [sign in](../../operate/sign-in.md#sessions), who sent the turn's message: the `issuer` of its token, its `subject` there, and its `name`, from the claim that `auth.nameClaim` names, if the token has one. |

A new client gets the events that come after it connects. One that comes
back with the `Last-Event-ID` of the last event that it got gets those that
followed, while the session has had a turn within `events.retentionSeconds`.
The stream sends a comment when it has been silent for a while, and ends
when the Supervisor stops: connect again.
