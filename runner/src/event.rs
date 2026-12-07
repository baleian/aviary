//! The data of a turn's events, made from what the harness sends over ACP.

use agent_client_protocol::v1::schema::{
    ContentBlock, ContentChunk, Meta, PromptResponse, RequestPermissionRequest, SessionUpdate,
    ToolCallContent, ToolCallStatus, ToolCallUpdate,
};
use serde::Serialize;
use serde_json::{Value, json};

/// Converts a session update of the harness into the name and data of a turn
/// event. Returns `None` for updates that are not reported.
pub fn of(update: SessionUpdate) -> Option<(&'static str, Value)> {
    match update {
        SessionUpdate::AgentMessageChunk(chunk) => Some(("message.delta", delta(chunk)?)),
        SessionUpdate::AgentThoughtChunk(chunk) => Some(("thought.delta", delta(chunk)?)),
        SessionUpdate::ToolCall(call) => Some((
            "tool.call",
            object([
                ("id", Some(json!(call.tool_call_id.to_string()))),
                ("title", Some(json!(call.title))),
                ("kind", Some(json!(name(&call.kind)))),
                ("status", Some(json!(name(&call.status)))),
                ("input", call.raw_input),
                (
                    "output",
                    call.raw_output
                        .or_else(|| failure(Some(call.status), Some(&call.content))),
                ),
                ("content", content(&call.content)),
                ("meta", call.meta.map(Value::Object)),
            ]),
        )),
        SessionUpdate::ToolCallUpdate(update) => Some(("tool.update", tool_update(update))),
        // The harness may name its session. An update without a title is
        // about something else.
        SessionUpdate::SessionInfoUpdate(info) => {
            let title = info.title.take().filter(|title| !title.trim().is_empty())?;
            Some(("session.update", json!({"title": title})))
        }
        // How full the context is: the tokens in it, of its window's size.
        SessionUpdate::UsageUpdate(usage) => Some((
            "context.update",
            json!({"used": usage.used, "size": usage.size}),
        )),
        SessionUpdate::Plan(plan) => Some((
            "plan.update",
            json!({
                "entries": plan
                    .entries
                    .into_iter()
                    .map(|entry| json!({
                        "content": entry.content,
                        "priority": name(&entry.priority),
                        "status": name(&entry.status),
                    }))
                    .collect::<Vec<_>>(),
            }),
        )),
        _ => None,
    }
}

/// Returns the data of a tool call update, which also describes the tool call
/// of an approval request. Only the fields that the harness sets are included.
fn tool_update(update: ToolCallUpdate) -> Value {
    let (output_delta, meta) = output_piece(update.meta);
    object([
        ("id", Some(json!(update.tool_call_id.to_string()))),
        ("title", update.fields.title.map(Value::from)),
        (
            "kind",
            update.fields.kind.as_ref().map(name).map(Value::from),
        ),
        (
            "status",
            update.fields.status.as_ref().map(name).map(Value::from),
        ),
        ("input", update.fields.raw_input),
        (
            "output",
            update
                .fields
                .raw_output
                .or_else(|| failure(update.fields.status, update.fields.content.as_deref())),
        ),
        (
            "content",
            content(update.fields.content.as_deref().unwrap_or(&[])),
        ),
        ("output_delta", output_delta),
        ("meta", meta),
    ])
}

/// The field of a tool call update's metadata in which a harness may tell the
/// next piece of a terminal's output: `{"data": "...", "terminal_id": "..."}`.
const TERMINAL_OUTPUT: &str = "terminal_output_delta";

/// Takes the piece of a terminal's output that a tool call update tells in
/// its metadata out of it. Returns the piece, and the rest of the metadata
/// if there is any.
fn output_piece(meta: Option<Meta>) -> (Option<Value>, Option<Value>) {
    let mut meta = meta.unwrap_or_default();
    let mut piece = None;
    if let Some(Value::Object(told)) = meta.get_mut(TERMINAL_OUTPUT)
        && told.get("data").is_some_and(Value::is_string)
    {
        piece = told.shift_remove("data");
        meta.shift_remove(TERMINAL_OUTPUT);
    }
    (piece, (!meta.is_empty()).then_some(Value::Object(meta)))
}

/// Returns what a tool call shows, one entry per piece of its content: a
/// content block, a diff, or a terminal.
fn content(pieces: &[ToolCallContent]) -> Option<Value> {
    let entries: Vec<Value> = pieces.iter().map(entry).collect();
    (!entries.is_empty()).then(|| Value::Array(entries))
}

/// Returns an entry of a tool call's content.
fn entry(piece: &ToolCallContent) -> Value {
    match piece {
        ToolCallContent::Content(piece) => {
            serde_json::to_value(&piece.content).unwrap_or(Value::Null)
        }
        ToolCallContent::Diff(diff) => object([
            ("type", Some(json!("diff"))),
            ("path", Some(json!(diff.path))),
            ("old_text", diff.old_text.as_ref().map(|text| json!(text))),
            ("new_text", Some(json!(diff.new_text))),
        ]),
        ToolCallContent::Terminal(terminal) => json!({
            "type": "terminal",
            "terminal_id": terminal.terminal_id.to_string(),
        }),
        _ => json!({"type": "unknown"}),
    }
}

/// Returns the text content of a failed tool call as its output: a harness
/// may say why a call failed only there.
fn failure(status: Option<ToolCallStatus>, content: Option<&[ToolCallContent]>) -> Option<Value> {
    if status != Some(ToolCallStatus::Failed) {
        return None;
    }
    let text: Vec<&str> = content?
        .iter()
        .filter_map(|piece| match piece {
            ToolCallContent::Content(piece) => match &piece.content {
                ContentBlock::Text(text) => Some(text.text.as_str()),
                _ => None,
            },
            _ => None,
        })
        .collect();
    (!text.is_empty()).then(|| json!(text.join("\n")))
}

/// Returns the data of a message or thought chunk. Only text is reported:
/// other content, such as images, returns `None`.
fn delta(chunk: ContentChunk) -> Option<Value> {
    match chunk.content {
        ContentBlock::Text(content) => Some(object([
            ("text", Some(json!(content.text))),
            (
                "message_id",
                chunk
                    .message_id
                    .map(|message_id| json!(message_id.to_string())),
            ),
        ])),
        _ => None,
    }
}

/// Returns the data of an approval.requested event.
pub fn requested(id: &str, request: &RequestPermissionRequest) -> Value {
    json!({
        "id": id,
        "tool_call": tool_update(request.tool_call.clone()),
        "options": request
            .options
            .iter()
            .map(|option| json!({
                "id": option.option_id.to_string(),
                "kind": name(&option.kind),
                "name": option.name,
            }))
            .collect::<Vec<_>>(),
    })
}

/// Returns the data of an approval.resolved event. The outcome is "selected",
/// with the option that a person chose, or "cancelled" if the turn was
/// cancelled before anyone answered.
pub fn resolved(id: &str, outcome: &str, option_id: Option<&str>) -> Value {
    object([
        ("id", Some(json!(id))),
        ("outcome", Some(json!(outcome))),
        ("option_id", option_id.map(Value::from)),
    ])
}

/// Returns the data of a finished event: why the harness ended the turn, and
/// the turn's token usage if the harness reports it. Unless the harness told
/// how full its context is in the turn, as `context_told` says, the usage's
/// total also stands for the context: it is the context where the harness
/// reports the usage of its last model request alone.
pub fn finished(outcome: PromptResponse, context_told: bool) -> Value {
    let context = outcome
        .usage
        .as_ref()
        .filter(|usage| !context_told && usage.total_tokens > 0)
        .map(|usage| json!({"used": usage.total_tokens}));
    let usage = outcome.usage.map(|usage| {
        object([
            ("total_tokens", Some(json!(usage.total_tokens))),
            ("input_tokens", Some(json!(usage.input_tokens))),
            ("output_tokens", Some(json!(usage.output_tokens))),
            ("thought_tokens", usage.thought_tokens.map(Value::from)),
            (
                "cached_read_tokens",
                usage.cached_read_tokens.map(Value::from),
            ),
            (
                "cached_write_tokens",
                usage.cached_write_tokens.map(Value::from),
            ),
        ])
    });
    object([
        ("stop_reason", Some(json!(name(&outcome.stop_reason)))),
        ("usage", usage),
        ("context", context),
    ])
}

/// Returns the ACP name of a value, such as "in_progress".
pub fn name(value: &impl Serialize) -> String {
    match serde_json::to_value(value) {
        Ok(Value::String(name)) => name,
        _ => String::new(),
    }
}

/// Builds a JSON object, leaving out the fields whose value is `None`.
fn object<const N: usize>(fields: [(&str, Option<Value>); N]) -> Value {
    Value::Object(
        fields
            .into_iter()
            .filter_map(|(name, value)| Some((name.to_owned(), value?)))
            .collect(),
    )
}

/// A string of a tool event that is longer than this many bytes is moved out
/// of the event, which keeps its first MOVED bytes.
const MOVED: usize = 64 << 10;
/// More strings of an event are moved, the longest first, until the event is
/// at most about this many bytes. They keep their first SHORT bytes.
const BUDGET: usize = 1 << 20;
const SHORT: usize = 4 << 10;

/// The field of an object that stands for a string moved out of its event.
pub const MOVED_VALUE: &str = "aviary_value";

/// Moves the long strings of a tool event's data out of it, and passes each
/// whole to `keep`, which returns a reference to it. An object stands for a
/// moved string: `{"aviary_value": <reference>, "size": <bytes>, "head":
/// <its first bytes>}`. Tool input and output can be megabytes, such as a
/// command's output, and the events that every client reads stay small.
pub fn lighten(data: &mut Value, keep: &mut dyn FnMut(String) -> String) {
    let mut found = Vec::new();
    strings(data, &mut String::new(), &mut found);
    found.sort_by_key(|&(_, length)| std::cmp::Reverse(length));
    let mut size = data.to_string().len();
    for (pointer, length) in found {
        let head = match length {
            length if length > MOVED => MOVED,
            length if size > BUDGET && length > SHORT => SHORT,
            _ => break,
        };
        let Some(slot) = data.pointer_mut(&pointer) else {
            continue;
        };
        let Value::String(text) = slot.take() else {
            continue;
        };
        let mut end = head;
        while !text.is_char_boundary(end) {
            end -= 1;
        }
        let first = text[..end].to_owned();
        *slot = json!({MOVED_VALUE: keep(text), "size": length, "head": first});
        size -= length - end;
    }
}

/// Adds the JSON pointer and the length of each string in `json` to `found`.
fn strings(json: &Value, at: &mut String, found: &mut Vec<(String, usize)>) {
    match json {
        Value::String(text) => found.push((at.clone(), text.len())),
        Value::Array(values) => {
            for (i, value) in values.iter().enumerate() {
                let before = at.len();
                at.push_str(&format!("/{i}"));
                strings(value, at, found);
                at.truncate(before);
            }
        }
        Value::Object(fields) => {
            for (name, value) in fields {
                let before = at.len();
                at.push('/');
                at.push_str(&name.replace('~', "~0").replace('/', "~1"));
                strings(value, at, found);
                at.truncate(before);
            }
        }
        _ => {}
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn update(json: Value) -> SessionUpdate {
        serde_json::from_value(json).expect("parse session update")
    }

    #[test]
    fn long_strings_are_moved_out() {
        let long = "가".repeat(MOVED / 3 + 1);
        let mut data =
            json!({"id": "t1", "output": {"stdout": long, "exit_code": 0}, "input": "ls"});
        let mut kept = Vec::new();
        lighten(&mut data, &mut |text| {
            kept.push(text);
            kept.len().to_string()
        });
        assert_eq!(kept, std::slice::from_ref(&long));
        let moved = &data["output"]["stdout"];
        assert_eq!(moved[MOVED_VALUE], "1");
        assert_eq!(moved["size"], long.len());
        // At a character's boundary.
        assert_eq!(moved["head"].as_str().unwrap().len(), MOVED - MOVED % 3);
        assert_eq!(data["input"], "ls");
        assert_eq!(data["output"]["exit_code"], 0);

        // Many shorter strings that add up to more than the budget are moved,
        // the longest first, until the event is within it.
        let mut data = json!({
            "content": (0..40).map(|i| json!({"type": "text", "text": "x".repeat(40_000 + i)})).collect::<Vec<_>>(),
        });
        let mut moved = 0;
        lighten(&mut data, &mut |_| {
            moved += 1;
            moved.to_string()
        });
        assert!(
            data.to_string().len() <= BUDGET,
            "{}",
            data.to_string().len()
        );
        assert!(moved > 0 && moved < 40, "{moved}");
        assert!(data["content"][39]["text"].get(MOVED_VALUE).is_some());
        assert!(data["content"][0]["text"].is_string());
    }

    #[test]
    fn message_and_thought_chunks_are_events() {
        let said = update(json!({
            "sessionUpdate": "agent_message_chunk",
            "content": {"type": "text", "text": "Hello"},
            "messageId": "m1",
        }));
        assert_eq!(
            of(said),
            Some((
                "message.delta",
                json!({"text": "Hello", "message_id": "m1"})
            ))
        );
        let thought = update(json!({
            "sessionUpdate": "agent_thought_chunk",
            "content": {"type": "text", "text": "Hm"},
        }));
        assert_eq!(of(thought), Some(("thought.delta", json!({"text": "Hm"}))));
    }

    #[test]
    fn unreported_updates_are_dropped() {
        for dropped in [
            json!({
                "sessionUpdate": "agent_message_chunk",
                "content": {"type": "image", "data": "", "mimeType": "image/png"},
            }),
            json!({
                "sessionUpdate": "user_message_chunk",
                "content": {"type": "text", "text": "Hello"},
            }),
            json!({"sessionUpdate": "available_commands_update", "availableCommands": []}),
        ] {
            let made = of(update(dropped.clone()));
            assert!(made.is_none(), "of({dropped}) = {made:?}, want None");
        }
    }

    #[test]
    fn tool_calls_are_events_with_their_texts_whole() {
        let call = update(json!({
            "sessionUpdate": "tool_call",
            "toolCallId": "t1",
            "title": "cat notes.txt",
            "kind": "execute",
            "status": "in_progress",
            "rawInput": {"command": "cat notes.txt"},
            "_meta": {"terminal": "0123456789"},
        }));
        assert_eq!(
            of(call),
            Some((
                "tool.call",
                json!({
                    "id": "t1", "title": "cat notes.txt", "kind": "execute", "status": "in_progress",
                    "input": {"command": "cat notes.txt"},
                    "meta": {"terminal": "0123456789"},
                })
            ))
        );

        let output = "0123456789".repeat(10);
        let update = update(json!({
            "sessionUpdate": "tool_call_update",
            "toolCallId": "t1",
            "status": "completed",
            "rawOutput": {"output": output, "exit_code": 0},
        }));
        assert_eq!(
            of(update),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "completed",
                    "output": {"output": output, "exit_code": 0},
                })
            ))
        );
    }

    #[test]
    fn a_piece_of_a_terminals_output_is_an_output_delta() {
        let exit = json!({"exit_code": 0, "signal": null, "terminal_id": "t1"});
        let ended = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed",
            "_meta": {
                "terminal_output_delta": {"data": "line 2\n", "terminal_id": "t1"},
                "terminal_exit": exit,
            },
        }));
        assert_eq!(
            of(ended),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "completed", "output_delta": "line 2\n",
                    "meta": {"terminal_exit": exit},
                })
            ))
        );
        let piece = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1",
            "_meta": {"terminal_output_delta": {"data": "line 1\n", "terminal_id": "t1"}},
        }));
        assert_eq!(
            of(piece),
            Some((
                "tool.update",
                json!({"id": "t1", "output_delta": "line 1\n"})
            ))
        );
        // Metadata of another shape stays as it is.
        let other = json!({"terminal_output_delta": {"bytes": [108, 49]}});
        let kept = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "_meta": other,
        }));
        assert_eq!(
            of(kept),
            Some(("tool.update", json!({"id": "t1", "meta": other})))
        );
    }

    #[test]
    fn a_failed_tool_call_says_why_in_its_output() {
        let said =
            json!([{"type": "content", "content": {"type": "text", "text": "the server refused"}}]);
        let failed = update(json!({
            "sessionUpdate": "tool_call", "toolCallId": "t1", "title": "start", "kind": "other",
            "status": "failed", "content": said,
        }));
        assert_eq!(
            of(failed),
            Some((
                "tool.call",
                json!({
                    "id": "t1", "title": "start", "kind": "other", "status": "failed",
                    "output": "the server refused",
                    "content": [{"type": "text", "text": "the server refused"}],
                })
            ))
        );
        let ended = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed", "content": said,
        }));
        assert_eq!(
            of(ended),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "failed", "output": "the server refused",
                    "content": [{"type": "text", "text": "the server refused"}],
                })
            ))
        );
        // The content of a call that has not failed, and the content of one
        // with raw output, are not its output.
        for kept in [
            json!({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "in_progress", "content": said}),
            json!({
                "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed", "content": said,
                "rawOutput": {"exit_code": 1},
            }),
        ] {
            let made = of(update(kept.clone())).unwrap().1;
            assert_eq!(made["output"], kept["rawOutput"], "{kept}");
        }
    }

    #[test]
    fn the_content_of_a_tool_call_is_sent_whole() {
        let pieces = json!([
            {"type": "content", "content": {"type": "text", "text": "0123456789"}},
            {"type": "content", "content": {"type": "image", "data": "AAAA", "mimeType": "image/png", "uri": "file:///a.png"}},
            {"type": "diff", "path": "/a.txt", "oldText": "old", "newText": "0123456789"},
            {"type": "terminal", "terminalId": "term1"},
        ]);
        let call = update(json!({
            "sessionUpdate": "tool_call", "toolCallId": "t1", "title": "edit", "content": pieces,
        }));
        let made = of(call).unwrap().1;
        assert_eq!(
            made["content"],
            json!([
                {"type": "text", "text": "0123456789"},
                {"type": "image", "data": "AAAA", "mimeType": "image/png", "uri": "file:///a.png"},
                {"type": "diff", "path": "/a.txt", "old_text": "old", "new_text": "0123456789"},
                {"type": "terminal", "terminal_id": "term1"},
            ])
        );
        // An update without content does not have the field.
        let status = update(
            json!({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed"}),
        );
        assert!(of(status).unwrap().1.get("content").is_none());
    }

    #[test]
    fn the_context_is_an_event() {
        let usage = update(json!({
            "sessionUpdate": "usage_update", "used": 18342, "size": 258400,
            "cost": {"amount": 0.045, "currency": "USD"},
        }));
        assert_eq!(
            of(usage),
            Some(("context.update", json!({"used": 18342, "size": 258400})))
        );
    }

    #[test]
    fn the_plan_is_an_event() {
        let plan = update(json!({
            "sessionUpdate": "plan",
            "entries": [
                {"content": "read the notes", "priority": "high", "status": "completed"},
                {"content": "answer", "priority": "medium", "status": "pending"},
            ],
        }));
        assert_eq!(
            of(plan),
            Some((
                "plan.update",
                json!({"entries": [
                    {"content": "read the notes", "priority": "high", "status": "completed"},
                    {"content": "answer", "priority": "medium", "status": "pending"},
                ]})
            ))
        );
    }

    #[test]
    fn approval_events_report_request_and_outcome() {
        let request: RequestPermissionRequest = serde_json::from_value(json!({
            "sessionId": "s1",
            "toolCall": {
                "toolCallId": "t1", "title": "rm -r build", "kind": "execute", "status": "pending",
                "rawInput": {"command": "rm -r build", "note": "x".repeat(200)},
            },
            "options": [
                {"optionId": "a", "name": "Yes, and do not ask again", "kind": "allow_always"},
                {"optionId": "b", "name": "No", "kind": "reject_once"},
                {"optionId": "c", "name": "Never", "kind": "reject_always"},
            ],
        }))
        .expect("parse permission request");
        let note = "x".repeat(200);
        assert_eq!(
            requested("3", &request),
            json!({
                "id": "3",
                "tool_call": {
                    "id": "t1", "title": "rm -r build", "kind": "execute", "status": "pending",
                    "input": {"command": "rm -r build", "note": note},
                },
                "options": [
                    {"id": "a", "kind": "allow_always", "name": "Yes, and do not ask again"},
                    {"id": "b", "kind": "reject_once", "name": "No"},
                    {"id": "c", "kind": "reject_always", "name": "Never"},
                ],
            })
        );
        assert_eq!(
            resolved("3", "selected", Some("b")),
            json!({"id": "3", "outcome": "selected", "option_id": "b"})
        );
        assert_eq!(
            resolved("3", "cancelled", None),
            json!({"id": "3", "outcome": "cancelled"})
        );
    }

    #[test]
    fn the_end_of_a_turn_reports_the_usage_that_the_harness_gives() {
        let outcome = |json: Value| -> PromptResponse {
            serde_json::from_value(json).expect("parse prompt response")
        };
        assert_eq!(
            finished(outcome(json!({"stopReason": "cancelled"})), false),
            json!({"stop_reason": "cancelled"})
        );
        let used = || {
            outcome(json!({
                "stopReason": "end_turn",
                "usage": {"totalTokens": 30, "inputTokens": 20, "outputTokens": 10, "cachedReadTokens": 5},
            }))
        };
        assert_eq!(
            finished(used(), true),
            json!({
                "stop_reason": "end_turn",
                "usage": {
                    "total_tokens": 30, "input_tokens": 20, "output_tokens": 10, "cached_read_tokens": 5,
                },
            })
        );
        // A harness that told no context: its usage stands for it.
        assert_eq!(finished(used(), false)["context"], json!({"used": 30}));
    }
}
