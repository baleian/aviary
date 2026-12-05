---
title: Approvals
description: What happens when a harness asks a person for permission, and how to answer.
---

The harness images run their harnesses without asking: an agent reads,
writes and runs what it needs to in its sandbox. Some requests for
permission are still made, and wait for a person:

- **Claude Code** asks to approve a plan after the model enters plan mode,
  asks before removals of a whole directory such as `rm -rf .`, and asks
  when the workspace's own settings say so.
- **Codex** asks whether to implement a plan after a message that begins
  with `/plan`.
- **OpenCode** asks when the workspace's own configuration says so.

## A turn that waits

When the harness asks, the turn waits for an answer, and its task requires
input: its status says what the harness wants to do and offers options,
such as "Allow once" and "Reject". The sandbox sleeps while the turn waits
longer than sessions stay idle, and wakes when the answer comes. The time
that a turn waits does not count toward the time that a turn may run.

## Answer

`aviary chat` shows the request and its options:

```
Permission required: rm -r build.
  1) Allow once
  2) Reject
answer> 1
```

An A2A client answers with a message to the task: a
[structured input](../reference/api/a2a.md#approvals) with the chosen
option, or text that names it. An answer that names none of the options is
asked again. The first answer to a request stands, and the turn goes on.
Cancelling the turn cancels the request.
