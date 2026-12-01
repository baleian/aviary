//! Tests of the surfaces that the agent draws with show, the tool of the
//! runner's MCP server, which the fake harness starts and calls.

mod support;

use reqwest::StatusCode;
use serde_json::{Value, json};
use support::{Event, Home, names, runner, said, start};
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

#[tokio::test(flavor = "multi_thread")]
async fn a_call_of_show_draws_surfaces_and_is_not_a_tool_call() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await.showing();
    assert_eq!(said(&runner.run("t1", "tools").await), "show");

    let call = json!({"ui": "<a2ui>\nsurface(\"figures\")\nroot = Stat(\"Runs\", 3)\n</a2ui>"});
    let events = runner.run("t2", &format!("show {call} ; tool ls")).await;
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
    assert_eq!(said(&events), "Shown.");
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
    let runner = start(runner(&home)).await.showing();
    let nowhere = json!({"ui": "<a2ui>\nsurface(\"nowhere\", update=true)\n$/x = 1\n</a2ui>"});
    let events = runner.run("t1", &format!("show {nowhere}")).await;
    assert!(!names(&events).contains(&"surface.update"));
    let error = said(&events);
    assert!(
        error.starts_with("error: this turn has no surface \"nowhere\"."),
        "{error}"
    );
    let wrong = json!({"messages": []});
    let events = runner.run("t2", &format!("show {wrong}")).await;
    assert_eq!(
        said(&events),
        "error: unknown field `messages`, expected `ui` or `waits`"
    );
    // Without a tool title from the image, the call is a tool call.
    assert_eq!(data(&events, "tool.call")[0]["title"], "show");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_harness_draws_only_for_a_sender_that_shows_surfaces() {
    let home = Home::new();
    let skills = home.path().join("harness-skills");
    let skill = skills.join("aviary-a2ui/SKILL.md");
    let mut command = runner(&home);
    command.env("AVIARY_SKILLS_DIR", &skills);
    let runner = start(command).await;
    let run = async |id: &str, text: &str, surfaces: bool| {
        let turn = json!({"text": text, "surfaces": surfaces});
        assert_eq!(runner.turn_with(id, turn).await, StatusCode::NO_CONTENT);
        runner.events(id).await
    };
    // The fake harness numbers tool calls per process.
    let call = |events: &[Event]| {
        let call = events.iter().find(|event| event.name == "tool.call");
        call.unwrap().data["id"].clone()
    };

    // For a sender that shows none, as one that does not say that it shows
    // them, the harness has neither the runner's MCP server nor the skill.
    let unsaid = json!({"text": "tools ; tool a"});
    assert_eq!(runner.turn_with("t1", unsaid).await, StatusCode::NO_CONTENT);
    let none = runner.events("t1").await;
    assert_eq!(said(&none), "error: no MCP server of the runner");
    assert!(!skill.exists());
    let still = run("t2", "tool b", false).await;
    assert_eq!(call(&still), "call-2");

    // A sender that shows them: a new harness, which has both and resumes
    // the session.
    let shown = run("t3", "tools ; tool c ; say , ; recall", true).await;
    assert_eq!(call(&shown), "call-1");
    assert_eq!(said(&shown), "show,tools ; tool a\ntool b");
    assert!(skill.exists());
    let drawn = run("t4", &format!("show {}", json!({"ui": DRAFT})), true).await;
    assert!(names(&drawn).contains(&"surface.update"));

    // And one that shows none again.
    let again = run("t5", "tools", false).await;
    assert_eq!(said(&again), "error: no MCP server of the runner");
    assert!(!skill.exists());
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_of_show_that_fails_is_reported() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "{server}: {tool}");
    let runner = start(command).await.showing();
    let nowhere = json!({"ui": "<a2ui>\nsurface(\"nowhere\", update=true)\n$/x = 1\n</a2ui>"});
    let events = runner.run("t1", &format!("show {nowhere}")).await;
    // Reported once, after it fails, with its input and the error.
    let calls = data(&events, "tool.call");
    assert_eq!(calls.len(), 1, "{calls:?}");
    assert!(data(&events, "tool.update").is_empty());
    let call = &calls[0];
    assert_eq!(call["status"], "failed");
    assert_eq!(call["input"], nowhere);
    assert_eq!(
        call["mcp"],
        json!({"server": "aviary", "slug": "aviary", "tool": "show"})
    );
    let output = call["output"]["output"].as_str().unwrap_or_default();
    assert!(
        output.starts_with("error: this turn has no surface \"nowhere\"."),
        "{output}"
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_that_waits_returns_the_answer_of_a_person() {
    let home = Home::new();
    let runner = start(runner(&home)).await.showing();
    let call = json!({"ui": DRAFT, "waits": "mail"});
    assert_eq!(
        runner.turn("t1", &format!("show {call}")).await,
        StatusCode::NO_CONTENT
    );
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
    assert_eq!(rest.last().unwrap().data["stop_reason"], "end_turn");

    // What a person writes is an answer too.
    let call = json!({"ui": DRAFT, "waits": "mail"});
    runner.turn("t2", &format!("show {call}")).await;
    let mut following = runner.follow("t2", 0).await;
    following.until("surface.waiting").await;
    runner
        .answer_surface("t2", "1", json!({"text": "Mention the call"}))
        .await;
    let rest = following.rest().await;
    assert_eq!(answered(&rest), json!({"text": "Mention the call"}));
}

#[tokio::test(flavor = "multi_thread")]
async fn waits_are_numbered_with_the_approval_requests() {
    let home = Home::new();
    let runner = start(runner(&home)).await.showing();
    let call = json!({"ui": DRAFT, "waits": "mail"});
    runner.turn("t1", &format!("ask ; show {call}")).await;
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
    let runner = start(runner(&home)).await.showing();
    let call = json!({"ui": DRAFT, "waits": "mail"});
    // A harness goes on after a call that failed, and may learn only then
    // that its turn is stopped: the call's result and the cancellation reach
    // it by different ways.
    runner
        .turn("t1", &format!("show {call} ; sleep 5000"))
        .await;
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
    assert_eq!(rest.last().unwrap().data["stop_reason"], "cancelled");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_call_that_the_harness_cancels_ends_its_wait() {
    let home = Home::new();
    let runner = start(runner(&home)).await.showing();
    let call = json!({"ui": DRAFT, "waits": "mail"});
    let events = runner.run("t1", &format!("giveup 300 {call}")).await;
    assert_eq!(said(&events), "gave up");
    assert_eq!(
        data(&events, "surface.cancelled"),
        [json!({"id": "mail", "request": "1"})]
    );
    let cancelled = names(&events)
        .iter()
        .position(|name| *name == "surface.cancelled");
    let waiting = names(&events)
        .iter()
        .position(|name| *name == "surface.waiting");
    assert!(waiting < cancelled, "{:?}", names(&events));
}

#[tokio::test(flavor = "multi_thread")]
async fn a_turn_waits_on_one_surface_at_a_time() {
    let home = Home::new();
    let runner = start(runner(&home)).await.showing();
    let call = json!({"ui": DRAFT, "waits": "mail"});
    runner.turn("t1", &format!("show {call}")).await;
    let mut following = runner.follow("t1", 0).await;
    following.until("surface.waiting").await;
    // Another call that waits, as from a harness that calls tools in
    // parallel.
    let socket = format!("/tmp/aviary-runner-{}.sock", runner.child.id().unwrap());
    let mut other = UnixStream::connect(socket).await.unwrap();
    let call = json!({"ui": "<a2ui>\nsurface(\"mail\", update=true)\n$/body = \"Hi\"\n</a2ui>", "waits": "mail"});
    other
        .write_all(format!("{call}\n").as_bytes())
        .await
        .unwrap();
    let mut reply = String::new();
    BufReader::new(other).read_line(&mut reply).await.unwrap();
    assert_eq!(
        serde_json::from_str::<Value>(&reply).unwrap(),
        json!({"error": "A call already waits on surface \"mail\": a turn waits on one surface at a time."})
    );
    runner
        .answer_surface("t1", "1", json!({"text": "Ok"}))
        .await;
    following.rest().await;
}

#[tokio::test(flavor = "multi_thread")]
async fn drawing_needs_no_approval() {
    let home = Home::new();
    let mut command = runner(&home);
    command.env("AVIARY_MCP_TOOL_TITLE", "mcp.{server}.{tool}");
    let runner = start(command).await.showing();
    let events = runner.run("t1", "ask-for mcp.aviary.show").await;
    assert_eq!(said(&events), "once");
    assert!(!names(&events).contains(&"approval.requested"));
}

/// For a message that reports what a person did on a surface of an earlier
/// turn, the prompt has the A2UI message that tells an agent of the action
/// after the text, without the surface's data.
#[tokio::test(flavor = "multi_thread")]
async fn the_action_of_a_message_follows_its_text() {
    let home = Home::new();
    let runner = start(runner(&home)).await;
    let action = json!({
        "turn": "0193a8b0-0000-7000-8000-000000000001", "surface": "churn", "name": "win_back",
        "context": {"segment": "trial"}, "data": {"rows": [1, 2]},
    });
    let start = json!({"text": "texts", "action": action});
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
    let start = json!({"text": "texts", "action": {"turn": "t", "surface": "s", "name": "go"}});
    runner.turn_with("t2", start).await;
    let blocks = said(&runner.events("t2").await);
    let told = blocks.split_once('\n').expect("two blocks").1;
    assert_eq!(
        serde_json::from_str::<Value>(told).unwrap(),
        json!({"version": "1.0", "action": {"name": "go", "surfaceId": "s", "context": {}}})
    );
    assert_eq!(said(&runner.run("t3", "texts").await), "texts");
}
