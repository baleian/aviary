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
skill, itself, whose ID is the agent's. Its capabilities say that it
streams, that it asks for approvals with the Structured Input extension,
and that it tells what it does with the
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
| [List the tasks of a context](#list-the-tasks-of-a-context) | `ListTasks` | `GET /a2a/agents/{agent}/tasks?contextId={context}` |
| [Cancel a task](#cancel-a-task) | `CancelTask` | `POST /a2a/agents/{agent}/tasks/{task}:cancel` |

The operations of push notifications and of the extended card are refused.

### Send a message

Queues the message as a turn, and returns the turn's [task](#tasks). A
message with a `taskId` is instead the answer to an
[approval request](#approvals) of that task, or on a [surface](#surfaces)
on which it waits.

- **The context.** A message without `contextId` begins a session of the
  agent, and the task's `contextId` is the session's ID. A message with the
  `contextId` of a session of the agent is the session's next message: if
  a turn of the session has not ended, the new task waits for it as
  `TASK_STATE_SUBMITTED`. Where callers [sign in](../../operate/sign-in.md#sessions), the
  session's owner and administrators send it, and each turn runs as its
  sender.
- **The content.** The message's parts reach the agent's harness in order,
  as ACP content: a text as text; a file's bytes, `raw`, as an image or a
  sound by its media type, and else as a resource; a file that a client
  [uploaded](./files.md) as a resource link to it in the sandbox; another
  `url` as a resource link; and `data` as text of its JSON. Whether the
  harness takes each kind is up to it. A message without content, no parts or only empty
  texts, is refused with `InvalidParamsError`.
- **The response.** By default, the response is the task once the turn has
  ended or waits for a person. With `configuration.returnImmediately`, it
  is the task as it is when the message is accepted. A Supervisor that stops
  answers with the task as it is then, and the turn goes on.

### Send a message for a stream

Takes the message as [Send a message](#send-a-message) does, and answers
with the [stream](#streams) of the turn's task.

### Read a task

Returns the [task](#tasks) of a turn of the agent.

### Subscribe to a task

Answers with the [stream](#streams) of a task that has not ended. A task
that has ended has no stream (`turn_ended`).

### List the tasks of a context

Returns the [tasks](#tasks) of a context, newest first, a page at a time:
`tasks`, `totalSize` with the number of tasks on all the pages, `pageSize`,
and `nextPageToken`, which is empty on the last page.

- **The context.** `contextId` is required: the tasks of every context are
  not listed. A context that is not the agent's has no tasks.
- **The page.** `pageSize` is 50 by default and at most 100, and
  `pageToken` is the `nextPageToken` of the page before.
- **The filters.** `status` lists only the tasks in that state, and
  `statusTimestampAfter` only those whose status is later than that time.
- **The tasks.** They have their artifacts only with `includeArtifacts`.

### Cancel a task

Cancels the turn of a task, and returns the [task](#tasks). A queued turn
ends at once. A running turn is told to stop, and the response waits until
the turn has ended: usually as cancelled, or as it ended in the meantime.
Cancelling a cancelled task returns it, and a task that ended in another way
is refused with `TaskNotCancelableError` (`turn_ended`).

## Tasks

A task is a turn: its `id` is the turn's ID, and its `contextId` the ID of
the turn's session.

| Turn | Task |
| --- | --- |
| `queued` | `TASK_STATE_SUBMITTED` |
| `running` | `TASK_STATE_WORKING`, or `TASK_STATE_INPUT_REQUIRED` while the turn waits for an [approval](#approvals). |
| `completed` | `TASK_STATE_COMPLETED` |
| `failed` | `TASK_STATE_FAILED`. The status message says why. |
| `cancelled` | `TASK_STATE_CANCELED` |
| `expired` | `TASK_STATE_REJECTED`. The status message says why. |

- **`artifacts`** has the artifact `response` once the agent has said
  something: what the agent has said so far, with a text part for each of
  its messages. The parts read as one text: each part after the first
  begins with a blank line. What the agent says that is not text, such as
  a picture, is a part of its own: its bytes as `raw`, a link as `url`, and
  any other ACP content block as `data`. What else the agent did is in the turn's record,
  which a caller of the [activity extension](../extensions/activity/v1.md)
  gets with the task.
- **`history`** has the turn's messages, in order: the message that began
  it, as its sender sent it; what the agent said, a message for each of its
  messages, with the parts that are not text together; and for each [approval request](#approvals), the question that
  the task's status asked and the answer that was taken, as its sender sent
  it. A request's `historyLength` keeps no more than that many of the
  latest: `0` keeps none.

## Streams

A stream begins with the task as it is, and then tells what happens in the
turn until it has ended or waits for a person:

- a `statusUpdate` when the task's status changes;
- an `artifactUpdate` with each piece of what the agent says, which a
  client appends to the `response` artifact that it has. The first piece of
  a new message of the agent begins with a blank line.

A stream ends after the task's last status: its end, or the status that
asks for an [approval](#approvals) or for an answer on a
[surface](#surfaces). After a stream breaks, use `GetTask` to replace the partial
result. Subscribe again if the task is still working or submitted. If the
task ends before the subscription opens, read it again with `GetTask`.
Never resend a message or an answer to recover a stream.

A task awaiting stop confirmation or in quarantine stays `TASK_STATE_WORKING`.
Its status message explains the block. The [activity extension](../extensions/activity/v1.md)
also reports `execution`. If the outcome is `unknown`, check whether external
actions took effect before sending another request, even for a cancelled task.

## Approvals

While a turn's harness waits for a person's approval, the turn's task is
`TASK_STATE_INPUT_REQUIRED`. Its status message asks with three parts:

- text for people: what the harness is about to do, and the names of the
  options;
- data with `toolCall`: the tool call that the harness asks about;
- the request as the
  [Structured Input extension](https://github.com/a2aproject/experimental-ext-structured-input)
  has it, which the agent's card declares: the JSON Schema of an object
  whose `option` is the ID of one of the options. Its ID is the ID of the
  approval request.

If several requests wait, the task asks for the oldest. A structured input
that names a request by its ID answers that one; an answer that names none
is for the oldest.

**The answer** is a message with the task's `taskId`: a structured input
such as `{"option": "allow"}`, or text that is the ID or the name of an
option, in any case.

- The first answer stands. The response is that of
  [Send a message](#send-a-message) or of its stream: the task goes on
  until its turn has ended or waits again. The question and the answer stay
  in the task's history.
- An answer that chooses none of the options is not taken. The response is
  the task, which still waits: its status message says why, and asks again.
- A message to a task that waits for no answer, or that has ended
  (`turn_ended`), is refused with `UnsupportedOperationError`, and one
  with a `contextId` that is not the task's with `InvalidParamsError`.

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
show surfaces, has the agent answer in text.

```json
{"a2uiRendererCapabilities": {"1.0": {"supportedCatalogIds": ["urn:aviary:a2ui:v1"]}}}
```

**A surface is told in A2UI messages**, as the `data` of a part whose
`mediaType`, and `metadata.mimeType`, is `application/a2ui+json`: a list of
A2UI messages. A [stream](#streams) tells each message as the agent draws
it, in the status message of a `statusUpdate`. A task has, in its
`history`, a message of the agent for each surface, with all of the
surface's messages in order. A caller of the
[activity extension](../extensions/activity/v1.md) also gets them as
`surface.update` events, and as the `surface` items of the turn's record.

**An agent may wait on a surface** until a person answers there, such as a
form to fill in or a draft to agree on. The task is then
`TASK_STATE_INPUT_REQUIRED`, and its status message names the surface in
text and as data, `{"surface": {"id": "..."}}`. The answer is a message with
the task's `taskId`, with any of:

- text: what the person said;
- a part with the A2UI `action` message of a button of that surface: a
  `data` part with a list of A2UI messages, whose `mediaType`, or
  `metadata.mimeType`, is `application/a2ui+json`. An answer without text
  takes the action's `name` as its text;
- the extension's `a2uiRendererDataModel` in its `metadata`: the surface's
  data as the person left it, which the surface then keeps.

The rest is as for an [approval](#approvals): who may answer, the first
answer, the response, and a message that answers nothing on the surface,
which is not taken.

**A button outlasts its task** if the agent did not wait on its surface. A
message reports its press with a part that has the button's A2UI `action`
message, as for an answer, and names the surface's task, alone, in
`referenceTaskIds`: an ended task of the message's context. The message is
the context's next, and starts a task; the agent is told of the action after
the message's text. The surface's data, in `a2uiRendererDataModel`, stays
with the message.

## Errors

A refused request is answered with one of the protocol's errors. Where the
error alone does not say why, its `ErrorInfo` has a `code` in its
`metadata`, as the API's [errors](./overview.md#errors) have:

| Code | Error | Means |
| --- | --- | --- |
| `session_ended` | `UnsupportedOperationError` | The context has ended. |
| `agent_deleted` | `UnsupportedOperationError` | The agent is deleted. |
| `queue_full` | Server error | Too many turns are queued: retry later. |
| `turn_ended` | `UnsupportedOperationError`, `TaskNotCancelableError` | The task has ended. |
| `chain_too_deep` | `UnsupportedOperationError` | The agent that sends the message is in a session as deep in a chain of agents as `limits.maxAgentDepth` allows. |
| `forbidden` | Permission denied | Where callers [sign in](../../operate/sign-in.md#sessions), the caller is not the context's owner or an administrator, and so does not send to it, answer its tasks or cancel them. It reads them. |

A task that does not exist or is not the agent's is not found. Neither is
such a context: a message to it is refused with `InvalidParamsError`.
