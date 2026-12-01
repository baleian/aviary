---
title: A2A
description: The agents as agents of the A2A protocol, with their addresses, their cards and the operations that they support.
---

Every agent is also an agent of the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org), version 1.0, so
that software that speaks the protocol, such as another agent or an AI
gateway, can give it work. A session is a context of the protocol, and a
turn is a task.

## The address of an agent

An agent's address is `/a2a/agents/{id}` at the API, with the agent's ID.
The agent is served there over two of the protocol's bindings: JSON-RPC at
the address itself, and HTTP+JSON below it. A request names the version of
the protocol in its `A2A-Version` header, and one without the header is
refused.

Callers authenticate as for the rest of the API, and have the same
[permissions](../../use/projects.md#permissions): see
[Callers](./overview.md#callers).

### Read the card of an agent

```http
GET /a2a/agents/{id}/.well-known/agent-card.json
```

Returns the agent's card. It names the agent by its name and description,
or by its slug where it has none, and lists the address with its bindings:
at the installation's `supervisor.url` (see
[Configuration](../configuration.md#supervisor)), or else at the address of
the request. The agent has one skill, itself, and its capabilities say that
it streams. The card does not say how callers authenticate. Every member of
the agent's project may read it. A deleted agent has no card: returns 404.

## Operations

The agents support the operations below. The others, which are those of
push notifications and the extended card, are refused with the protocol's
errors.

| Operation | JSON-RPC method | HTTP+JSON request |
| --- | --- | --- |
| [Send a message](#send-a-message) | `SendMessage` | `POST /a2a/agents/{id}/message:send` |
| [Send a message for a stream](#send-a-message-for-a-stream) | `SendStreamingMessage` | `POST /a2a/agents/{id}/message:stream` |
| [Read a task](#read-a-task) | `GetTask` | `GET /a2a/agents/{id}/tasks/{task}` |
| [Subscribe to a task](#subscribe-to-a-task) | `SubscribeToTask` | `GET /a2a/agents/{id}/tasks/{task}:subscribe` |
| [List the tasks of a context](#list-the-tasks-of-a-context) | `ListTasks` | `GET /a2a/agents/{id}/tasks?contextId={context}` |
| [Cancel a task](#cancel-a-task) | `CancelTask` | `POST /a2a/agents/{id}/tasks/{task}:cancel` |

### Send a message

Queues the message as a turn, and returns the turn's
[task](#tasks).

- **The context.** A message without `contextId` starts a session of the
  caller, with the agent's MCP servers and without a title, and the task's
  `contextId` is the session's ID. A message with the `contextId` of a
  session of the agent is the session's next message: apart from
  administrators, only the session's creator may send it.
- **The content.** The text of the message is its text parts, with a blank
  line between them. A message with a part of another kind is refused with
  `ContentTypeNotSupportedError`.
- **The response.** By default, the response is the task once the turn has
  ended. With `configuration.returnImmediately`, it is the task as it is
  when the message is accepted. A Supervisor that stops answers with the
  task as it is then, and the turn goes on.

A message is refused with `UnsupportedOperationError` if its context has a
task that has not ended, or has ended itself, and with a server error if
too many turns are queued. A message with a `taskId` is refused too: a task
takes no more messages.

### Send a message for a stream

Queues the message as [Send a message](#send-a-message) does, with the same
refusals, and answers with the [stream](#streams) of the turn's task.

### Read a task

Returns the [task](#tasks) of a turn that the caller may read. A task that
the caller may not read, or that is not the agent's, is reported as not
found.

### Subscribe to a task

Answers with the [stream](#streams) of a task that the caller may read. A
task that has ended has no stream: the request is refused with
`UnsupportedOperationError`.

### List the tasks of a context

Returns the [tasks](#tasks) of a context, newest first, a page at a time:
`tasks`, `totalSize` with the number of tasks on all the pages, `pageSize`,
and `nextPageToken`, which is empty on the last page.

- **The context.** `contextId` is required: the tasks of every context are
  not listed, and a request without it is refused with
  `UnsupportedOperationError`. A context that the caller may not read, or
  that is not the agent's, has no tasks.
- **The page.** `pageSize` is 50 by default and at most 100, and
  `pageToken` is the `nextPageToken` of the page before.
- **The filters.** `status` lists only the tasks in that state, and
  `statusTimestampAfter` only those whose status is later than that time.
- **The tasks.** They have their artifacts only with `includeArtifacts`,
  and their history as `historyLength` has it.

### Cancel a task

Cancels the turn of a task that the caller may read, and returns the
[task](#tasks). Cancelling a task that another member sent needs
`sessions.control_all`.

A queued turn ends at once. A running turn is told to stop, and the
response waits until the turn has ended: usually as cancelled, or as it
ended in the meantime. A Supervisor that stops answers with the task as it
is then. Cancelling a cancelled task returns it, and a task that ended in
another way is refused with `TaskNotCancelableError`.

## Tasks

A task is a turn: its `id` is the turn's ID, and its `contextId` the ID of
the turn's session.

| Turn | Task |
| --- | --- |
| `queued` | `TASK_STATE_SUBMITTED` |
| `running` | `TASK_STATE_WORKING` |
| `completed` | `TASK_STATE_COMPLETED` |
| `failed` | `TASK_STATE_FAILED`. The status message says why. |
| `cancelled` | `TASK_STATE_CANCELED` |
| `expired` | `TASK_STATE_REJECTED`. The status message says why. |

- **`history`** has the message that started the turn, with the `messageId`
  that its sender gave it.
- **`artifacts`** has the artifact `response` once the agent has said
  something: what the agent has said so far, with a text part for each of
  its messages. The parts read as one text: each part after the first
  begins with a blank line. A turn that did not complete keeps what the
  agent had said until then. What else the agent did is in the turn's
  [record](./turns.md#turn-records).

## Streams

The stream of a task begins with the task as it is, and goes on with what
happens in its turn until the turn has ended. Every 15 seconds, a comment
keeps the stream from being closed as idle.

| Event | Sent when |
| --- | --- |
| `statusUpdate` | The turn started: `TASK_STATE_WORKING`. The turn ended: the task's last status, which is the last event of the stream. |
| `artifactUpdate` | The agent said something: the next chunk of the artifact `response`. |

- **Chunks.** The first chunk of a task without the artifact makes it, and
  every later chunk has `append`: its part follows the parts that the
  artifact has, and all of them read as one text. A chunk that begins
  another message of the agent begins with a blank line. No chunk has
  `lastChunk`: the artifact is complete once the task has ended.
- **What comes again.** If the event log loses events of a turn, what the
  agent said follows again from its beginning: a chunk without `append`
  replaces the artifact.
- **A Supervisor that stops** ends its streams without a last status. The
  tasks go on, and a client subscribes to them again.
