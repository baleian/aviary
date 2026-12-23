---
title: Approvals
description: What happens when a harness asks a person for permission, and how to answer.
---

An agent can ask for permission before carrying out a plan. It can also
read files, write them and run commands in its sandbox without asking.

## A turn that waits

The sandbox can sleep while you decide. Your answer wakes it. Time spent
waiting for you does not count against the turn's time limit.

A subagent can also ask after its turn has ended. The sandbox then stays
awake, and you can go on talking to the agent before you answer.

## Answer

Choose an option such as "Allow once" or "Reject". If several requests
are open, answer each separately. The first answer to each request stands.

To handle approvals in your application, see
[Approvals in the A2A reference](../reference/api/a2a.md#approvals) and
[Approvals of background work](../reference/api/sessions.md#approvals-of-background-work).
You can also answer a turn's requests in `aviary chat` or the
[terminal UI](./terminal-ui.md#talk-to-an-agent).
