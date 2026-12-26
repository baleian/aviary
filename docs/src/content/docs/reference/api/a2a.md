---
title: A2A
description: The agents as agents of the A2A protocol, with their addresses, their cards and the operations that they support.
---

Every agent is an agent of the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org), version 1.0, and a
conversation with it runs over the protocol: the `aviary` command speaks it,
and so can any software that does, such as another agent or an AI gateway.
A session is a context of the protocol, and a turn is a task.

## The address of an agent

An agent's address is `/a2a/agents/{agent}` on the API. The agent is served
there over two of the protocol's bindings: JSON-RPC at the address itself,
and HTTP+JSON below it. A request with a body must say that it is JSON, with
the media type `application/json` or `application/a2a+json`, and has at
most `limits.maxMessageBytes`.

### The card

```http
GET /a2a/agents/{agent}/.well-known/agent-card.json
```

Returns the agent's card. It names the agent by its name and description,
and lists the address with its bindings: at the installation's
`supervisor.url`, or else at the address of the request. The agent has one
skill, itself, whose ID is the agent's, with the agent's
[examples](./registry.md#agents). Its capabilities say that it streams, that
it asks for approvals with the Structured Input extension, and that it tells
what it does with the
[activity extension](../extensions/activity/v1.md). The card of an agent
that draws [surfaces](#surfaces) declares the A2A extension of A2UI too. A
deleted agent has no card.

## Operations

| Operation | JSON-RPC method | HTTP+JSON request |
| --- | --- | --- |
| [Send a message](#send-a-message) | `SendMessage` | `POST /a2a/agents/{agent}/message:send` |
| [Send a message for a stream](#send-a-message-for-a-stream) | `SendStreamingMessage` | `POST /a2a/agents/{agent}/message:stream` |
| [Read a task](#read-a-task) | `GetTask` | `GET /a2a/agents/{agent}/tasks/{task}` |
| [Subscribe to a task](#subscribe-to-a-task) | `SubscribeToTask` | `GET /a2a/agents/{agent}/tasks/{task}:subscribe` |
| [List tasks](#list-tasks) | `ListTasks` | `GET /a2a/agents/{agent}/tasks` |
| [Cancel a task](#cancel-a-task) | `CancelTask` | `POST /a2a/agents/{agent}/tasks/{task}:cancel` |

The operations of push notifications and of the extended card are refused.

### Send a message

Queues the message as a turn, and returns the turn's [task](#tasks). A
message with a `taskId` is instead the answer to an
[approval request](#approvals) of that task, or on a [surface](#surfaces)
on which it waits.

- **The message ID.** Use a fresh UUID for each new message. Other unique
  strings up to 256 UTF-8 bytes also work. While the task exists,
  repeating the same message with the same `messageId`
  returns that task. Keep the original `contextId` or leave it out again
  if the first send opened a session. IDs are scoped to the sender,
  agent and requested context. Calls from an agent also use its calling
  session. Clients sharing an identity, including all clients without
  sign-in, share the same IDs.
- **The context.** A message without `contextId` begins a session of the
  agent, and the task's `contextId` is the session's ID. A message with the
  `contextId` of a session of the agent is the session's next message: if
  a turn of the session has not ended, the new task waits for it as
  `TASK_STATE_SUBMITTED`. Where callers [sign in](../../operate/sign-in.md#sessions),
  only the session's owner can send messages and answer requests.
- **The content.** The message's parts reach the agent's harness in order,
  as ACP content: a text as text; a file's bytes, `raw`, as an image or a
  sound by its media type, and else as a resource; a file that a client
  [uploaded](./files.md) as a resource link to it in the sandbox; another
  `url` as a resource link; and `data` as text of its JSON. Whether the
  harness takes each kind is up to it. A message without content, no parts or only empty
  texts, is refused with `InvalidParamsError`.
- **The response.** By default, the call returns the task when the turn
  ends, needs input or enters quarantine. Set `configuration.returnImmediately`
  to get the task on acceptance. A Supervisor shutting down can return
  the current task while the turn is still running.
- **While the call waits**, it sends a blank line every 15 seconds, which
  keeps the connection open and which JSON parsers skip. The status `200`
  goes with the first. If the connection then closes without a task, the
  turn goes on: the same message with the same `messageId` returns its
  task, to read or [subscribe](#subscribe-to-a-task) to.
  [`CancelTask`](#cancel-a-task) waits in the same way.

### Send a message for a stream

Takes the message as [Send a message](#send-a-message) does, and answers
with the [stream](#streams) of the turn's task.

### Read a task

Returns the [task](#tasks) of a turn of the agent.

### Subscribe to a task

Answers with the [stream](#streams) of a task that has not ended. A task
that has ended has no stream (`turn_ended`).

### List tasks

Lists the agent's [tasks](#tasks) across contexts, most recent status
timestamp first. Set `contextId` to list one context. A context belonging
to another agent returns an empty page.

- `status` selects a state. `statusTimestampAfter` includes tasks whose
  status timestamp is **at or after** the given time. Timestamps have
  millisecond precision. Answering a question can change the timestamp
  even if another question keeps the task in `TASK_STATE_INPUT_REQUIRED`.
- Set `includeArtifacts` to include artifacts.
- `pageSize` defaults to 50 and accepts 1 to 100. `totalSize` counts all
  matching tasks before pagination.

Pages with history or artifacts return at most 32 tasks. To list up to 100,
set `historyLength` to 0 and omit `includeArtifacts`.
Pass `nextPageToken` unchanged as
`pageToken` with the same filters until the token is empty. A status
change can move a task to an earlier page. Start again from the first
page to see updates.

### Cancel a task

A queued turn ends at once. For a running turn, `CancelTask` requests a
stop and normally waits for the turn to end. If Aviary cannot confirm
the stop, it can return a [quarantined task](#tasks) still in
`TASK_STATE_WORKING`.

[Background work](./sessions.md#background-work) goes on when its task is
cancelled. It is lost if the harness does not
[stop the turn](./sessions.md#how-a-turn-stops) in time.

Cancelling a cancelled task returns it. Cancelling a task that ended
another way returns `TaskNotCancelableError` (`turn_ended`).

## Tasks

A task is a turn: its `id` is the turn's ID, and its `contextId` the ID of
the turn's session.

| Turn | Task |
| --- | --- |
| `queued` | `TASK_STATE_SUBMITTED` |
| `running` | `TASK_STATE_WORKING`, or `TASK_STATE_INPUT_REQUIRED` for an [approval](#approvals) or a [surface](#surfaces). |
| `completed` | `TASK_STATE_COMPLETED` |
| `failed` | `TASK_STATE_FAILED`. The status message says why. |
| `cancelled` | `TASK_STATE_CANCELED` |
| `expired` | `TASK_STATE_REJECTED`. The status message says why. |

A task awaiting stop confirmation or in quarantine stays `TASK_STATE_WORKING`.
Its status message explains the block. The
[activity extension](../extensions/activity/v1.md#the-turn-of-a-task)
reports the turn's [execution status](./sessions.md#execution).

- **`artifacts`** includes the agent's reply in the `response` artifact.
  If the parent agent starts reporting the result of earlier background
  work during this turn, `response` can include that result. What it
  reports after the turn is a [follow-up](./sessions.md#follow-ups), which
  no task has.
  Text messages are separated by a blank line. Other parts carry bytes
  (`raw`), links (`url`) or structured content (`data`). A list of tasks
  includes artifacts only when requested with `includeArtifacts`.
- **`history`** includes messages in turn order, including questions and
  answers. Long turns can omit intermediate history. `historyLength` keeps
  at most that many of the latest entries and `0` omits them all.

### Reading a large reply

A large picture, audio or file of a reply is a file part with a `url` and
`mediaType`. Of a long text there is a preview: its beginning, a notice, and
a file part with all of the text. Use the file in place of the preview. An
input preview keeps the sender's `messageId`. When messages between the first
part of a reply and its last message are omitted, `messages.json` links
to them in order. Each entry is an array of the parts of one message.

Fetch Aviary files with the same credentials as the task. Never forward
credentials to other origins. A link has what was said by the time of the
reply. On `410 body_gone`, read the task again. Text parts can also carry
`metadata.aviarySource`, which tells
[how much of the text is saved](./sessions.md#turns). The blank line between
messages is not part of it.

## Streams

The first event is the current task. A `statusUpdate` carries the task's
status. For each `artifactUpdate`, find the artifact by ID. Append the
parts only when `append` is true. Otherwise replace the artifact, including
any earlier preview and file links. `lastChunk` marks a final update.

The stream ends when the turn ends or asks for input. If the stream
breaks, use `GetTask` to replace the partial result. Subscribe again if
the task is still working or submitted. If it ends before the subscription
opens, read it again with `GetTask`. **Do not resend the message or answer
to recover a stream.**

## Approvals

While a turn's harness waits for a person's approval, the turn's task is
`TASK_STATE_INPUT_REQUIRED`. Its status message can include these parts:

- text for people: what the harness is about to do, and the names of the
  options;
- data with `toolCall`: the tool call that the harness asks about;
- the request as the
  [Structured Input extension](https://github.com/a2aproject/experimental-ext-structured-input)
  has it, which the agent's card declares: the JSON Schema of an object
  whose `option` is the ID of one of the options. Its ID is the ID of the
  approval request.

Read any linked tool call and options before granting permission.
Integer identifiers outside JavaScript's safe range appear as decimal
strings in tool data.

If several requests wait, the task asks for the oldest. A structured input
answers the request with its ID. Plain text answers the oldest request.
If the reply includes A2UI renderer capabilities or surface data, use
structured input to approve a tool. The text alone cannot approve it.

**The answer** is a message with the task's `taskId`: a structured input
such as `{"option": "allow"}`, or text that is the ID or the name of an
option, in any case.

- The first accepted answer stands. Acceptance alone does not confirm
  delivery. Check the [activity extension](../extensions/activity/v1.md#the-turn-of-a-task)
  for the approval outcome.
- While the task is open for answers, an identical retry with the same
  `messageId` applies to the original request. Reusing the ID with a
  different sender or body returns `UnsupportedOperationError`.
- An invalid choice leaves the request open. The task asks again and
  explains why.
- A new answer to a closed request, a stopping task or a task with no
  pending question returns `UnsupportedOperationError`. An ended task
  also reports `turn_ended`. A mismatched `contextId` returns
  `InvalidParamsError`.

## Surfaces

An agent whose `a2ui` is `true` (see [Agents](./registry.md#agents)) draws
surfaces, such as charts, tables and forms, in [A2UI](https://a2ui.org) 1.0,
as the
[A2A extension of A2UI](https://github.com/a2ui-project/a2ui/blob/main/specification/v1_0/extensions/a2a/docs/a2ui_extension_specification.md)
has it. Its card declares the extension, with the catalog that agents draw
with, `urn:aviary:a2ui:v1`.

The agent draws only in a turn whose message says that its sender shows
that catalog: in its `metadata`, or else in that of one of its `data`
parts, the extension's `a2uiRendererCapabilities` list it for version
`1.0`. A turn of any other message, such as one from a client that does not
show surfaces, has the agent answer in text. The agent cannot draw either while
the session has [background work](./sessions.md#background-work).

```json
{"a2uiRendererCapabilities": {"1.0": {"supportedCatalogIds": ["urn:aviary:a2ui:v1"]}}}
```

**A surface is told in A2UI messages**, as the `data` of a part whose
`mediaType`, and `metadata.mimeType`, is `application/a2ui+json`: a list of
A2UI messages. A [stream](#streams) can carry these messages in a `statusUpdate`.
Task history groups them by surface. If the status or history links to
the messages, read the file before drawing the surface. The
[activity extension](../extensions/activity/v1.md) provides `surface.update`
events and the `surface` items of the turn's record.

For results outside the included history, check the `surfaces` artifact.
When listing tasks, set `includeArtifacts` to `true` to receive it.
It can carry A2UI parts or a link to `surfaces.json`, a list of file parts
grouped by surface in creation order. Read the linked messages before
enabling actions. On `412 changed`, read the task again.

If a result becomes a question, the stream replaces the `surfaces`
artifact with the remaining results. An empty A2UI list clears the
last result. Use the status message for the question.

**An agent may wait on a surface** until a person answers there, such as a
form to fill in or a draft to agree on. The task is then
`TASK_STATE_INPUT_REQUIRED`. The status message names the surface and the
request in a data part, such as `{"surface": {"id": "mail", "request": "2"}}`.
Copy that part into the reply with the task's `taskId`. Each wait on the
same surface has a new request ID. A reply that names a closed request
cannot answer a later one.

Include text or a button's A2UI `action`, or both. Send the action in a
list of A2UI messages in a `data` part whose `mediaType` or
`metadata.mimeType` is `application/a2ui+json`. An answer without text
takes the action's `name` as its text. To keep the person's edits, include
`a2uiRendererDataModel` in the message's `metadata`.

Without the `surface` part, an action identifies the surface by `surfaceId`.
Text with a data model alone identifies a surface only if the model names
exactly one. The same [answer rules](#approvals) apply to surfaces.

**A button outlasts its task** if the agent did not wait on its surface. A
message reports its press with a part that has the button's A2UI `action`
message, as for an answer, and names the surface's task, alone, in
`referenceTaskIds`: an ended task of the message's context. The message is
the context's next, and starts a task; the agent is told of the action after
the message's text. The surface's data, in `a2uiRendererDataModel`, stays
with the message.

## Errors

Both bindings can return HTTP `429 request_busy` before the operation
starts. Reduce [concurrent requests](./overview.md#concurrent-requests)
and retry later.

For protocol errors, `ErrorInfo.metadata.code` can give a more specific
reason.

| Code | Error | Means |
| --- | --- | --- |
| `message_id_conflict` | `InvalidParamsError` | Another message already uses this ID. |
| `session_ended` | `UnsupportedOperationError` | The context has ended. |
| `agent_deleted` | `UnsupportedOperationError` | The agent is deleted. |
| `request_busy` | Server error | The operation could not start. Retry later. |
| `queue_full` | Server error | The shared queue is full. |
| `sender_queue_full` | Server error | The sender reached the [per-sender limit](../configuration.md#per-sender-limits). |
| `delegation_limit` | Server error | An agent cannot begin this task. The request has reached a [limit on tasks](../configuration.md#calls-between-agents), or the calling turn has stopped or cannot be told from the session's background work. The message says which. Aviary has not created a task. |
| `delegation_deadlock` | Server error | An agent cannot wait for this task, which might [never start](../configuration.md#calls-between-agents) while it waits. The next task of the agent's own context never does. Aviary has not created a task. |
| `storage_rate` | Server error | The sender reached a [creation rate limit](../configuration.md#storage-per-sender). Retry the message later. |
| `storage_full` | Server error | The message exceeds the sender's [storage allowance](../configuration.md#storage-per-sender). Free space before retrying. |
| `task_response_busy` | Server error | The Supervisor could not return the task data. Retry reads later. |
| `turn_ended` | `UnsupportedOperationError`, `TaskNotCancelableError` | The task has ended. |
| `chain_too_deep` | `UnsupportedOperationError` | The agent that sends the message is in a session as deep in a chain of agents as `limits.maxAgentDepth` allows. |
| `forbidden` | Permission denied | Only the session owner can send messages or answer requests. [Administrators](./overview.md#who-may-call-what) can also cancel tasks. |

If a message, answer or cancellation returns `task_response_busy`, it
may already have taken effect. Call `GetTask` with the `taskId` in the
error metadata and subscribe again if needed. If the connection drops
before you get a task ID, check your sessions before sending again.
A new message ID can start a second task.

If you receive either queue error, Aviary has not created a task.
You can retry the send later.

For `delegation_deadlock`, let the calling agent do the work itself, or
send with `configuration.returnImmediately` and let the calling turn
finish.

A task that does not exist or is not the agent's is not found. Neither is
such a context: a message to it is refused with `InvalidParamsError`.
