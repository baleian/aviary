---
title: Events
description: The events of a running turn, why a turn fails, and the changes to a project's sessions.
---

## Turn events

`GET /v1/turns/{id}/events` streams the turn's events as server-sent
events, and ends after the turn's last event. A client that reconnects
sends `Last-Event-ID` and receives the events after that one. For a turn
whose events are no longer kept, the stream has only its last event. The
events of a turn can come again: after `turn.rewound`, they follow again
from `turn.started`, and a client that has assembled what the turn said
discards it.

| Event | Data |
| --- | --- |
| `turn.queued` | `position`: the turn's place in the queue, 1 for the turn that runs next. |
| `turn.started` | The turn's harness is ready for the message. |
| `turn.rewound` | The event log lost events of the turn. Its events follow again, from `turn.started`. |
| `message.delta`, `thought.delta` | `text`: the next piece of what the agent says or thinks. Pieces with the same `message_id` belong together. |
| `tool.call` | `id`, `title`, `kind`, `status`, `input`, and `output` and `meta` if the harness gives them: the agent started to use a tool. A call to a tool of an MCP server also has `mcp`: the `server` by ID, its `slug`, and the `tool`; for a failed call of the runner's `show`, `server` and `slug` are `aviary`. Text is truncated as in `tool.update`. |
| `tool.update` | `id`, and those of `title`, `kind`, `status`, `input`, `output` and `meta` that changed. `meta` is the harness's own data about the call. A failed call without `output` has the harness's text about the failure as its `output`. Each text in `input`, `output` or `meta` that is longer than `runtime.maxToolOutputBytes` is truncated, and says so at its end. |
| `plan.update` | `entries`: the agent's plan, each entry with `content`, `priority` and `status`. |
| `session.update` | `title`: a title that the harness gives the session. Aviary does not apply it: a client that wants it changes the session's title. |
| `mcp.unsupported` | `servers`: the MCP servers that are on for the session but whose transport the harness does not support, each with `id`, `name` and `transport`. The turn runs without them. |
| `approval.requested` | The harness asks a person, and waits. `id`: the request. `tool_call`: what the harness is about to do, with those fields of `tool.call` that the harness gives, which may be only the `id` of a call that it reported. `options`: the possible answers, each with `id`, `name` and `kind`, which is `allow_once`, `allow_always`, `reject_once` or `reject_always`. |
| `approval.resolved` | The harness has its answer to the request `id`. `outcome`: `selected` with the chosen `option_id`, or `cancelled` if the turn was stopped before an answer came. `answered_by`: with an identity provider, the ID of the user who answered. |
| `surface.update` | `id`: a surface that the agent draws, and `message`: its next A2UI message, which the runner has checked against the components that agents draw with. A surface belongs to the turn that creates it. |
| `surface.waiting` | The agent waits until a person answers on the surface `id`. `request`: the request's ID in the turn, numbered together with the approval requests. |
| `surface.answered` | The agent has the answer to request `request` on the surface `id`: `text`; `action` if the person pressed a button; `data` if the person changed the surface's data; and `by`: with an identity provider, the ID of the user who answered. |
| `surface.cancelled` | The agent no longer waits on the surface `id` for request `request`, and has no answer: the turn was stopped, or the harness gave up the call. |
| `turn.completed` | `stop_reason`: why the harness ended the turn. `usage`: the token usage that the harness reported, if any. The last event of the turn. |
| `turn.failed` | The turn did not complete. `reason`: one of the reasons below. `message`: what is known of the failure. The last event of the turn. |
| `turn.cancelled` | The turn was cancelled. The last event of the turn. |
| `turn.expired` | The turn was queued for longer than `runtime.maxQueueWaitSeconds`. The last event of the turn. |

The events that come from the agent are passed on as the runner emits them:
see `runner/src/main.rs`.

## Failure reasons

| Failure reason | Meaning |
| --- | --- |
| `harness_error` | The harness could not be started or returned an error. A harness also reports a refusal by the model endpoint this way. |
| `resume_failed` | The harness could not continue the session, because its saved conversation is missing or unreadable. The session's next turn tries again, so a session whose harness cannot recover fails every turn. |
| `startup_timed_out` | The harness was not ready for the message within `runtime.maxStartupSeconds`, for example because the sandbox could not be created. The message says what the turn waited for, such as a worker with room for the sandbox. A sandbox that was still being created or woken is kept with the agent's files, and the session's next turn uses it. |
| `timed_out` | The turn ran for longer than `runtime.maxTurnSeconds`. |
| `sandbox_lost` | The session's sandbox is gone, with everything that the agent had in it, and the session's next turn gets a new one. A sandbox that crashed while the turn ran fails it the same way: the sandbox goes back to its last snapshot in the object storage, and the session's next turn wakes it there. |
| `attachment_failed` | A file that the message carries could not be written into the session's sandbox, because its home has no room. The message names the file. |
| `session_expired` | The session's previous message is older than `sandboxes.retentionSeconds`, and its sandbox is gone: the session has ended. A message fails this way only if it arrives before a Supervisor has ended the session. |
| `runner_error` | The runner failed in another way, or no longer has the turn, as when the sandbox woke with only its files: see [The snapshot](../../operate/storage.md#the-snapshot). |

A failed turn also has its reason and message in its `failure` field.
Whether an error of the model endpoint fails the turn depends on the
harness: OpenCode and Claude Code fail the turn, while Codex mostly ends it
normally, with the error as the agent's reply. Claude Code first retries a
request that the endpoint refused with 401 for several minutes, unless the
response has `x-should-retry: false`.

## Session changes

`GET /v1/projects/{id}/events` reports a project's sessions as they change,
so that a client can show their state without polling. An event has the
type `session`, and its data is the session as `GET /v1/sessions/{id}`
returns it. A session is sent when:

- it is created, gets another title, or ends;
- an MCP server is turned on or off for it, its agent's MCP servers change,
  or one of its MCP servers is deleted;
- its sandbox wakes, sleeps or is lost;
- its newest turn changes: a message is accepted, the turn leaves the queue
  or starts, an approval request is made or answered, the agent waits on a
  surface or a person answers there, the turn is asked to stop, or it ends.

Changes in quick succession are sent as one event, with the session as it
is then. A caller is sent the sessions that it may read: its own with
`sessions.run`, and everyone's with `sessions.view_all`. What the agent says
and does is not sent here: a client that shows a conversation follows the
events of its turn.

The stream starts with the changes after it opens, and cannot be resumed
with `Last-Event-ID`. A client opens the stream and then reads the sessions
that it shows, and does both again when the stream ends. The Supervisor
ends a stream after about five minutes, so that the caller's token and
permissions are checked again, and earlier if the client reads too slowly.
