---
title: Approvals
description: What a harness asks a person, and what the answers do.
---

An agent acts without asking: it reads and changes files, runs commands and
calls MCP servers' tools on its own. Its harness may still ask a person what
only a person can decide, such as whether to carry out a plan. The turn then
emits `approval.requested`, and the harness waits. A client answers with
[`POST /v1/turns/{id}/approvals/{request}`](../reference/api/turns.md#answer-an-approval-request)
and one of the options that the harness offered. The harness continues with
that answer, and the turn emits `approval.resolved`, which says who
answered. While a request waits, it is listed in the turn's `approvals`,
both in `GET /v1/turns/{id}` and in the session's list of turns, so a client
that connects later can find it.

In the web UI, the request shows in the conversation with what the agent is
about to do and the answers that its harness offers, and the project's
overview says that an agent is waiting for you.

![A request for approval in a conversation](../../../assets/screens/approval.png)

- **What a harness asks depends on the harness** and on how its image
  configures it. Aviary passes the requests and the answers through
  unchanged, except that the runner itself allows calls to
  [`show`](./surfaces.md) when the image sets `AVIARY_MCP_TOOL_TITLE`. The
  images in this repository start their harnesses so that they do not ask
  before acting: see [Harness images](../operate/harness-images.md). Claude
  Code still asks whether to carry out a plan that it made in plan mode, and
  asks for confirmation before a few actions in any mode.
- **A request waits until a person answers it.** Meanwhile the session's
  sandbox goes to sleep as an idle one does (see
  [Sessions and storage](../operate/storage.md#the-life-of-a-sandbox)), and
  the answer wakes it where it left off. Time spent waiting does not count
  toward `runtime.maxTurnSeconds`. Cancelling the turn ends its requests as
  `cancelled`.
- **What an option does depends on the harness too.** After a refusal,
  Claude Code tells the model and goes on, but a refused plan ends the turn.
  The answer to a plan also sets how Claude Code continues: with “Yes, and
  bypass permissions” it keeps acting without asking, and with “Yes,
  manually approve edits” it asks before acting for the rest of the session.
- **Approval is not a security boundary.** The harness that asks runs in
  the sandbox, next to the agent's tools and as the same user. Approval
  keeps a well-meaning agent from acting on a mistake. What a sandbox can
  reach is limited by its egress policy, whatever was approved.
