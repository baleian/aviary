---
title: Turns
description: The requests for turns, and what a turn's record holds.
---

## Turns

### List the turns of a session

```http
GET /v1/sessions/{id}/turns
```

Lists the session's turns, newest first: `{"turns": [...]}`. `?limit=` sets the page size: 20 by default, at most 100. `?before=` takes a turn's `seq` and returns the turns before it; use it to read the next page. A session's first turn has `seq` 1.

### Read a turn

```http
GET /v1/turns/{id}
```

Returns the turn, as [Turn records](#turn-records) describes it.

### Cancel a turn

```http
POST /v1/turns/{id}/cancel
```

Cancels a turn. A queued turn ends at once: returns 200 with the turn. A running turn is told to stop, and ends when its harness has stopped: returns 202 with the turn. Cancelling a cancelled turn returns 200; a turn that ended in another way returns 409.

### Answer an approval request

```http
POST /v1/turns/{id}/approvals/{request}
```

Answers one of the turn's approval requests. Body: `{"option_id": "..."}`, the `id` of one of the request's options. Returns 202 with the request's `id` and the `option_id` when the answer is on its way to the harness; 400 if the request has no such option; 404 if the turn has no such request; and 409 `approval_answered` if the request already has an answer or no longer waits, or `turn_ended`.

### Answer on a surface

```http
POST /v1/turns/{id}/surfaces/{surface}/answer
```

Answers on a surface that the agent drew in the turn and is waiting on. Body: `{"text": "...", "action": {"name": "...", "context": {...}}, "data": {...}}`. `text`, which is required, is what the person said, in words or by pressing a button; `action` is the pressed button's action, as the surface gives it; `data` is the surface's data, if the person changed it. The agent gets `text` and `action`. The turn's record keeps `data`, so that the surface can be drawn as the person left it. Returns 202 with the answer, its `surface` and its `request` when it is on its way to the agent; 404 if the agent did not wait on the surface in this turn; and 409 `surface_answered` if the surface already has an answer or is no longer waited on, or `turn_ended`.

## Turn records

A turn, as `GET /v1/turns/{id}` and the session's list of turns return it,
has `attachments` if its message carries files: each with its `id`, `name`,
`media_type` and `size`, in the message's order. Files with the same name
get different names there: the second `report.pdf` is `report (2).pdf`.

A turn also has `items`: what the agent said and did, in order. The items
are assembled from the events when the turn ends, so a turn that has not
ended has none; a client follows its events instead. The events are kept
for an hour after the turn ends.

| Item `type` | Fields |
| --- | --- |
| `message`, `thought` | `text`: consecutive pieces, joined into one text. |
| `tool_call` | The fields of `tool.call`, with the call's updates applied. |
| `plan` | `entries`: the plan as it last stood. |
| `mcp_unsupported` | The fields of `mcp.unsupported`. |
| `approval` | The fields of `approval.requested`, and those of `approval.resolved` once the request is resolved: `outcome`, `option_id` and `answered_by`. A request without `outcome` was not resolved before the turn ended, as when the harness exited. |
| `surface` | `id`: a surface that the agent drew; `messages`: its A2UI messages, in order; and `asked` if the agent waited on it. An answer with `data` adds it to `messages` as an `updateDataModel` message, so that the surface shows what the person left there. |
| `answer` | What a person said on a surface: `surface`, `text`, the button's `action` if any, and `by`. |

A turn that has not ended has `approvals`, its approval requests that are
waiting for an answer, and `surfaces`, the IDs of the surfaces that the
agent is waiting on. A turn whose message is what a person did on a surface
of an earlier turn has `action`, as the message gave it.

A turn is `queued` until it leaves the queue, then `running` until it ends,
including while its sandbox starts. `started_at` is set once the harness
is ready for the message.

A turn that did not complete keeps what happened until then: the text that
the agent had written so far, and each tool call with its last status. A
turn's `state`, `failure` and `stop_reason` say how it ended. A turn has a
`stop_reason` only if its runner reported how it ended; a turn without one
was stopped from outside, or its harness was never ready for the message.

| `state` | `stop_reason` | Meaning |
| --- | --- | --- |
| `completed` | `end_turn`, `max_tokens`, `max_turn_requests` or `refusal` | The harness ended the turn. |
| `completed` | `cancelled` | The harness ended the turn because a person refused what it asked approval for. Which refusals do this depends on the harness: see [Harness images](../../operate/harness-images.md#what-to-watch-for). |
| `cancelled` | `cancelled` | The turn was cancelled, and the harness stopped when it was asked to, or the runner stopped the turn before it sent the harness the message. |
| `cancelled` | none | Without `started_at`, the turn was cancelled before its harness was ready for the message. Otherwise the turn ended in another way after it was asked to stop, as when its harness did not stop in time and its sandbox went back to its last snapshot. |
| `failed` | none | The turn failed, for the reason in `failure`. |
| `expired` | none | The turn was queued for longer than allowed. |

The items are what the user saw. The harness may remember less of a turn
that did not complete: if what runs in the sandbox is stopped before the
turn ends, as when the turn runs too long, the harness stops before it can
save what it was saying. The sandbox goes back to its last snapshot in the
object storage, and what the agent did since then is lost.

`usage` is the token usage that the harness reported when it ended the
turn: `total_tokens`, `input_tokens` and `output_tokens`, and
`thought_tokens`, `cached_read_tokens` and `cached_write_tokens` if the
harness reports them. It is what the harness reports, not a measurement,
and harnesses count differently: Codex and Claude Code report the sum over
a turn's model requests, OpenCode only the last request. The egress
gateway logs each connection and request of a sandbox, and the Supervisors
log each secret that they give it for one, with its turn: see
[Network and egress](../../operate/egress.md).
