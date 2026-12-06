---
title: Approvals
description: What happens when a harness asks a person for permission, and how to answer.
---

The harness images run their harnesses without asking: an agent reads,
writes and runs what it needs to in its sandbox. A few requests for
permission still wait for a person:

- **Claude Code** asks to approve a plan after the model enters plan mode,
  asks before removing a whole directory such as `rm -rf .`, and asks when
  the workspace's own settings say so.
- **Codex** asks whether to implement a plan after a message that begins
  with `/plan`.
- **OpenCode** asks when the workspace's own configuration says so.

## A turn that waits

While the harness waits for an answer, the turn's task is in the
input-required state, with the request and its options, such as "Allow
once" and "Reject". If the wait lasts longer than sessions stay idle, the
sandbox sleeps and wakes again when the answer comes. Waiting does not count
toward the turn's time limit.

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
option, or text that names it. The first answer stands. Cancelling the turn
cancels the request.
