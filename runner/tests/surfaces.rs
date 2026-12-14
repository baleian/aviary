//! Tests of the surfaces that the agent draws with show, the tool of the
//! runner's MCP server, which the fake harness starts and calls.

mod support;

use reqwest::StatusCode;
use serde_json::{Value, json};
use support::{Event, Home, Session, names, prompt, runner, said, start};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixStream;

fn data(events: &[Event], name: &str) -> Vec<Value> {
    events
        .iter()
        .filter(|event| event.name == name)
        .map(|event| event.data.clone())
        .collect()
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
        "error: unknown field `messages`, expected `ui`"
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
    // The runner's socket, which the environment of the tests does not move
    // from /tmp.
    let socket = format!("/tmp/aviary-runner-{}.sock", runner.child.id().unwrap());
    let mut call = UnixStream::connect(socket).await.unwrap();
    let ui = json!({"ui": "<a2ui>\nsurface(\"late\")\nroot = Text(\"Hi\")\n</a2ui>"});
    call.write_all(format!("{ui}\n").as_bytes()).await.unwrap();
    let mut reply = String::new();
    BufReader::new(call).read_line(&mut reply).await.unwrap();
    assert_eq!(
        serde_json::from_str::<Value>(&reply).unwrap(),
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
    // A command of the agent's that finds the runner's socket.
    let socket = format!("/tmp/aviary-runner-{}.sock", runner.child.id().unwrap());
    let mut call = UnixStream::connect(socket).await.unwrap();
    let ui = json!({"ui": "<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"});
    call.write_all(format!("{ui}\n").as_bytes()).await.unwrap();
    let mut reply = String::new();
    BufReader::new(call).read_line(&mut reply).await.unwrap();
    assert_eq!(
        serde_json::from_str::<Value>(&reply).unwrap(),
        json!({"error": "The agent draws no surfaces in this turn."})
    );
    assert_eq!(runner.cancel("t1").await, StatusCode::NO_CONTENT);
    assert!(!names(&runner.events("t1").await).contains(&"surface.update"));
}
