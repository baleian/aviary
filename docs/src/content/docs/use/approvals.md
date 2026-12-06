---
title: Approvals
description: What happens when a harness asks a person for permission, and how to answer.
---

The harness images run their harnesses without asking: an agent reads,
writes and runs what it needs to in its sandbox. A harness can still ask a
person for permission, such as before it carries out a plan.

## A turn that waits

When the harness asks, the turn waits for an answer. Its task asks for input,
with the request and its options, such as "Allow once" and "Reject". If the
wait lasts longer than sessions stay idle, the sandbox goes to sleep, and the
answer wakes it. Waiting does not count toward the turn's time limit.

## Answer

`aviary chat` and the [terminal UI](./terminal-ui.md#talk-to-an-agent) show
the request and its options. An A2A client answers with a message to the
task: see [Approvals](../reference/api/a2a.md#approvals) in the A2A
reference. The first answer stands, and cancelling the turn cancels the
request.
