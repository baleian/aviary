//! ACP v2 acknowledges prompt insertion. Only the parent session's transition
//! back to idle completes foreground work. Terminal lifetimes are independent.

use std::collections::HashSet;
use std::sync::Mutex;

use agent_client_protocol::v1::schema as old;
use agent_client_protocol::v2::{ConnectionTo, Responder, schema as acp};
use agent_client_protocol::{ConnectTo, Error};
use serde::{Serialize, de::DeserializeOwned};

use super::{
    Agent, Arc, Client, ContentBlock, Failure, McpServer, MessageId, Ordering, Origin, PathBuf,
    PromptResponse, ProtocolVersion, Report, SessionId, SessionNotification, Value, dispatch, json,
    oneshot, remember,
};
use crate::turn::ReplyTo;

pub(super) async fn connect(
    io: impl ConnectTo<Client> + 'static,
    report: Arc<Report>,
    serve: impl AsyncFnOnce(ConnectionTo<Agent>) -> Result<(), Error>,
) -> Result<(), Error> {
    Client
        .v2()
        .on_receive_notification(
            {
                let report = report.clone();
                let mut updates = Updates::default();
                async move |notification: acp::UpdateSessionNotification, _| {
                    dispatch(updates.apply(&report, notification)?).await
                }
            },
            agent_client_protocol::on_receive_notification!(),
        )
        .on_receive_notification(
            {
                let runner = report.runner.clone();
                async move |_: acp::CancelRequestNotification, _| {
                    runner.withdraw_permissions();
                    Ok(())
                }
            },
            agent_client_protocol::on_receive_notification!(),
        )
        .on_receive_request(
            async move |request: acp::RequestPermissionRequest, responder, _| {
                dispatch(permission(&report, request, responder)?).await
            },
            agent_client_protocol::on_receive_request!(),
        )
        .connect_with(io, serve)
        .await
}

// Both schemas use the same wire representation for content blocks, usage,
// subagent updates and permission choices.
fn convert<T: DeserializeOwned>(value: impl Serialize) -> Result<T, Error> {
    serde_json::to_value(value)
        .and_then(serde_json::from_value)
        .map_err(Error::into_internal_error)
}

pub(super) async fn open(
    peer: &ConnectionTo<Agent>,
    session: Option<SessionId>,
    cwd: PathBuf,
    drawing: Option<McpServer>,
    servers: &[crate::mcp::Server],
    report: &Arc<Report>,
) -> Result<(SessionId, Vec<Value>), Failure> {
    let initialized = peer
        .send_request(acp::InitializeRequest::new(
            ProtocolVersion::V2,
            acp::Implementation::new("aviary", env!("CARGO_PKG_VERSION")),
        ))
        .block_task()
        .await
        .map_err(Failure::answered)?;
    if initialized.protocol_version != ProtocolVersion::V2
        || initialized.capabilities.session.is_none()
    {
        return Err(Failure::harness(
            "The harness did not select ACP v2 sessions.",
        ));
    }
    let takes = initialized
        .capabilities
        .session
        .unwrap()
        .mcp
        .unwrap_or_default();
    let mut mcp = Vec::new();
    let mut unsupported = Vec::new();
    let caps = old::McpCapabilities::new().http(takes.http.is_some());
    for server in servers {
        if let Some(s) = server
            .given(&caps)
            .filter(|_| server.transport != "stdio" || takes.stdio.is_some())
        {
            mcp.push(s);
        } else {
            unsupported
                .push(json!({"id":server.id,"name":server.name,"transport":server.transport}));
        }
    }
    mcp.extend(drawing);
    let mut list = Vec::new();
    for mut server in mcp {
        // V2 requires an absolute executable. Preserve PATH lookup inside
        // the harness, including any environment supplied for this server.
        if let McpServer::Stdio(stdio) = &mut server
            && !stdio.command.is_absolute()
        {
            let program = stdio.command.to_string_lossy().into_owned();
            if program.contains('=') {
                return Err(Failure::harness(
                    "Use an absolute MCP command path for names containing '='.",
                ));
            }
            stdio.command = "/usr/bin/env".into();
            stdio.args.splice(..0, ["--".into(), program]);
        }
        let mut value = json!(server);
        if value.get("type").is_none() {
            value["type"] = json!("stdio");
        }
        list.push(convert(value).map_err(Failure::answered)?);
    }
    if let Some(id) = session {
        let _ = report.parent.set(id.clone());
        // No replay cursor. The Supervisor already owns the confirmed history.
        peer.send_request(acp::ResumeSessionRequest::new(id.0.clone(), cwd).mcp_servers(list))
            .block_task()
            .await
            .map_err(Failure::forgotten)?;
        return Ok((id, unsupported));
    }
    let (send, recv) = oneshot::channel();
    let parent = report.clone();
    peer.prepare_request(acp::NewSessionRequest::new(cwd).mcp_servers(list))
        .on_receiving_result(async move |result| {
            if let Ok(opened) = &result {
                let _ = parent
                    .parent
                    .set(SessionId::new(opened.session_id.0.clone()));
            }
            let _ = send.send(result);
            Ok(())
        })
        .map_err(Failure::answered)?;
    let id = SessionId::new(
        recv.await
            .map_err(Failure::harness)?
            .map_err(Failure::answered)?
            .session_id
            .0,
    );
    remember(&id)?;
    Ok((id, unsupported))
}

type Completion = oneshot::Sender<Result<PromptResponse, Failure>>;

#[derive(Default)]
pub(super) struct Prompt(Mutex<Parent>);

#[derive(Default)]
struct Parent {
    running: bool,
    pending: Option<Completion>,
    message: Option<acp::MessageId>,
}

impl Parent {
    // A session can run on its own between sending a prompt and inserting it.
    // Insertion can also join an already running session.
    fn inserted(&mut self, report: &Report, id: acp::MessageId) {
        if self.pending.is_some() && self.message.is_none() {
            self.message = Some(id);
            report.in_prompt.store(self.running, Ordering::Release);
        }
    }
}

pub(super) async fn prompt(
    peer: &ConnectionTo<Agent>,
    session: &SessionId,
    blocks: Vec<ContentBlock>,
    report: &Arc<Report>,
    done: Completion,
) -> Result<(), Failure> {
    let request = acp::PromptRequest::new(
        session.0.clone(),
        convert(blocks).map_err(Failure::answered)?,
    );
    {
        let mut parent = report.prompt.0.lock().unwrap();
        parent.pending = Some(done);
        parent.message = None;
    }
    // The echo and ACK can arrive in either order. Even an early idle
    // does not complete the turn until the insertion ID is confirmed.
    let (send, recv) = oneshot::channel();
    let report = report.clone();
    peer.prepare_request(request)
        .on_receiving_result(async move |result| {
            let mut parent = report.prompt.0.lock().unwrap();
            let accepted = result.map_err(Failure::answered).and_then(|ack| {
                if parent
                    .message
                    .as_ref()
                    .is_some_and(|id| id != &ack.message_id)
                {
                    return Err(Failure::harness(
                        "The harness confirmed a different prompt.",
                    ));
                }
                parent.inserted(&report, ack.message_id);
                Ok(())
            });
            if accepted.is_err() {
                parent.pending = None;
                report.in_prompt.store(false, Ordering::Release);
            }
            let _ = send.send(accepted);
            Ok(())
        })
        .map_err(Failure::answered)?;
    recv.await.map_err(Failure::harness)??;
    Ok(())
}

fn settle(idle: acp::IdleStateUpdate) -> Result<PromptResponse, Failure> {
    let reason = match idle.stop_reason {
        Some(acp::StopReason::Error(reason)) => {
            return Err(match reason.error {
                Some(e) => Failure {
                    data: e.data,
                    ..Failure::harness(e.message)
                },
                None => Failure::harness("The harness failed to finish the prompt."),
            });
        }
        Some(reason) => convert(&json!(reason)["stopReason"]).map_err(Failure::answered)?,
        None => old::StopReason::EndTurn,
    };
    let mut outcome = PromptResponse::new(reason);
    outcome.usage = convert(idle.usage).map_err(Failure::answered)?;
    Ok(outcome)
}

fn tool_patch(mut tool: acp::ToolCallUpdate) -> Result<Value, Error> {
    use acp::ToolCallStatus as Status;
    match tool.status.value() {
        Some(Status::Cancelled) => tool = tool.status(Status::Failed),
        Some(Status::Paused) => tool = tool.status(Status::InProgress),
        _ => {}
    }
    // V1 silently discards v2 diffs. Keep the authoritative changes and
    // optional git patch, flattening only the common display blocks.
    let pieces = std::mem::take(&mut tool.content);
    let mut data = crate::event::tool_update(convert(tool)?);
    if let Some(pieces) = pieces.take() {
        let mut content = Vec::with_capacity(pieces.len());
        for piece in pieces {
            content.push(match piece {
                acp::ToolCallContent::Content(_) | acp::ToolCallContent::Terminal(_) => {
                    crate::event::entry(&convert(piece)?)
                }
                _ => json!(piece),
            });
        }
        data["content"] = Value::Array(content);
    }
    Ok(data)
}

fn permission(
    report: &Report,
    request: acp::RequestPermissionRequest,
    to: Responder<acp::RequestPermissionResponse>,
) -> Result<bool, Error> {
    let session = SessionId::new(request.session_id.0);
    let origin = report.origin(&session);
    let mut tool = match request.subject {
        Some(acp::RequestPermissionSubject::ToolCall(subject)) => tool_patch(subject.tool_call)?,
        Some(acp::RequestPermissionSubject::Command(cmd)) => {
            let id = cmd
                .tool_call_id
                .as_ref()
                .map(|id| id.0.as_ref())
                .unwrap_or("command");
            json!({"id":id,"kind":"execute","input":cmd})
        }
        _ => {
            // An unsupported subject must never become a generic allow button.
            to.respond(acp::RequestPermissionResponse::new(
                acp::RequestPermissionOutcome::Cancelled(acp::CancelledPermissionOutcome::new()),
            ))?;
            return Ok(true);
        }
    };
    if tool["title"].is_null() {
        tool["title"] = json!(request.title);
    }
    let question = crate::event::Permission {
        session_id: session,
        tool,
        options: convert(request.options)?,
    };
    report
        .runner
        .request_approval(question, ReplyTo::V2(to), &report.titles, origin)
}

#[derive(Default)]
struct Updates {
    follow_up: Option<MessageId>,
    tools: HashSet<acp::ToolCallId>,
}

impl Updates {
    fn apply(
        &mut self,
        report: &Report,
        notification: acp::UpdateSessionNotification,
    ) -> Result<bool, Error> {
        use acp::SessionUpdate as U;
        // As in v1. An agent can repeat its state, which is no more work.
        if !matches!(
            notification.update,
            U::AvailableCommandsUpdate(_)
                | U::ConfigOptionUpdate(_)
                | U::Notice(_)
                | U::SessionInfoUpdate(_)
                | U::StateUpdate(_)
                | U::UsageUpdate(_)
        ) {
            report.runner.progressed();
        }
        let session = SessionId::new(notification.session_id.0);
        let parent = report.parent.get() == Some(&session);
        let foreground = report.origin(&session) == Origin::Prompt;
        let update = match notification.update {
            U::TerminalUpdate(update) => {
                return Ok(report.runner.terminal(&session, update, false, foreground));
            }
            U::TerminalOutputChunk(chunk) => {
                let update = acp::TerminalUpdate::new(chunk.terminal_id)
                    .output(acp::TerminalOutput::new(chunk.data));
                return Ok(report.runner.terminal(&session, update, true, foreground));
            }
            U::UserMessage(message) if parent => {
                report
                    .prompt
                    .0
                    .lock()
                    .unwrap()
                    .inserted(report, message.message_id);
                return Ok(true);
            }
            U::UserMessageChunk(chunk) if parent => {
                report
                    .prompt
                    .0
                    .lock()
                    .unwrap()
                    .inserted(report, chunk.message_id);
                return Ok(true);
            }
            U::StateUpdate(state) => {
                if !report.runner.background(&session, &state) {
                    return Ok(false);
                }
                if parent {
                    let mut p = report.prompt.0.lock().unwrap();
                    match state {
                        acp::StateUpdate::Idle(idle) if p.running => {
                            p.running = false;
                            let reason = idle.stop_reason.as_ref();
                            // A turn that joined the response has the usage.
                            let usage = if report.in_prompt.load(Ordering::Acquire) {
                                None
                            } else {
                                convert(&idle.usage)?
                            };
                            if !report.runner.parent_idle(&session, reason, usage) {
                                return Ok(false);
                            }
                            if report.in_prompt.swap(false, Ordering::AcqRel) {
                                self.tools.clear();
                                if let Some(done) = p.pending.take() {
                                    let _ = done.send(settle(idle));
                                }
                            }
                        }
                        acp::StateUpdate::Running(_) | acp::StateUpdate::RequiresAction(_)
                            if !p.running =>
                        {
                            p.running = true;
                            if p.pending.is_some() && p.message.is_some() {
                                report.in_prompt.store(true, Ordering::Release);
                            } else {
                                return Ok(report.runner.parent_running(&session));
                            }
                        }
                        _ => {}
                    }
                }
                return Ok(true);
            }
            U::ToolCallUpdate(tool) => {
                if let Some(pieces) = tool.content.value() {
                    for piece in pieces {
                        if let acp::ToolCallContent::Terminal(link) = piece
                            && !report.runner.link_terminal(
                                &session,
                                &link.terminal_id,
                                &tool.tool_call_id,
                            )
                        {
                            return Ok(false);
                        }
                    }
                }
                let first = foreground && self.tools.insert(tool.tool_call_id.clone());
                let data = tool_patch(tool)?;
                return Ok(report.publish(
                    &session,
                    foreground,
                    if first { "tool.call" } else { "tool.update" },
                    data,
                ));
            }
            U::PlanUpdate(plan) => {
                let acp::PlanUpdateContent::Items(items) = plan.plan else {
                    return Ok(true);
                };
                old::SessionUpdate::Plan(old::Plan::new(convert(items.entries)?))
            }
            U::AgentMessageChunk(_)
            | U::AgentThoughtChunk(_)
            | U::UsageUpdate(_)
            | U::SessionInfoUpdate(_)
            | U::SubagentUpdate(_)
            | U::SessionMessage(_)
            | U::SessionMessageChunk(_)
            | U::Notice(_) => convert(notification.update)?,
            _ => return Ok(true),
        };
        Ok(report.update(
            SessionNotification::new(session, update),
            &mut self.follow_up,
        ))
    }
}
