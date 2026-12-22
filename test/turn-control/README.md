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
| `stop` | 200 status. Revoke an unused reservation or request cancellation of that execution. Wait for completion if activation won. |
| `answer_approval`, `answer_surface` | 204, empty body. Only the matching resolution event confirms the outcome. |
| `fork` | 204, empty body. Bind a fresh child to its own session before saving its first snapshot. |
| `events` | 200 event stream, resuming strictly after the supplied position. Validate the execution and cursor before opening the stream. |

Only the writer that prepared the reservation and has not attempted
activation can send `activate`. Check the committed grant again before
sending, including after losing the grant reply. A successor adopts the
recorded execution. If it is still prepared, revoke it and report an
unknown outcome. Never grant a replacement execution for this turn.

A `fork` names distinct parent and child session IDs. Only send it to the
new actor returned by creation from the verified parent's tag. Check its
UID before binding and before publishing the fork. Binding discards the
copied control state and keeps the harness. It rejects a different parent
or a live execution. Repeating the same binding leaves child work intact.
Never send this command in response to a generic session mismatch.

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
memory. Only activation replaces that execution's replay buffer. Restarting
with just the files loses both identities. A delayed activation cannot
recreate a reservation.

When a later prepare gets `busy`, the Runner remembers its owner and input
fingerprint. Earlier prepares and delayed activation of an older unused
reservation are stale. A running turn keeps running. Its owner can still
inspect, answer or stop it. A targeted stop during this cleanup preserves
the interrupted turn's oldest open request for the next `started` event.
Adopting an execution closes the previous writer's event stream.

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
establish that a restored history matches the database.

`through` also counts generated events. `generation.bytes` sums the UTF-8
bytes of their names and serialized JSON after batching, including hidden
and terminal events. Reading or replaying an event adds nothing.
`generation.last_second` reports events and bytes in the last complete
second since activation. `generation.peak` gives their independent maxima
over those fixed intervals, including the current partial interval.
Both readings freeze with the terminal event.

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
| 409 | `busy` | Another execution blocks the command. Only this refusal includes `current`. Leave it running. The Supervisor must verify its identity and prior completion in the database before targeting it for cleanup. |
| 409 | `aborted`, `not_active` | Activation of a revoked reservation, or an operation requiring a started execution. |
| 409 | `replay_gap`, `replay_ahead` | The cursor precedes the retained range or exceeds its upper bound. |

## Restore checks

Run `make e2e-restore` after `make e2e-up` and before `make e2e-down`,
using the same dedicated `E2E_CLUSTER` throughout. Run it separately from
other workloads because it reserves space on both workers to force a move.
The Go client talks to the Runner through the Substrate router. OpenCode
uses a mock model inside the actor. The test needs no Aviary session or DB.

- **Reservation.** Capture the actor UID and generation before preparing.
  Suspending a prepared turn advances the generation. After resuming and
  completing the turn, Revert can bring back the unconsumed reservation
  without changing the UID, generation, snapshot UUID or worker epoch
  observed at activation. Do not retry activation based on these values.
- **Waiting.** On a different worker, compare the replayed events and open
  question before replying. Revert can roll back the writer and cursor.
  Even the same execution and event position can then hold different
  outcomes, such as a reply and a cancellation.
- **Fork.** Before binding, the copied process rejects a child prepare with
  `session_mismatch`. After binding, saving and restoring the child, verify
  that a parent activation is refused and the first child turn completes.
- **Files.** A volumes-only restore preserves the workspace but loses the
  reservation. Recreating the actor under the same name changes its UID.
  In both cases the previous execution is missing.
