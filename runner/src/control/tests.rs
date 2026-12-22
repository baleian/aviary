use super::*;
use serde_json::{Value, json};

const EXAMPLES: &str = include_str!("../../../test/turn-control/examples.json");

fn examples() -> Value {
    serde_json::from_str(EXAMPLES).unwrap()
}

fn reason(result: Result<(), Rejection>) -> Value {
    match result {
        Ok(()) => json!(""),
        Err(error) => json!(error)["reason"].clone(),
    }
}

fn uuid(id: &str) -> NonNilUuid {
    uuid::Uuid::parse_str(id).unwrap().try_into().unwrap()
}

fn execution(control_seq: i64) -> Execution {
    Execution {
        owner: Owner {
            session_id: uuid("11111111-1111-4111-8111-111111111111"),
            turn_seq: 7,
            turn_id: uuid("22222222-2222-4222-8222-222222222222"),
            control_seq,
        },
        execution_id: uuid("33333333-3333-4333-8333-333333333333"),
    }
}

const FIRST: i64 = 9_007_199_254_740_993;

#[test]
fn commands_target_one_execution_across_handoff() {
    let first = execution(FIRST);
    let next = execution(FIRST + 1);
    let examples = examples();
    let commands = examples["commands"].as_array().unwrap();
    assert_eq!(commands.len(), 9);
    for body in commands {
        match Command::parse(body.to_string().as_bytes()).unwrap() {
            Command::Fork(fork) => {
                assert_eq!(fork.parent, first.owner.session_id);
                assert_eq!(fork.child, uuid("44444444-4444-4444-8444-444444444444"));
            }
            Command::Prepare { owner, input } => {
                assert_eq!(owner, first.owner);
                assert!(input.start.surfaces);
                assert_eq!(input.start.instructions, "be brief");
            }
            Command::Activate(target) | Command::Inspect(target) => assert_eq!(target, first),
            Command::Adopt(target) | Command::Stop(target) => assert_eq!(target, next),
            Command::Events { execution, after } => assert_eq!((execution, after), (next, 12)),
            Command::AnswerApproval {
                execution,
                request,
                option_id,
            } => {
                assert_eq!(execution, next);
                assert_eq!(request, "2");
                assert_eq!(option_id, "once");
            }
            Command::AnswerSurface {
                execution,
                request,
                reply: _reply,
            } => {
                assert_eq!(execution, next);
                assert_eq!(request, "10");
            }
        }
    }
}

#[test]
fn retries_compare_the_original_input_including_extensions() {
    #[derive(Deserialize)]
    struct Retry<'a> {
        reason: String,
        #[serde(borrow)]
        input: &'a RawValue,
    }
    #[derive(Deserialize)]
    struct Examples<'a> {
        #[serde(borrow)]
        commands: Vec<&'a RawValue>,
        #[serde(borrow)]
        retries: Vec<Retry<'a>>,
    }
    let cases: Examples = serde_json::from_str(EXAMPLES).unwrap();
    let Command::Prepare { owner, input } =
        Command::parse(cases.commands[0].get().as_bytes()).unwrap()
    else {
        panic!("expected prepare");
    };
    for retry in cases.retries {
        let body = format!(
            r#"{{"prepare":{{"owner":{},"input":{}}}}}"#,
            json!(owner),
            retry.input
        );
        let Command::Prepare { input: other, .. } = Command::parse(body.as_bytes()).unwrap() else {
            panic!("expected prepare");
        };
        assert_eq!(
            reason(other.check_retry(&input.fingerprint)),
            retry.reason,
            "{body}"
        );
    }
}

#[test]
fn malformed_commands_cannot_change_the_target_or_supply_a_reservation() {
    let examples = examples();
    let commands = &examples["commands"];
    let mut bad = vec![
        json!({}),
        json!({"launch":commands[1]["activate"]}),
        json!({"activate":commands[1]["activate"], "stop":commands[7]["stop"]}),
    ];
    for (n, path, field, value) in [
        (
            0,
            "/prepare",
            "execution_id",
            json!(execution(FIRST).execution_id),
        ),
        (0, "/prepare", "input", json!({"prompt":"wrong type"})),
        (1, "/activate", "input", json!({})),
        (1, "/activate", "execution_id", json!(uuid::Uuid::nil())),
        (1, "/activate/owner", "turn_seq", json!(0)),
        (3, "/adopt/owner", "control_seq", json!(-1)),
        (
            3,
            "/adopt/owner",
            "control_seq",
            json!(9223372036854775808u64),
        ),
        (4, "/events", "after", json!(-1)),
        (5, "/answer_approval", "request", json!("")),
        (6, "/answer_surface", "request", json!("01")),
        (6, "/answer_surface", "option_id", json!("once")),
        (6, "/answer_surface", "reply", json!({"text": 42})),
        (7, "/stop/owner", "future", json!(true)),
    ] {
        let mut example = commands[n].clone();
        example.pointer_mut(path).unwrap()[field] = value;
        bad.push(example);
    }
    for body in bad {
        assert!(
            matches!(
                Command::parse(body.to_string().as_bytes()),
                Err(Rejection::InvalidRequest)
            ),
            "{body}"
        );
    }
}

#[test]
fn statuses_describe_replay_and_open_requests() {
    let first = execution(FIRST);
    let next = execution(FIRST + 1);
    let status = |execution, state, after, through, waiting| Status {
        execution,
        state,
        after,
        through,
        generation: Generation {
            bytes: through as u64 * 32,
            last_second: Rate::default(),
            peak: Rate {
                events: through as u64,
                bytes: through as u64 * 32,
            },
        },
        waiting,
    };
    let statuses = [
        status(first, State::Prepared, 0, 0, vec![]),
        status(next, State::Active, 4, 21, vec!["2".into(), "10".into()]),
        status(next, State::Stopping, 4, 23, vec![]),
        status(next, State::Finished, 4, 24, vec![]),
        status(first, State::Aborted, 0, 0, vec![]),
    ];
    let examples = examples();
    assert_eq!(json!(statuses), examples["statuses"]);
    for case in examples["replay"].as_array().unwrap() {
        let after = case["after"].as_i64().unwrap();
        assert_eq!(reason(statuses[1].check_replay(after)), case["reason"]);
    }
    for status in [&statuses[0], &statuses[4]] {
        assert_eq!(status.check_replay(0), Err(Rejection::NotActive));
    }
}

#[test]
fn every_refusal_has_a_status_and_a_reason() {
    use Rejection::*;
    let current = Execution {
        owner: Owner {
            turn_seq: 6,
            turn_id: uuid("44444444-4444-4444-8444-444444444444"),
            ..execution(5).owner
        },
        execution_id: uuid("55555555-5555-4555-8555-555555555555"),
    };
    let rejections = [
        InvalidRequest,
        ExecutionMissing,
        SessionMismatch,
        StaleTurn,
        TurnConflict,
        StaleControl,
        AdoptRequired,
        ExecutionMismatch,
        InputConflict,
        Busy { current },
        Aborted,
        NotActive,
        ReplayGap,
        ReplayAhead,
    ]
    .map(|error| json!({"status":error.status().as_u16(), "body":error}));
    assert_eq!(json!(rejections), examples()["rejections"]);
}
