//! The supervisor control protocol against the runner process and fake harness.

mod support;

use reqwest::StatusCode;
use serde_json::{Value, json};
use support::{
    Home, ending, names, open_call, prepare, refused, reserve, runner, said, start, status,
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
        refused(&runner, json!({(op):first}), "execution_mismatch").await;
    }
    let next = handoff(&second, 10);
    refused(&runner, json!({"activate":next}), "adopt_required").await;
    let adopted = status(&runner, json!({"adopt":next})).await;
    assert_eq!(adopted["execution"], next);
    assert_eq!(adopted["state"], "prepared");
    refused(&runner, json!({"activate":second}), "stale_control").await;
    for _ in 0..2 {
        let stopped = status(&runner, json!({"stop":next})).await;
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
    assert_eq!(
        status(&runner, json!({"stop":first})).await["state"],
        "aborted"
    );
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
    assert_eq!(finished, status(&runner, json!({"stop":first})).await);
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
    assert_eq!(
        names(&events),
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
    assert_eq!(events[1].data["text"], r#""first" 한글"#);
    assert_eq!(events[3].data["output"]["output"], "x".repeat(262144));
    assert_eq!(events[4].data["text"], r#"a\b"#);
    assert_eq!(events[6].data["output"]["output"], "x".repeat(1024));
    assert_eq!(events[7].data["text"], "done");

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
    refused(&runner, json!({"stop":first}), "stale_turn").await;
    let mut wrong = second.clone();
    wrong["owner"]["session_id"] = json!(Uuid::new_v4());
    refused(&runner, json!({"stop":wrong}), "session_mismatch").await;
    wrong = second.clone();
    wrong["owner"]["turn_id"] = first["owner"]["turn_id"].clone();
    refused(&runner, json!({"stop":wrong}), "turn_conflict").await;
    wrong = handoff(&second, 99);
    wrong["execution_id"] = first["execution_id"].clone();
    refused(&runner, json!({"adopt":wrong}), "execution_mismatch").await;
    let busy = refused(&runner, prepare(3, 1, "say three"), "busy").await;
    assert_eq!(busy["current"], second);
    let current = status(&runner, json!({"inspect":second})).await;
    assert_eq!(current["state"], "active");
    assert_eq!(current["waiting"], json!(["1"]));

    let stopping = status(&runner, json!({"stop":second})).await;
    assert_eq!(stopping["state"], "stopping");
    assert_eq!(stopping["waiting"], json!([]));
    status(&runner, json!({"stop":second})).await;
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
    let runner = start(runner(&home)).await;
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
        refused(&runner, json!({(op):next}), "adopt_required").await;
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
        refused(&runner, json!({(op):first}), "stale_control").await;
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
    status(&runner, json!({"stop":next})).await;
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
        refused(&second, json!({(op):previous}), "execution_missing").await;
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
        let execution = reserve(&runner, prepare(seq, 1, "ask")).await;
        let activate = json!({"activate":execution});
        let (start, stop) = tokio::join!(
            runner.control(activate.clone()),
            status(&runner, json!({"stop":execution})),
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
async fn a_fork_discards_the_parents_commands_but_never_an_active_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let parent = reserve(&runner, prepare(1, 1, "say old")).await;
    let source = Uuid::from_u128(100);
    let child = Uuid::from_u128(200);
    let bind = json!({"fork":{"parent":source,"child":child}});
    let mut first = prepare(2, 1, "ask");
    first["prepare"]["owner"]["session_id"] = json!(child);
    refused(&runner, first.clone(), "session_mismatch").await;
    refused(
        &runner,
        json!({"fork":{"parent":child,"child":source}}),
        "session_mismatch",
    )
    .await;
    refused(
        &runner,
        json!({"fork":{"parent":source,"child":source}}),
        "invalid_request",
    )
    .await;
    assert_eq!(
        runner.control(bind.clone()).await.status(),
        StatusCode::NO_CONTENT
    );
    for op in ["activate", "adopt", "stop", "inspect"] {
        refused(&runner, json!({(op):parent}), "session_mismatch").await;
    }
    refused(&runner, prepare(3, 9, "say old"), "session_mismatch").await;
    let current = reserve(&runner, first).await;
    status(&runner, json!({"activate":current})).await;
    let mut events = runner.replay(&current, 0).await;
    events.until("approval.requested").await;
    assert_eq!(runner.control(bind).await.status(), StatusCode::NO_CONTENT);
    refused(
        &runner,
        json!({"fork":{"parent":child,"child":Uuid::from_u128(300)}}),
        "session_mismatch",
    )
    .await;
    assert_eq!(
        status(&runner, json!({"inspect":current})).await["state"],
        "active"
    );
    status(&runner, json!({"stop":current})).await;
    events.rest().await;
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
