//! The supervisor control protocol against the runner process and fake harness.

mod support;

use reqwest::StatusCode;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use support::{
    Event, Home, confirm, ending, names, on, open_call, prepare, refused, reserve, runner, said,
    sent, start, status, stop, stop_earlier, stop_within, whole,
};
use uuid::Uuid;

fn handoff(execution: &Value, writer: i64) -> Value {
    let mut next = execution.clone();
    next["owner"]["control_seq"] = json!(writer);
    next
}

#[tokio::test]
async fn only_the_owner_can_retry_replace_or_revoke_a_reservation() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let request = prepare(3, 7, "say hello");
    let first = reserve(&runner, request.clone()).await;
    assert_eq!(reserve(&runner, request.clone()).await, first);
    let mut changed = request.clone();
    changed["prepare"]["input"]["future"] = json!(true);
    refused(&runner, changed, "input_conflict").await;
    refused(&runner, prepare(3, 7, "say changed"), "input_conflict").await;
    refused(&runner, prepare(3, 6, "say stale"), "stale_control").await;
    refused(
        &runner,
        json!({"events":{"execution":first,"after":0}}),
        "not_active",
    )
    .await;
    refused(
        &runner,
        json!({"answer_approval":{"execution":first,"request":"1","option_id":"once"}}),
        "not_active",
    )
    .await;

    let second = reserve(&runner, prepare(3, 9, "say new")).await;
    assert_ne!(first["execution_id"], second["execution_id"]);
    for op in ["activate", "adopt", "stop", "inspect"] {
        refused(&runner, on(op, &first), "execution_mismatch").await;
    }
    let next = handoff(&second, 10);
    refused(&runner, json!({"activate":next}), "adopt_required").await;
    let adopted = status(&runner, json!({"adopt":next})).await;
    assert_eq!(adopted["execution"], next);
    assert_eq!(adopted["state"], "prepared");
    refused(&runner, json!({"activate":second}), "stale_control").await;
    for _ in 0..2 {
        let stopped = status(&runner, stop(&next)).await;
        assert_eq!(stopped["state"], "aborted");
        refused(&runner, json!({"activate":next}), "aborted").await;
    }
    assert_eq!(
        status(&runner, prepare(3, 10, "say new")).await["state"],
        "aborted"
    );
    assert!(!home.path().join(".aviary/turn").exists());
    assert!(!home.path().join(".aviary/harness-session").exists());
    reserve(&runner, prepare(4, 1, "say later")).await;
}

#[tokio::test]
async fn a_later_prepare_prevents_delayed_execution_during_cleanup() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let first = reserve(&runner, prepare(1, 1, "ask")).await;
    let later = prepare(3, 8, "say later");
    let busy = refused(&runner, later.clone(), "busy").await;
    assert_eq!(busy["current"], first);
    refused(&runner, json!({"activate":first}), "stale_turn").await;
    assert_eq!(
        status(&runner, json!({"inspect":first})).await["state"],
        "prepared"
    );
    assert_eq!(status(&runner, stop(&first)).await["state"], "aborted");
    refused(&runner, prepare(2, 1, "say late"), "stale_turn").await;
    refused(&runner, prepare(3, 7, "say late"), "stale_control").await;
    refused(&runner, prepare(3, 8, "say changed"), "input_conflict").await;
    let third = reserve(&runner, later).await;
    refused(&runner, json!({"activate":first}), "stale_turn").await;
    status(&runner, json!({"activate":third})).await;
    let events = runner.replay(&third, 0).await.rest().await;
    assert_eq!(said(&events), "later");
    assert!(events[0].data.get("before").is_none());
}

#[tokio::test(flavor = "multi_thread")]
async fn activation_is_consumed_once_and_preserves_replay_until_the_next_activation() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let request = prepare(1, 1, "ask");
    let first = reserve(&runner, request.clone()).await;
    let activate = json!({"activate":first});
    let (a, b) = tokio::join!(
        status(&runner, activate.clone()),
        status(&runner, activate.clone())
    );
    for activated in [a, b] {
        assert_eq!(activated["execution"], first);
        assert_eq!(activated["state"], "active");
    }
    let mut events = runner.replay(&first, 0).await;
    let pending = events.until("approval.requested").await;
    let current = status(&runner, request.clone()).await;
    assert_eq!(current["waiting"], json!(["1"]));
    assert_eq!(current["through"], pending.seq);
    refused(&runner, prepare(1, 1, "say changed"), "input_conflict").await;
    refused(
        &runner,
        json!({"events":{"execution":first,"after":pending.seq+1}}),
        "replay_ahead",
    )
    .await;
    let response = runner
        .control(json!({"answer_approval":{"execution":first,"request":"1","option_id":"once"}}))
        .await;
    assert_eq!(response.status(), StatusCode::NO_CONTENT);
    let rest = events.rest().await;
    assert_eq!(said(&rest), "once");
    let finished = status(&runner, activate).await;
    assert_eq!(finished["state"], "finished");
    assert!(ending(&rest).seq > pending.seq);
    assert_eq!(finished["through"], ending(&rest).seq);
    assert_eq!(finished, status(&runner, request).await);
    assert_eq!(finished, status(&runner, stop(&first)).await);
    refused(&runner, prepare(1, 1, "say changed"), "input_conflict").await;

    let second = reserve(&runner, prepare(4, 1, "recall")).await;
    let mut conflicting = prepare(5, 1, "say late");
    conflicting["prepare"]["owner"]["turn_id"] = first["owner"]["turn_id"].clone();
    refused(&runner, conflicting, "turn_conflict").await;
    assert_eq!(runner.replay(&first, pending.seq).await.rest().await, rest);
    assert!(
        runner
            .replay(&first, ending(&rest).seq)
            .await
            .rest()
            .await
            .is_empty()
    );
    status(&runner, json!({"activate":second})).await;
    let next = runner.replay(&second, 0).await.rest().await;
    assert_eq!(said(&next), "ask");
    assert_eq!(next[0].data["before"]["turn"], first["owner"]["turn_id"]);
    refused(&runner, json!({"activate":first}), "stale_turn").await;
    refused(&runner, prepare(1, 1, "ask"), "stale_turn").await;
}

#[tokio::test]
async fn replay_preserves_mixed_payloads_across_handoff() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let script = r#"say "first" 한글 ; big 262144 ; think a\b ; big 1024 ; say done"#;
    let mut request = prepare(1, 1, script);
    request["prepare"]["input"]["batch_milliseconds"] = json!(60_000);
    let first = reserve(&runner, request).await;
    status(&runner, json!({"activate":first})).await;
    let events = runner.replay(&first, 0).await.rest().await;
    let told = whole(&events);
    assert_eq!(sent(&events), 262144);
    assert_eq!(
        names(&told),
        [
            "started",
            "message.delta",
            "tool.call",
            "tool.update",
            "thought.delta",
            "tool.call",
            "tool.update",
            "message.delta",
            "finished",
        ]
    );
    assert_eq!(told[1].data["text"], r#""first" 한글"#);
    assert_eq!(told[3].data["output"]["output"], "x".repeat(262144));
    assert_eq!(told[4].data["text"], r#"a\b"#);
    assert_eq!(told[6].data["output"]["output"], "x".repeat(1024));
    assert_eq!(told[7].data["text"], "done");

    let next = handoff(&first, 2);
    let adopted = status(&runner, json!({"adopt":next})).await;
    assert_eq!(adopted["through"], events.len());
    let bytes: usize = events
        .iter()
        .map(|e| e.name.len() + e.data.to_string().len())
        .sum();
    assert_eq!(adopted["generation"]["bytes"], bytes);
    let mut full = runner.replay(&next, 0).await;
    let mut tail = runner.replay(&next, events[2].seq).await;
    let (all, rest) = tokio::join!(full.rest(), tail.rest());
    assert_eq!(all, events);
    assert_eq!(rest, events[3..]);
    let checked = status(&runner, json!({"inspect":next})).await;
    assert_eq!(checked["generation"]["bytes"], bytes);
    assert_eq!(checked["generation"]["peak"], adopted["generation"]["peak"]);
}

fn digest(events: &[Event]) -> String {
    let mut digest = [0; 32];
    for event in events {
        digest = Sha256::new()
            .chain_update(digest)
            .chain_update(event.seq.to_be_bytes())
            .chain_update((event.name.len() as u64).to_be_bytes())
            .chain_update(&event.name)
            .chain_update(event.data.to_string())
            .finalize()
            .into();
    }
    digest.iter().map(|byte| format!("{byte:02x}")).collect()
}

#[tokio::test]
async fn what_is_confirmed_is_dropped_and_known_by_its_digest() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let reserved = reserve(&runner, prepare(1, 1, "say one ; ask ; say two")).await;
    refused(&runner, confirm(&reserved, 0), "not_active").await;
    let first = reserved;
    status(&runner, json!({"activate":first})).await;
    let mut stream = runner.replay(&first, 0).await;
    let mut events = Vec::new();
    while events
        .last()
        .is_none_or(|e: &Event| e.name != "approval.requested")
    {
        events.push(stream.next().await.unwrap());
    }
    let through = events.len() as u64;
    let before = status(&runner, json!({"inspect":first})).await;
    assert_eq!(
        (&before["after"], &before["digest"]),
        (&json!(0), &json!("0".repeat(64)))
    );

    // The last event is not saved. Saying less again changes nothing.
    for saved in [through - 1, through - 1, 1] {
        runner.confirm(&first, saved).await;
    }
    let after = status(&runner, json!({"inspect":first})).await;
    let mut want = before.clone();
    want["after"] = json!(through - 1);
    want["digest"] = json!(digest(&events[..events.len() - 1]));
    assert_eq!(after, want);
    let gap = json!({"events":{"execution":first,"after":through - 2}});
    refused(&runner, gap, "replay_gap").await;
    refused(&runner, confirm(&first, through + 1), "replay_ahead").await;
    let again = runner.replay(&first, through - 1).await.next().await;
    assert_eq!(again.as_ref(), events.last());

    // Only the writer knows what is saved.
    let second = handoff(&first, 2);
    refused(&runner, confirm(&second, through), "adopt_required").await;
    assert_eq!(
        status(&runner, json!({"adopt":second})).await["digest"],
        want["digest"]
    );
    refused(&runner, confirm(&first, through), "stale_control").await;
    runner.answer(&second, "1", "once").await;
    events.extend(runner.replay(&second, through).await.rest().await);
    let end = ending(&events).seq;
    runner.confirm(&second, end).await;
    let ended = status(&runner, json!({"inspect":second})).await;
    assert_eq!(ended["state"], "finished");
    assert_eq!(
        (&ended["after"], &ended["through"]),
        (&json!(end), &json!(end))
    );
    assert_eq!(ended["digest"], digest(&events));
    assert!(runner.replay(&second, end).await.next().await.is_none());
    assert_eq!(
        said(&runner.run(2, "recall").await),
        "say one ; ask ; say two"
    );
}

/// Twelve results of a megabyte.
fn much() -> String {
    ["big 1000000"; 12].join(" ; ")
}

const ENOUGH: u64 = 8 << 20;

#[tokio::test]
async fn a_harness_waits_until_enough_of_what_it_said_is_saved() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let turn = runner.turn(1, &much()).await;
    let waiting = runner.stuck(&turn, ENOUGH).await;
    let (through, bytes) = (&waiting["through"], &waiting["generation"]["bytes"]);
    assert_eq!(waiting["state"], "active");
    assert!(bytes.as_u64() < Some(ENOUGH + (2 << 20)), "{bytes} bytes");

    // Reading alone makes no room, and neither does another writer.
    let mut events = runner.replay(&turn, 0).await;
    let mut seen = Vec::new();
    for _ in 0..through.as_u64().unwrap() {
        seen.push(events.next().await.unwrap());
    }
    let next = handoff(&turn, 2);
    status(&runner, json!({"adopt":next})).await;
    assert_eq!(runner.stuck(&next, ENOUGH).await["through"], *through);

    runner.confirm(&next, seen.last().unwrap().seq).await;
    seen.extend(runner.replay(&next, seen.len() as u64).await.rest().await);
    assert_eq!(ending(&seen).name, "finished");
    let told = whole(&seen);
    let results = told.iter().filter(|e| e.data.to_string().len() > 1_000_000);
    assert_eq!(results.count(), 12);
}

#[tokio::test]
async fn a_harness_that_waits_can_be_ended() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let turn = runner.turn(1, &much()).await;
    let waiting = runner.stuck(&turn, ENOUGH).await;
    status(&runner, stop_within(&turn, 100)).await;
    let events = runner.replay(&turn, 0).await.rest().await;
    assert_eq!(ending(&events).name, "failed");
    assert!(ending(&events).seq > waiting["through"].as_u64().unwrap());
    // Nobody confirms the rest of a turn that has ended. It takes no room.
    assert_eq!(said(&runner.run(2, "say next").await), "next");
}

#[tokio::test]
async fn a_late_start_or_wrong_target_never_stops_another_execution() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let first = reserve(&runner, prepare(1, 1, "say one")).await;
    status(&runner, json!({"activate":first})).await;
    runner.replay(&first, 0).await.rest().await;
    let second = reserve(&runner, prepare(2, 3, "ask")).await;
    status(&runner, json!({"activate":second})).await;
    let mut events = runner.replay(&second, 0).await;
    events.until("approval.requested").await;
    refused(&runner, prepare(2, 3, "say old"), "input_conflict").await;
    refused(
        &runner,
        json!({"events":{"execution":first,"after":0}}),
        "stale_turn",
    )
    .await;
    refused(
        &runner,
        json!({"answer_approval":{"execution":first,"request":"1","option_id":"always"}}),
        "stale_turn",
    )
    .await;
    refused(&runner, prepare(1, 9, "say one"), "stale_turn").await;
    refused(&runner, stop(&first), "stale_turn").await;
    let mut wrong = second.clone();
    wrong["owner"]["session_id"] = json!(Uuid::new_v4());
    refused(&runner, stop(&wrong), "session_mismatch").await;
    wrong = second.clone();
    wrong["owner"]["turn_id"] = first["owner"]["turn_id"].clone();
    refused(&runner, stop(&wrong), "turn_conflict").await;
    wrong = handoff(&second, 99);
    wrong["execution_id"] = first["execution_id"].clone();
    refused(&runner, json!({"adopt":wrong}), "execution_mismatch").await;
    let busy = refused(&runner, prepare(3, 1, "say three"), "busy").await;
    assert_eq!(busy["current"], second);
    let current = status(&runner, json!({"inspect":second})).await;
    assert_eq!(current["state"], "active");
    assert_eq!(current["waiting"], json!(["1"]));

    // The turns before the second have ended, and then the second has too.
    for ended_before in [2, 3] {
        let response = runner.control(stop_earlier(&second, ended_before)).await;
        assert_eq!(response.status(), StatusCode::NO_CONTENT);
        // The harness can have stopped by the time that this asks.
        let states: &[&str] = match ended_before {
            2 => &["active"],
            _ => &["stopping", "finished"],
        };
        let seen = status(&runner, json!({"inspect":second})).await;
        assert!(states.contains(&seen["state"].as_str().unwrap()), "{seen}");
    }
    let stopping = status(&runner, stop(&second)).await;
    assert_eq!(stopping["waiting"], json!([]));
    status(&runner, stop(&second)).await;
    let rest = events.rest().await;
    assert_eq!(rest[0].data, json!({"id":"1","outcome":"cancelled"}));
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");
    let third = reserve(&runner, prepare(3, 1, "say three")).await;
    status(&runner, json!({"activate":third})).await;
    let next = runner.replay(&third, 0).await.rest().await;
    assert_eq!(
        next[0].data["before"],
        json!({"turn":second["owner"]["turn_id"],"left":true,"waiting":"1"})
    );
}

#[tokio::test]
async fn adoption_moves_the_event_stream_and_both_kinds_of_answers() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    let call =
        json!({"ui":"<a2ui>\nsurface(\"mail\")\nroot = Text(\"Hi\")\n</a2ui>", "waits":"mail"});
    let mut request = prepare(1, 7, &format!("ask ; show {call}"));
    request["prepare"]["input"]["surfaces"] = json!(true);
    let first = reserve(&runner, request.clone()).await;
    status(&runner, json!({"activate":first})).await;
    let mut old = runner.replay(&first, 0).await;
    let asked = old.until("approval.requested").await;
    let next = handoff(&first, 12);
    for op in ["activate", "inspect", "stop"] {
        refused(&runner, on(op, &next), "adopt_required").await;
    }
    request["prepare"]["owner"] = next["owner"].clone();
    refused(&runner, request.clone(), "adopt_required").await;
    let adopted = status(&runner, json!({"adopt":next})).await;
    assert_eq!(adopted["execution"], next);
    assert_eq!(adopted["state"], "active");
    assert_eq!(adopted["waiting"], json!(["1"]));
    assert_eq!(adopted["through"], asked.seq);
    assert_eq!(old.next().await, None);
    assert_eq!(status(&runner, json!({"adopt":next})).await, adopted);
    assert_eq!(status(&runner, request).await, adopted);
    for op in ["activate", "inspect", "stop", "adopt"] {
        refused(&runner, on(op, &first), "stale_control").await;
    }
    refused(
        &runner,
        json!({"events":{"execution":first,"after":0}}),
        "stale_control",
    )
    .await;
    let mut events = runner.replay(&next, asked.seq).await;
    let approve = |execution: &Value| json!({"answer_approval":{"execution":execution,"request":"1","option_id":"once"}});
    refused(&runner, approve(&first), "stale_control").await;
    assert_eq!(
        runner.control(approve(&next)).await.status(),
        StatusCode::NO_CONTENT
    );
    let resolved = events.next().await.unwrap();
    assert_eq!(resolved.seq, asked.seq + 1);
    assert_eq!(resolved.name, "approval.resolved");
    let waiting = events.until("surface.waiting").await;
    assert_eq!(waiting.data["request"], "2");
    assert_eq!(
        status(&runner, json!({"inspect":next})).await["waiting"],
        json!(["2"])
    );
    let reply = |execution: &Value| json!({"answer_surface":{"execution":execution,"request":"2","reply":{"text":"Fine"}}});
    refused(&runner, reply(&first), "stale_control").await;
    assert_eq!(
        runner.control(reply(&next)).await.status(),
        StatusCode::NO_CONTENT
    );
    let rest = events.rest().await;
    assert_eq!(rest[0].name, "surface.answered");
    assert_eq!(
        rest[0].data,
        json!({"id":"mail","request":"2","text":"Fine"})
    );
    assert_eq!(ending(&rest).data["stop_reason"], "end_turn");
    assert_eq!(said(&rest), r#"{"text":"Fine"}"#);
    let last = handoff(&first, 15);
    let finished = status(&runner, json!({"adopt":last})).await;
    assert_eq!(finished["state"], "finished");
    assert_eq!(runner.replay(&last, waiting.seq).await.rest().await, rest);
}

#[tokio::test]
async fn adoption_lists_open_requests_in_issuance_order_across_kinds() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let mut request = prepare(1, 1, "ask ; ask 11");
    request["prepare"]["input"]["surfaces"] = json!(true);
    let first = reserve(&runner, request).await;
    status(&runner, json!({"activate":first})).await;
    let mut events = runner.replay(&first, 0).await;
    events.until("approval.requested").await;
    let _call = open_call(
        &runner,
        json!({
            "ui":"<a2ui>\nsurface(\"mail\")\nroot = Text(\"Hi\")\n</a2ui>", "waits":"mail",
        }),
    )
    .await;
    let waiting = events.until("surface.waiting").await;
    assert_eq!(waiting.data["request"], "2");
    let answer = json!({"answer_approval":{"execution":first, "request":"1", "option_id":"once"}});
    assert_eq!(
        runner.control(answer).await.status(),
        StatusCode::NO_CONTENT
    );
    for _ in 0..11 {
        events.until("approval.requested").await;
    }
    let next = handoff(&first, 2);
    let adopted = status(&runner, json!({"adopt":next})).await;
    let expected: Vec<_> = (2..=13).map(|id| id.to_string()).collect();
    assert_eq!(adopted["waiting"], json!(expected));
    status(&runner, stop(&next)).await;
    let rest = runner
        .replay(&next, adopted["through"].as_u64().unwrap())
        .await
        .rest()
        .await;
    assert_eq!(rest[0].name, "surface.cancelled");
    assert_eq!(ending(&rest).data["stop_reason"], "cancelled");
}

#[tokio::test]
async fn a_restart_cannot_recreate_a_reservation_from_a_delayed_activation() {
    let home = Home::new();
    let first = start(runner(&home)).await;
    let request = prepare(1, 1, "ask");
    let previous = reserve(&first, request.clone()).await;
    drop(first);
    let second = start(runner(&home)).await;
    for op in ["activate", "inspect", "adopt", "stop"] {
        refused(&second, on(op, &previous), "execution_missing").await;
    }
    let current = reserve(&second, request).await;
    assert_ne!(current["execution_id"], previous["execution_id"]);
    refused(&second, json!({"activate":previous}), "execution_mismatch").await;
    status(&second, json!({"activate":current})).await;
    second
        .replay(&current, 0)
        .await
        .until("approval.requested")
        .await;
    drop(second);
    let third = start(runner(&home)).await;
    refused(&third, json!({"activate":current}), "execution_missing").await;
    let next = reserve(&third, prepare(2, 1, "say next")).await;
    status(&third, json!({"activate":next})).await;
    let events = third.replay(&next, 0).await.rest().await;
    assert_eq!(
        events[0].data["before"],
        json!({"turn":current["owner"]["turn_id"],"left":true,"waiting":"1"})
    );
}

#[tokio::test]
async fn concurrent_stop_and_activate_either_revoke_or_cancel_once() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    for seq in 1..=6 {
        // Denying a late approval can finish "ask" before session/cancel
        // arrives. Keep the prompt alive until the harness sees the stop.
        let execution = reserve(&runner, prepare(seq, 1, "ask ; sleep 5000")).await;
        let activate = json!({"activate":execution});
        let (start, stop) = tokio::join!(
            runner.control(activate.clone()),
            status(&runner, stop(&execution)),
        );
        match stop["state"].as_str().unwrap() {
            "aborted" => {
                assert_eq!(start.status(), StatusCode::CONFLICT);
                assert_eq!(start.json::<Value>().await.unwrap()["reason"], "aborted");
                refused(&runner, activate, "aborted").await;
                assert_eq!(stop["through"], 0);
            }
            "stopping" => {
                assert_eq!(start.status(), StatusCode::OK);
                assert_eq!(start.json::<Value>().await.unwrap()["state"], "active");
                let events = runner.replay(&execution, 0).await.rest().await;
                assert_eq!(
                    names(&events)
                        .iter()
                        .filter(|&&name| name == "started")
                        .count(),
                    1
                );
                assert_eq!(ending(&events).data["stop_reason"], "cancelled");
                assert_eq!(status(&runner, activate).await["state"], "finished");
            }
            state => panic!("unexpected stop state {state}"),
        }
    }
}

#[tokio::test]
async fn invalid_commands_do_not_bind_the_runner() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    refused(&runner, json!({}), "invalid_request").await;
    refused(&runner, prepare(1, 0, "ask"), "invalid_request").await;
    let mut request = prepare(1, 1, "ask");
    request["prepare"]["owner"]["session_id"] = json!(Uuid::new_v4());
    let execution = reserve(&runner, request).await;
    status(&runner, json!({"activate":execution})).await;
    let mut events = runner.replay(&execution, 0).await;
    events.until("approval.requested").await;
    refused(&runner, prepare(1, 1, "say late"), "session_mismatch").await;
    runner.answer(&execution, "1", "once").await;
    assert_eq!(said(&events.rest().await), "once");
}

#[tokio::test]
async fn a_turn_id_alone_cannot_control_a_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let client = reqwest::Client::new();
    let request = prepare(1, 1, "ask");
    let id = request["prepare"]["owner"]["turn_id"].as_str().unwrap();
    let url = format!("{}/turns/{id}", runner.url);
    for call in [
        client.put(&url).json(&request["prepare"]["input"]),
        client.get(format!("{url}/events")),
        client.post(format!("{url}/cancel")),
        client
            .put(format!("{url}/approvals/1"))
            .json(&json!({"option_id":"once"})),
        client
            .put(format!("{url}/surfaces/1"))
            .json(&json!({"text":"ok"})),
    ] {
        assert_eq!(call.send().await.unwrap().status(), StatusCode::NOT_FOUND);
    }
    reserve(&runner, request).await;
}
