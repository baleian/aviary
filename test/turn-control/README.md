# Runner turn control

[examples.json](examples.json) is the shared contract for the Supervisor
and Runner. Go writes the commands and reads the replies. Rust reads the
commands and writes the replies.

Send one JSON command per `POST /control`. Keep execution IDs, inputs and
answers out of URLs and logs. Reject unknown command names, extra control
fields and unrecognized status or rejection bodies. The existing turn input
and surface reply formats keep their own extension rules.

## Identity

The owner names a session, a turn within it and its writer. IDs are nonzero
UUIDs. Compare positive `turn_seq` values only within a session. Compare
positive `control_seq` values only for the same turn. A writer keeps the
revision at acquisition through subsequent writes. Only an explicit adoption
can advance the owner of an existing execution. No command grants permission
to run. The Supervisor must commit that decision before activation.

| Command | Successful response and effect |
| --- | --- |
| `prepare` | 200 status. Reserve the input without running it. Only the Runner generates the random execution ID. Same owner and input return the same ID. A new writer replacing an ungranted reservation gets a fresh ID. |
| `activate` | 200 status. Consume that reservation once. Repeating activation returns its status without starting again. |
| `inspect` | 200 status for the named execution and owner, without changing either. |
| `adopt` | 200 status. Supply the same execution ID with the new writer's sequence. Repeating the same adoption is harmless. |
| `stop` | 200 status. Revoke an unused reservation or request cancellation of that execution. Wait for completion if activation won. If the execution has not ended after `kill_after_milliseconds`, the Runner ends the harness with all that runs in it. Repeating a stop can bring that forward, never put it off. |
| `confirm` | 204, empty body. The events through `through` are saved. The Runner drops them and keeps their digest. Repeating it, or confirming less, changes nothing. |
| `stop_earlier` | 204, empty body. The turns of the session before `turn_seq` have all ended in the record. Stop what the Runner still has of them, as `stop` does. It names no writer: any Supervisor can send it, also late, since what has ended stays so. |
| `answer_approval`, `answer_surface` | 204, empty body. Only the matching resolution event confirms the outcome. |
| `events` | 200 event stream, resuming strictly after the supplied position. Validate the execution and cursor before opening the stream. |

Only the writer that prepared the reservation and has not attempted
activation can send `activate`. Check the committed grant again before
sending, including after losing the grant reply. A successor adopts the
recorded execution. If it is still prepared, revoke it and report an
unknown outcome. Never grant a replacement execution for this turn.

The Supervisor grants `input.output_limit` in `prepare`. Its `events`
and `bytes` cover the same prefix as `through` and `generation.bytes`.
They include request cancellations and a terminal event. A failed turn
with `reason: output_limit` has a replayable end. The rate observations
are diagnostic and do not authorize more output.

Retry prepare with the original bytes of the JSON value under `input`.
The Runner compares SHA-256 fingerprints computed locally over that value,
including unknown fields, internal whitespace and key order. The surrounding
command is excluded. The `retries` examples compare against the first
command. Preserve the formatting inside each input when editing this file.

The Runner keeps one reservation and the most recent started execution in
memory. Only activation replaces that execution's replay buffer, which has
the events that are not confirmed. Restarting
with just the files loses both identities. A delayed activation cannot
recreate a reservation.

When a later prepare gets `busy`, the Runner remembers its owner and input
fingerprint. Earlier prepares and delayed activation of an older unused
reservation are stale. A running turn keeps running. Its owner can still
inspect, answer or stop it. Adopting an execution closes the previous
writer's event stream.

A sandbox can come back from a snapshot in which a turn still runs whose
record has ended since. Whoever wakes one sends `stop_earlier` before
anything uses it. The next `started` event then tells how far the harness
had that turn: up to its oldest open request, if it had one.

## Session events

`input.session_events: true` means the Supervisor can consume the session
stream. The image opts in with `AVIARY_ACP_SUBAGENTS=1` for v1 subagents
or `AVIARY_ACP_VERSION=2` for v2 sessions. Without a receiver the Runner
uses v1 without subagents. With a stream the turn's `started` and
terminal events carry `session_stream` with the stream `id`, the current
`harness_id` and the session position `through`. A new harness gets a
new ID even when it resumes the same ACP session. Restarting the Runner
from files changes the stream ID.

The `sessionCommands` examples use a separate writer sequence for the
session. Opening `session_events` with a newer writer takes over after
validating the stream ID and cursor. It closes the previous reader and
does not change the writer of a prompt. Use the last committed session
position as `after`. Send `confirm_session` only after committing a
contiguous prefix. This releases that prefix and is safe to repeat.

Each event carries the harness ID, the outer ACP `session_id` and `data`.
An activity's `work.start` identifies its activity by the first session event
of that run. Its `turn_id` is present only for a known origin. A parent
message outside a prompt can have no work or turn.

In ACP v2, `parent.running` starts an autonomous parent response.
Keep the harness available until `parent.idle` with the same `work.start`,
even if the terminal has already exited. A new prompt can join that run.
The final event has the `stopReason` and `error` that the harness gave.

Keep ACP message updates as patches. In each outer session,
`session.message` updates the message with that `messageId` and
`session.message_chunk` appends a content block. Follow the sender
and recipient IDs to link both transcripts of a delegation. Neither
side is a new user turn.

A registered child can ask for permission before reporting its state.
Until then the request has a session ID but no confirmed work.
A later state report for that work leaves the originating turn unknown,
even if the request was answered while no prompt was running.
Answer a session approval by its session event number with
`answer_session_approval`.
A 204 response acknowledges the command. Wait for `approval.resolved`.
A `harness.ended` event closes any outstanding work and requests for that
harness with an unknown outcome. Its `reason` is `output_limit` if the
harness sent more at once than the Runner takes, and `disconnected`
otherwise. Never replay the commands that started them.

Use `stop_work` with `work.start` to cancel one activity. A 204 response
means the Runner sent the cancellation or already requested it. `attempt`
tells the two apart: the Runner passes each attempt on once, however often
the command is repeated. Send another one only to ask again, after the
first was not confirmed in time. For an ACP child, wait for the parent's `subagent.update` with `idle` and
`stopReason` of `cancelled`. A normal completion can win the race.
A child session can run again with a different start position. Never
substitute a parent cancellation for an unsupported child cancellation.

`stop_work` also stops an autonomous parent response, and leaves the
background work running. While a prompt is under way it gets
`cancel_unsupported`, because ACP would cancel both. Stop the prompt instead.

For a background terminal use the same `work.start` across prompts and
writer changes. The initial `terminal.update` identifies the terminal by
`session_id` and `data.terminalId`. It can link the originating tool by
`data.toolCallId`, whose content has what the terminal printed until then.
Later updates patch the terminal. `data.output` replaces
the output and `terminal.output` appends the bytes in `data.data`. Decode
each base64 segment separately. Send `stop_work` only when the terminal
advertises `capabilities.cancel`. Wait for a non-null `exitStatus` even
after cancellation. An empty status confirms exit without giving a cause.
If the adapter refuses the request, the next delivery of the same attempt
sends it again. An outstanding or accepted request suppresses that.

## Long values

The data of an event has at most 2 MiB. The Runner takes what is long out
of it, and sends that ahead as bodies. A body is UTF-8 text. It comes in
pieces of up to 256 KiB, each in an event of its own, in the log of the
event that needs them:

`body` `{"body":"7","start":0,"text":"..."}`

The ID of a body is the number of its first event. A piece begins at the byte
where the one before it ended. The event that needs a body then names it in
`bodies`, which is part of the data of a turn's event and beside `data` in
the session stream.

| Field | Meaning |
| --- | --- |
| `at` | The place of the value in `data`, as a JSON Pointer. |
| `body`, `end` | The value is the first `end` bytes of the body. |
| `sha256` | The SHA-256 of those bytes, in hexadecimal. |
| `appends` | The body goes on from the text at the place, such as the head of a data URL. Without it the body is all of the text, and the place has the beginning at most. |
| `json` | The body is the JSON of the value, and the place has `null`. |

A place inside another long value comes after that one. The `bodies`
examples are events and what they say with each value in its place.

A tool or a plan can have the same value again, or one that goes on from it.
The Runner then names the same body again, and sends only the rest. An event
of a tool has the values that changed, and one of a plan has all of them. A
body that no value of its item names any more is gone: the Runner sends the
text again if it needs it.

How much stays in an event is up to the Runner: it takes long texts out of
any field that has more than 4 KiB. The Supervisor keeps up to 64 KiB of
a field as it is. What agents say and think, and what terminals print, has no
bodies. It comes in events of up to 32 KiB, each of which appends.

IDs, states and the options of a request always stay in the event. The
Runner ends a harness with `output_limit` if one of them has more than 64 KiB,
or if one message of the harness has more than 64 MiB.

## Status

The response echoes the owner and execution ID. Check both against the
command. Prepare is the only command that can learn a new execution ID.
`prepared` and `aborted` have no events. `active` includes the interval
before the first event. `stopping` still needs a terminal event.
`finished` includes failures and cancellations. Only `active` may list open
request IDs in `waiting`. These are positive decimal strings in increasing
issuance order, with no leading zeros. Verify their contents by replay
before redelivering answers after a restore.

The contiguous replay range is `(after, through]`. Both bounds are required,
nonnegative signed 64-bit integers. A saved cursor may equal either bound.
A prepared or revoked reservation has no stream. The `replay` examples
use the active status. A matching range alone cannot
establish that a restored history matches the database. The digest does.

`digest` covers the history through `after`, in hexadecimal. The digest
through an event is the SHA-256 of the digest before it, the event's number
and the length of its name as 8 big-endian bytes each, the name, and the data
as it is sent. Before the first event it is 32 zero bytes. The `history`
examples follow one another. A writer that takes over starts from `after`,
extends the digest over the events through its saved position, and goes on
only if the result is the digest that it saved there.

Send `confirm` only after committing a contiguous prefix. While more than
8 MiB of events, of the turn and of the session together, are not confirmed,
the Runner reads nothing more from the harness, which then waits. Each event
counts 256 bytes more than its name and data. A writer that does not confirm
every save counts the same way, and confirms well before that. A turn that
has ended holds nothing back.

`through` also counts generated events. `generation.bytes` sums the UTF-8
bytes of their names and serialized JSON after batching, including hidden
and terminal events. Reading or replaying an event adds nothing.
`generation.last_second` reports events and bytes in the last complete
second since activation. `generation.peak` gives their independent maxima
over those fixed intervals, including the current partial interval.
Both readings freeze with the terminal event.

`stalled_milliseconds` tells how long an active turn has gone without the
harness telling of work: text, thoughts, tool calls, plans, output of
commands, subagents or background work. Titles, how full the context is,
settings, repeated states and notices are no work. The Runner counts in
samples, one per `input.sample_milliseconds`, which leaves out the time
that a suspended sandbox slept. The count starts over once a person who was
asked, also by a subagent, has answered, and once the Runner reads the
harness again. Every state but `active` has zero.

## Refusals

Require the HTTP status and JSON reason to agree. A transport failure, an
unrecognized response or a bare HTTP error leaves execution uncertain.
Never infer permission to prepare or activate from a refusal.

| HTTP | Reason | Meaning |
| --- | --- | --- |
| 400 | `invalid_request` | Invalid command or field. |
| 404 | `execution_missing` | The Runner has no record of the requested execution. |
| 409 | `session_mismatch` | The session differs from the Runner's session. |
| 409 | `stale_turn`, `turn_conflict` | An older turn, or a different turn ID at the same sequence. |
| 409 | `stale_control`, `adopt_required` | A superseded writer, or a higher sequence supplied without adoption. |
| 409 | `execution_mismatch` | The turn exists with another reservation. |
| 409 | `input_conflict` | The same owner supplied different input. |
| 409 | `busy` | Another execution blocks the command. Only this refusal includes `current`. Leave it running. If its turn has ended in the database, `stop_earlier` stops it. |
| 409 | `aborted`, `not_active` | Activation of a revoked reservation, or an operation requiring a started execution. |
| 409 | `cancel_unsupported` | The harness does not offer cancellation of this work. |
| 409 | `replay_gap`, `replay_ahead` | The cursor precedes the retained range or exceeds its upper bound. |

## Restore checks

Run `make e2e-restore` after `make e2e-up` and before `make e2e-down`,
using the same dedicated `E2E_CLUSTER` throughout. Run it separately from
other workloads because it reserves space on both workers to force a move.
The Go client talks to the Runner through the Substrate router. The first
harness in `E2E_HARNESSES` uses a mock model inside the actor. The test
needs no Aviary session or DB.

- **Reservation.** Capture the actor UID and generation before preparing.
  Suspending a prepared turn advances the generation. After resuming and
  completing the turn, Revert can bring back the unconsumed reservation
  without changing the UID, generation, snapshot UUID or worker epoch
  observed at activation. Do not retry activation based on these values.
- **Waiting.** On a different worker, compare the replayed events and open
  question before replying. Revert can roll back the writer and cursor.
  Even the same execution and event position can then hold different
  outcomes, such as a reply and a cancellation.
- **Files.** A volumes-only restore preserves the workspace but loses the
  reservation. Recreating the actor under the same name changes its UID.
  In both cases the previous execution is missing.
