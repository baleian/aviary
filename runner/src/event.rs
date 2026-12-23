//! The data of a turn's events, made from what the harness sends over ACP.

use agent_client_protocol::v1::schema::{
    ContentBlock, ContentChunk, PermissionOption, PromptResponse, RequestPermissionRequest,
    SessionId, SessionUpdate, ToolCallContent, ToolCallUpdate, Usage,
};
use serde::Serialize;
use serde_json::{Value, json};

use crate::turn::{SAID, THOUGHT};

/// Converts a session update of the harness into the name and data of a turn
/// event. Returns `None` for updates that are not reported.
pub fn of(update: SessionUpdate) -> Option<(&'static str, Value)> {
    match update {
        SessionUpdate::AgentMessageChunk(chunk) => Some((SAID, delta(chunk))),
        SessionUpdate::AgentThoughtChunk(chunk) => Some((THOUGHT, delta(chunk))),
        SessionUpdate::ToolCall(call) => Some((
            "tool.call",
            object([
                ("id", Some(json!(call.tool_call_id.to_string()))),
                ("title", Some(json!(call.title))),
                ("kind", Some(json!(name(&call.kind)))),
                ("status", Some(json!(name(&call.status)))),
                ("input", call.raw_input),
                ("output", call.raw_output),
                (
                    "content",
                    (!call.content.is_empty()).then(|| content(&call.content)),
                ),
                (
                    "locations",
                    (!call.locations.is_empty()).then(|| json!(call.locations)),
                ),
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
            object([
                (
                    "entries",
                    Some(Value::Array(
                        plan.entries
                            .into_iter()
                            .map(|entry| {
                                object([
                                    ("content", Some(json!(entry.content))),
                                    ("priority", Some(json!(name(&entry.priority)))),
                                    ("status", Some(json!(name(&entry.status)))),
                                    ("meta", entry.meta.map(Value::Object)),
                                ])
                            })
                            .collect(),
                    )),
                ),
                ("meta", plan.meta.map(Value::Object)),
            ]),
        )),
        _ => None,
    }
}

/// Returns the data of a tool call update, which also describes the tool call
/// of an approval request. Only the fields that the harness sets are included.
pub fn tool_update(update: ToolCallUpdate) -> Value {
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
        ("output", update.fields.raw_output),
        ("content", update.fields.content.as_deref().map(content)),
        (
            "locations",
            update.fields.locations.map(|locations| json!(locations)),
        ),
        ("meta", update.meta.map(Value::Object)),
    ])
}

/// Returns what a tool call shows, one entry per piece of its content: a
/// content block as the harness sent it, a diff, or a terminal. The `_meta`
/// of a piece is its entry's `meta`.
fn content(pieces: &[ToolCallContent]) -> Value {
    Value::Array(pieces.iter().map(entry).collect())
}

/// Returns an entry of a tool call's content.
pub fn entry(piece: &ToolCallContent) -> Value {
    match piece {
        ToolCallContent::Content(piece) => {
            let mut block = serde_json::to_value(&piece.content).unwrap_or(Value::Null);
            if let (Value::Object(fields), Some(meta)) = (&mut block, &piece.meta) {
                fields.insert("meta".to_owned(), Value::Object(meta.clone()));
            }
            block
        }
        ToolCallContent::Diff(diff) => object([
            ("type", Some(json!("diff"))),
            ("path", Some(json!(diff.path))),
            ("old_text", diff.old_text.as_ref().map(|text| json!(text))),
            ("new_text", Some(json!(diff.new_text))),
            ("meta", diff.meta.clone().map(Value::Object)),
        ]),
        ToolCallContent::Terminal(terminal) => object([
            ("type", Some(json!("terminal"))),
            ("terminal_id", Some(json!(terminal.terminal_id.to_string()))),
            ("meta", terminal.meta.clone().map(Value::Object)),
        ]),
        // Content that a later version of ACP adds, as the harness sent it.
        other => serde_json::to_value(other).unwrap_or(Value::Null),
    }
}

/// Returns the data of a message or thought chunk: its text, or a content
/// block that is not text, such as an image, as the harness sent it.
fn delta(chunk: ContentChunk) -> Value {
    let (name, piece) = match chunk.content {
        ContentBlock::Text(content) => ("text", json!(content.text)),
        block => (
            "content",
            serde_json::to_value(&block).unwrap_or(Value::Null),
        ),
    };
    object([
        (name, Some(piece)),
        (
            "message_id",
            chunk
                .message_id
                .map(|message_id| json!(message_id.to_string())),
        ),
    ])
}
pub struct Permission {
    pub session_id: SessionId,
    pub tool: Value,
    pub options: Vec<PermissionOption>,
}

impl From<RequestPermissionRequest> for Permission {
    fn from(request: RequestPermissionRequest) -> Self {
        Self {
            session_id: request.session_id,
            tool: tool_update(request.tool_call),
            options: request.options,
        }
    }
}

/// Returns the data of an approval.requested event.
pub fn requested(id: &str, request: &Permission) -> Value {
    json!({
        "id": id,
        "tool_call": request.tool,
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

/// A request is cancelled if no choice reached the harness.
pub fn resolved(id: &str, option_id: Option<&str>) -> Value {
    let outcome = if option_id.is_some() {
        "selected"
    } else {
        "cancelled"
    };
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
    object([
        ("stop_reason", Some(json!(name(&outcome.stop_reason)))),
        ("usage", outcome.usage.map(usage)),
        ("context", context),
    ])
}

/// Returns the token usage of a turn, or of a response that no turn has.
pub fn usage(usage: Usage) -> Value {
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

#[cfg(test)]
mod tests {
    use super::*;

    fn update(json: Value) -> SessionUpdate {
        serde_json::from_value(json).expect("parse session update")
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
    fn message_chunks_that_are_not_text_are_events_with_their_blocks() {
        let picture = json!({"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png"});
        let said = update(json!({
            "sessionUpdate": "agent_message_chunk", "content": picture, "messageId": "m1",
        }));
        assert_eq!(
            of(said),
            Some((
                "message.delta",
                json!({"content": picture, "message_id": "m1"})
            ))
        );
        let link = json!({"type": "resource_link", "uri": "file:///home/workspace/a.csv", "name": "a.csv"});
        let thought = update(json!({"sessionUpdate": "agent_thought_chunk", "content": link}));
        assert_eq!(
            of(thought),
            Some(("thought.delta", json!({"content": link})))
        );
    }

    #[test]
    fn unreported_updates_are_dropped() {
        for dropped in [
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
    fn tool_calls_are_events_with_their_fields_whole() {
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

        let output = "0123456789".repeat(100_000);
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
    fn the_output_of_a_tool_call_is_its_raw_output() {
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
                    "content": [{"type": "text", "text": "the server refused"}],
                })
            ))
        );
        let ended = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1", "status": "failed", "content": said,
            "rawOutput": {"exit_code": 1},
        }));
        assert_eq!(
            of(ended),
            Some((
                "tool.update",
                json!({
                    "id": "t1", "status": "failed", "output": {"exit_code": 1},
                    "content": [{"type": "text", "text": "the server refused"}],
                })
            ))
        );
        // An update that empties the content says so.
        let emptied =
            update(json!({"sessionUpdate": "tool_call_update", "toolCallId": "t1", "content": []}));
        assert_eq!(of(emptied).unwrap().1["content"], json!([]));
    }

    #[test]
    fn the_locations_and_the_metas_of_a_tool_call_are_kept() {
        let call = update(json!({
            "sessionUpdate": "tool_call", "toolCallId": "t1", "title": "edit", "kind": "edit",
            "locations": [{"path": "/home/workspace/a.txt", "line": 3}],
            "content": [
                {"type": "content", "content": {"type": "text", "text": "x"}, "_meta": {"a": 1}},
                {"type": "diff", "path": "/a.txt", "newText": "y", "_meta": {"b": 2}},
                {"type": "terminal", "terminalId": "term1", "_meta": {"c": 3}},
            ],
        }));
        let made = of(call).unwrap().1;
        assert_eq!(
            made["locations"],
            json!([{"path": "/home/workspace/a.txt", "line": 3}])
        );
        assert_eq!(
            made["content"],
            json!([
                {"type": "text", "text": "x", "meta": {"a": 1}},
                {"type": "diff", "path": "/a.txt", "new_text": "y", "meta": {"b": 2}},
                {"type": "terminal", "terminal_id": "term1", "meta": {"c": 3}},
            ])
        );
        let moved = update(json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t1",
            "locations": [{"path": "/home/workspace/b.txt"}],
        }));
        assert_eq!(
            of(moved).unwrap().1["locations"],
            json!([{"path": "/home/workspace/b.txt"}])
        );
    }

    #[test]
    fn the_content_of_a_tool_call_is_sent_whole() {
        let pieces = json!([
            {"type": "content", "content": {"type": "text", "text": "0123456789".repeat(100_000)}},
            {"type": "content", "content": {
                "type": "image", "data": "AAAA", "mimeType": "image/png", "uri": "file:///a.png",
                "annotations": {"priority": 0.5}, "_meta": {"seen": true},
            }},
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
                {"type": "text", "text": "0123456789".repeat(100_000)},
                {
                    "type": "image", "data": "AAAA", "mimeType": "image/png", "uri": "file:///a.png",
                    "annotations": {"priority": 0.5}, "_meta": {"seen": true},
                },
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
                {"content": "read the notes", "priority": "high", "status": "completed", "_meta": {"a": 1}},
                {"content": "answer", "priority": "medium", "status": "pending"},
            ],
        }));
        assert_eq!(
            of(plan),
            Some((
                "plan.update",
                json!({"entries": [
                    {"content": "read the notes", "priority": "high", "status": "completed", "meta": {"a": 1}},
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
        assert_eq!(
            requested("3", &request.into()),
            json!({
                "id": "3",
                "tool_call": {
                    "id": "t1", "title": "rm -r build", "kind": "execute", "status": "pending",
                    "input": {"command": "rm -r build", "note": "x".repeat(200)},
                },
                "options": [
                    {"id": "a", "kind": "allow_always", "name": "Yes, and do not ask again"},
                    {"id": "b", "kind": "reject_once", "name": "No"},
                    {"id": "c", "kind": "reject_always", "name": "Never"},
                ],
            })
        );
        assert_eq!(
            resolved("3", Some("b")),
            json!({"id": "3", "outcome": "selected", "option_id": "b"})
        );
        assert_eq!(
            resolved("3", None),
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
