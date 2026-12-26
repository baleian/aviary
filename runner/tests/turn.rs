//! Tests of the runner's HTTP API, with the fake harness.

mod support;

use std::fs;
use std::process::Stdio;
use std::time::Duration;

use reqwest::StatusCode;
use serde_json::{Value, json};
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::time;

use support::{
    Event, Home, PATIENCE, Session, at, ending, names, on_path, owner, prepare, prompt, refused,
    runner, said, sent, start, status, stop, stop_within, whole,
};

/// The tests of the Supervisor read the same examples.
#[test]
fn the_values_of_the_contract_are_whole_with_their_bodies() {
    let examples: Value =
        serde_json::from_str(include_str!("../../test/turn-control/examples.json")).unwrap();
    let told = examples["bodies"]["events"].as_array().unwrap().iter();
    let events: Vec<Event> = (1..)
        .zip(told)
        .map(|(seq, event)| Event {
            seq,
            name: event["name"].as_str().unwrap().to_owned(),
            data: event["data"].clone(),
        })
        .collect();
    let whole: Vec<Value> = whole(&events).into_iter().map(|event| event.data).collect();
    assert_eq!(json!(whole), examples["bodies"]["whole"]);
}

#[tokio::test(flavor = "multi_thread")]
async fn idle_reports_cannot_exhaust_a_turn_waiting_for_approval() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // Room for a second of reports, as they go on until the harness asks.
    let input = json!({"prompt":prompt("ask"),"sample_milliseconds":20,
        "output_limit":{"events":50,"bytes":65536}});
    let execution = runner.turn_with(1, input).await;
    let mut log = runner.replay(&execution, 0).await;
    log.until("approval.requested").await;
    // More reporting intervals than the entire event allowance.
    time::sleep(Duration::from_millis(1200)).await;
    let status = status(&runner, json!({"inspect":execution})).await;
    assert_eq!(status["waiting"], json!(["1"]));
    runner.answer(&execution, "1", "once").await;
    let tail = log.rest().await;
    assert_eq!(tail[0].name, "approval.resolved");
    assert_eq!(ending(&tail).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn output_limit_stops_only_the_current_harness_and_keeps_the_prefix() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    for (seq, script, events, bytes) in [
        (1, "say one two three ; deaf ; sleep 60000", 4, 4096),
        (2, "say one two ; big 4096 ; sleep 60000", 100, 1024),
    ] {
        let input =
            json!({"prompt": prompt(script), "output_limit":{"events":events, "bytes":bytes}});
        let execution = runner.turn_with(seq, input).await;
        let log = runner.events(&execution).await;
        let expected = if seq == 1 { "one two " } else { "one two" };
        assert_eq!(said(&log), expected);
        assert_eq!(log.last().unwrap().name, "failed");
        assert_eq!(log.last().unwrap().data["reason"], "output_limit");
        let seen = status(&runner, json!({"inspect":execution})).await;
        assert_eq!(seen["state"], "finished");
        assert_eq!(seen["through"], log.len());
        assert!(log.len() <= events);
        assert!(seen["generation"]["bytes"].as_u64().unwrap() <= bytes);
        let replay = runner.events(&execution).await;
        assert_eq!(names(&log), names(&replay));
        assert_eq!(said(&replay), expected);
    }
    assert_eq!(said(&runner.run(3, "say next").await), "next");
}

#[tokio::test(flavor = "multi_thread")]
async fn output_limit_keeps_room_to_cancel_published_requests_once() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let input = json!({"prompt": prompt("ask 3"), "output_limit":{"events":6,"bytes":8192}});
    let execution = runner.turn_with(1, input).await;
    let events = runner.events(&execution).await;
    assert_eq!(
        names(&events),
        [
            "started",
            "approval.requested",
            "approval.requested",
            "approval.resolved",
            "approval.resolved",
            "failed"
        ]
    );
    for i in [1, 2] {
        assert_eq!(
            events[i + 2].data,
            json!({"id":i.to_string(),"outcome":"cancelled"})
        );
    }
    assert_eq!(events[5].data["reason"], "output_limit");
}

#[tokio::test(flavor = "multi_thread")]
async fn text_is_gathered_for_the_batch_of_a_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // The pieces of what the agent says or thinks are one event, until it
    // does something else.
    let script = "think it over ; think once more ; say Hello there ; tool ls ; say . Done now";
    let gathers = json!({"prompt": prompt(script), "batch_milliseconds": 60_000});
    let execution = runner.turn_with(1, gathers).await;
    let events = runner.events(&execution).await;
    assert_eq!(
        names(&events),
        [
            "started",
            "thought.delta",
            "message.delta",
            "tool.call",
            "tool.update",
            "message.delta",
            "finished"
        ]
    );
    assert_eq!(events[1].data, json!({"text": "it overonce more"}));
    assert_eq!(events[2].data, json!({"text": "Hello there"}));
    assert_eq!(events[5].data, json!({"text": ". Done now"}));

    // What nothing follows is reported once the batch has passed.
    let script = "say Hello ; sleep 1500 ; say Done";
    let waits = json!({"prompt": prompt(script), "batch_milliseconds": 50});
    let execution = runner.turn_with(2, waits).await;
    let mut following = runner.replay(&execution, 0).await;
    let began = time::Instant::now();
    assert_eq!(
        following.until("message.delta").await.data,
        json!({"text": "Hello"})
    );
    assert!(
        began.elapsed() < Duration::from_secs(1),
        "{:?}",
        began.elapsed()
    );
    assert_eq!(
        names(&following.rest().await),
        ["message.delta", "finished"]
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn turn_events_are_streamed_in_order() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner
        .run(
            1,
            "think so ; say Hello there ; tool ls -a ; plan answer ; say . Done",
        )
        .await;

    assert_eq!(
        names(&events),
        [
            "started",
            "thought.delta",
            "message.delta",
            "message.delta",
            "tool.call",
            "tool.update",
            "plan.update",
            "message.delta",
            "message.delta",
            "finished"
        ]
    );
    let numbers: Vec<u64> = events.iter().map(|event| event.seq).collect();
    assert_eq!(numbers, (1..=10).collect::<Vec<u64>>());
    assert_eq!(said(&events), "Hello there. Done");
    let session = events[0].data["harness_session_id"].as_str().unwrap();
    assert!(session.starts_with("session-"), "{session}");
    assert_eq!(events[1].data, json!({"text": "so"}));
    let (began, ended) = (&events[4].data["started_at"], &events[5].data["ended_at"]);
    assert_eq!(
        events[4].data,
        json!({
            "id": "call-1", "title": "ls -a", "kind": "execute", "status": "in_progress",
            "input": {"command": "ls -a"}, "started_at": began,
        })
    );
    assert_eq!(
        events[5].data,
        json!({
            "id": "call-1", "status": "completed", "output": {"output": "ran ls -a"},
            "ended_at": ended,
        })
    );
    assert!(at(began) <= at(ended));
    assert_eq!(
        events[6].data,
        json!({"entries": [{"content": "answer", "priority": "medium", "status": "pending"}]})
    );
    assert_eq!(
        ending(&events).data,
        json!({
            "stop_reason": "end_turn",
            "usage": {"total_tokens": 18, "input_tokens": 11, "output_tokens": 7},
            "context": {"used": 18},
        })
    );
}

// A call takes from when the harness first told of it until it told that the
// call had ended, whatever it told of it between.
#[tokio::test(flavor = "multi_thread")]
async fn tool_calls_have_the_times_of_their_start_and_end() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let update = |kind: &str, id: &str, status: &str| json!({"sessionUpdate": kind, "toolCallId": id, "title": id, "status": status});
    let script = [
        format!("update {}", update("tool_call", "slow", "pending")),
        "sleep 150".to_owned(),
        format!(
            "update {}",
            update("tool_call_update", "slow", "in_progress")
        ),
        format!("update {}", update("tool_call", "refused", "failed")),
        "sleep 150".to_owned(),
        format!("update {}", update("tool_call_update", "slow", "completed")),
    ];
    let events = runner.run(1, &script.join(" ; ")).await;
    let times = |nth: usize| {
        let data = &events[nth].data;
        (data.get("started_at").map(at), data.get("ended_at").map(at))
    };
    let (Some(began), None) = times(1) else {
        panic!("a call that began: {:?}", events[1])
    };
    assert_eq!(times(2), (None, None));
    let (Some(refused), Some(left)) = times(3) else {
        panic!("a call that failed at once: {:?}", events[3])
    };
    assert!(refused <= left);
    let (None, Some(ended)) = times(4) else {
        panic!("a call that ended: {:?}", events[4])
    };
    // As long as one wait at the least, however late the runner heard of it.
    assert!((ended - began).whole_milliseconds() >= 150);
}

#[tokio::test(flavor = "multi_thread")]
async fn context_that_the_harness_tells_is_reported() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner
        .run(1, "context 30 200 ; say done ; context 45 200")
        .await;
    assert_eq!(
        names(&events),
        [
            "started",
            "context.update",
            "message.delta",
            "context.update",
            "finished"
        ]
    );
    assert_eq!(events[1].data, json!({"used": 30, "size": 200}));
    assert_eq!(events[3].data, json!({"used": 45, "size": 200}));
    // The harness told it: the usage does not stand for it.
    assert_eq!(ending(&events).data.get("context"), None);
}

#[tokio::test(flavor = "multi_thread")]
async fn resources_in_use_are_reported_as_often_as_the_turn_says() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let reports = json!({"prompt": prompt("sleep 500 ; say done"), "sample_milliseconds": 20});
    let execution = runner.turn_with(1, reports).await;
    let events = runner.events(&execution).await;
    let reported: Vec<&Event> = events
        .iter()
        .filter(|event| event.name == "resources.update")
        .collect();
    assert!(reported.len() > 1, "{:?}", names(&events));
    for event in reported {
        let (cpu, memory) = (&event.data["cpu"], &event.data["memory"]);
        assert!(
            cpu["used"].as_f64().is_some_and(|used| used >= 0.0),
            "{cpu}"
        );
        assert!(cpu["limit"].as_u64().is_some_and(|cpus| cpus > 0), "{cpu}");
        let (used, limit) = (memory["used"].as_u64(), memory["limit"].as_u64());
        assert!(used > Some(0) && used <= limit, "{memory}");
    }
    assert_eq!(ending(&events).name, "finished");

    // A turn that does not say reports none, also right after one that did.
    let events = runner.run(2, "sleep 100 ; say done").await;
    assert_eq!(names(&events), ["started", "message.delta", "finished"]);
}

/// A turn that counts how long it goes without progress.
fn counted(script: &str) -> Value {
    json!({"prompt": prompt(script), "sample_milliseconds": 10})
}

/// Says that the harness is quiet, does something, and is quiet for good.
fn quiet_but_for(what: &str) -> String {
    format!("sleep 300 ; {what} ; sleep 60000")
}

#[tokio::test(flavor = "multi_thread")]
async fn only_work_that_the_harness_tells_of_is_progress() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let mut seq = 0;
    for (what, progress) in [
        ("say something", true),
        ("think something", true),
        ("tool ls", true),
        (
            r#"update {"sessionUpdate":"tool_call_update","toolCallId":"build","rawOutput":"more"}"#,
            true,
        ),
        ("plan something", true),
        ("title Something", false),
        ("context 30 200", false),
        ("notice Something", false),
        (
            r#"update {"sessionUpdate":"available_commands_update","availableCommands":[]}"#,
            false,
        ),
        (
            r#"update {"sessionUpdate":"current_mode_update","currentModeId":"ask"}"#,
            false,
        ),
        (
            r#"update {"sessionUpdate":"config_option_update","configOptions":[]}"#,
            false,
        ),
    ] {
        seq += 1;
        let turn = runner.turn_with(seq, counted(&quiet_but_for(what))).await;
        assert_eq!(runner.stalls(&turn, 500).await, progress, "{what}");
        runner.cancel(&turn).await;
        runner.events(&turn).await;
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn time_to_start_the_harness_is_without_progress() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FAKE_HARNESS_START_MS", "60000");
    let runner = start(command).await;
    let turn = runner.turn_with(1, counted("say too late")).await;
    assert!(!runner.stalls(&turn, 300).await);
}

#[tokio::test(flavor = "multi_thread")]
async fn time_that_a_person_is_asked_is_not_without_progress() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // The runner counts seldom enough to tell what the questions themselves do.
    let input =
        json!({"prompt": prompt("sleep 600 ; ask 2 ; sleep 60000"), "sample_milliseconds": 400});
    let turn = runner.turn_with(1, input).await;
    let mut log = runner.replay(&turn, 0).await;
    for request in ["1", "2"] {
        assert_eq!(log.until("approval.requested").await.data["id"], request);
        assert_eq!(runner.stalled(&turn).await, 0);
    }
    for request in ["1", "2"] {
        time::sleep(Duration::from_millis(500)).await;
        assert_eq!(runner.stalled(&turn).await, 0);
        runner.answer(&turn, request, "once").await;
    }
    runner.stalls(&turn, 400).await;
}

#[tokio::test(flavor = "multi_thread")]
async fn time_that_the_harness_is_not_read_is_not_without_progress() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let much = ["big 1000000"; 12].join(" ; ");
    let turn = runner.turn_with(1, counted(&much)).await;
    let waiting = runner.stuck(&turn, 8 << 20).await;
    assert_eq!(waiting["stalled_milliseconds"], 0, "{waiting}");
}

/// A sandbox that sleeps stops its processes, whose clock goes on.
#[tokio::test(flavor = "multi_thread")]
async fn time_that_the_sandbox_sleeps_is_not_without_progress() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let turn = runner.turn_with(1, counted("sleep 60000")).await;
    runner.stalls(&turn, 100).await;
    let id = runner.child.id().unwrap() as i32;
    let signal = |signal| {
        // SAFETY: the runner is a child that has not been waited for.
        assert_eq!(unsafe { libc::kill(id, signal) }, 0);
    };
    signal(libc::SIGSTOP);
    let before = time::Instant::now();
    time::sleep(Duration::from_secs(2)).await;
    signal(libc::SIGCONT);
    let stalled = runner.stalled(&turn).await;
    let asleep = before.elapsed().as_millis() as u64;
    assert!(stalled >= 100 && stalled < asleep / 2, "{stalled} ms");
    runner.stalls(&turn, stalled + 100).await;
}

#[tokio::test(flavor = "multi_thread")]
async fn session_title_of_the_harness_is_reported() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // Session information without a title is not reported.
    let events = runner
        .run(1, "title ; title Fix the build ; say done")
        .await;
    assert_eq!(
        names(&events),
        ["started", "session.update", "message.delta", "finished"]
    );
    assert_eq!(events[1].data, json!({"title": "Fix the build"}));
}

#[tokio::test(flavor = "multi_thread")]
async fn notices_of_the_harness_are_not_in_the_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner.run(1, "notice Unknown model ; say done").await;
    assert_eq!(names(&events), ["started", "message.delta", "finished"]);
    assert_eq!(said(&events), "done");
}

#[tokio::test(flavor = "multi_thread")]
async fn harness_is_reused_across_turns() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let first = runner.run(1, "say one").await;
    let second = runner.run(2, "recall").await;
    let third = runner.run(3, "recall").await;

    assert_eq!(said(&second), "say one");
    assert_eq!(said(&third), "say one\nrecall");
    // The same harness session, in the same process: the fake harness numbers
    // tool calls per process.
    for later in [&second, &third] {
        assert_eq!(
            later[0].data["harness_session_id"],
            first[0].data["harness_session_id"]
        );
    }
    let calls = runner.run(4, "tool a").await;
    let more = runner.run(5, "tool b").await;
    assert_eq!(calls[1].data["id"], "call-1");
    assert_eq!(more[1].data["id"], "call-2");
}

#[tokio::test(flavor = "multi_thread")]
async fn starting_a_turn_is_idempotent() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let input = "say once ; sleep 300";
    let execution = runner.turn(1, input).await;
    let retry = status(&runner, prepare(1, 1, input)).await;
    assert_eq!(retry["execution"], execution);
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["started", "message.delta", "finished"]);
    refused(&runner, prepare(1, 1, "say once"), "input_conflict").await;
    let retry = status(&runner, prepare(1, 1, input)).await;
    assert_eq!(retry["execution"], execution);
    assert_eq!(retry["state"], "finished");
    assert_eq!(runner.events(&execution).await, events);

    assert_eq!(said(&runner.run(2, "recall").await), "say once ; sleep 300");
}

/// Whoever sends a turn may be newer than the runner, and know fields that
/// the runner does not.
/// The harness is given the turn's prompt as it is: its content blocks, in
/// order, of whatever type.
#[tokio::test]
async fn harness_is_given_the_prompt_as_it_is() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let prompt = json!([
        {"type": "text", "text": "blocks"},
        {"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png"},
        {"type": "resource_link", "uri": "https://files.example.com/report.pdf", "name": "report.pdf", "mimeType": "application/pdf"},
    ]);
    let execution = runner.turn_with(1, json!({"prompt": prompt})).await;
    let events = runner.events(&execution).await;
    assert_eq!(
        said(&events),
        "text image:image/png resource_link:application/pdf"
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn unknown_fields_of_a_turn_are_ignored() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let start = json!({
        "prompt": prompt("say hello ; mcp"),
        "mcp_servers": [{
            "id": "1", "name": "notes", "transport": "stdio", "command": "notes-mcp",
            "startup_timeout": 30,
        }],
        "deadline": {"seconds": 30},
        "priority": "high",
    });
    let execution = runner.turn_with(1, start).await;
    let events = runner.events(&execution).await;
    assert_eq!(said(&events), "hellostdio notes notes-mcp");
    assert_eq!(ending(&events).name, "finished");

    // A turn without a message is not one.
    let start = json!({"instructions": "Answer in French."});
    refused(
        &runner,
        json!({"prepare":{"owner":owner(2,1), "input":start}}),
        "invalid_request",
    )
    .await;
}

#[tokio::test(flavor = "multi_thread")]
async fn turn_larger_than_the_http_library_takes_by_default_is_accepted() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // axum refuses a body of more than 2 MiB unless told otherwise.
    let text = format!("size{}", " ".repeat(3 << 20));
    assert_eq!(said(&runner.run(1, &text).await), text.len().to_string());
}

#[tokio::test(flavor = "multi_thread")]
async fn another_start_does_not_cancel_a_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "ask").await;
    let mut events = runner.replay(&execution, 0).await;
    events.until("approval.requested").await;
    refused(&runner, prepare(2, 1, "say two"), "busy").await;
    runner.answer(&execution, "1", "once").await;
    let rest = events.rest().await;
    assert_eq!(said(&rest), "once");
    assert_eq!(ending(&rest).data["stop_reason"], "end_turn");
    let next = runner.run(2, "say two").await;
    assert_eq!(
        next[0].data["before"],
        json!({"turn": owner(1,1)["turn_id"]})
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_left_while_it_waited_tells_the_request() {
    let left = json!({"turn": owner(1,1)["turn_id"], "left": true, "waiting": "1"});
    let home = Home::new();
    let first = start(runner(&home)).await;
    let execution = first.turn(1, "ask").await;
    first
        .replay(&execution, 0)
        .await
        .until("approval.requested")
        .await;
    // As when a sandbox that waited for an answer comes back with only its
    // files.
    drop(first);
    let again = start(runner(&home)).await;
    let next = again.run(2, "say two").await;
    assert_eq!(next[0].data["before"], left);
}

#[tokio::test(flavor = "multi_thread")]
async fn missing_and_replaced_executions_are_distinct() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let missing = json!({"owner":owner(1,1), "execution_id":uuid::Uuid::new_v4()});
    for command in [
        json!({"events":{"execution":missing,"after":0}}),
        stop(&missing),
        json!({"answer_approval":{"execution":missing,"request":"1","option_id":"once"}}),
    ] {
        refused(&runner, command, "execution_missing").await;
    }
    let first = runner.turn(1, "say one").await;
    runner.events(&first).await;
    let second = runner.turn(2, "say two").await;
    runner.events(&second).await;
    refused(
        &runner,
        json!({"events":{"execution":first,"after":0}}),
        "stale_turn",
    )
    .await;
    refused(&runner, stop(&first), "stale_turn").await;
    runner.cancel(&second).await;
}

#[tokio::test(flavor = "multi_thread")]
async fn events_resume_after_the_given_cursor() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "say a b ; sleep 300 ; say c d").await;

    let mut reader = runner.replay(&execution, 0).await;
    let mut read = Vec::new();
    for _ in 0..3 {
        read.push(reader.next().await.unwrap());
    }
    drop(reader);
    assert_eq!(names(&read), ["started", "message.delta", "message.delta"]);

    let mut rest = runner.replay(&execution, 3).await;
    let mut all = runner.replay(&execution, 0).await;
    while let Some(event) = rest.next().await {
        read.push(event);
    }
    let mut whole = Vec::new();
    while let Some(event) = all.next().await {
        whole.push(event);
    }
    assert_eq!(read, whole);
    assert_eq!(said(&read), "a bc d");
    assert_eq!(ending(&read).name, "finished");
    assert_eq!(ending(&read).seq, 6);

    assert_eq!(runner.events(&execution).await, whole);
    assert!(runner.replay(&execution, 6).await.next().await.is_none());
}

#[tokio::test(flavor = "multi_thread")]
async fn harness_error_fails_the_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner
        .run(1, "say I try ; fail the model is out of order")
        .await;
    assert_eq!(
        names(&events),
        ["started", "message.delta", "message.delta", "failed"]
    );
    assert_eq!(
        ending(&events).data,
        json!({"reason": "harness_error", "message": "the model is out of order"})
    );

    let next = runner.run(2, "recall").await;
    assert_eq!(said(&next), "say I try ; fail the model is out of order");
    assert_eq!(
        next[0].data["harness_session_id"],
        events[0].data["harness_session_id"]
    );
    assert_eq!(ending(&next).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn exited_harness_is_restarted() {
    let home = Home::new();
    let mut command = runner(&home);
    command.stderr(Stdio::piped());
    let mut runner = start(command).await;
    let mut logged = BufReader::new(runner.child.stderr.take().unwrap()).lines();

    // The harness exits mid-turn.
    let died = runner.run(1, "say going ; die").await;
    assert_eq!(ending(&died).name, "failed");
    assert_eq!(ending(&died).data["reason"], "harness_error");
    let next = runner.run(2, "recall").await;
    assert_eq!(said(&next), "say going ; die");
    assert_eq!(ending(&next).name, "finished");

    // The harness exits between turns.
    let left = runner.run(3, "say bye ; leave").await;
    assert_eq!(ending(&left).name, "finished");
    let exited = time::timeout(PATIENCE, async {
        while let Some(line) = logged.next_line().await.unwrap() {
            if line.contains("harness exited") {
                return;
            }
        }
        panic!("runner closed stderr without logging that the harness exited");
    });
    exited
        .await
        .expect("runner did not log that the harness exited");
    let back = runner.run(4, "say back").await;
    assert_eq!(said(&back), "back", "{back:?}");
    assert_eq!(ending(&back).name, "finished");
    assert_eq!(
        back[0].data["harness_session_id"],
        died[0].data["harness_session_id"]
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn lost_harness_session_fails_every_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    runner.run(1, "say one ; die").await;
    // Deletes the sessions that the fake harness stored.
    fs::remove_dir_all(home.path().join("workspace/.fake-harness")).unwrap();
    for turn in [2, 3] {
        let events = runner.run(turn, "say two").await;
        assert_eq!(names(&events), ["failed"]);
        assert_eq!(ending(&events).data["reason"], "resume_failed");
        let message = ending(&events).data["message"].as_str().unwrap();
        assert!(message.contains("unknown session"), "{message}");
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn new_runner_resumes_the_session() {
    let home = Home::new();
    let first = start(runner(&home)).await;
    let before = first.run(1, "say one").await;
    // As when a sandbox wakes from a snapshot that kept only its files: a new
    // runner in the same home.
    drop(first);
    let runner = start(runner(&home)).await;
    let after = runner.run(2, "recall").await;
    assert_eq!(said(&after), "say one");
    assert_eq!(
        after[0].data["harness_session_id"],
        before[0].data["harness_session_id"]
    );
    // The new runner tells the turn before from the home.
    assert_eq!(
        after[0].data["before"],
        json!({"turn": owner(1,1)["turn_id"]})
    );
}

/// A turn's started event tells the turn that the runner ran before it, if
/// any.
#[tokio::test(flavor = "multi_thread")]
async fn started_tells_the_turn_before() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let first = runner.run(1, "say one").await;
    assert_eq!(first[0].data.get("before"), None);
    // The harness exits after this turn, and the next one gets a new harness.
    let leaving = runner.run(2, "say two ; leave").await;
    assert_eq!(
        leaving[0].data["before"],
        json!({"turn": owner(1,1)["turn_id"]})
    );
    let next = runner.run(3, "say three").await;
    assert_eq!(
        next[0].data["before"],
        json!({"turn": owner(2,1)["turn_id"]})
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn turn_runs_on_after_sigterm() {
    let home = Home::new();
    let mut runner = start(runner(&home)).await;
    let input = "say on ; sleep 60000";
    let execution = runner.turn(1, input).await;
    let mut events = runner.replay(&execution, 0).await;
    assert_eq!(events.next().await.unwrap().name, "started");
    // As when the sandbox's worker goes away: the sandbox must still be
    // suspended, with the turn in it, before the worker goes.
    let pid = runner.child.id().unwrap().to_string();
    let told = std::process::Command::new("kill")
        .args(["-TERM", &pid])
        .status()
        .unwrap();
    assert!(told.success());
    // The runner would have exited by now if SIGTERM stopped it.
    time::sleep(Duration::from_secs(1)).await;
    assert!(
        runner.child.try_wait().unwrap().is_none(),
        "runner exited on SIGTERM"
    );
    assert_eq!(runner.healthy().await, StatusCode::OK);
    assert_eq!(
        status(&runner, prepare(1, 1, input)).await["execution"],
        execution
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn requests_from_own_sandbox_are_forbidden() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_RUNNER_ADDRESS", "0.0.0.0:0");
    let runner = start(command).await;
    let port = runner.url.rsplit(':').next().unwrap().to_owned();
    for address in ["127.0.0.1".to_owned(), own_address()] {
        let ours = Session::at(format!("http://{address}:{port}"));
        let execution = json!({"owner":owner(1,1), "execution_id":uuid::Uuid::new_v4()});
        for command in [
            prepare(1, 1, "say hello"),
            stop(&execution),
            json!({"answer_approval":{"execution":execution,"request":"1","option_id":"once"}}),
            json!({}),
        ] {
            assert_eq!(
                ours.control(command).await.status(),
                StatusCode::FORBIDDEN,
                "{address}"
            );
        }
    }
}

/// Returns the address that this machine sends from to other hosts.
fn own_address() -> String {
    let socket = std::net::UdpSocket::bind("0.0.0.0:0").unwrap();
    socket
        .connect("10.255.255.255:9")
        .expect("connect UDP socket");
    let address = socket.local_addr().unwrap().ip();
    assert!(!address.is_loopback(), "{address}");
    address.to_string()
}

#[tokio::test(flavor = "multi_thread")]
async fn misconfigured_runner_fails_the_turn() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env_remove("AVIARY_HARNESS_COMMAND");
    let runner = start(command).await;
    let events = runner.run(1, "say Hello").await;
    assert_eq!(names(&events), ["failed"]);
    assert_eq!(
        ending(&events).data,
        json!({"reason": "runner_error", "message": "AVIARY_HARNESS_COMMAND is not set"})
    );

    let mut command = support::runner(&home);
    command.env("AVIARY_HARNESS_COMMAND", "/nowhere/harness");
    let runner = start(command).await;
    let events = runner.run(1, "say Hello").await;
    assert_eq!(names(&events), ["failed"]);
    assert_eq!(ending(&events).data["reason"], "harness_error");
}

#[tokio::test(flavor = "multi_thread")]
async fn instructions_file_is_written_every_turn() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_INSTRUCTIONS_FILE", home.instructions());
    let runner = start(command).await;
    let execution = runner
        .turn_with(
            1,
            json!({"prompt": prompt("instructions"), "instructions": "Answer in French."}),
        )
        .await;
    assert_eq!(said(&runner.events(&execution).await), "Answer in French.");
    // Without instructions, the file is emptied.
    assert_eq!(
        said(&runner.run(2, "instructions").await),
        "no instructions"
    );

    // Without AVIARY_INSTRUCTIONS_FILE, only agents without instructions run.
    let other = Home::new();
    let runner = start(support::runner(&other)).await;
    assert_eq!(said(&runner.run(1, "instructions").await), "no file");
    let runner = start(support::runner(&other)).await;
    let execution = runner
        .turn_with(
            1,
            json!({"prompt": prompt("instructions"), "instructions": "Answer in French."}),
        )
        .await;
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["failed"]);
    assert_eq!(ending(&events).data["reason"], "runner_error");
    let message = ending(&events).data["message"].as_str().unwrap();
    assert!(message.contains("AVIARY_INSTRUCTIONS_FILE"), "{message}");
}

/// A harness may read the instructions only when it starts.
#[tokio::test(flavor = "multi_thread")]
async fn harness_starts_with_the_instructions() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_INSTRUCTIONS_FILE", home.instructions());
    let runner = start(command).await;
    let run = async |id: u64, instructions: &str| {
        let start = json!({"prompt": prompt("instructed ; tool a"), "instructions": instructions});
        let execution = runner.turn_with(id, start).await;
        runner.events(&execution).await
    };
    // The fake harness numbers tool calls per process.
    let call = |events: &[Event]| {
        let call = events.iter().find(|event| event.name == "tool.call");
        call.unwrap().data["id"].clone()
    };
    let first = run(1, "Answer in French.").await;
    assert_eq!(said(&first), "Answer in French.");
    let same = run(2, "Answer in French.").await;
    assert_eq!(call(&same), "call-2");

    // Other instructions: a new harness, which has them.
    let other = run(3, "Answer in German.").await;
    assert_eq!(said(&other), "Answer in German.");
    assert_eq!(call(&other), "call-1");
}

#[tokio::test(flavor = "multi_thread")]
async fn harness_starts_with_the_turn_environment() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FROM_THE_IMAGE", "image");
    let runner = start(command).await;
    let execution = runner
        .turn_with(
            1,
            json!({
                "prompt": prompt("env AVIARY_LLM_MODEL ; say , ; env FROM_THE_IMAGE"),
                "environment": {"AVIARY_LLM_MODEL": "a-model"},
            }),
        )
        .await;
    assert_eq!(said(&runner.events(&execution).await), "a-model,image");
}

#[tokio::test(flavor = "multi_thread")]
async fn turn_with_other_settings_gets_a_new_harness() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    // Runs a turn with the model.
    let run = async |id: u64, text: &str, model: &str| {
        let start = json!({"prompt": prompt(text), "environment": {"AVIARY_LLM_MODEL": model}});
        let execution = runner.turn_with(id, start).await;
        runner.events(&execution).await
    };
    // The fake harness numbers tool calls per process.
    let first = run(1, "env AVIARY_LLM_MODEL ; tool a", "one").await;
    assert_eq!(said(&first), "one");
    assert_eq!(first[2].data["id"], "call-1");
    let same = run(2, "tool b", "one").await;
    assert_eq!(same[1].data["id"], "call-2");

    // Another model: a new harness, which resumes the session.
    let other = run(3, "env AVIARY_LLM_MODEL ; tool c", "two").await;
    assert_eq!(said(&other), "two");
    assert_eq!(other[2].data["id"], "call-1");
    assert_eq!(
        other[0].data["harness_session_id"],
        first[0].data["harness_session_id"]
    );

    // And back: a new harness, which has the whole session.
    let back = run(4, "recall", "one").await;
    assert_eq!(
        said(&back),
        "env AVIARY_LLM_MODEL ; tool a\ntool b\nenv AVIARY_LLM_MODEL ; tool c"
    );
}

/// The harness gets a turn's MCP servers: one over HTTP with its URL and
/// headers, one over stdio with its command, arguments and variables.
#[tokio::test(flavor = "multi_thread")]
async fn harness_starts_with_the_mcp_servers_of_the_turn() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FAKE_HARNESS_MCP", "http");
    let runner = start(command).await;
    let tracker = json!({"id": "1", "name": "tracker", "transport": "http", "url": "https://tracker.example.com/mcp",
        "headers": [{"name": "authorization", "value": "aviary"}, {"name": "x-team", "value": "a-team"}]});
    let notes = json!({"id": "2", "name": "notes", "transport": "stdio", "command": "uvx",
        "args": ["notes-mcp", "--read-only"], "env": {"NOTES_DIR": "/home/notes", "LEVEL": "debug"}});
    let run = async |id: u64, text: &str, servers: Value| {
        let start = json!({"prompt": prompt(text), "mcp_servers": servers});
        let execution = runner.turn_with(id, start).await;
        runner.events(&execution).await
    };
    // The fake harness numbers tool calls per process.
    let call = |events: &[Event]| {
        let call = events.iter().find(|event| event.name == "tool.call");
        call.unwrap().data["id"].clone()
    };
    let first = run(1, "mcp ; tool a", json!([tracker, notes])).await;
    assert_eq!(
        said(&first),
        "http tracker https://tracker.example.com/mcp authorization=aviary x-team=a-team\n\
         stdio notes uvx notes-mcp --read-only LEVEL=debug NOTES_DIR=/home/notes"
    );
    assert_eq!(
        names(&first),
        [
            "started",
            "message.delta",
            "tool.call",
            "tool.update",
            "finished"
        ]
    );
    let same = run(2, "tool b", json!([tracker, notes])).await;
    assert_eq!(call(&same), "call-2");

    // Other servers: a new harness, which resumes the session with them.
    let other = run(3, "mcp ; tool c ; say , ; recall", json!([notes])).await;
    assert_eq!(call(&other), "call-1");
    assert_eq!(
        said(&other),
        "stdio notes uvx notes-mcp --read-only LEVEL=debug NOTES_DIR=/home/notes,\
         mcp ; tool a\ntool b"
    );
    // The same server with another argument is another server.
    let mut changed = notes.clone();
    changed["args"] = json!(["notes-mcp"]);
    let changed = run(4, "mcp ; tool d", json!([changed])).await;
    assert_eq!(call(&changed), "call-1");
    assert_eq!(
        said(&changed),
        "stdio notes uvx notes-mcp LEVEL=debug NOTES_DIR=/home/notes"
    );
    let none = run(5, "mcp", json!([])).await;
    assert_eq!(said(&none), "none");
}

/// A server is left out if its transport is one that the harness does not
/// say it takes, or one that the runner does not pass on, such as sse.
#[tokio::test(flavor = "multi_thread")]
async fn mcp_servers_that_the_harness_does_not_support_are_left_out() {
    let servers = json!([
        {"id": "1", "name": "tracker", "transport": "http", "url": "https://tracker.example.com/mcp"},
        {"id": "2", "name": "docs", "transport": "sse", "url": "http://docs.example.com/sse"},
        {"id": "3", "name": "notes", "transport": "stdio", "command": "notes-mcp"},
        {"id": "4", "name": "later", "transport": "something-new", "address": "later:1"},
    ]);
    // Returns what a turn says of the servers that it goes without.
    let unsupported = |left_out: &[usize]| {
        let left_out: Vec<Value> = left_out
            .iter()
            .map(|at| &servers[*at])
            .map(|server| json!({"id": server["id"], "name": server["name"], "transport": server["transport"]}))
            .collect();
        json!({"servers": left_out})
    };
    for (takes, given, left_out) in [
        (
            "http,sse",
            "http tracker https://tracker.example.com/mcp\nstdio notes notes-mcp",
            unsupported(&[1, 3]),
        ),
        ("", "stdio notes notes-mcp", unsupported(&[0, 1, 3])),
    ] {
        let home = Home::new();
        let mut command = runner(&home);
        command.env("FAKE_HARNESS_MCP", takes);
        let runner = start(command).await;
        // Every turn of the harness says which it goes without.
        for id in [1, 2] {
            let execution = runner
                .turn_with(id, json!({"prompt": prompt("mcp"), "mcp_servers": servers}))
                .await;
            let events = runner.events(&execution).await;
            assert_eq!(names(&events)[..2], ["started", "mcp.unsupported"]);
            assert_eq!(events[1].data, left_out, "{takes:?}");
            assert_eq!(said(&events), given, "{takes:?}");
        }
    }
}

/// The image says how the harness titles calls of MCP servers' tools, and
/// such a call names its server and tool, also when the harness asks before
/// it.
#[tokio::test(flavor = "multi_thread")]
async fn calls_of_mcp_tools_name_their_server() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let server =
        json!({"id": "1", "name": "tracker", "transport": "stdio", "command": "tracker-mcp"});
    let turn = json!({
        "prompt": prompt("tool tracker: search ; tool ls ; ask-for tracker: delete ; ask-for rm"),
        "mcp_servers": [server],
    });
    let execution = runner.turn_with(1, turn).await;
    let mut events = runner.replay(&execution, 0).await;
    let mut calls = Vec::new();
    for _ in 0..2 {
        calls.push(events.until("tool.call").await.data);
    }
    assert_eq!(
        calls[0]["mcp"],
        json!({"server": "1", "slug": "tracker", "tool": "search"})
    );
    assert_eq!(calls[1].get("mcp"), None, "{}", calls[1]);

    let asked = events.until("approval.requested").await.data;
    assert_eq!(
        asked["tool_call"],
        json!({
            "id": "call-asked", "title": "tracker: delete", "kind": "other",
            "mcp": {"server": "1", "slug": "tracker", "tool": "delete"},
        })
    );
    runner.answer(&execution, "1", "once").await;
    let asked = events.until("approval.requested").await.data;
    assert_eq!(
        asked["tool_call"],
        json!({"id": "call-asked", "title": "rm", "kind": "other"})
    );
    runner.answer(&execution, "2", "never").await;
    let rest = events.rest().await;
    assert_eq!(said(&rest), "never");
    assert_eq!(ending(&rest).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn tool_output_is_whole() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner.run(1, "big 1000000").await;
    let output = &whole(&events)[2].data["output"]["output"];
    assert_eq!(*output, "x".repeat(1_000_000));
}

/// A tool returns a picture and shows it too. It goes once, in pieces.
#[tokio::test(flavor = "multi_thread")]
async fn large_picture_goes_ahead_of_its_event() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner.run(1, "draw 6000000 ; say done").await;
    let picture = "iVBORw0K".repeat(1_000_000);
    assert_eq!(sent(&events), picture.len());
    let told = whole(&events);
    assert_eq!(
        names(&told),
        ["started", "tool.call", "message.delta", "finished"]
    );
    assert_eq!(told[1].data["output"]["result"], picture);
    assert_eq!(told[1].data["content"][0]["data"], picture);
    let call = events.iter().find(|e| e.name == "tool.call").unwrap();
    assert!(call.data.to_string().len() < 1000, "{}", call.data);
}

/// A tool tells all of its output again as it grows. Only what is new goes.
#[tokio::test(flavor = "multi_thread")]
async fn growing_output_goes_once() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let output = |lines: usize| "a line of a log\n".repeat(lines);
    let update = |lines: usize| {
        let update = json!({
            "sessionUpdate": "tool_call_update", "toolCallId": "t", "rawOutput": output(lines),
        });
        format!("update {update}")
    };
    let script = [1000, 1000, 5000, 100, 5000].map(update).join(" ; ");
    let events = runner.run(1, &script).await;
    let told = whole(&events);
    for (event, lines) in told[1..].iter().zip([1000, 1000, 5000, 100, 5000]) {
        assert_eq!(event.data["output"], output(lines));
    }
    // The short one took the place of the others, which are gone since.
    assert_eq!(sent(&events), output(5000).len() + output(5000).len());
}

/// A plan is told whole each time. What it leaves out is gone, and goes again
/// once the harness says it again.
#[tokio::test(flavor = "multi_thread")]
async fn value_that_a_plan_leaves_out_is_gone() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let note = "why ".repeat(2000);
    let plan = |meta: Value| {
        let update = json!({"sessionUpdate": "plan", "entries": [], "_meta": meta});
        format!("update {update}")
    };
    let long = json!({"note": note});
    let script = [long.clone(), long.clone(), Value::Null, long.clone()].map(plan);
    let events = runner.run(1, &script.join(" ; ")).await;
    let told: Vec<Value> = whole(&events).into_iter().map(|event| event.data).collect();
    let with_note = json!({"entries": [], "meta": long});
    let plans = [
        with_note.clone(),
        with_note.clone(),
        json!({"entries": []}),
        with_note,
    ];
    assert_eq!(told[1..5], plans);
    assert_eq!(sent(&events), 2 * note.len());
}

#[tokio::test(flavor = "multi_thread")]
async fn long_text_is_many_events() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let text = "가나다 ".repeat(20_000);
    for (seq, batch) in [(1, 0), (2, 50)] {
        let script = format!("think {text} ; say {text}");
        let input = json!({"prompt": prompt(&script), "batch_milliseconds": batch});
        let execution = runner.turn_with(seq, input).await;
        let events = runner.events(&execution).await;
        let all = |name: &str| -> String {
            let events = events.iter().filter(|event| event.name == name);
            let texts = events.map(|event| event.data["text"].as_str().unwrap());
            texts
                .inspect(|text| assert!(text.len() <= 32 << 10))
                .collect()
        };
        assert_eq!(all("thought.delta").trim_end(), text.trim_end());
        assert_eq!(all("message.delta").trim_end(), text.trim_end());
    }
}

/// What a person is asked can be long too. The answer goes by the request.
#[tokio::test(flavor = "multi_thread")]
async fn long_approval_request_goes_ahead_of_its_event() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let title = format!("write {}", "all of a file ".repeat(20_000));
    let execution = runner.turn(1, &format!("ask-for {title}")).await;
    let mut events = runner.replay(&execution, 0).await;
    let mut seen = Vec::new();
    while seen
        .last()
        .is_none_or(|e: &Event| e.name != "approval.requested")
    {
        seen.push(events.next().await.unwrap());
    }
    let asked = seen.last().unwrap();
    assert!(asked.data.to_string().len() < 4096);
    let told = whole(&seen);
    let title = title.trim_end();
    assert_eq!(told.last().unwrap().data["tool_call"]["title"], title);
    runner.answer(&execution, "1", "once").await;
    assert_eq!(said(&events.rest().await), "once");
}

/// One line of the harness has a limit. The turn says so, and the next one
/// goes on with the same session.
#[tokio::test(flavor = "multi_thread")]
async fn too_much_at_once_ends_the_harness_and_says_why() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let events = runner
        .run(1, "say before ; flood 67108864 ; say after")
        .await;
    assert_eq!(said(&events), "before");
    let end = ending(&events);
    assert_eq!(end.name, "failed");
    assert_eq!(end.data["reason"], "output_limit");
    let message = end.data["message"].as_str().unwrap();
    assert!(message.contains("64 MiB"), "{message}");
    let next = runner.run(2, "recall").await;
    assert_eq!(said(&next), "say before ; flood 67108864 ; say after");
}

/// A harness can say any amount of what the turn has no use for.
#[tokio::test(flavor = "multi_thread")]
async fn long_errors_and_notices_take_no_room() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let long = "why ".repeat(500_000);
    let events = runner.run(1, &format!("notice {long} ; fail {long}")).await;
    assert_eq!(names(&events), ["started", "failed"]);
    let message = ending(&events).data["message"].as_str().unwrap();
    assert!(message.len() == 256 << 10 && message.starts_with("why why"));
}

#[tokio::test(flavor = "multi_thread")]
async fn approval_requests_wait_for_an_answer() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "ask ; ask").await;
    let mut events = runner.replay(&execution, 0).await;
    assert_eq!(events.next().await.unwrap().name, "started");
    let asked = events.next().await.unwrap();
    assert_eq!(asked.name, "approval.requested");
    assert_eq!(
        asked.data,
        json!({
            "id": "1",
            "tool_call": {
                "id": "call-0", "title": "ask", "kind": "execute", "input": {"command": "ask"},
            },
            "options": [
                {"id": "always", "kind": "allow_always", "name": "Always"},
                {"id": "once", "kind": "allow_once", "name": "Once"},
                {"id": "never", "kind": "reject_once", "name": "Never"},
            ],
        })
    );

    // Answers with an unknown option or request are accepted and ignored.
    runner.answer(&execution, "1", "perhaps").await;
    runner.answer(&execution, "7", "once").await;
    runner.answer(&execution, "1", "never").await;
    // Only the first valid answer counts.
    runner.answer(&execution, "1", "always").await;
    let resolved = events.next().await.unwrap();
    assert_eq!(resolved.name, "approval.resolved");
    assert_eq!(
        resolved.data,
        json!({"id": "1", "outcome": "selected", "option_id": "never"})
    );
    assert_eq!(events.next().await.unwrap().data, json!({"text": "never"}));

    let again = events.next().await.unwrap();
    assert_eq!(
        (again.name.as_str(), &again.data["id"]),
        ("approval.requested", &json!("2"))
    );
    runner.answer(&execution, "2", "always").await;
    assert_eq!(
        events.next().await.unwrap().data,
        json!({"id": "2", "outcome": "selected", "option_id": "always"})
    );
    assert_eq!(events.next().await.unwrap().data, json!({"text": "always"}));
    assert_eq!(events.next().await.unwrap().name, "finished");
    assert!(events.next().await.is_none());
}

#[tokio::test(flavor = "multi_thread")]
async fn concurrent_approval_requests_get_their_own_answers() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "ask 3").await;
    let mut events = runner.replay(&execution, 0).await;
    assert_eq!(events.next().await.unwrap().name, "started");
    for request in ["1", "2", "3"] {
        let asked = events.next().await.unwrap();
        assert_eq!(asked.name, "approval.requested");
        assert_eq!(asked.data["id"], request);
    }
    runner.answer(&execution, "2", "never").await;
    runner.answer(&execution, "3", "once").await;
    runner.answer(&execution, "1", "always").await;
    let mut rest = Vec::new();
    while let Some(event) = events.next().await {
        rest.push(event);
    }
    assert_eq!(said(&rest), "always never once");
    assert_eq!(ending(&rest).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn the_turn_resolves_approvals_the_harness_left_open() {
    for (script, terminal) in [
        ("ask-any 3", "finished"),
        ("ask-any 3 ; fail broken", "failed"),
        ("ask-any 3 ; die", "failed"),
    ] {
        let home = Home::new();
        let runner = start(runner(&home)).await;
        let turn = json!({"prompt": prompt(script), "batch_milliseconds": 60000});
        let execution = runner.turn_with(1, turn).await;
        let mut events = runner.replay(&execution, 0).await;
        for id in ["1", "2", "3"] {
            assert_eq!(events.until("approval.requested").await.data["id"], id);
        }
        runner.answer(&execution, "2", "once").await;
        let rest = events.rest().await;
        let outcomes: Vec<_> = rest
            .iter()
            .filter(|event| event.name == "approval.resolved")
            .map(|event| &event.data)
            .collect();
        assert_eq!(
            outcomes,
            [
                &json!({"id": "2", "outcome": "selected", "option_id": "once"}),
                &json!({"id": "1", "outcome": "cancelled"}),
                &json!({"id": "3", "outcome": "cancelled"}),
            ],
            "{script}: {rest:?}"
        );
        assert_eq!(ending(&rest).name, terminal, "{script}: {rest:?}");
        if terminal == "finished" {
            assert_eq!(
                names(&rest),
                [
                    "approval.resolved",
                    "message.delta",
                    "approval.resolved",
                    "approval.resolved",
                    "finished"
                ]
            );
        }
        runner.answer(&execution, "1", "always").await;
        runner.cancel(&execution).await;
        assert_eq!(
            runner
                .replay(&execution, rest[0].seq - 1)
                .await
                .rest()
                .await,
            rest
        );
        let next = runner.run(2, "say ok").await;
        assert_eq!(
            next[0].data["before"],
            json!({"turn": owner(1,1)["turn_id"]})
        );
    }
}

#[tokio::test(flavor = "multi_thread")]
async fn cancel_resolves_pending_approval_requests() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "ask 2 ; say on").await;
    let mut events = runner.replay(&execution, 0).await;
    for name in ["started", "approval.requested", "approval.requested"] {
        assert_eq!(events.next().await.unwrap().name, name);
    }
    runner.cancel(&execution).await;
    let mut rest = Vec::new();
    while let Some(event) = events.next().await {
        rest.push(event);
    }
    assert_eq!(rest[0].data, json!({"id": "1", "outcome": "cancelled"}));
    assert_eq!(rest[1].data, json!({"id": "2", "outcome": "cancelled"}));
    assert!(said(&rest).starts_with("cancelled cancelled"), "{rest:?}");
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");
    runner.answer(&execution, "1", "once").await;
}

#[tokio::test(flavor = "multi_thread")]
async fn cancelled_turn_is_stopped_by_the_harness() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FAKE_HARNESS_STOP_MS", "300");
    let runner = start(command).await;
    let execution = runner
        .turn(1, "drawl one two three four five six seven eight nine ten")
        .await;
    let mut events = runner.replay(&execution, 0).await;
    for _ in 0..3 {
        events.next().await.unwrap();
    }
    // Repeated cancellations reach the harness once.
    for _ in 0..3 {
        runner.cancel(&execution).await;
    }
    let mut rest = Vec::new();
    while let Some(event) = events.next().await {
        rest.push(event);
    }
    let text = said(&rest);
    assert!(text.ends_with("[told to stop 1 times]"), "{text}");
    assert!(!text.contains("ten"), "{text}");
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");

    // The cancellation does not carry over to the next turn.
    let next = runner.run(2, "sleep 100 ; say on").await;
    assert_eq!(said(&next), "on");
    assert_eq!(ending(&next).data["stop_reason"], "end_turn");
}

/// Only the harness ends if it ignores a stop: the agent's files stay, and
/// the next turn's harness resumes the session.
#[tokio::test(flavor = "multi_thread")]
async fn harness_that_ignores_a_stop_is_ended() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let script = "write kept.txt ; deaf ; sleep 60000";
    let execution = runner.turn(1, script).await;
    let mut log = runner.replay(&execution, 0).await;
    let started = log.next().await.unwrap();
    assert_eq!(log.until("message.delta").await.data["text"], "wrote");
    // The first leaves it more time than the second, which counts.
    for milliseconds in [60_000, 300] {
        let told = status(&runner, stop_within(&execution, milliseconds)).await;
        assert_eq!(told["state"], "stopping");
    }
    let rest = log.rest().await;
    assert_eq!(names(&rest), ["failed"]);
    assert_eq!(rest[0].data["reason"], "harness_error");
    let message = rest[0].data["message"].as_str().unwrap();
    assert!(message.contains("did not stop in time"), "{message}");
    assert_eq!(
        status(&runner, json!({"inspect":execution})).await["state"],
        "finished"
    );
    assert!(home.path().join("workspace/kept.txt").is_file());

    let next = runner.run(2, "recall").await;
    assert_eq!(said(&next), script);
    assert_eq!(
        next[0].data["harness_session_id"],
        started.data["harness_session_id"]
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn signal_to_the_group_of_a_harness_spares_the_runner() {
    let home = Home::new();
    let mut command = runner(&home);
    // Were the runner in the harness's group, the test would be too.
    command.process_group(0);
    let runner = start(command).await;
    let first = runner.run(1, "say before ; die-together").await;
    assert_eq!(ending(&first).name, "failed");
    assert_eq!(said(&runner.run(2, "say after").await), "after");
}

#[tokio::test(flavor = "multi_thread")]
async fn harness_that_does_not_start_is_ended_by_a_stop() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FAKE_HARNESS_START_MS", "60000");
    let runner = start(command).await;
    let execution = runner.turn(1, "say never").await;
    status(&runner, stop_within(&execution, 300)).await;
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["failed"]);
    assert_eq!(events[0].data["reason"], "harness_error");
}

/// The time that a stop left a harness ends with the turn that it stopped.
#[tokio::test(flavor = "multi_thread")]
async fn harness_that_stops_in_time_runs_the_next_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let execution = runner.turn(1, "say on ; sleep 60000").await;
    let mut log = runner.replay(&execution, 0).await;
    log.until("message.delta").await;
    status(&runner, stop_within(&execution, 500)).await;
    assert_eq!(ending(&log.rest().await).data["stop_reason"], "cancelled");
    let next = runner.run(2, "say one ; sleep 1000 ; say two").await;
    assert_eq!(said(&next), "onetwo");
    assert_eq!(ending(&next).name, "finished");
}

#[tokio::test(flavor = "multi_thread")]
async fn turn_cancelled_before_prompt_is_not_sent() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("FAKE_HARNESS_START_MS", "500");
    let runner = start(command).await;
    let execution = runner.turn(1, "say Hello").await;
    runner.cancel(&execution).await;
    let events = runner.events(&execution).await;
    assert_eq!(names(&events), ["started", "finished"]);
    assert_eq!(ending(&events).data, json!({"stop_reason": "cancelled"}));
    assert_eq!(said(&runner.run(2, "recall").await), "nothing");
}

#[tokio::test(flavor = "multi_thread")]
async fn idle_runner_uses_no_cpu() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    runner.run(1, "say Hello").await;
    // Measures an idle second with the harness running, then a turn that
    // waits on the harness.
    let before = cpu(runner.child.id().unwrap());
    time::sleep(Duration::from_secs(1)).await;
    let execution = runner.turn(2, "sleep 1000").await;
    runner.events(&execution).await;
    let used = cpu(runner.child.id().unwrap()) - before;
    assert!(used < 0.2, "runner CPU = {used}s in 2s, want < 0.2s");
}

/// Returns the CPU seconds, user and system, that the process has used.
fn cpu(process: u32) -> f64 {
    let stat = fs::read_to_string(format!("/proc/{process}/stat")).unwrap();
    // Skips the command name, which may contain spaces.
    let fields: Vec<&str> = stat[stat.rfind(')').unwrap() + 2..].split(' ').collect();
    let ticks: f64 = fields[11].parse::<f64>().unwrap() + fields[12].parse::<f64>().unwrap();
    ticks / 100.0
}

/// Under bubblewrap, the harness changes what its user may, but not the
/// runner's state, the files of messages or the runner itself, and it does
/// not see the runner. The test needs bubblewrap on the PATH.
#[tokio::test(flavor = "multi_thread")]
async fn harness_runs_confined() {
    let Some(bubblewrap) = on_path("bwrap") else {
        eprintln!("skipped: no bwrap on the PATH");
        return;
    };
    let home = Home::new();
    let own = std::path::Path::new(env!("CARGO_BIN_EXE_aviary-runner"))
        .parent()
        .unwrap();
    let mut command = runner(&home);
    command.env("AVIARY_BWRAP", bubblewrap);
    let runner = start(command).await;
    let script = format!(
        "write probe ; say | ; write {home}/notes ; say | ; write {home}/.aviary/probe ; say | ; \
         write {home}/.attachments/probe ; say | ; write {own}/probe ; say | ; pid1",
        home = home.path().display(),
        own = own.display(),
    );
    let events = runner.run(1, &script).await;
    let read_only = std::io::ErrorKind::ReadOnlyFilesystem.to_string();
    assert_eq!(
        said(&events),
        format!("wrote|wrote|{read_only}|{read_only}|{read_only}|bwrap"),
        "{:?}",
        ending(&events)
    );
    assert!(home.path().join("workspace/probe").is_file());
    assert!(home.path().join("notes").is_file());
    assert!(!own.join("probe").exists());
}
