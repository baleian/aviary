//! Tests of the surfaces that the agent draws with show, the tool of the
//! runner's MCP server, which the fake harness starts and calls.

mod support;

use serde_json::{Value, json};
use support::{
    Event, Home, PATIENCE, Session, ending, names, on, open_call, owner, prompt, refused, runner,
    said, start, status, stop,
};
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::net::UnixStream;

/// A draft that a person answers on, in A2UI Express.
const DRAFT: &str = r#"<a2ui>
surface("mail")
$/body = "Hi"
root = Column([TextField("Body", $/body), Button(Text("Send"), action=Event("send", {body: $/body}))])
</a2ui>"#;

fn data(events: &[Event], name: &str) -> Vec<Value> {
    events
        .iter()
        .filter(|event| event.name == name)
        .map(|event| event.data.clone())
        .collect()
}

/// Returns the call's result, which the fake harness says, as JSON.
fn answered(events: &[Event]) -> Value {
    serde_json::from_str(&said(events)).unwrap_or_else(|_| json!(said(events)))
}

async fn reply(call: UnixStream) -> Value {
    let mut line = String::new();
    tokio::time::timeout(PATIENCE, BufReader::new(call).read_line(&mut line))
        .await
        .unwrap()
        .unwrap();
    serde_json::from_str(&line).unwrap()
}

/// Starts a turn in which the agent draws.
async fn drawing(runner: &Session, id: u64, text: &str) -> Value {
    let turn = json!({"prompt": prompt(text), "surfaces": true});
    runner.turn_with(id, turn).await
}

/// Runs a turn in which the agent draws, or not, to its end, and returns its
/// events.
async fn run(runner: &Session, id: u64, text: &str, surfaces: bool) -> Vec<Event> {
    let turn = json!({"prompt": prompt(text), "surfaces": surfaces});
    let execution = runner.turn_with(id, turn).await;
    runner.events(&execution).await
}

#[tokio::test(flavor = "multi_thread")]
async fn output_limit_during_startup_survives_stop_and_adoption() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let input = json!({
        "prompt": prompt("say too late"), "surfaces": true,
        "environment": {"FAKE_HARNESS_START_MS": "60000"},
        "output_limit": {"events": 2, "bytes": 256},
    });
    let mut execution = runner.turn_with(1, input).await;
    let result = reply(open_call(&runner, json!({"ui":DRAFT})).await).await;
    assert!(
        result["error"].as_str().unwrap().contains("output limit"),
        "{result}"
    );
    for command in ["stop", "inspect", "stop", "adopt", "stop"] {
        if command == "adopt" {
            execution["owner"] = owner(1, 2);
        }
        let seen = status(&runner, on(command, &execution)).await;
        assert!(
            matches!(seen["state"].as_str(), Some("stopping" | "finished")),
            "{command}: {seen}"
        );
    }
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["failed"]);
    assert_eq!(events[0].data["reason"], "output_limit");
    let stopped = status(&runner, stop(&execution)).await;
    assert_eq!(stopped["state"], "finished");
    assert_eq!(stopped["through"], 1);
    assert_eq!(said(&runner.run(2, "say next").await), "next");
}

#[tokio::test(flavor = "multi_thread")]
async fn show_reports_belong_to_the_turn_that_made_them() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let mut script = Vec::new();
    for (id, status) in [
        ("done", "completed"),
        ("bad", "failed"),
        ("open", "in_progress"),
    ] {
        let call = json!({
            "sessionUpdate": "tool_call", "toolCallId": id, "title": "aviary: show",
            "status": "in_progress", "rawInput": {"ui": id},
        });
        let end = json!({
            "sessionUpdate": "tool_call_update", "toolCallId": id,
            "status": status, "rawOutput": {"output": id},
        });
        script.push(format!("update {call} ; update {end}"));
    }
    let events = run(&runner, 1, &script.join(" ; "), true).await;
    assert!(data(&events, "tool.update").is_empty());
    let failed = data(&events, "tool.call");
    assert_eq!(failed.len(), 1);
    assert_eq!(failed[0]["input"]["ui"], "bad");
    assert_eq!(failed[0]["output"]["output"], "bad");
    let next = ["done", "bad", "open"].map(|id| {
        let call = json!({"sessionUpdate": "tool_call", "toolCallId": id, "title": "ls"});
        format!("update {call}")
    });
    let events = run(&runner, 2, &next.join(" ; "), true).await;
    let calls = data(&events, "tool.call");
    assert_eq!(
        calls.iter().map(|c| &c["id"]).collect::<Vec<_>>(),
        ["done", "bad", "open"]
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn unfinished_show_calls_cannot_grow_without_limit() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let calls = ["a", "b"].map(|id| {
        let call = json!({
            "sessionUpdate": "tool_call", "toolCallId": id, "title": "aviary: show",
            "rawInput": {"ui": "x".repeat(3000)},
        });
        format!("update {call}")
    });
    let input = json!({
        "prompt": prompt(&format!("say before ; {}", calls.join(" ; "))),
        "surfaces": true, "batch_milliseconds": 60000,
        "output_limit": {"events": 32, "bytes": 4096}
    });
    let execution = runner.turn_with(1, input).await;
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["started", "message.delta", "failed"]);
    assert_eq!(said(&events), "before");
    assert_eq!(events[2].data["reason"], "output_limit");
}

#[tokio::test(flavor = "multi_thread")]
async fn output_limit_never_draws_a_question_without_its_wait() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let call = json!({"ui":DRAFT,"waits":"mail"});
    let input = json!({"prompt":prompt(&format!("show {call}")), "surfaces":true,
        "output_limit":{"events":4,"bytes":4096}});
    let execution = runner.turn_with(1, input).await;
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["started", "failed"]);
    assert_eq!(events[1].data["reason"], "output_limit");
}

#[tokio::test(flavor = "multi_thread")]
async fn output_limit_cancels_a_surface_instead_of_delivering_an_unrecordable_reply() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let call = json!({"ui":DRAFT,"waits":"mail"});
    let input = json!({"prompt":prompt(&format!("show {call}")), "surfaces":true,
        "output_limit":{"events":64,"bytes":4096}});
    let execution = runner.turn_with(1, input).await;
    let mut following = runner.replay(&execution, 0).await;
    following.until("surface.waiting").await;
    runner
        .answer_surface(&execution, "1", json!({"text":"x".repeat(4096)}))
        .await;
    let tail = following.rest().await;
    assert_eq!(names(&tail), ["surface.cancelled", "failed"]);
    assert_eq!(tail[0].data, json!({"id":"mail","request":"1"}));
    assert_eq!(tail[1].data["reason"], "output_limit");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_of_show_draws_surfaces_and_is_not_a_tool_call() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    assert_eq!(said(&run(&runner, 1, "tools", true).await), "show");

    let call = json!({"ui": "<a2ui>\nsurface(\"figures\")\nroot = Stat(\"Runs\", 3)\n</a2ui>"});
    let events = run(&runner, 2, &format!("show {call} ; tool ls"), true).await;
    // What the agent wrote, as A2UI.
    assert_eq!(
        data(&events, "surface.update"),
        [
            json!({"id": "figures", "message": {"version": "1.0", "createSurface": {
                "surfaceId": "figures", "catalogId": "urn:aviary:a2ui:v1",
                "components": [{"id": "root", "component": "Stat", "label": "Runs", "value": 3}],
            }}})
        ]
    );
    assert!(said(&events).starts_with("Shown."), "{}", said(&events));
    // The call of show is reported as what it drew, and not as a tool call.
    let calls: Vec<Value> = data(&events, "tool.call")
        .into_iter()
        .map(|call| call["title"].clone())
        .collect();
    assert_eq!(calls, ["ls"]);
    assert_eq!(data(&events, "tool.update").len(), 1);
}

#[tokio::test(flavor = "multi_thread")]
async fn the_agent_is_told_what_is_wrong_with_what_it_draws() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let nowhere = json!({"ui": "<a2ui>\nsurface(\"nowhere\", update=true)\n$/x = 1\n</a2ui>"});
    let events = run(&runner, 1, &format!("show {nowhere}"), true).await;
    assert!(!names(&events).contains(&"surface.update"));
    let error = said(&events);
    assert!(
        error.starts_with("error: this turn has no surface \"nowhere\"."),
        "{error}"
    );
    // A call that failed is reported, with what went wrong.
    let failed = &data(&events, "tool.call")[0];
    assert_eq!(failed["status"], "failed");
    assert_eq!(
        failed["mcp"],
        json!({"server": "aviary", "slug": "aviary", "tool": "show"})
    );
    assert_eq!(failed["output"]["output"], error);

    let wrong = json!({"messages": []});
    let events = run(&runner, 2, &format!("show {wrong}"), true).await;
    assert_eq!(
        said(&events),
        "error: unknown field `messages`, expected `ui` or `waits`"
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn without_a_title_from_the_image_a_call_of_show_is_a_tool_call() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": "<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"});
    let events = run(&runner, 1, &format!("show {call}"), true).await;
    assert_eq!(data(&events, "surface.update").len(), 1);
    assert_eq!(data(&events, "tool.call")[0]["title"], "show");
}

#[tokio::test(flavor = "multi_thread")]
async fn only_a_harness_that_draws_has_the_server_and_the_skill() {
    let home = Home::new();
    let skills = home.path().join("harness-skills");
    let skill = skills.join("aviary-a2ui/SKILL.md");
    let read = home.path().join(".aviary/skills/aviary-a2ui/SKILL.md");
    let mut command = runner(&home);
    command.env("AVIARY_SKILLS_DIR", &skills);
    let runner = start(command).await;
    // The fake harness numbers tool calls per process.
    let call = |events: &[Event]| data(events, "tool.call")[0]["id"].clone();

    // A turn in which the agent does not draw, as one that does not say.
    let unsaid = runner.run(1, "tools ; tool a").await;
    assert_eq!(said(&unsaid), "error: no MCP server of the runner");
    assert!(!skill.exists() && !read.exists());
    let still = run(&runner, 2, "tool b", false).await;
    assert_eq!(call(&still), "call-2");

    // A turn in which it draws: a new harness, which has both and resumes
    // the session.
    let drawing = run(&runner, 3, "tools ; tool c ; say , ; recall", true).await;
    assert_eq!(call(&drawing), "call-1");
    assert_eq!(said(&drawing), "show,tools ; tool a\ntool b");
    assert!(skill.is_file() && read.is_file());
    let shown = std::fs::read_to_string(&skill).unwrap();
    assert!(
        shown.contains("A turn creates at most 32 surfaces"),
        "{shown}"
    );

    // And not again.
    let not = run(&runner, 4, "tools ; mcp", false).await;
    assert_eq!(said(&not), "error: no MCP server of the runnernone");
    assert!(!skill.exists() && !read.exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_after_its_turn_draws_nothing() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    assert_eq!(said(&run(&runner, 1, "say hi", true).await), "hi");
    let ui = json!({"ui": "<a2ui>\nsurface(\"late\")\nroot = Text(\"Hi\")\n</a2ui>"});
    assert_eq!(
        reply(open_call(&runner, ui).await).await,
        json!({"error": "No turn is running."})
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_that_does_not_draw_takes_no_call() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner
        .turn_with(1, json!({"prompt": prompt("sleep 2000")}))
        .await;
    let ui = json!({"ui": "<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"});
    assert_eq!(
        reply(open_call(&runner, ui).await).await,
        json!({"error": "The agent draws no surfaces in this turn."})
    );
    runner.cancel(&execution).await;
    assert!(!names(&runner.events(&execution).await).contains(&"surface.update"));
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_does_not_stall_while_a_person_can_answer_on_a_surface() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let script = format!("sleep 300 ; show {call} ; sleep 60000");
    let input = json!({"prompt": prompt(&script), "surfaces": true, "sample_milliseconds": 10});
    let turn = runner.turn_with(1, input).await;
    let mut log = runner.replay(&turn, 0).await;
    log.until("surface.waiting").await;
    tokio::time::sleep(std::time::Duration::from_millis(500)).await;
    assert!(runner.stalled(&turn).await < 100);
    runner
        .answer_surface(&turn, "1", json!({"text": "Send"}))
        .await;
    runner.stalls(&turn, 300).await;
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_that_waits_returns_the_answer_of_a_person() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let execution = drawing(&runner, 1, &format!("show {call}")).await;
    let mut following = runner.replay(&execution, 0).await;
    let waiting = following.until("surface.waiting").await;
    assert_eq!(waiting.data, json!({"id": "mail", "request": "1"}));

    // Answers to other requests and turns are not taken.
    let other = json!({"text": "No"});
    runner.answer_surface(&execution, "2", other.clone()).await;
    let mut wrong = execution.clone();
    wrong["owner"] = owner(2, 1);
    refused(
        &runner,
        json!({"answer_surface":{"execution":wrong,"request":"1","reply":other}}),
        "execution_missing",
    )
    .await;
    let action = json!({"name": "send", "context": {"body": "Hi, Kim"}});
    let answer = json!({"text": "Send", "action": action, "data": {"body": "Hi, Kim"}});
    runner.answer_surface(&execution, "1", answer).await;
    // Only the first answer counts.
    runner.answer_surface(&execution, "1", other).await;
    let rest = following.rest().await;
    assert_eq!(
        data(&rest, "surface.answered"),
        [json!({
            "id": "mail", "request": "1", "text": "Send", "action": action,
            "data": {"body": "Hi, Kim"},
        })]
    );
    // The agent gets what the person said, without the data.
    assert_eq!(answered(&rest), json!({"text": "Send", "action": action}));
    assert_eq!(ending(&rest).data["stop_reason"], "end_turn");

    // What a person writes is an answer too.
    let execution = drawing(&runner, 2, &format!("show {call}")).await;
    let mut following = runner.replay(&execution, 0).await;
    following.until("surface.waiting").await;
    runner
        .answer_surface(&execution, "1", json!({"text": "Mention the call"}))
        .await;
    let rest = following.rest().await;
    assert_eq!(answered(&rest), json!({"text": "Mention the call"}));
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_waits_only_on_a_surface_of_its_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": "<a2ui>\nsurface(\"a\")\nroot = Text(\"Hi\")\n</a2ui>", "waits": "b"});
    let events = run(&runner, 1, &format!("show {call}"), true).await;
    assert_eq!(
        said(&events),
        "error: waits: this turn has no surface \"b\""
    );
    assert!(!names(&events).contains(&"surface.update"));
}

#[tokio::test(flavor = "multi_thread")]
async fn waits_are_numbered_with_the_approval_requests() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let execution = drawing(&runner, 1, &format!("ask ; show {call}")).await;
    let mut following = runner.replay(&execution, 0).await;
    let asked = following.until("approval.requested").await;
    assert_eq!(asked.data["id"], "1");
    runner.answer(&execution, "1", "once").await;
    let waiting = following.until("surface.waiting").await;
    assert_eq!(waiting.data["request"], "2");
    runner
        .answer_surface(&execution, "2", json!({"text": "Fine"}))
        .await;
    // The ACP approval text can arrive on either side of the MCP call.
    following.rest().await;
    let all = runner.replay(&execution, 0).await.rest().await;
    assert_eq!(said(&all), r#"once{"text":"Fine"}"#);
}

#[tokio::test(flavor = "multi_thread")]
async fn stopping_the_turn_ends_its_wait() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    // A harness goes on after a call that failed, and may learn only then
    // that its turn is stopped: the call's result and the cancellation reach
    // it by different ways.
    let execution = drawing(&runner, 1, &format!("show {call} ; sleep 5000")).await;
    let mut following = runner.replay(&execution, 0).await;
    following.until("surface.waiting").await;
    runner.cancel(&execution).await;
    let rest = following.rest().await;
    assert_eq!(
        data(&rest, "surface.cancelled"),
        [json!({"id": "mail", "request": "1"})]
    );
    assert!(
        said(&rest).starts_with("error: The turn was stopped."),
        "{}",
        said(&rest)
    );
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_that_the_harness_cancels_ends_its_wait() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let events = run(&runner, 1, &format!("giveup 300 {call}"), true).await;
    assert_eq!(said(&events), "gave up");
    assert_eq!(
        data(&events, "surface.cancelled"),
        [json!({"id": "mail", "request": "1"})]
    );
    let at = |name: &str| names(&events).iter().position(|named| *named == name);
    assert!(
        at("surface.waiting") < at("surface.cancelled"),
        "{:?}",
        names(&events)
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn disconnect_and_turn_end_cancel_a_wait_once_in_either_order() {
    for (script, disconnect, terminal) in [
        ("ask", true, "finished"),
        ("ask", false, "finished"),
        ("ask ; fail broken", false, "failed"),
    ] {
        let home = Home::new();
        let runner = start(runner(&home)).await;
        let execution = drawing(&runner, 1, script).await;
        let mut events = runner.replay(&execution, 0).await;
        events.until("approval.requested").await;
        let call = open_call(&runner, json!({"ui": DRAFT, "waits": "mail"})).await;
        let waiting = events.until("surface.waiting").await;
        assert_eq!(waiting.data, json!({"id": "mail", "request": "2"}));
        if disconnect {
            drop(call);
            assert_eq!(events.next().await.unwrap().name, "surface.cancelled");
            runner.answer(&execution, "1", "once").await;
        } else {
            runner.answer(&execution, "1", "once").await;
            assert_eq!(reply(call).await, json!({"error": "The turn has ended."}));
        }
        let rest = events.rest().await;
        assert_eq!(ending(&rest).name, terminal);
        runner
            .answer_surface(&execution, "2", json!({"text": "late"}))
            .await;
        let replay = runner.replay(&execution, waiting.seq).await.rest().await;
        assert_eq!(data(&replay, "surface.cancelled"), [waiting.data]);
        assert!(data(&replay, "surface.answered").is_empty());
        assert_eq!(ending(&replay), ending(&rest));
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn a_stopping_turn_takes_no_new_requests() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let execution = drawing(&runner, 1, &format!("deaf ; ask ; ask ; show {call}")).await;
    let mut events = runner.replay(&execution, 0).await;
    events.until("approval.requested").await;
    runner.cancel(&execution).await;
    let rest = events.rest().await;
    assert_eq!(
        data(&rest, "approval.resolved"),
        [json!({"id": "1", "outcome": "cancelled"})]
    );
    assert!(data(&rest, "approval.requested").is_empty());
    assert!(data(&rest, "surface.waiting").is_empty());
    assert_eq!(
        said(&rest),
        "cancelledcancellederror: The turn is not taking requests."
    );
    assert_eq!(ending(&rest).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn cancellation_and_answers_settle_each_request_once() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = drawing(&runner, 1, "ask 2").await;
    let mut events = runner.replay(&execution, 0).await;
    events.until("approval.requested").await;
    events.until("approval.requested").await;
    let call = open_call(&runner, json!({"ui": DRAFT, "waits": "mail"})).await;
    let waiting = events.until("surface.waiting").await;
    tokio::join!(
        runner.cancel(&execution),
        runner.answer(&execution, "1", "once"),
        runner.answer_surface(&execution, "3", json!({"text": "ok"})),
    );
    let rest = events.rest().await;
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");
    let approvals = data(&rest, "approval.resolved");
    assert_eq!(approvals.len(), 2, "{rest:?}");
    assert_eq!(approvals[1], json!({"id": "2", "outcome": "cancelled"}));
    let selected = json!({"id": "1", "outcome": "selected", "option_id": "once"});
    let cancelled = json!({"id": "1", "outcome": "cancelled"});
    assert!(approvals[0] == selected || approvals[0] == cancelled);
    let answers = data(&rest, "surface.answered");
    let cancellations = data(&rest, "surface.cancelled");
    assert_eq!(answers.len() + cancellations.len(), 1, "{rest:?}");
    if answers.is_empty() {
        assert_eq!(cancellations, [waiting.data]);
        assert_eq!(reply(call).await, json!({"error": "The turn was stopped."}));
    } else {
        assert_eq!(
            answers,
            [json!({"id": "mail", "request": "3", "text": "ok"})]
        );
        assert_eq!(reply(call).await, json!({"text": r#"{"text":"ok"}"#}));
    }
    assert_eq!(
        runner.replay(&execution, waiting.seq).await.rest().await,
        rest
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_waits_on_one_surface_at_a_time() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let execution = drawing(&runner, 1, &format!("show {call}")).await;
    let mut following = runner.replay(&execution, 0).await;
    following.until("surface.waiting").await;
    // Another call that waits, as from a harness that calls tools in
    // parallel.
    let update = json!({"ui": "<a2ui>\nsurface(\"mail\", update=true)\n$/body = \"Hi\"\n</a2ui>", "waits": "mail"});
    assert_eq!(
        reply(open_call(&runner, update).await).await,
        json!({"error": "A call already waits on surface \"mail\": a turn waits on one surface at a time."})
    );
    runner
        .answer_surface(&execution, "1", json!({"text": "Ok"}))
        .await;
    following.rest().await;
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_left_while_a_call_waits_tells_the_request() {
    let home = Home::new();
    let first = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let execution = drawing(&first, 1, &format!("show {call}")).await;
    first
        .replay(&execution, 0)
        .await
        .until("surface.waiting")
        .await;
    drop(first);
    let again = start(runner(&home)).await;
    let events = run(&again, 2, "say hi", true).await;
    assert_eq!(
        events[0].data["before"],
        json!({"turn": owner(1,1)["turn_id"], "left": true, "waiting": "1"})
    );
}

/// For a message that reports what a person did on a surface of an earlier
/// turn, the prompt has the A2UI message that tells an agent of the action
/// after the text, without the surface's data.
#[tokio::test(flavor = "multi_thread")]
async fn the_action_of_a_message_follows_its_text() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let action = json!({
        "surface": "churn", "name": "win_back",
        "context": {"segment": "trial"}, "data": {"rows": [1, 2]},
    });
    let start = json!({"prompt": prompt("texts"), "action": action});
    let execution = runner.turn_with(1, start).await;
    let blocks = said(&runner.events(&execution).await);
    let (text, told) = blocks.split_once('\n').expect("two blocks");
    assert_eq!(text, "texts");
    assert_eq!(
        serde_json::from_str::<Value>(told).unwrap(),
        json!({"version": "1.0", "action": {"name": "win_back", "surfaceId": "churn", "context": {"segment": "trial"}}})
    );
    // An action without a context has an empty one, and a message without
    // an action is its text alone.
    let start = json!({"prompt": prompt("texts"), "action": {"surface": "s", "name": "go"}});
    let execution = runner.turn_with(2, start).await;
    let blocks = said(&runner.events(&execution).await);
    let told = blocks.split_once('\n').expect("two blocks").1;
    assert_eq!(
        serde_json::from_str::<Value>(told).unwrap(),
        json!({"version": "1.0", "action": {"name": "go", "surfaceId": "s", "context": {}}})
    );
    assert_eq!(said(&runner.run(3, "texts").await), "texts");
}
