---
title: A2A
description: The agents as agents of the A2A protocol, with their addresses, their cards and the operations that they support.
---

Every agent is an agent of the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org), version 1.0, and a
conversation with it runs over the protocol: the web UI speaks it, and so
can any software that does, such as another agent or an AI gateway. A
session is a context of the protocol, and a turn is a task.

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
it streams, that it asks for approvals with the Structured Input extension,
that it draws [surfaces](#surfaces) with the A2A extension of A2UI, and
that it tells what it does with the
[activity extension](../extensions/activity/v1.md). The card does not say
how callers authenticate. Every member of the agent's project may read it.
A deleted agent has no card: returns 404.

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

A refused request is answered with one of the protocol's errors. Where the
error alone does not say why, its `ErrorInfo` also has a `code` in its
`metadata`: the code of the API's [error](./overview.md#errors) for the
same refusal, where the API has one. The codes are given in brackets below.

### Send a message

Queues the message as a turn, and returns the turn's
[task](#tasks). A message with a `taskId` is instead the answer for which
the task waits: to an [approval request](#approval-requests), or on a
[surface](#surfaces).

- **The context.** A message without `contextId` starts a session of the
  caller, with the agent's MCP servers and without a title, and the task's
  `contextId` is the session's ID. A message with the `contextId` of a
  session of the agent is the session's next message: apart from
  administrators, only the session's creator may send it.
- **The content.** The text of the message is its text parts, with a blank
  line between them. A message carries files as file parts, and may
  consist of them alone:
    - `raw` is the file itself, which becomes an
      [attachment](./sessions.md#attachments) of the session, with the
      part's `filename` and `mediaType`.
    - `url` with the address at which the API serves an attachment of the
      session, `/v1/attachments/{id}` at the address of the agent's card,
      is that attachment, which no message carries yet. The path alone
      names it too, for a client that reaches the API at another address.
    - `url` with any other `http` or `https` address names a file
      elsewhere. The agent is given the address, and fetches the file if
      its sandbox may reach it.

  A message carries at most `runtime.maxAttachments` attachments, each of
  at most `runtime.maxAttachmentBytes`, and names at most 32 files
  elsewhere (see [Configuration](../configuration.md#runtime)). A message
  beyond these limits is refused with `InvalidParamsError`
  (`too_many_attachments`, `attachment_too_large`), as is one that names
  an attachment which its session does not have or which a message
  carries already (`unknown_attachment`). An installation that takes no
  attachments refuses a message with one with
  `ContentTypeNotSupportedError` (`attachments_disabled`).

  A message may also report the action of a button on a
  [surface](#surfaces). A message with any other data part is refused with
  `ContentTypeNotSupportedError`, and a request of more than
  `runtime.maxMessageBytes` as one that cannot be parsed.
- **Surfaces.** The agent draws [surfaces](#surfaces) in the turn only if
  the message says that its sender shows them.
- **The response.** By default, the response is the task once the turn has
  ended or waits for a person. With `configuration.returnImmediately`,
  it is the task as it is when the message is accepted. A Supervisor that
  stops answers with the task as it is then, and the turn goes on.

A message is refused with `UnsupportedOperationError` if its context has a
task that has not ended (`session_busy`) or has ended itself
(`session_ended`), or if the agent is deleted (`agent_deleted`), and with a
server error if too many turns are queued (`queue_full`).

### Send a message for a stream

Takes the message as [Send a message](#send-a-message) does, with the same
refusals, and answers with the [stream](#streams) of the turn's task.

### Read a task

Returns the [task](#tasks) of a turn that the caller may read. A task that
the caller may not read, or that is not the agent's, is reported as not
found.

### Subscribe to a task

Answers with the [stream](#streams) of a task that the caller may read. A
task that has ended has no stream: the request is refused with
`UnsupportedOperationError` (`turn_ended`).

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
another way is refused with `TaskNotCancelableError` (`turn_ended`).

## Tasks

A task is a turn: its `id` is the turn's ID, and its `contextId` the ID of
the turn's session.

| Turn | Task |
| --- | --- |
| `queued` | `TASK_STATE_SUBMITTED` |
| `running` | `TASK_STATE_WORKING`, or `TASK_STATE_INPUT_REQUIRED` while the turn waits for an [approval](#approval-requests) or on a [surface](#surfaces). |
| `completed` | `TASK_STATE_COMPLETED` |
| `failed` | `TASK_STATE_FAILED`. The status message says why. |
| `cancelled` | `TASK_STATE_CANCELED` |
| `expired` | `TASK_STATE_REJECTED`. The status message says why. |

- **`history`** has the message that started the turn, with the `messageId`
  that its sender gave it. Its files are `url` parts: an attachment with
  the address at which the API serves it, and a file elsewhere with its
  own, and an action that it reports is an A2UI part. After it come a
  message of the agent for each [surface](#surfaces) that the agent drew,
  and a message of the user for each answer on a surface.
- **`artifacts`** has the artifact `response` once the agent has said
  something: what the agent has said so far, with a text part for each of
  its messages. The parts read as one text: each part after the first
  begins with a blank line. A turn that did not complete keeps what the
  agent had said until then. What else the agent did is in the turn's
  [record](./turns.md#turn-records), which a caller of the
  [activity extension](../extensions/activity/v1.md) gets with the task.

## Approval requests

While a turn's harness waits for a person's approval, the turn's task is
`TASK_STATE_INPUT_REQUIRED`. Its status message asks with three parts:

- text for people: what the harness is about to do, and the names of the
  options;
- data with `toolCall`: the tool call as the
  [`approval.requested`](./events.md#turn-events) event has it;
- the request as the
  [Structured Input extension](https://github.com/a2aproject/experimental-ext-structured-input)
  has it, which the agent's card declares: the JSON Schema of an object
  whose `option` is the ID of one of the options. Its ID is the ID of the
  approval request.

If several requests wait, for approvals or on surfaces, the task asks for
the oldest. An answer may be for any of them: a structured input that names
an approval request by its ID answers that request, and an
[action](#surfaces) answers on its surface. An answer that names no request
is for the oldest.

**The answer** is a message with the task's `taskId`: a structured input
such as `{"option": "allow"}`, or text that is the ID or the name of an
option, in any case. Answering a task that another member sent needs
`sessions.control_all`.

- The first answer stands. The response is that of
  [Send a message](#send-a-message) or of its stream: the task goes on
  until its turn has ended or waits again.
- An answer that chooses none of the options is not taken. The response is
  the task, which still waits: its status message says why and asks again,
  with the extension's validation errors if the schema refuses the input.
- An answer that names a request which does not wait, as when someone
  else answered it first, is not taken either.
- A message to a task that waits for no answer, or that has ended
  (`turn_ended`), is refused with `UnsupportedOperationError`, and one
  with a `contextId` that is not the task's with `InvalidParamsError`.

## Surfaces

An agent draws [surfaces](../../use/surfaces.md) for a client that shows
them, as the
[A2A extension of A2UI 1.0](https://github.com/a2ui-project/a2ui/blob/main/specification/v1_0/extensions/a2a/docs/a2ui_extension_specification.md)
has it.

- **A message says that its sender shows them** with the extension's
  `a2uiRendererCapabilities` in its `metadata`: the catalogs that the
  sender shows, by version of A2UI. The agent has what it draws with only
  in a turn whose message lists the agents' catalog, `urn:aviary:a2ui:v1`,
  for version `1.0`:

  ```json
  {"a2uiRendererCapabilities": {"1.0": {"supportedCatalogIds": ["urn:aviary:a2ui:v1"]}}}
  ```

- **A surface is told in A2UI messages**, each as the data of a part with
  the `mediaType` `application/a2ui+json`, which the part's
  `metadata.mimeType` says too. A [stream](#streams) has each message as the
  agent draws it, in a message of the agent. A task has, in its `history`,
  one message of the agent for each surface, with all of the surface's
  A2UI messages in order.
- **An agent may wait on a surface** until a person answers there. The
  task is then `TASK_STATE_INPUT_REQUIRED`, and its status message names
  the surface in text and as data, `{"surface": {"id": "..."}}`. The
  answer is a message with the task's `taskId`, which has any of:
    - text: what the person said;
    - a part with an A2UI `action` message of that surface: the button
      that the person pressed. An answer without text takes the action's
      `userMessage`, or else its name, as its text;
    - the extension's `a2uiRendererDataModel` in its `metadata`: the data
      of the surface as the person left it, which the task's history then
      has as the surface's last A2UI message.

  The rest is as for an [approval](#approval-requests): who may answer,
  the first answer, the response, and a message that answers nothing on
  the surface, which is not taken.

- **A button outlasts its task** if the agent did not wait on the button's
  surface. A message reports its press with a part that has the button's
  A2UI `action` message, and names the surface's task, alone, in
  `referenceTaskIds`: an ended task of the message's context. The message
  is the context's next, and starts a task: its text is its own, or else
  the action's `userMessage` or name, and the surface's data is taken from
  `a2uiRendererDataModel` as above.

## Streams

The stream of a task begins with the task as it is, and goes on with what
happens in its turn until the turn has ended or waits for a person: for
an [approval](#approval-requests) or on a [surface](#surfaces). Every 15
seconds, a comment keeps the stream from being closed as idle.

| Event | Sent when |
| --- | --- |
| `statusUpdate` | The turn started: `TASK_STATE_WORKING`. The agent drew on a [surface](#surfaces): `TASK_STATE_WORKING`, with the A2UI message in the status message. The turn waits for a person: `TASK_STATE_INPUT_REQUIRED`. The turn ended: the task's last status. The last two end the stream. |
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
