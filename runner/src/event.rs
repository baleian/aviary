//! The data of a turn's events, made from what the harness sends over ACP.

use agent_client_protocol::v1::schema::{
    ContentBlock, ContentChunk, PromptResponse, RequestPermissionRequest, SessionUpdate,
    ToolCallContent, ToolCallStatus, ToolCallUpdate,
};
use serde::Serialize;
use serde_json::{Value, json};

/// Converts a session update of the harness into the name and data of a turn
/// event. Returns `None` for updates that are not reported. Strings longer
/// than `longest` bytes are cut.
pub fn of(update: SessionUpdate, longest: Option<usize>) -> Option<(&'static str, Value)> {
    // Tool input and output can be megabytes, such as a command's output.
    // The events are for people to read; the harness keeps the full text for
    // the model.
    let cut = |json| cut(json, longest);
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
                ("input", call.raw_input.map(cut)),
                (
                    "output",
                    call.raw_output
                        .or_else(|| failure(Some(call.status), Some(&call.content)))
                        .map(cut),
                ),
                ("content", content(&call.content, longest)),
                ("meta", call.meta.map(Value::Object).map(cut)),
            ]),
        )),
        SessionUpdate::ToolCallUpdate(update) => {
            Some(("tool.update", tool_update(update, longest)))
        }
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
fn tool_update(update: ToolCallUpdate, longest: Option<usize>) -> Value {
    let cut = |json| cut(json, longest);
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
        ("input", update.fields.raw_input.map(cut)),
        (
            "output",
            update
                .fields
                .raw_output
                .or_else(|| failure(update.fields.status, update.fields.content.as_deref()))
                .map(cut),
        ),
        (
            "content",
            content(update.fields.content.as_deref().unwrap_or(&[]), longest),
        ),
        ("meta", update.meta.map(Value::Object).map(cut)),
    ])
}

/// Returns what a tool call shows, one entry per piece of its content: text,
/// a diff, a terminal, or another block without its binary data. Every text is
/// cut to `longest`; once the entries reach `longest` bytes in all, the rest
/// are replaced by one `omitted` entry that counts them.
fn content(pieces: &[ToolCallContent], longest: Option<usize>) -> Option<Value> {
    let mut entries = Vec::new();
    let mut size = 0;
    for (shown, piece) in pieces.iter().enumerate() {
        if longest.is_some_and(|longest| size >= longest) {
            entries.push(json!({"type": "omitted", "count": pieces.len() - shown}));
            break;
        }
        let entry = cut(entry(piece), longest);
        size += entry.to_string().len();
        entries.push(entry);
    }
    (!entries.is_empty()).then(|| Value::Array(entries))
}

/// Returns an entry of a tool call's content.
fn entry(piece: &ToolCallContent) -> Value {
    match piece {
        ToolCallContent::Content(piece) => {
            let mut block = serde_json::to_value(&piece.content).unwrap_or(Value::Null);
            strip(&mut block);
            block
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

/// Removes the binary data and the extra fields of a content block, which
/// keeps its type and small fields such as the mime type and the URI.
fn strip(block: &mut Value) {
    if let Value::Object(fields) = block {
        fields
            .retain(|name, _| !matches!(name.as_str(), "data" | "blob" | "annotations" | "_meta"));
        fields.values_mut().for_each(strip);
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
pub fn requested(id: &str, request: &RequestPermissionRequest, longest: Option<usize>) -> Value {
    json!({
        "id": id,
        "tool_call": tool_update(request.tool_call.clone(), longest),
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

/// Truncates the strings in `json` that are longer than `longest` bytes, and
/// appends to each how many bytes were cut. `None` means no limit.
fn cut(json: Value, longest: Option<usize>) -> Value {
    let Some(longest) = longest else {
        return json;
    };
    match json {
        Value::String(text) if text.len() > longest => {
            let mut end = longest;
            while !text.is_char_boundary(end) {
                end -= 1;
            }
            let cut = text.len() - end;
            Value::String(format!("{}... [{cut} more bytes cut]", &text[..end]))
        }
        Value::Array(values) => Value::Array(
            values
                .into_iter()
                .map(|value| self::cut(value, Some(longest)))
                .collect(),
        ),
        Value::Object(fields) => Value::Object(
            fields
                .into_iter()
                .map(|(name, value)| (name, self::cut(value, Some(longest))))
                .collect(),
        ),
        other => other,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn update(json: Value) -> SessionUpdate {
        serde_json::from_value(json).expect("parse session update")
    }

    #[test]
    fn long_strings_are_cut() {
        assert_eq!(
            cut(json!("0123456789"), Some(4)),
            json!("0123... [6 more bytes cut]")
        );
        assert_eq!(cut(json!("0123"), Some(4)), json!("0123"));
        assert_eq!(cut(json!("0123456789"), None), json!("0123456789"));
        // At a character boundary.
        assert_eq!(
            cut(json!("가나다"), Some(4)),
            json!("가... [6 more bytes cut]")
        );
        assert_eq!(
            cut(
                json!({"a": ["0123456789", 7], "b": {"c": "0123456789"}}),
                Some(4)
            ),
            json!({
                "a": ["0123... [6 more bytes cut]", 7],
                "b": {"c": "0123... [6 more bytes cut]"},
            })
        );
    }

    #[test]
    fn message_and_thought_chunks_are_events() {
        let said = update(json!({
            "sessionUpdate": "agent_message_chunk",
            "content": {"type": "text", "text": "Hello"},
            "messageId": "m1",
        }));
        assert_eq!(
            of(said, None),
            Some((
                "message.delta",
                json!({"text": "Hello", "message_id": "m1"})
            ))
        );
        let thought = update(json!({
            "sessionUpdate": "agent_thought_chunk",
            "content": {"type": "text", "text": "Hm"},
        }));
        assert_eq!(
            of(thought, None),
            Some(("thought.delta", json!({"text": "Hm"})))
        );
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
            let made = of(update(dropped.clone()), None);
            assert!(made.is_none(), "of({dropped}) = {made:?}, want None");
        }
    }

    #[test]
    fn tool_calls_are_events_with_their_long_texts_cut() {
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
            of(call, Some(15)),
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
            of(update, Some(15)),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "completed",
                    "output": {"output": "012345678901234... [85 more bytes cut]", "exit_code": 0},
                })
            ))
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
            of(failed, None),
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
            of(ended, None),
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
            let made = of(update(kept.clone()), None).unwrap().1;
            assert_eq!(made["output"], kept["rawOutput"], "{kept}");
        }
    }

    #[test]
    fn the_content_of_a_tool_call_is_sent_and_cut() {
        let pieces = json!([
            {"type": "content", "content": {"type": "text", "text": "0123456789"}},
            {"type": "content", "content": {"type": "image", "data": "AAAA", "mimeType": "image/png", "uri": "file:///a.png"}},
            {"type": "diff", "path": "/a.txt", "oldText": "old", "newText": "0123456789"},
            {"type": "terminal", "terminalId": "term1"},
        ]);
        let call = update(json!({
            "sessionUpdate": "tool_call", "toolCallId": "t1", "title": "edit", "content": pieces,
        }));
        let made = of(call, None).unwrap().1;
        assert_eq!(
            made["content"],
            json!([
                {"type": "text", "text": "0123456789"},
                {"type": "image", "mimeType": "image/png", "uri": "file:///a.png"},
                {"type": "diff", "path": "/a.txt", "old_text": "old", "new_text": "0123456789"},
                {"type": "terminal", "terminal_id": "term1"},
            ])
        );
        // Texts are cut, and the entries after the limit are counted.
        let ended = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "content": pieces,
        }));
        let made = of(ended, Some(8)).unwrap().1;
        assert_eq!(
            made["content"],
            json!([
                {"type": "text", "text": "01234567... [2 more bytes cut]"},
                {"type": "omitted", "count": 3},
            ])
        );
        // An update without content does not have the field.
        let status = update(
            json!({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "completed"}),
        );
        assert!(of(status, None).unwrap().1.get("content").is_none());
    }

    #[test]
    fn the_context_is_an_event() {
        let usage = update(json!({
            "sessionUpdate": "usage_update", "used": 18342, "size": 258400,
            "cost": {"amount": 0.045, "currency": "USD"},
        }));
        assert_eq!(
            of(usage, None),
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
            of(plan, None),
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
        let note = format!("{}... [100 more bytes cut]", "x".repeat(100));
        assert_eq!(
            requested("3", &request, Some(100)),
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
