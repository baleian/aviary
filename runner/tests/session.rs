//! Prompt and session streams on the same ACP connection.

mod support;

use std::time::Duration;

use base64::{Engine, engine::general_purpose::STANDARD};
use reqwest::StatusCode;
use serde_json::{Value, json};
use support::{
    Event, Following, Home, Session, ending, names, owner, prompt, refused, runner, said, sent,
    start, status, stop_within, whole,
};
use tokio::time::{sleep, timeout};

const REGISTER: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"worker"}"#;
const RUN: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"worker","state":{"state":"running"}}"#;
const IDLE: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"worker","state":{"state":"idle","stopReason":"end_turn"}}"#;

fn with_subagents(home: &Home) -> tokio::process::Command {
    let mut command = runner(home);
    command.env("AVIARY_ACP_SUBAGENTS", "1");
    command
}

async fn submit(session: &Session, seq: u64, script: &str) -> Value {
    session
        .turn_with(seq, json!({"prompt":prompt(script),"session_events":true}))
        .await
}

/// Like submit, for a turn that counts how long it goes without progress.
async fn counted(session: &Session, seq: u64, script: &str) -> Value {
    let input = json!({"prompt":prompt(script),"session_events":true,"sample_milliseconds":10});
    session.turn_with(seq, input).await
}

fn writer(started: &Event, rev: i64) -> Value {
    let stream = &started.data["session_stream"];
    assert!(stream["harness_id"].is_string());
    json!({"session_id":owner(1,1)["session_id"],"stream_id":stream["id"],"control_seq":rev})
}

fn read(writer: &Value, after: u64) -> Value {
    json!({"session_events":{"writer":writer,"after":after}})
}

async fn follow(session: &Session, writer: &Value, after: u64) -> Following {
    let response = session.control(read(writer, after)).await;
    assert_eq!(response.status(), StatusCode::OK);
    Following::new(response)
}

async fn next(events: &mut Following, seq: u64, name: &str) -> Value {
    let event = events.next().await.expect("session event");
    assert_eq!(event.seq, seq);
    assert_eq!(event.name, name, "{event:?}");
    event.data
}

#[tokio::test]
async fn a_different_prompt_protocol_fails_before_starting_the_session() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let wrong = runner
        .turn_with(
            1,
            json!({
                "prompt": prompt("say never"), "session_events":true,
                "environment":{"FAKE_HARNESS_V2":"1"}
            }),
        )
        .await;
    let log = runner.events(&wrong).await;
    assert_eq!(names(&log), ["failed"]);
    assert_eq!(ending(&log).data["reason"], "harness_error");
    let retry = submit(&runner, 2, "say ready").await;
    assert_eq!(said(&runner.events(&retry).await), "ready");
}

#[tokio::test]
async fn the_image_must_declare_subagents() {
    for setting in [None, Some("0")] {
        let home = Home::new();
        let mut command = runner(&home);
        if let Some(value) = setting {
            command.env("AVIARY_ACP_SUBAGENTS", value);
        }
        let running = start(command).await;
        let turn = running
            .turn_with(
                1,
                json!({
                    "prompt":prompt("subagents"), "session_events":true,
                    "environment":{"AVIARY_ACP_SUBAGENTS":"1"}
                }),
            )
            .await;
        let log = running.events(&turn).await;
        assert_eq!(said(&log), "no");
        assert!(
            log.iter()
                .all(|event| event.data.get("session_stream").is_none())
        );
    }
}

#[tokio::test]
async fn only_the_parent_prompt_updates_the_turn() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script =
        "subagents ; on foreign say wrong ; on foreign context 77 90 ; on foreign ask ; say done";
    let log = runner.run(1, script).await;
    assert_eq!(said(&log), "nodone");
    assert_eq!(ending(&log).data["context"]["used"], 18);
    assert!(log[0].data.get("session_stream").is_none());
    assert!(!names(&log).contains(&"approval.requested"));
}

#[tokio::test]
async fn background_output_waits_until_enough_of_it_is_saved() {
    let much = ["on worker big 1000000"; 12].join(" ; ");
    waits_until_saved(&much, "tool.update", 12).await;
}

/// Few bytes take room too if they come in many events.
#[tokio::test]
async fn small_background_output_waits_until_enough_of_it_is_saved() {
    let much = format!("on worker say {}", "w ".repeat(33_000));
    waits_until_saved(&much, "message.delta", 33_000).await;
}

/// A turn that has ended holds nothing back, also if nobody saves it.
#[tokio::test]
async fn background_output_does_not_wait_for_a_turn_that_has_ended() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let much = ["on worker big 1000000"; 4].join(" ; ");
    let script = format!("{RUN} ; big 7900000 ; after {much}");
    let turn = submit(&runner, 1, &script).await;
    let log = runner.events(&turn).await;
    assert_eq!(ending(&log).name, "finished");
    let mut events = follow(&runner, &writer(&log[0], 1), 0).await;
    for _ in 0..4 {
        events.until("tool.update").await;
    }
}

async fn waits_until_saved(output: &str, name: &str, times: usize) {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script = format!("{RUN} ; say done ; after {output}");
    let turn = submit(&runner, 1, &script).await;
    let log = runner.events(&turn).await;
    let session = writer(&log[0], 1);
    let mut events = follow(&runner, &session, 0).await;
    let (mut said, mut seen) = (0, 0);
    // A few can be on their way when there is no more room.
    let quiet = Duration::from_millis(500);
    loop {
        let event = match timeout(quiet, events.next()).await {
            Ok(event) => event.unwrap(),
            Err(_) if said < times / 2 => continue,
            Err(_) => break,
        };
        assert_ne!(event.name, "harness.ended", "after {said}: {}", event.data);
        seen = event.seq;
        said += usize::from(event.name == name);
    }
    assert!(said < times, "{said} events that nobody saved");
    let saved = json!({"confirm_session":{"writer":session,"through":seen}});
    let answer = runner.control(saved).await;
    assert_eq!(answer.status(), StatusCode::NO_CONTENT);
    while said < times {
        let event = events.next().await.unwrap();
        said += usize::from(event.name == name);
    }
}

#[tokio::test]
async fn a_shared_show_call_cannot_be_assigned_to_an_overlapping_prompt() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let call = json!({"ui":"<a2ui>\nsurface(\"runs\")\nroot = Stat(\"Runs\", 3)\n</a2ui>"});
    let script = format!("{RUN} ; show {call} ; {IDLE} ; show {call}");
    let turn = runner
        .turn_with(
            1,
            json!({"prompt": prompt(&script), "surfaces":true,"session_events":true}),
        )
        .await;
    let log = runner.events(&turn).await;
    assert!(said(&log).contains("Cannot identify"), "{}", said(&log));
    assert_eq!(
        names(&log)
            .iter()
            .filter(|name| **name == "surface.update")
            .count(),
        1
    );
    assert_eq!(ending(&log).name, "finished");
}

#[tokio::test]
async fn a_parent_message_stays_on_the_session_across_a_prompt() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let chunk = |id: &str, text: &str| {
        json!({"sessionUpdate":"agent_message_chunk","messageId":id,
               "content":{"type":"text","text":text}})
    };
    let start = chunk("m1", "first");
    let first = submit(&runner, 1, &format!("{RUN} ; after update {start}")).await;
    let log = runner.events(&first).await;
    let parent = &log[0].data["harness_session_id"];
    let mut source = follow(&runner, &writer(&log[0], 1), 1).await;
    let head = next(&mut source, 2, "message.delta").await;
    assert_eq!(head["session_id"], *parent);
    assert_eq!(head["data"]["message_id"], "m1");
    assert_eq!(head["data"]["text"], "first");

    let child = chunk("m1", "child");
    let tail = chunk("m1", "last");
    let reply = chunk("m2", "reply");
    let follow_up = chunk("m3", "another");
    let script = format!(
        "on worker update {child} ; on worker say extra ; update {tail} ; update {reply} ; {IDLE} ; after update {follow_up}"
    );
    let second = submit(&runner, 2, &script).await;
    let log = runner.events(&second).await;
    assert_eq!(said(&log), "reply");
    let child = next(&mut source, 3, "message.delta").await;
    assert_eq!(child["session_id"], "worker");
    assert_eq!(child["data"]["text"], "child");
    assert_eq!(
        next(&mut source, 4, "message.delta").await["session_id"],
        "worker"
    );
    let last = next(&mut source, 5, "message.delta").await;
    assert_eq!(last["session_id"], *parent);
    assert_eq!(last["data"]["message_id"], head["data"]["message_id"]);
    assert_eq!(last["data"]["text"], "last");
    next(&mut source, 6, "subagent.update").await;
    let another = next(&mut source, 7, "message.delta").await;
    assert_eq!(another["data"]["message_id"], "m3");

    let third = submit(&runner, 3, "say unnamed").await;
    assert_eq!(said(&runner.events(&third).await), "unnamed");
}

// Each time that the agent of the turn gives a subagent work, and not where
// that goes on, where a subagent does the same, or after the turn.
#[tokio::test]
async fn a_turn_tells_where_the_work_of_a_subagent_began() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let nested = RUN.replace("worker", "helper");
    let script = format!(
        "{REGISTER} ; say one ; {RUN} ; say two ; {RUN} ; on worker {nested} ; {IDLE} ; {RUN} ; {IDLE} ; after {RUN}"
    );
    // What the agent has said by then comes first, though it is held.
    let input = json!({"prompt":prompt(&script),"session_events":true,"batch_milliseconds":1000});
    let turn = runner.turn_with(1, input).await;
    let log = runner.events(&turn).await;
    assert_eq!(
        names(&log),
        [
            "started",
            "message.delta",
            "subagent.started",
            "message.delta",
            "subagent.started",
            "finished"
        ]
    );
    for nth in [2, 4] {
        assert_eq!(log[nth].data, json!({"id": "worker"}));
    }
    let mut source = follow(&runner, &writer(&log[0], 1), 0).await;
    let mut began = Vec::new();
    for seq in 1..=8 {
        let event = next(&mut source, seq, "subagent.update").await;
        if event["work"]["start"] == seq {
            began.push((
                event["data"]["sessionId"].as_str().unwrap().to_owned(),
                event["work"].get("turn_id").is_some(),
            ));
        }
    }
    let work = |id: &str, of_the_turn| (id.to_owned(), of_the_turn);
    assert_eq!(
        began,
        [
            work("worker", true),
            work("helper", true),
            work("worker", true),
            work("worker", false),
        ]
    );
}

#[tokio::test]
async fn only_the_title_of_the_conversation_is_told_after_the_prompt() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script =
        format!("{RUN} ; say done ; after on worker title A child's ; title Greetings ; {IDLE}");
    let turn = submit(&runner, 1, &script).await;
    let log = runner.events(&turn).await;
    let mut events = follow(&runner, &writer(&log[0], 1), 0).await;
    next(&mut events, 1, "subagent.update").await;
    let told = next(&mut events, 2, "session.update").await;
    assert_eq!(told["data"], json!({"title": "Greetings"}));
    next(&mut events, 3, "subagent.update").await;
}

#[tokio::test]
async fn child_outlives_its_prompt_and_a_session_writer() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(
        &runner,
        1,
        &format!("{RUN} ; subagents ; after on worker say one ; say follow-up"),
    )
    .await;
    let log = runner.events(&first).await;
    assert_eq!(
        names(&log),
        ["started", "subagent.started", "message.delta", "finished"]
    );
    assert_eq!(said(&log), "yes");
    let parent = &log[0].data["harness_session_id"];
    let old = writer(&log[0], 1);
    let mut source = follow(&runner, &old, 0).await;
    let work = json!({"start":1,"turn_id":first["owner"]["turn_id"]});
    let child = next(&mut source, 1, "subagent.update").await;
    assert_eq!(child["work"], work);
    assert_eq!(child["session_id"], *parent);
    assert_eq!(child["data"]["sessionId"], "worker");
    let one = next(&mut source, 2, "message.delta").await;
    assert_eq!(one["work"], work);
    assert_eq!(one["session_id"], "worker");
    assert_eq!(one["data"]["text"], "one");
    let extra = next(&mut source, 3, "message.delta").await;
    assert_eq!(extra["session_id"], *parent);
    assert_eq!(extra["data"]["text"], "follow-up");
    assert!(extra.get("work").is_none());
    assert_eq!(runner.events(&first).await, log);

    let new = writer(&log[0], 2);
    refused(&runner, read(&new, 4), "replay_ahead").await;
    let confirm = |writer: &Value, n: u64| json!({"confirm_session":{"writer":writer,"through":n}});
    refused(&runner, confirm(&new, 2), "adopt_required").await;
    for n in [2, 1, 2] {
        assert_eq!(
            runner.control(confirm(&old, n)).await.status(),
            StatusCode::NO_CONTENT
        );
    }
    refused(&runner, read(&new, 1), "replay_gap").await;
    let mut current = follow(&runner, &new, 2).await;
    assert!(source.next().await.is_none());
    refused(&runner, read(&old, 2), "stale_control").await;
    refused(&runner, confirm(&old, 3), "stale_control").await;
    assert_eq!(next(&mut current, 3, "message.delta").await, extra);
    let second = submit(
        &runner,
        2,
        &format!("on worker say two ; on worker context 10 20 ; say answer ; {IDLE}"),
    )
    .await;
    let log = runner.events(&second).await;
    assert_eq!(said(&log), "answer");
    assert_eq!(ending(&log).data["context"]["used"], 18);
    let two = next(&mut current, 4, "message.delta").await;
    assert_eq!(two["work"], work);
    assert_eq!(two["data"]["text"], "two");
    assert_eq!(next(&mut current, 5, "context.update").await["work"], work);
    assert_eq!(next(&mut current, 6, "subagent.update").await["work"], work);

    let third = submit(&runner, 3, &format!("{RUN} ; {RUN} ; {IDLE}")).await;
    runner.events(&third).await;
    for seq in 7..=9 {
        let again = next(&mut current, seq, "subagent.update").await;
        assert_eq!(
            again["work"],
            json!({"start":7,"turn_id":third["owner"]["turn_id"]})
        );
    }
}

#[tokio::test]
async fn a_child_approval_survives_foreground_cancel_and_handoff() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(
        &runner,
        1,
        &format!("{RUN} ; after on worker ask-for build ; {IDLE}"),
    )
    .await;
    let log = runner.events(&first).await;
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    let question = stream.until("approval.requested").await;
    assert_eq!(question.data["data"]["id"], "2");
    assert_eq!(question.data["data"]["tool_call"]["title"], "build");
    let second = submit(&runner, 2, "say next ; sleep 60000").await;
    let mut foreground = runner.replay(&second, 0).await;
    foreground.until("message.delta").await;
    runner.cancel(&second).await;
    let tail = foreground.rest().await;
    assert_eq!(ending(&tail).data["stop_reason"], "cancelled");
    assert_eq!(ending(&tail).data["session_stream"]["through"], 2);
    let new = writer(&log[0], 2);
    let mut current = follow(&runner, &new, 1).await;
    assert_eq!(current.next().await.unwrap(), question);
    let answer = |writer: &Value, choice: &str| {
        json!({
            "answer_session_approval":{"writer":writer,"request":"2","option_id":choice}
        })
    };
    refused(&runner, answer(&old, "always"), "stale_control").await;
    for choice in ["unknown", "once", "always"] {
        assert_eq!(
            runner.control(answer(&new, choice)).await.status(),
            StatusCode::NO_CONTENT
        );
    }
    let resolved = next(&mut current, 3, "approval.resolved").await;
    assert_eq!(resolved["data"]["option_id"], "once");
    assert_eq!(resolved["work"], question.data["work"]);
    assert_eq!(
        next(&mut current, 4, "message.delta").await["data"]["text"],
        "once"
    );
    next(&mut current, 5, "subagent.update").await;
    assert_eq!(
        status(&runner, json!({"inspect":second})).await["waiting"],
        json!([])
    );
}

#[tokio::test]
async fn work_and_questions_of_a_child_keep_its_turn_from_stalling() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script = format!(
        "{RUN} ; sleep 300 ; on worker say hi ; sleep 300 ; on worker ask-for build ; sleep 60000"
    );
    let turn = counted(&runner, 1, &script).await;
    let started = runner.replay(&turn, 0).await.until("started").await;
    let writer = writer(&started, 1);
    let mut stream = follow(&runner, &writer, 0).await;
    // Once before it says something, once before it asks.
    for event in ["message.delta", "approval.requested"] {
        assert!(runner.stalled(&turn).await < 500);
        stream.until(event).await;
    }
    sleep(Duration::from_millis(500)).await;
    assert!(runner.stalled(&turn).await < 100);
    let answer =
        json!({"answer_session_approval":{"writer":writer,"request":"3","option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    runner.stalls(&turn, 300).await;
}

#[tokio::test]
async fn child_idle_settles_only_its_unanswered_requests() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(
        &runner,
        1,
        &format!("{RUN} ; after on worker ask-any 2 ; {IDLE}"),
    )
    .await;
    let log = runner.events(&first).await;
    let writer = writer(&log[0], 1);
    let mut stream = follow(&runner, &writer, 0).await;
    let child = next(&mut stream, 1, "subagent.update").await;
    for id in 2..=3 {
        let q = next(&mut stream, id, "approval.requested").await;
        assert_eq!(q["work"], child["work"]);
    }
    let confirmed = runner
        .control(json!({"confirm_session":{"writer":writer,"through":3}}))
        .await;
    assert_eq!(confirmed.status(), StatusCode::NO_CONTENT);
    let answer =
        json!({"answer_session_approval":{"writer":writer,"request":"3","option_id":"never"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    let chosen = next(&mut stream, 4, "approval.resolved").await;
    assert_eq!(chosen["data"]["id"], "3");
    assert_eq!(chosen["data"]["option_id"], "never");
    next(&mut stream, 5, "message.delta").await;
    let cancelled = next(&mut stream, 6, "approval.resolved").await;
    assert_eq!(cancelled["data"], json!({"id":"2","outcome":"cancelled"}));
    next(&mut stream, 7, "subagent.update").await;
    let fresh = runner.run(2, "say replaced").await;
    assert_eq!(said(&fresh), "replaced");
}

// Background work runs in the harness, so ending one that does not stop its
// turn ends the work too.
#[tokio::test]
async fn work_ends_with_a_harness_that_ignores_a_stop() {
    let home = Home::new();
    let running = start(with_subagents(&home)).await;
    let first = submit(&running, 1, RUN).await;
    let log = running.events(&first).await;
    let mut stream = follow(&running, &writer(&log[0], 1), 0).await;
    let old = next(&mut stream, 1, "subagent.update").await;
    let deaf = submit(&running, 2, "deaf ; sleep 60000").await;
    let mut told = running.replay(&deaf, 0).await;
    told.until("started").await;
    status(&running, stop_within(&deaf, 300)).await;
    assert_eq!(names(&told.rest().await), ["failed"]);
    let lost = next(&mut stream, 2, "harness.ended").await;
    assert_eq!(lost["harness_id"], old["harness_id"]);
    // The next turn has a harness of its own.
    let fresh = submit(&running, 3, "say fresh").await;
    let log = running.events(&fresh).await;
    assert_eq!(said(&log), "fresh");
    assert_ne!(
        log[0].data["session_stream"]["harness_id"],
        old["harness_id"]
    );
}

#[tokio::test]
async fn active_work_protects_the_process_and_its_loss_is_replayable() {
    let home = Home::new();
    let running = start(with_subagents(&home)).await;
    let first = submit(&running, 1, RUN).await;
    let log = running.events(&first).await;
    assert_eq!(ending(&log).data["session_stream"]["through"], 1);
    let original = writer(&log[0], 1);
    let mut invalid = original.clone();
    invalid["session_id"] = owner(93, 1)["turn_id"].clone();
    refused(&running, read(&invalid, 0), "session_mismatch").await;
    invalid = original.clone();
    invalid["control_seq"] = json!(0);
    refused(&running, read(&invalid, 0), "invalid_request").await;
    let blocked = running.run(2, "say discarded").await;
    assert_eq!(ending(&blocked).data["reason"], "harness_busy");
    let die = submit(&running, 3, "on worker say progress ; die").await;
    assert_eq!(ending(&running.events(&die).await).name, "failed");
    let fresh = submit(&running, 4, RUN).await;
    let restarted = running.events(&fresh).await;
    assert_eq!(
        log[0].data["harness_session_id"],
        restarted[0].data["harness_session_id"]
    );
    assert_eq!(writer(&restarted[0], 1), original);
    let mut stream = follow(&running, &original, 0).await;
    let old = next(&mut stream, 1, "subagent.update").await;
    assert_eq!(
        next(&mut stream, 2, "message.delta").await["work"],
        old["work"]
    );
    let lost = next(&mut stream, 3, "harness.ended").await;
    assert_eq!(lost["harness_id"], old["harness_id"]);
    assert_eq!(lost["reason"], "disconnected");
    let current = next(&mut stream, 4, "subagent.update").await;
    assert_ne!(current["harness_id"], old["harness_id"]);
    assert_eq!(current["work"]["start"], 4);
    drop(running);
    let restored = start(with_subagents(&home)).await;
    let task = submit(&restored, 5, RUN).await;
    let resumed = restored.events(&task).await;
    assert_ne!(writer(&resumed[0], 1), original);
    refused(&restored, read(&original, 0), "execution_mismatch").await;
}

#[tokio::test]
async fn a_question_after_the_prompt_uses_the_session_writer() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(&runner, 1, "say done ; after ask-for continuation").await;
    let log = runner.events(&first).await;
    let writer = writer(&log[0], 1);
    let mut stream = follow(&runner, &writer, 0).await;
    let question = next(&mut stream, 1, "approval.requested").await;
    assert_eq!(question["session_id"], log[0].data["harness_session_id"]);
    assert!(question.get("work").is_none());
    runner.answer(&first, "1", "always").await;
    let answer =
        json!({"answer_session_approval":{"writer":writer,"request":"1","option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    next(&mut stream, 2, "approval.resolved").await;
    assert_eq!(
        next(&mut stream, 3, "message.delta").await["data"]["text"],
        "once"
    );
    assert_eq!(runner.events(&first).await, log);
}

const A: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"A","title":"Build","capabilities":{"cancel":{}},"state":{"state":"running"}}"#;
const B: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"B","title":"Index","capabilities":{"cancel":{}},"state":{"state":"running"}}"#;
const CANCELLED: &str = r#"update {"sessionUpdate":"subagent_update","sessionId":"A","state":{"state":"idle","stopReason":"cancelled"}}"#;

fn stop(writer: &Value, work: u64) -> Value {
    stop_again(writer, work, 1)
}

fn stop_again(writer: &Value, work: u64, attempt: u64) -> Value {
    json!({"stop_work":{"writer":writer,"work":work,"attempt":attempt}})
}

#[tokio::test]
async fn cancelling_one_child_leaves_its_sibling_and_the_next_prompt_running() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(&runner, 1, &format!("{A} ; {B} ; say first")).await;
    let log = runner.events(&first).await;
    assert_eq!(said(&log), "first");
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    for (n, title) in [(1, "Build"), (2, "Index")] {
        let item = next(&mut stream, n, "subagent.update").await;
        assert_eq!(item["data"]["title"], title);
        assert_eq!(item["work"]["start"], n);
    }
    let script = format!(
        "on A say building ; on B say indexing ; ask-for parent ; \
         on A ask-for late ; {CANCELLED} ; on B say continuing ; say second"
    );
    let second = submit(&runner, 2, &script).await;
    let mut prompt = runner.replay(&second, 0).await;
    prompt.until("approval.requested").await;
    for n in [1, 2] {
        let item = next(&mut stream, n + 2, "message.delta").await;
        assert_eq!(item["work"]["start"], n);
        assert_eq!(item["work"]["turn_id"], first["owner"]["turn_id"]);
    }
    let current = writer(&log[0], 2);
    let mut receipts = follow(&runner, &current, 4).await;
    refused(&runner, stop(&old, 1), "stale_control").await;
    for _ in 0..2 {
        assert_eq!(
            runner.control(stop(&current, 1)).await.status(),
            StatusCode::NO_CONTENT
        );
    }
    let notice = next(&mut receipts, 5, "message.delta").await;
    assert_eq!(notice["session_id"], "A");
    assert_eq!(notice["data"]["text"], "cancel received");
    // Asked once more after the first request went unconfirmed.
    assert_eq!(
        runner.control(stop_again(&current, 1, 2)).await.status(),
        StatusCode::NO_CONTENT
    );
    let notice = next(&mut receipts, 6, "message.delta").await;
    assert_eq!(notice["data"]["text"], "cancel received");
    assert_eq!(
        status(&runner, json!({"inspect":second})).await["waiting"],
        json!(["1"])
    );
    runner.answer(&second, "1", "once").await;
    let late = next(&mut receipts, 7, "message.delta").await;
    assert_eq!(late["session_id"], "A");
    assert_eq!(late["data"]["text"], "cancelled");
    let idle = next(&mut receipts, 8, "subagent.update").await;
    assert_eq!(idle["work"]["start"], 1);
    assert_eq!(idle["data"]["state"]["stopReason"], "cancelled");
    let sibling = next(&mut receipts, 9, "message.delta").await;
    assert_eq!(sibling["session_id"], "B");
    assert_eq!(sibling["work"]["start"], 2);
    assert_eq!(sibling["data"]["text"], "continuing");
    let tail = prompt.rest().await;
    assert_eq!(said(&tail), "oncesecond");
    assert_eq!(ending(&tail).data["stop_reason"], "end_turn");
    refused(&runner, stop(&current, 1), "not_active").await;
}

#[tokio::test]
async fn clearing_the_child_state_keeps_the_work_and_cancel_capability() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let clear =
        r#"update {"sessionUpdate":"subagent_update","sessionId":"A","title":null,"state":null}"#;
    let turn = submit(&runner, 1, &format!("{A} ; {clear}")).await;
    let log = runner.events(&turn).await;
    let writer = writer(&log[0], 1);
    let mut events = follow(&runner, &writer, 1).await;
    let update = next(&mut events, 2, "subagent.update").await;
    assert_eq!(update["work"]["start"], 1);
    assert_eq!(
        update["data"],
        json!({"sessionId":"A","title":null,"state":null})
    );
    assert_eq!(
        runner.control(stop(&writer, 1)).await.status(),
        StatusCode::NO_CONTENT
    );
}

#[tokio::test]
async fn work_reuse_and_capability_changes_fence_cancellation() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(&runner, 1, &format!("{A} ; {CANCELLED}")).await;
    let log = runner.events(&first).await;
    let writer = writer(&log[0], 1);
    let mut events = follow(&runner, &writer, 2).await;
    let again =
        r#"update {"sessionUpdate":"subagent_update","sessionId":"A","state":{"state":"running"}}"#;
    let second = submit(
        &runner,
        2,
        &format!("{again} ; on A ask-for child ; {CANCELLED}"),
    )
    .await;
    next(&mut events, 3, "subagent.update").await;
    let question = next(&mut events, 4, "approval.requested").await;
    assert_eq!(question["work"]["start"], 3);
    refused(&runner, stop(&writer, 1), "not_active").await;
    assert_eq!(
        runner.control(stop(&writer, 3)).await.status(),
        StatusCode::NO_CONTENT
    );
    let cancelled = next(&mut events, 5, "approval.resolved").await;
    assert_eq!(cancelled["data"], json!({"id":"4","outcome":"cancelled"}));
    assert_eq!(cancelled["work"], question["work"]);
    events.until("subagent.update").await;
    assert_eq!(ending(&runner.events(&second).await).name, "finished");
    let clear = r#"update {"sessionUpdate":"subagent_update","sessionId":"A","capabilities":null}"#;
    let third = submit(&runner, 3, &format!("{again} ; {clear} ; {RUN}")).await;
    runner.events(&third).await;
    let active = events.until("subagent.update").await;
    let cleared = events.until("subagent.update").await;
    assert_eq!(active.data["work"], cleared.data["work"]);
    let unsupported = events.until("subagent.update").await;
    for id in [active.seq, unsupported.seq] {
        refused(&runner, stop(&writer, id), "cancel_unsupported").await;
    }
}

#[tokio::test]
async fn delegation_messages_are_replayable_on_both_sides_of_the_prompt() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let sent = json!({
        "sessionUpdate":"session_message", "messageId":"send", "senderSessionId":"parent",
        "recipientSessionId":"worker", "recipientMessageId":"receive",
        "content":[{"type":"text","text":"build"}]
    });
    let received = json!({
        "sessionUpdate":"session_message", "messageId":"receive", "senderSessionId":"parent",
        "recipientSessionId":"worker", "senderMessageId":"send"
    });
    let chunk = json!({
        "sessionUpdate":"session_message_chunk", "messageId":"receive",
        "content":{"type":"text","text":"build"}
    });
    let patch = json!({
        "sessionUpdate":"session_message", "messageId":"send", "recipientMessageId":null
    });
    let script = format!(
        "{RUN} ; update {sent} ; on worker update {received} ; say ok ; after on worker update {chunk} ; update {patch} ; {IDLE}"
    );
    let task = submit(&runner, 1, &script).await;
    let log = runner.events(&task).await;
    assert_eq!(said(&log), "ok");
    let parent = &log[0].data["harness_session_id"];
    let mut events = follow(&runner, &writer(&log[0], 1), 1).await;
    for (i, (session, name, mut payload)) in [
        (parent.clone(), "session.message", sent),
        (json!("worker"), "session.message", received),
        (json!("worker"), "session.message_chunk", chunk),
        (parent.clone(), "session.message", patch),
    ]
    .into_iter()
    .enumerate()
    {
        if i == 2 {
            events = follow(&runner, &writer(&log[0], 2), 3).await;
        }
        let event = next(&mut events, i as u64 + 2, name).await;
        payload.as_object_mut().unwrap().remove("sessionUpdate");
        assert_eq!(event["data"], payload);
        assert_eq!(event["session_id"], session);
        assert_eq!(
            event["work"]["start"].as_u64(),
            (session == "worker").then_some(1)
        );
    }
    next(&mut events, 6, "subagent.update").await;
    assert_eq!(runner.events(&task).await, log);
}

#[tokio::test]
async fn exhausted_turn_keeps_the_session_cursor_after_the_harness_ends() {
    for (events, bytes) in [(2, 4096), (100, 1024)] {
        let home = Home::new();
        let runner = start(with_subagents(&home)).await;
        let script = format!("{RUN} ; big 4096 ; sleep 60000");
        let input = json!({
            "prompt":prompt(&script), "session_events":true,
            "output_limit":{"events":events,"bytes":bytes},
        });
        let task = runner.turn_with(1, input).await;
        let log = runner.events(&task).await;
        assert_eq!(log[0].name, "started");
        assert_eq!(ending(&log).name, "failed");
        assert!(log.len() <= events);
        let failure = &ending(&log).data;
        assert_eq!(failure["reason"], "output_limit");
        let mut expected = log[0].data["session_stream"].clone();
        expected["through"] = json!(2);
        assert_eq!(failure["session_stream"], expected);
        let mut stream = follow(&runner, &writer(&log[0], 1), 1).await;
        let lost = next(&mut stream, 2, "harness.ended").await;
        assert_eq!(lost["harness_id"], expected["harness_id"]);
        let seen = status(&runner, json!({"inspect":task})).await;
        assert!(seen["generation"]["bytes"].as_u64().unwrap() <= bytes);
        assert_eq!(runner.events(&task).await, log);
    }
}

#[tokio::test]
async fn registered_child_can_ask_before_reporting_its_state() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script =
        format!("{REGISTER} ; after on stray ask-for unknown ; on worker ask-for child ; {IDLE}");
    let first = submit(&runner, 1, &script).await;
    let log = runner.events(&first).await;
    let mut stream = follow(&runner, &writer(&log[0], 1), 1).await;
    let stray = next(&mut stream, 2, "message.delta").await;
    assert_eq!(stray["data"]["text"], "cancelled");
    let q = next(&mut stream, 3, "approval.requested").await;
    assert_eq!(q["session_id"], "worker");
    assert!(q.get("work").is_none());
    let blocked = r#"update {"sessionUpdate":"subagent_update","sessionId":"worker","state":{"state":"requires_action"}}"#;
    let second = submit(&runner, 2, blocked).await;
    assert_eq!(ending(&runner.events(&second).await).name, "finished");
    let writer = writer(&log[0], 2);
    let mut stream = follow(&runner, &writer, 3).await;
    let state = next(&mut stream, 4, "subagent.update").await;
    assert!(state["work"].get("turn_id").is_none());
    let answer =
        json!({"answer_session_approval":{"writer":writer,"request":"3","option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    let result = next(&mut stream, 5, "approval.resolved").await;
    assert_eq!(result["data"]["option_id"], "once");
    assert_eq!(
        next(&mut stream, 6, "message.delta").await["data"]["text"],
        "once"
    );
    next(&mut stream, 7, "subagent.update").await;
}

#[tokio::test]
async fn answering_before_the_first_state_does_not_move_work_to_the_next_turn() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let script = format!("{REGISTER} ; after on worker ask-for child");
    let first = submit(&runner, 1, &script).await;
    let log = runner.events(&first).await;
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 1).await;
    next(&mut stream, 2, "approval.requested").await;
    let answer = json!({"answer_session_approval":{"writer":old,"request":"2","option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    next(&mut stream, 3, "approval.resolved").await;
    let receipt = next(&mut stream, 4, "message.delta").await;
    assert_eq!(receipt["data"]["text"], "once");
    let confirm = json!({"confirm_session":{"writer":old,"through":4}});
    assert_eq!(
        runner.control(confirm).await.status(),
        StatusCode::NO_CONTENT
    );

    let second = submit(
        &runner,
        2,
        &format!("{RUN} ; on worker say building ; {IDLE}"),
    )
    .await;
    let second_log = runner.events(&second).await;
    assert_eq!(names(&second_log), ["started", "finished"]);
    let state = next(&mut stream, 5, "subagent.update").await;
    let output = next(&mut stream, 6, "message.delta").await;
    let mut replay = follow(&runner, &writer(&second_log[0], 2), 4).await;
    assert_eq!(next(&mut replay, 5, "subagent.update").await, state);
    assert_eq!(next(&mut replay, 6, "message.delta").await, output);
    let idle = next(&mut replay, 7, "subagent.update").await;
    assert_eq!(output["work"], state["work"]);
    assert_eq!(idle["work"], state["work"]);
    assert_eq!(state["work"], json!({"start":5}));

    let third = submit(&runner, 3, RUN).await;
    runner.events(&third).await;
    let new = next(&mut replay, 8, "subagent.update").await;
    assert_eq!(
        new["work"],
        json!({"start":8,"turn_id":third["owner"]["turn_id"]})
    );
}

#[tokio::test]
async fn terminal_work_survives_idle_and_a_writer_change_until_its_own_exit() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let first = submit(&runner, 1, concat!(
        r#"update {"sessionUpdate":"terminal_update","terminalId":"A","command":"build","capabilities":{"cancel":{}}} ; "#,
        r#"update {"sessionUpdate":"terminal_output_chunk","terminalId":"A","data":"YQ=="} ; "#,
        r#"update {"sessionUpdate":"state_update","state":"running","background":[{"type":"terminal","terminalId":"A"}]} ; "#,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"B","command":"test"} ; say ready"#,
    )).await;
    let log = runner.events(&first).await;
    assert_eq!(said(&log), "ready", "{log:?}");
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    let a = next(&mut stream, 1, "terminal.update").await;
    let b = next(&mut stream, 2, "terminal.update").await;
    assert_eq!(a["data"]["output"]["data"], "YQ==");
    assert_eq!(a["data"]["command"], "build");
    assert_eq!(b["data"]["command"], "test");
    assert_eq!(a["work"]["turn_id"], first["owner"]["turn_id"]);
    assert_eq!(ending(&log).data["session_stream"]["through"], 2);
    let interrupted = submit(&runner, 2, "say started ; sleep 60000").await;
    runner
        .replay(&interrupted, 0)
        .await
        .until("message.delta")
        .await;
    runner.cancel(&interrupted).await;
    let stopped = runner.events(&interrupted).await;
    assert_eq!(ending(&stopped).data["stop_reason"], "cancelled");
    assert_eq!(ending(&stopped).data["session_stream"]["through"], 2);
    let failed = submit(&runner, 3, "fail rejected").await;
    assert_eq!(ending(&runner.events(&failed).await).name, "failed");
    let next_prompt = submit(&runner, 4, concat!(
        "ask-for parent ; ",
        r#"update {"sessionUpdate":"terminal_update","terminalId":"A","exitStatus":{}} ; "#,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"B","output":{"data":"b2s="}} ; "#,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"B","exitStatus":{"exitCode":0}} ; say finished"#,
    )).await;
    let mut prompt = runner.replay(&next_prompt, 0).await;
    assert_eq!(
        prompt.until("approval.requested").await.data["tool_call"]["title"],
        "parent"
    );
    let current = writer(&log[0], 2);
    let mut replay = follow(&runner, &current, 1).await;
    assert_eq!(next(&mut replay, 2, "terminal.update").await, b);
    refused(&runner, stop(&old, 1), "stale_control").await;
    refused(&runner, stop(&current, 2), "cancel_unsupported").await;
    for _ in 0..2 {
        assert_eq!(
            runner.control(stop(&current, 1)).await.status(),
            StatusCode::NO_CONTENT
        );
    }
    let receipt = next(&mut replay, 3, "terminal.output").await;
    assert_eq!(receipt["work"], a["work"]);
    assert_eq!(receipt["data"]["data"], "c3RvcA==");
    runner.answer(&next_prompt, "1", "once").await;
    let end = next(&mut replay, 4, "terminal.update").await;
    assert_eq!(end["work"], a["work"]);
    assert!(end["data"]["exitStatus"].is_object());
    for i in [5, 6] {
        assert_eq!(
            next(&mut replay, i, "terminal.update").await["work"],
            b["work"]
        );
    }
    let log = runner.events(&next_prompt).await;
    assert_eq!(said(&log), "oncefinished");
    assert_eq!(ending(&log).data["session_stream"]["through"], 6);
}

#[tokio::test]
async fn v2_idle_can_precede_insertion_ack_and_foreground_output_stays_on_the_tool() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let script = concat!(
        r#"update {"sessionUpdate":"terminal_update","terminalId":"T","command":"echo hi"} ; "#,
        r#"update {"sessionUpdate":"tool_call_update","toolCallId":"C","title":"Run","content":[{"type":"terminal","terminalId":"T"}]} ; "#,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"T","output":{"data":"aA=="}} ; "#,
        r#"update {"sessionUpdate":"terminal_output_chunk","terminalId":"T","data":"aQ=="} ; "#,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"T","exitStatus":{"exitCode":0}} ; "#,
        r#"update {"sessionUpdate":"tool_call_update","toolCallId":"C","status":"completed"} ; say done"#,
    );
    let turn = runner.turn_with(1,json!({"session_events":true,"prompt":prompt(script),"environment":{"FAKE_LATE_ACK":"1"}})).await;
    let log = runner.events(&turn).await;
    assert_eq!(said(&log), "done");
    let tool = log
        .iter()
        .find(|e| e.name == "tool.update" && e.data["content"].is_array())
        .unwrap();
    assert_eq!(tool.data["id"], "C");
    assert_eq!(tool.data["content"][0]["text"], "hi");
    assert_eq!(ending(&log).data["session_stream"]["through"], 0);
}

fn with_terminals(home: &Home) -> tokio::process::Command {
    let mut command = runner(home);
    command.env("AVIARY_ACP_VERSION", "2");
    command
}

const BUILD: &str = concat!(
    r#"update {"sessionUpdate":"terminal_update","terminalId":"T","command":"build"} ; "#,
    r#"update {"sessionUpdate":"tool_call_update","toolCallId":"C","title":"Run","content":[{"type":"terminal","terminalId":"T"}]}"#,
);
const EXIT: &str =
    r#"update {"sessionUpdate":"terminal_update","terminalId":"T","exitStatus":{"exitCode":0}}"#;

/// Returns what the tool of the command shows of its output in the end.
fn printed(events: &[Event]) -> Option<String> {
    let mut told = whole(events).into_iter().rev();
    told.find_map(|e| Some(e.data["content"][0]["text"].as_str()?.to_owned()))
}

// What a command prints leaves the runner as it comes, so that saving it makes
// room for more, and its end tells all of it.
#[tokio::test]
async fn v2_command_can_say_more_than_may_wait_unsaved() {
    let home = Home::new();
    let runner = start(with_terminals(&home)).await;
    let much = ["output T 300"; 12].join(" ; ");
    let turn = submit(&runner, 1, &format!("{BUILD} ; {much} ; {EXIT} ; say done")).await;
    let waiting = runner.stuck(&turn, 8 << 20).await;
    assert_eq!(waiting["state"], "active");
    let mut stream = runner.replay(&turn, 0).await;
    let mut events = Vec::new();
    for _ in 0..waiting["through"].as_u64().unwrap() {
        events.push(stream.next().await.unwrap());
    }
    assert!(printed(&events).is_none() && sent(&events) > 8_000_000);
    runner.confirm(&turn, events.last().unwrap().seq).await;
    events.extend(stream.rest().await);
    assert_eq!(said(&events), "done");
    assert_eq!(printed(&events).unwrap(), "xxx".repeat(12 * 300_000));
    assert_eq!(sent(&events), 12 * 900_000);
}

// Each output that comes as a whole takes the place of the one before.
#[tokio::test]
async fn v2_command_that_tells_its_output_again_sends_the_last() {
    let home = Home::new();
    let runner = start(with_terminals(&home)).await;
    let all = |byte: &str| {
        let data = STANDARD.encode(byte.repeat(1_500_000));
        let update = json!({
            "sessionUpdate": "terminal_update", "terminalId": "T", "output": {"data": data},
        });
        format!("update {update}")
    };
    let script = format!(
        "{BUILD} ; output T 400 ; {} ; {} ; {EXIT}",
        all("a"),
        all("b")
    );
    let turn = submit(&runner, 1, &script).await;
    let events = runner.events(&turn).await;
    assert_eq!(printed(&events).unwrap(), "b".repeat(1_500_000));
    assert_eq!(sent(&events), 1_200_000 + 1_500_000);
}

#[tokio::test]
async fn v2_command_that_is_cut_short_keeps_what_it_printed() {
    let home = Home::new();
    let runner = start(with_terminals(&home)).await;
    let script = format!("{BUILD} ; output T 400 ; output T 1 ; die");
    let turn = submit(&runner, 1, &script).await;
    let events = runner.events(&turn).await;
    assert_eq!(ending(&events).data["reason"], "harness_error");
    assert_eq!(printed(&events).unwrap(), "xxx".repeat(401_000));
}

// The turn hears of what a command prints only at the end, or of a megabyte.
#[tokio::test]
async fn v2_command_that_prints_is_progress() {
    let home = Home::new();
    let runner = start(with_terminals(&home)).await;
    let content = r#""content":{"type":"content","content":{"type":"text","text":"more"}}"#;
    let chunk = format!(
        r#"update {{"sessionUpdate":"tool_call_content_chunk","toolCallId":"C",{content}}}"#
    );
    let mut seq = 0;
    for (what, progress) in [
        ("output T 1", true),
        (
            r#"update {"sessionUpdate":"terminal_update","terminalId":"T","output":{"data":"aA=="}}"#,
            true,
        ),
        (
            r#"update {"sessionUpdate":"tool_call_update","toolCallId":"C","status":"in_progress"}"#,
            true,
        ),
        // The runner does not take these.
        (&chunk, true),
        ("say something", true),
        // A state that is told again is no more work.
        (
            r#"update {"sessionUpdate":"state_update","state":"running"}"#,
            false,
        ),
        ("title Something", false),
        ("context 30 200", false),
    ] {
        seq += 1;
        let script = format!("{BUILD} ; sleep 300 ; {what} ; sleep 60000");
        let turn = counted(&runner, seq, &script).await;
        assert_eq!(runner.stalls(&turn, 500).await, progress, "{what}");
        runner.cancel(&turn).await;
        runner.events(&turn).await;
    }
}

// The tool keeps what was printed until then, and the work has the rest.
#[tokio::test]
async fn v2_command_that_goes_on_in_the_background_loses_nothing() {
    let home = Home::new();
    let runner = start(with_terminals(&home)).await;
    let goes_on = r#"update {"sessionUpdate":"state_update","state":"running","background":[{"type":"terminal","terminalId":"T"}]}"#;
    let script = format!(
        "{BUILD} ; output T 400 ; output T 200 ; {goes_on} ; output T 100 ; {EXIT} ; say done"
    );
    let turn = submit(&runner, 1, &script).await;
    let events = runner.events(&turn).await;
    assert_eq!(said(&events), "done");
    assert_eq!(printed(&events).unwrap(), "xxx".repeat(400_000));
    let through = ending(&events).data["session_stream"]["through"].clone();
    let mut stream = follow(&runner, &writer(&events[0], 1), 0).await;
    let mut work = Vec::new();
    for _ in 0..through.as_u64().unwrap() {
        work.push(stream.next().await.unwrap());
    }
    let mut output = Vec::new();
    let mut start = None;
    for event in &work {
        assert!(event.data.to_string().len() < 400 << 10);
        if event.name == "terminal.update" {
            start.get_or_insert(event.seq);
        }
    }
    for event in whole(&work) {
        assert_eq!(event.data["work"]["start"], start.unwrap());
        for data in [
            &event.data["data"]["output"]["data"],
            &event.data["data"]["data"],
        ] {
            STANDARD
                .decode_vec(data.as_str().unwrap_or_default(), &mut output)
                .unwrap();
        }
    }
    assert_eq!(output, "xxx".repeat(300_000).as_bytes());
}

/// What is long in the work of a subagent goes ahead of its events, whose
/// numbers name the work and the requests.
#[tokio::test]
async fn long_values_of_background_work_go_ahead_of_their_events() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let title = "a long task ".repeat(1000);
    let run = json!({
        "sessionUpdate": "subagent_update", "sessionId": "worker", "title": title, "state": {"state": "running"},
    });
    let script = format!(
        "update {run} ; say ready ; after on worker draw 3000000 ; on worker think {title} ; on worker ask-for {title} ; {IDLE}"
    );
    let turn = submit(&runner, 1, &script).await;
    let log = runner.events(&turn).await;
    let session = writer(&log[0], 1);
    let mut stream = follow(&runner, &session, 0).await;
    let mut events = Vec::new();
    while events
        .last()
        .is_none_or(|e: &Event| e.name != "approval.requested")
    {
        events.push(stream.next().await.unwrap());
    }
    let asked = events.last().unwrap().seq;
    let told = whole(&events);
    assert_eq!(
        names(&told),
        [
            "subagent.update",
            "tool.call",
            "thought.delta",
            "approval.requested"
        ]
    );
    let title = title.trim_end();
    assert_eq!(
        told[0].data["data"]["title"].as_str().unwrap().trim_end(),
        title
    );
    assert!(told[0].seq > 1);
    for event in &told {
        assert_eq!(event.data["work"]["start"], told[0].seq);
    }
    let picture = "iVBORw0K".repeat(500_000);
    assert_eq!(told[1].data["data"]["content"][0]["data"], picture);
    assert_eq!(told[1].data["data"]["output"]["result"], picture);
    assert_eq!(told[3].data["data"]["id"], asked.to_string());
    assert_eq!(told[3].data["data"]["tool_call"]["title"], title);
    let answer = json!({"answer_session_approval":{"writer":session,"request":asked.to_string(),"option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    let answered = stream.until("approval.resolved").await;
    assert_eq!(answered.data["data"]["option_id"], "once");
}

/// The work of a harness that told too much at once ends for that reason,
/// with a turn and without.
#[tokio::test]
async fn too_much_at_once_ends_the_work_and_says_why() {
    let ends = async |script: String| {
        let home = Home::new();
        let runner = start(with_subagents(&home)).await;
        let turn = submit(&runner, 1, &script).await;
        let log = runner.events(&turn).await;
        let mut events = follow(&runner, &writer(&log[0], 1), 0).await;
        let lost = events.until("harness.ended").await;
        assert_eq!(lost.data["reason"], "output_limit");
        let next = submit(&runner, 2, "say next").await;
        assert_eq!(said(&runner.events(&next).await), "next");
        ending(&log).clone()
    };
    let (with, without) = tokio::join!(
        ends(format!("{RUN} ; flood 67108864")),
        ends(format!("{RUN} ; after flood 67108864"))
    );
    assert_eq!(with.data["reason"], "output_limit");
    assert_eq!(without.name, "finished");
}

#[tokio::test]
async fn v2_prompt_waits_for_insertion_and_the_matching_idle() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let first = submit(&runner, 1, "say first").await;
    let log = runner.events(&first).await;
    let mut stream = follow(&runner, &writer(&log[0], 1), 0).await;
    for (seq, text) in [(2, "follow-up say actual"), (3, "join say actual")] {
        let turn = submit(&runner, seq, text).await;
        let log = runner.events(&turn).await;
        assert_eq!(said(&log), "actual", "{log:?}");
        let n = (seq - 2) * 3 + 1;
        next(&mut stream, n, "parent.running").await;
        let previous = next(&mut stream, n + 1, "message.delta").await;
        assert_eq!(previous["data"]["text"], "previous");
        let end = next(&mut stream, n + 2, "parent.idle").await;
        // The turn that joined the response has the usage of both.
        let used = json!({"total_tokens": 5, "input_tokens": 3, "output_tokens": 2});
        let alone = if seq == 2 { used } else { Value::Null };
        assert_eq!(end["data"]["usage"], alone, "{text}");
        assert_eq!(ending(&log).data["usage"]["total_tokens"], 18);
    }
    let rejected = submit(&runner, 4, "reject input").await;
    assert_eq!(ending(&runner.events(&rejected).await).name, "failed");
    let retry = submit(&runner, 5, "say retry").await;
    assert_eq!(said(&runner.events(&retry).await), "retry");
}

#[tokio::test]
async fn v2_stops_a_response_only_while_no_prompt_has_joined_it() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    command.env("FAKE_HARNESS_STOP_MS", "300");
    let runner = start(command).await;
    let joined = submit(&runner, 1, "join ask-for parent").await;
    let mut log = runner.replay(&joined, 0).await;
    let started = log.until("started").await;
    let writer = writer(&started, 1);
    log.until("approval.requested").await;
    let mut stream = follow(&runner, &writer, 0).await;
    let response = next(&mut stream, 1, "parent.running").await;
    assert_eq!(response["data"], json!({"capabilities":{"cancel":{}}}));
    next(&mut stream, 2, "message.delta").await;
    refused(&runner, stop(&writer, 1), "cancel_unsupported").await;
    runner.answer(&joined, "1", "once").await;
    assert_eq!(
        ending(&runner.events(&joined).await).data["stop_reason"],
        "end_turn"
    );
    let end = next(&mut stream, 3, "parent.idle").await;
    assert_eq!(end["data"], json!({"stopReason":"end_turn"}));

    let alone = submit(
        &runner,
        2,
        concat!(
            "say first ; after ",
            r#"update {"sessionUpdate":"state_update","state":"running"} ; ask-for alone"#,
        ),
    )
    .await;
    runner.events(&alone).await;
    let response = next(&mut stream, 4, "parent.running").await;
    let question = next(&mut stream, 5, "approval.requested").await;
    assert_eq!(question["work"], response["work"]);
    // Nobody can answer what it asked any more. The harness gets each request
    // once, however often it is repeated.
    for attempt in [1, 1, 2, 2] {
        assert_eq!(
            runner
                .control(stop_again(&writer, 4, attempt))
                .await
                .status(),
            StatusCode::NO_CONTENT
        );
    }
    let closed = next(&mut stream, 6, "approval.resolved").await;
    assert_eq!(closed["work"], response["work"]);
    assert_eq!(closed["data"], json!({"id":"5","outcome":"cancelled"}));
    let (said, idle) = until_idle(&mut stream, 7).await;
    assert_eq!(said, "cancelled[told to stop 2 times]");
    assert_eq!(idle["work"], response["work"]);
    assert_eq!(idle["data"], json!({"stopReason":"cancelled"}));
}

async fn until_idle(stream: &mut Following, first: u64) -> (String, Value) {
    let mut said = String::new();
    for seq in first.. {
        let event = stream.next().await.expect("session event");
        assert_eq!(event.seq, seq);
        if event.name == "parent.idle" {
            return (said, event.data);
        }
        assert_eq!(event.name, "message.delta");
        said += event.data["data"]["text"].as_str().unwrap();
    }
    unreachable!()
}

#[tokio::test]
async fn v2_refuses_what_a_response_asks_while_it_stops() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let first = submit(
        &runner,
        1,
        concat!(
            "say first ; after ",
            r#"update {"sessionUpdate":"state_update","state":"running"} ; "#,
            "deaf ; ask-for one ; ask-for another ; ",
            r#"update {"sessionUpdate":"state_update","state":"idle","stopReason":"cancelled"}"#,
        ),
    )
    .await;
    let log = runner.events(&first).await;
    let writer = writer(&log[0], 1);
    let mut stream = follow(&runner, &writer, 0).await;
    next(&mut stream, 1, "parent.running").await;
    next(&mut stream, 2, "approval.requested").await;
    assert_eq!(
        runner.control(stop(&writer, 1)).await.status(),
        StatusCode::NO_CONTENT
    );
    next(&mut stream, 3, "approval.resolved").await;
    assert_eq!(until_idle(&mut stream, 4).await.0, "cancelledcancelled");
}

#[tokio::test]
async fn v2_closes_what_a_response_asked_with_the_turn_that_joined_it() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let first = submit(
        &runner,
        1,
        concat!(
            "say first ; after ",
            r#"update {"sessionUpdate":"state_update","state":"running"} ; ask-for alone"#,
        ),
    )
    .await;
    let log = runner.events(&first).await;
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    let response = next(&mut stream, 1, "parent.running").await;
    next(&mut stream, 2, "approval.requested").await;
    drop(stream);

    let joined = submit(&runner, 2, "join drawl one two three four five six").await;
    let mut log = runner.replay(&joined, 0).await;
    let new = writer(&log.until("started").await, 2);
    let mut stream = follow(&runner, &new, 2).await;
    next(&mut stream, 3, "message.delta").await;
    log.until("message.delta").await;
    runner.cancel(&joined).await;
    let closed = next(&mut stream, 4, "approval.resolved").await;
    assert_eq!(closed["work"], response["work"]);
    assert_eq!(closed["data"], json!({"id":"2","outcome":"cancelled"}));
}

#[tokio::test]
async fn v2_repeats_a_terminal_stop_only_if_refused_or_asked_again() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let turn = submit(&runner, 1, r#"update {"sessionUpdate":"terminal_update","terminalId":"retry","command":"build","capabilities":{"cancel":{}}}"#).await;
    let log = runner.events(&turn).await;
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    next(&mut stream, 1, "terminal.update").await;
    assert_eq!(
        runner.control(stop(&old, 1)).await.status(),
        StatusCode::NO_CONTENT
    );
    assert_eq!(
        next(&mut stream, 2, "terminal.output").await["data"]["data"],
        "bm8="
    );
    let current = writer(&log[0], 2);
    let mut replay = follow(&runner, &current, 2).await;
    assert_eq!(
        runner.control(stop(&current, 1)).await.status(),
        StatusCode::NO_CONTENT
    );
    let receipt = tokio::time::timeout(
        std::time::Duration::from_secs(3),
        next(&mut replay, 3, "terminal.output"),
    )
    .await
    .expect("retry not delivered");
    assert_eq!(receipt["data"]["data"], "c3RvcA==");
    assert_eq!(
        runner.control(stop(&current, 1)).await.status(),
        StatusCode::NO_CONTENT
    );
    assert_eq!(
        runner.control(stop_again(&current, 1, 2)).await.status(),
        StatusCode::NO_CONTENT
    );
    let receipt = next(&mut replay, 4, "terminal.output").await;
    assert_eq!(receipt["data"]["data"], "c3RvcA==");
    let finish = submit(
        &runner,
        2,
        r#"update {"sessionUpdate":"terminal_update","terminalId":"retry","exitStatus":{}}"#,
    )
    .await;
    assert_eq!(
        ending(&runner.events(&finish).await).data["session_stream"]["through"],
        5
    );
    next(&mut replay, 5, "terminal.update").await;
}

#[tokio::test]
async fn v2_permission_keeps_changes_without_a_patch() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let turn = submit(&runner, 1, "ask-edit").await;
    let mut stream = runner.replay(&turn, 0).await;
    let question = stream.until("approval.requested").await;
    let file = &question.data["tool_call"]["content"][0];
    assert_eq!(
        file["changes"][0],
        json!({"operation":"modify","path":"/file"})
    );
    assert!(file.get("new_text").is_none());
    runner.answer(&turn, "1", "once").await;
    assert_eq!(said(&runner.events(&turn).await), "once");
}

#[tokio::test]
async fn v2_withdraws_only_the_named_permission_during_a_follow_up() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let turn = submit(
        &runner,
        1,
        concat!(
            "say first ; after ",
            r#"update {"sessionUpdate":"state_update","state":"running"} ; "#,
            "offer 2 ; withdraw 0 ; withdraw 0 ; ",
            r#"update {"sessionUpdate":"state_update","state":"idle"}"#,
        ),
    )
    .await;
    let log = runner.events(&turn).await;
    let writer = writer(&log[0], 2);
    let mut stream = follow(&runner, &writer, 0).await;
    next(&mut stream, 1, "parent.running").await;
    next(&mut stream, 2, "approval.requested").await;
    next(&mut stream, 3, "approval.requested").await;
    let cancelled = next(&mut stream, 4, "approval.resolved").await;
    assert_eq!(cancelled["data"], json!({"id":"2","outcome":"cancelled"}));
    next(&mut stream, 5, "parent.idle").await;

    // The second permission is independent of foreground idleness.
    for request in ["2", "3"] {
        let answer = json!({"answer_session_approval":{"writer":writer,"request":request,"option_id":"once"}});
        assert_eq!(
            runner.control(answer).await.status(),
            StatusCode::NO_CONTENT
        );
    }
    let resolved = next(&mut stream, 6, "approval.resolved").await;
    assert_eq!(resolved["data"]["id"], "3");
    assert_eq!(resolved["data"]["option_id"], "once");
}

#[tokio::test]
async fn v2_prompt_withdrawal_precedes_further_output_and_idle() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let turn = submit(
        &runner,
        1,
        "offer 2 ; withdraw 1 ; say continuing ; withdraw 0",
    )
    .await;
    let log = runner.events(&turn).await;
    let replies: Vec<_> = log
        .iter()
        .filter(|event| event.name == "approval.resolved" || event.name == "message.delta")
        .collect();
    assert_eq!(replies.len(), 3);
    assert_eq!(replies[0].data, json!({"id":"2", "outcome":"cancelled"}));
    assert_eq!(replies[1].data["text"], "continuing");
    assert_eq!(replies[2].data, json!({"id":"1", "outcome":"cancelled"}));
}

#[tokio::test]
async fn v2_harness_that_exits_during_a_prompt_fails_the_turn_and_ends_its_work() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_ACP_VERSION", "2");
    let runner = start(command).await;
    let first = submit(&runner, 1, concat!(
        r#"update {"sessionUpdate":"terminal_update","terminalId":"A","command":"serve"} ; "#,
        r#"update {"sessionUpdate":"state_update","state":"running","background":[{"type":"terminal","terminalId":"A"}]} ; say ready"#,
    )).await;
    let log = runner.events(&first).await;
    let mut stream = follow(&runner, &writer(&log[0], 1), 0).await;
    let work = next(&mut stream, 1, "terminal.update").await;
    let died = submit(&runner, 2, "say going ; die").await;
    let log = tokio::time::timeout(std::time::Duration::from_secs(10), runner.events(&died))
        .await
        .expect("the turn ends with its harness");
    assert_eq!(ending(&log).name, "failed");
    assert_eq!(ending(&log).data["reason"], "harness_error");
    let lost = next(&mut stream, 2, "harness.ended").await;
    assert_eq!(lost["harness_id"], work["harness_id"]);
    let next_prompt = submit(&runner, 3, "say resumed").await;
    let log = runner.events(&next_prompt).await;
    assert_eq!(said(&log), "resumed");
}

#[tokio::test]
async fn a_failed_prompt_keeps_the_work_of_an_earlier_one() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    let first = submit(&runner, 1, RUN).await;
    let log = runner.events(&first).await;
    let mut stream = follow(&runner, &writer(&log[0], 1), 0).await;
    let child = next(&mut stream, 1, "subagent.update").await;
    let failed = submit(&runner, 2, "fail rejected").await;
    let log = runner.events(&failed).await;
    assert_eq!(ending(&log).data["reason"], "harness_error");
    let last = submit(&runner, 3, &format!("on worker say more ; {IDLE}")).await;
    runner.events(&last).await;
    let more = next(&mut stream, 2, "message.delta").await;
    assert_eq!(more["work"], child["work"]);
    assert_eq!(more["harness_id"], child["harness_id"]);
}

#[tokio::test]
async fn a_supervisor_that_lost_track_gets_a_new_harness_that_remembers() {
    let home = Home::new();
    let runner = start(with_subagents(&home)).await;
    // The harness still has much to tell as it is given up.
    let telling = "word ".repeat(5000);
    let script = format!("{RUN} ; say one ; after on foreign say {telling}");
    let first = submit(&runner, 1, &script).await;
    let log = runner.events(&first).await;
    let old = writer(&log[0], 1);
    let mut stream = follow(&runner, &old, 0).await;
    next(&mut stream, 1, "subagent.update").await;

    let input = json!({"prompt":prompt("recall"),"session_events":true});
    let second = runner.fresh_turn(2, input).await;
    let log = runner.events(&second).await;
    assert!(said(&log).contains("say one"), "{log:?}");
    let new = writer(&log[0], 1);
    assert_ne!(new["stream_id"], old["stream_id"]);
    assert_eq!(ending(&log).data["session_stream"]["through"], 0);
    // What the old one told until then is on its stream, which ends.
    while stream.next().await.is_some() {}
    refused(&runner, read(&old, 0), "execution_mismatch").await;

    // The next turn goes on with the harness and what it does by then.
    let third = submit(&runner, 3, RUN).await;
    let log = runner.events(&third).await;
    assert_eq!(writer(&log[0], 1), new);
    let mut stream = follow(&runner, &new, 0).await;
    let work = next(&mut stream, 1, "subagent.update").await;
    assert_eq!(work["work"]["turn_id"], third["owner"]["turn_id"]);
}
