//! Tests of the surfaces that the agent draws with show, the tool of the
//! runner's MCP server, which the fake harness starts and calls.

mod support;

use reqwest::StatusCode;
use serde_json::{Value, json};
use support::{
    Event, Home, PATIENCE, Running, Session, ending, names, prompt, runner, said, start,
};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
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

/// Opens a call independently of the harness, so the turn can end while it waits.
async fn open_call(runner: &Running, arguments: Value) -> UnixStream {
    let socket = format!("/tmp/aviary-runner-{}.sock", runner.child.id().unwrap());
    let mut call = UnixStream::connect(socket).await.unwrap();
    call.write_all(format!("{arguments}\n").as_bytes())
        .await
        .unwrap();
    call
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
async fn drawing(runner: &Session, id: &str, text: &str) {
    let turn = json!({"prompt": prompt(text), "surfaces": true});
    assert_eq!(runner.turn_with(id, turn).await, StatusCode::NO_CONTENT);
}

/// Runs a turn in which the agent draws, or not, to its end, and returns its
/// events.
async fn run(runner: &Session, id: &str, text: &str, surfaces: bool) -> Vec<Event> {
    let turn = json!({"prompt": prompt(text), "surfaces": surfaces});
    assert_eq!(runner.turn_with(id, turn).await, StatusCode::NO_CONTENT);
    runner.events(id).await
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_of_show_draws_surfaces_and_is_not_a_tool_call() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await;
    assert_eq!(said(&run(&runner, "t1", "tools", true).await), "show");

    let call = json!({"ui": "<a2ui>\nsurface(\"figures\")\nroot = Stat(\"Runs\", 3)\n</a2ui>"});
    let events = run(&runner, "t2", &format!("show {call} ; tool ls"), true).await;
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
    let events = run(&runner, "t1", &format!("show {nowhere}"), true).await;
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
    let events = run(&runner, "t2", &format!("show {wrong}"), true).await;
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
    let events = run(&runner, "t1", &format!("show {call}"), true).await;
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
    let unsaid = runner.run("t1", "tools ; tool a").await;
    assert_eq!(said(&unsaid), "error: no MCP server of the runner");
    assert!(!skill.exists() && !read.exists());
    let still = run(&runner, "t2", "tool b", false).await;
    assert_eq!(call(&still), "call-2");

    // A turn in which it draws: a new harness, which has both and resumes
    // the session.
    let drawing = run(&runner, "t3", "tools ; tool c ; say , ; recall", true).await;
    assert_eq!(call(&drawing), "call-1");
    assert_eq!(said(&drawing), "show,tools ; tool a\ntool b");
    assert!(skill.is_file() && read.is_file());
    let shown = std::fs::read_to_string(&skill).unwrap();
    assert!(
        shown.contains("A turn creates at most 32 surfaces"),
        "{shown}"
    );

    // And not again.
    let not = run(&runner, "t4", "tools ; mcp", false).await;
    assert_eq!(said(&not), "error: no MCP server of the runnernone");
    assert!(!skill.exists() && !read.exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_after_its_turn_draws_nothing() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    assert_eq!(said(&run(&runner, "t1", "say hi", true).await), "hi");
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
    assert_eq!(
        runner
            .turn_with("t1", json!({"prompt": prompt("sleep 2000")}))
            .await,
        StatusCode::NO_CONTENT
    );
    let ui = json!({"ui": "<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"});
    assert_eq!(
        reply(open_call(&runner, ui).await).await,
        json!({"error": "The agent draws no surfaces in this turn."})
    );
    assert_eq!(runner.cancel("t1").await, StatusCode::NO_CONTENT);
    assert!(!names(&runner.events("t1").await).contains(&"surface.update"));
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_that_waits_returns_the_answer_of_a_person() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    drawing(&runner, "t1", &format!("show {call}")).await;
    let mut following = runner.follow("t1", 0).await;
    let waiting = following.until("surface.waiting").await;
    assert_eq!(waiting.data, json!({"id": "mail", "request": "1"}));

    // Answers to other requests and turns are not taken.
    let other = json!({"text": "No"});
    assert_eq!(
        runner.answer_surface("t1", "2", other.clone()).await,
        StatusCode::NO_CONTENT
    );
    assert_eq!(
        runner.answer_surface("t0", "1", other.clone()).await,
        StatusCode::NOT_FOUND
    );
    let action = json!({"name": "send", "context": {"body": "Hi, Kim"}});
    let answer = json!({"text": "Send", "action": action, "data": {"body": "Hi, Kim"}});
    assert_eq!(
        runner.answer_surface("t1", "1", answer).await,
        StatusCode::NO_CONTENT
    );
    // Only the first answer counts.
    assert_eq!(
        runner.answer_surface("t1", "1", other).await,
        StatusCode::NO_CONTENT
    );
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
    drawing(&runner, "t2", &format!("show {call}")).await;
    let mut following = runner.follow("t2", 0).await;
    following.until("surface.waiting").await;
    runner
        .answer_surface("t2", "1", json!({"text": "Mention the call"}))
        .await;
    let rest = following.rest().await;
    assert_eq!(answered(&rest), json!({"text": "Mention the call"}));
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_waits_only_on_a_surface_of_its_turn() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": "<a2ui>\nsurface(\"a\")\nroot = Text(\"Hi\")\n</a2ui>", "waits": "b"});
    let events = run(&runner, "t1", &format!("show {call}"), true).await;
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
    drawing(&runner, "t1", &format!("ask ; show {call}")).await;
    let mut following = runner.follow("t1", 0).await;
    let asked = following.until("approval.requested").await;
    assert_eq!(asked.data["id"], "1");
    runner.answer("t1", "1", "once").await;
    let waiting = following.until("surface.waiting").await;
    assert_eq!(waiting.data["request"], "2");
    runner
        .answer_surface("t1", "2", json!({"text": "Fine"}))
        .await;
    let rest = following.rest().await;
    assert_eq!(said(&rest), r#"{"text":"Fine"}"#);
}

#[tokio::test(flavor = "multi_thread")]
async fn stopping_the_turn_ends_its_wait() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    // A harness goes on after a call that failed, and may learn only then
    // that its turn is stopped: the call's result and the cancellation reach
    // it by different ways.
    drawing(&runner, "t1", &format!("show {call} ; sleep 5000")).await;
    let mut following = runner.follow("t1", 0).await;
    following.until("surface.waiting").await;
    assert_eq!(runner.cancel("t1").await, StatusCode::NO_CONTENT);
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
    let events = run(&runner, "t1", &format!("giveup 300 {call}"), true).await;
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
        drawing(&runner, "t1", script).await;
        let mut events = runner.follow("t1", 0).await;
        events.until("approval.requested").await;
        let call = open_call(&runner, json!({"ui": DRAFT, "waits": "mail"})).await;
        let waiting = events.until("surface.waiting").await;
        assert_eq!(waiting.data, json!({"id": "mail", "request": "2"}));
        if disconnect {
            drop(call);
            assert_eq!(events.next().await.unwrap().name, "surface.cancelled");
            runner.answer("t1", "1", "once").await;
        } else {
            runner.answer("t1", "1", "once").await;
            assert_eq!(reply(call).await, json!({"error": "The turn has ended."}));
        }
        let rest = events.rest().await;
        assert_eq!(ending(&rest).name, terminal);
        runner
            .answer_surface("t1", "2", json!({"text": "late"}))
            .await;
        let replay = runner.follow("t1", waiting.seq).await.rest().await;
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
    drawing(&runner, "t1", &format!("deaf ; ask ; ask ; show {call}")).await;
    let mut events = runner.follow("t1", 0).await;
    events.until("approval.requested").await;
    runner.cancel("t1").await;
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
    drawing(&runner, "t1", "ask 2").await;
    let mut events = runner.follow("t1", 0).await;
    events.until("approval.requested").await;
    events.until("approval.requested").await;
    let call = open_call(&runner, json!({"ui": DRAFT, "waits": "mail"})).await;
    let waiting = events.until("surface.waiting").await;
    tokio::join!(
        runner.cancel("t1"),
        runner.answer("t1", "1", "once"),
        runner.answer_surface("t1", "3", json!({"text": "ok"})),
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
    assert_eq!(runner.follow("t1", waiting.seq).await.rest().await, rest);
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_waits_on_one_surface_at_a_time() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    drawing(&runner, "t1", &format!("show {call}")).await;
    let mut following = runner.follow("t1", 0).await;
    following.until("surface.waiting").await;
    // Another call that waits, as from a harness that calls tools in
    // parallel.
    let update = json!({"ui": "<a2ui>\nsurface(\"mail\", update=true)\n$/body = \"Hi\"\n</a2ui>", "waits": "mail"});
    assert_eq!(
        reply(open_call(&runner, update).await).await,
        json!({"error": "A call already waits on surface \"mail\": a turn waits on one surface at a time."})
    );
    runner
        .answer_surface("t1", "1", json!({"text": "Ok"}))
        .await;
    following.rest().await;
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_left_while_a_call_waits_tells_the_request() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let call = json!({"ui": DRAFT, "waits": "mail"});
    drawing(&runner, "t1", &format!("show {call}")).await;
    let mut following = runner.follow("t1", 0).await;
    following.until("surface.waiting").await;
    // The next turn comes as after the sandbox went back to a snapshot taken
    // while the call waited: the runner stops the turn, and refuses the next
    // one until it has stopped.
    let next = json!({"prompt": prompt("say hi"), "surfaces": true});
    assert_eq!(
        runner.turn_with("t2", next.clone()).await,
        StatusCode::CONFLICT
    );
    following.rest().await;
    assert_eq!(runner.turn_with("t2", next).await, StatusCode::NO_CONTENT);
    let events = runner.events("t2").await;
    assert_eq!(
        events[0].data["before"],
        json!({"turn": "t1", "left": true, "waiting": "1"})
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
    assert_eq!(runner.turn_with("t1", start).await, StatusCode::NO_CONTENT);
    let blocks = said(&runner.events("t1").await);
    let (text, told) = blocks.split_once('\n').expect("two blocks");
    assert_eq!(text, "texts");
    assert_eq!(
        serde_json::from_str::<Value>(told).unwrap(),
        json!({"version": "1.0", "action": {"name": "win_back", "surfaceId": "churn", "context": {"segment": "trial"}}})
    );
    // An action without a context has an empty one, and a message without
    // an action is its text alone.
    let start = json!({"prompt": prompt("texts"), "action": {"surface": "s", "name": "go"}});
    runner.turn_with("t2", start).await;
    let blocks = said(&runner.events("t2").await);
    let told = blocks.split_once('\n').expect("two blocks").1;
    assert_eq!(
        serde_json::from_str::<Value>(told).unwrap(),
        json!({"version": "1.0", "action": {"name": "go", "surfaceId": "s", "context": {}}})
    );
    assert_eq!(said(&runner.run("t3", "texts").await), "texts");
}
