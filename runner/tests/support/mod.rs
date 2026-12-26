//! Test helpers: running the runner binary with the fake harness, and a client
//! for its HTTP API.

#![allow(dead_code)]

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::Duration;

use ::time::OffsetDateTime;
use ::time::format_description::well_known::Rfc3339;
use futures::StreamExt;
use reqwest::StatusCode;
use serde_json::{Value, json};
use tempfile::TempDir;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixStream;
use tokio::process::{Child, Command};
use tokio::time;
use uuid::Uuid;

/// How long a test waits for the runner.
pub const PATIENCE: Duration = Duration::from_secs(20);

/// The moment that an event tells.
pub fn at(told: &Value) -> OffsetDateTime {
    OffsetDateTime::parse(told.as_str().expect("a time"), &Rfc3339).unwrap()
}

/// A temporary session home, laid out as in a sandbox: outside /tmp, which
/// a confined command has of its own.
pub struct Home(TempDir);

impl Home {
    pub fn new() -> Self {
        let home = TempDir::new_in(env!("CARGO_TARGET_TMPDIR")).unwrap();
        std::fs::create_dir(home.path().join("workspace")).unwrap();
        Self(home)
    }

    pub fn path(&self) -> &Path {
        self.0.path()
    }

    /// A path for `AVIARY_INSTRUCTIONS_FILE`.
    pub fn instructions(&self) -> PathBuf {
        self.path().join("AGENTS.md")
    }
}

/// Returns a command that runs the runner with the fake harness in `home`,
/// on a free loopback port, with the stand-in for bubblewrap.
pub fn runner(home: &Home) -> Command {
    let runner = Path::new(env!("CARGO_BIN_EXE_aviary-runner"));
    let harness = runner.with_file_name("examples").join("fake-harness");
    assert!(
        harness.is_file(),
        "{} not found: run `cargo test` for the whole package to build it",
        harness.display()
    );
    let mut command = Command::new(runner);
    command
        .env_clear()
        .env("HOME", home.path())
        .env("AVIARY_RUNNER_ADDRESS", "127.0.0.1:0")
        .env("AVIARY_HARNESS_COMMAND", harness)
        .env(
            "AVIARY_BWRAP",
            Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/support/bwrap"),
        )
        .current_dir(home.path().join("workspace"))
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::inherit())
        .kill_on_drop(true);
    command
}

/// A runner process started by a test.
pub struct Running {
    pub child: Child,
    session: Session,
}

impl std::ops::Deref for Running {
    type Target = Session;

    fn deref(&self) -> &Session {
        &self.session
    }
}

/// A client of a runner's HTTP API.
pub struct Session {
    /// The runner's base URL.
    pub url: String,
    client: reqwest::Client,
}

impl Session {
    pub fn at(url: String) -> Self {
        let client = reqwest::Client::new();
        Self { url, client }
    }
}

/// Returns the program on the PATH, if any.
pub fn on_path(program: &str) -> Option<PathBuf> {
    std::env::split_paths(&std::env::var_os("PATH")?)
        .map(|directory| directory.join(program))
        .find(|path| path.is_file())
}

/// Returns a prompt of one text block, as a turn's start request has it.
pub fn prompt(text: &str) -> Value {
    json!([{"type": "text", "text": text}])
}

/// Starts the runner and waits until it listens.
pub async fn start(mut command: Command) -> Running {
    let mut child = command.spawn().unwrap();
    let mut said = BufReader::new(child.stdout.take().unwrap()).lines();
    let line = time::timeout(PATIENCE, said.next_line())
        .await
        .expect("timed out waiting for the runner to listen")
        .unwrap()
        .expect("runner exited before listening");
    let address = line
        .strip_prefix("listening on ")
        .unwrap_or_else(|| panic!("runner printed {line:?}, want listening on <address>"));
    Running {
        child,
        session: Session::at(format!("http://{address}")),
    }
}

/// A turn event, as read from the event stream.
#[derive(Clone, Debug, PartialEq)]
pub struct Event {
    pub seq: u64,
    pub name: String,
    pub data: Value,
}

pub fn owner(seq: u64, writer: i64) -> Value {
    json!({
        "session_id": Uuid::from_u128(100),
        "turn_id": Uuid::from_u128(seq.into()),
        "turn_seq": seq,
        "control_seq": writer,
    })
}

pub fn prepare(seq: u64, writer: i64, script: &str) -> Value {
    json!({"prepare": {
        "owner": owner(seq, writer),
        "input": {"prompt":prompt(script)},
    }})
}

/// The command named op, one of those that take just an execution or stop it.
pub fn on(op: &str, execution: &Value) -> Value {
    match op {
        "stop" => stop(execution),
        _ => json!({(op):execution}),
    }
}

/// A command that stops the execution, and leaves its harness time to do so.
pub fn stop(execution: &Value) -> Value {
    stop_within(execution, 60_000)
}

/// A command that tells that the turns before the given one have ended, for
/// the session of the execution.
pub fn stop_earlier(execution: &Value, turn_seq: u64) -> Value {
    json!({"stop_earlier":{
        "session_id":execution["owner"]["session_id"],
        "turn_seq":turn_seq,
        "kill_after_milliseconds":60_000,
    }})
}

/// A command that tells that the events through a position are saved.
pub fn confirm(execution: &Value, through: u64) -> Value {
    json!({"confirm":{"execution":execution,"through":through}})
}

/// A command that stops the execution, and ends its harness if it has not
/// stopped after the milliseconds.
pub fn stop_within(execution: &Value, milliseconds: u64) -> Value {
    json!({"stop":{"execution":execution,"kill_after_milliseconds":milliseconds}})
}

pub async fn refused(runner: &Session, command: Value, reason: &str) -> Value {
    let response = runner.control(command).await;
    let code = match reason {
        "invalid_request" => StatusCode::BAD_REQUEST,
        "execution_missing" => StatusCode::NOT_FOUND,
        _ => StatusCode::CONFLICT,
    };
    assert_eq!(response.status(), code, "expected {reason}");
    let body: Value = response.json().await.unwrap();
    assert_eq!(body["reason"], reason, "{body}");
    body
}

impl Session {
    pub async fn turn(&self, seq: u64, text: &str) -> Value {
        self.turn_with(seq, json!({"prompt": prompt(text)})).await
    }

    pub async fn turn_with(&self, seq: u64, input: Value) -> Value {
        self.begin(json!({"owner":owner(seq, 1), "input":input}))
            .await
    }

    /// Like turn_with, for a Supervisor that follows no stream of the session.
    pub async fn fresh_turn(&self, seq: u64, input: Value) -> Value {
        self.begin(json!({"owner":owner(seq, 1), "input":input, "fresh":true}))
            .await
    }

    async fn begin(&self, preparation: Value) -> Value {
        let execution = reserve(self, json!({"prepare":preparation})).await;
        let active = status(self, json!({"activate":execution})).await;
        assert_eq!(active["execution"], execution);
        assert_eq!(active["state"], "active");
        execution
    }

    pub async fn answer_surface(&self, execution: &Value, request: &str, reply: Value) {
        let command =
            json!({"answer_surface":{ "execution":execution, "request":request, "reply":reply }});
        assert_eq!(self.control(command).await.status(), StatusCode::NO_CONTENT);
    }

    pub async fn cancel(&self, execution: &Value) {
        let stopped = status(self, stop(execution)).await;
        assert_eq!(stopped["execution"], *execution);
        assert_eq!(stopped["stalled_milliseconds"], 0);
        assert!(matches!(
            stopped["state"].as_str(),
            Some("stopping" | "finished")
        ));
    }

    pub async fn confirm(&self, execution: &Value, through: u64) {
        let answer = self.control(confirm(execution, through)).await;
        assert_eq!(answer.status(), StatusCode::NO_CONTENT);
    }

    /// Waits until the turn has so many bytes of events, then for the harness
    /// to say more, and returns the status.
    pub async fn stuck(&self, execution: &Value, bytes: u64) -> Value {
        let inspect = json!({"inspect":execution});
        let deadline = time::Instant::now() + PATIENCE;
        while status(self, inspect.clone()).await["generation"]["bytes"].as_u64() < Some(bytes) {
            assert!(
                time::Instant::now() < deadline,
                "the harness says too little"
            );
            time::sleep(Duration::from_millis(10)).await;
        }
        time::sleep(Duration::from_millis(500)).await;
        status(self, inspect).await
    }

    /// Returns how long the turn has gone without progress, in milliseconds.
    pub async fn stalled(&self, execution: &Value) -> u64 {
        let seen = status(self, json!({"inspect":execution})).await;
        assert_eq!(seen["state"], "active", "{seen}");
        seen["stalled_milliseconds"].as_u64().unwrap()
    }

    /// Waits until the turn has gone without progress for `most` milliseconds,
    /// and returns whether it had less than that in between.
    pub async fn stalls(&self, execution: &Value, most: u64) -> bool {
        let deadline = time::Instant::now() + PATIENCE;
        let mut progressed = false;
        let mut before = 0;
        loop {
            let stalled = self.stalled(execution).await;
            progressed |= stalled < before;
            before = stalled;
            if stalled >= most {
                return progressed;
            }
            assert!(
                time::Instant::now() < deadline,
                "still at {stalled} ms of {most}"
            );
            time::sleep(Duration::from_millis(5)).await;
        }
    }

    pub async fn answer(&self, execution: &Value, request: &str, option: &str) {
        let command = json!({"answer_approval":{ "execution":execution, "request":request, "option_id":option }});
        assert_eq!(self.control(command).await.status(), StatusCode::NO_CONTENT);
    }

    /// Writes a file of a message at the path below the home's files, and
    /// returns the status and the URI that the runner answers with.
    pub async fn file(
        &self,
        path: &str,
        content: impl Into<reqwest::Body>,
    ) -> (StatusCode, String) {
        let answer = self
            .client
            .put(format!("{}/files/{path}", self.url))
            .body(content)
            .send()
            .await
            .unwrap();
        let status = answer.status();
        let body: Value = answer.json().await.unwrap_or_default();
        (status, body["uri"].as_str().unwrap_or_default().to_owned())
    }

    /// Asks whether the runner serves.
    pub async fn healthy(&self) -> StatusCode {
        self.answered(self.client.get(format!("{}/healthz", self.url)))
            .await
            .status()
    }

    /// Returns the URL of a workspace request: `at` follows /workspace, and
    /// `query` is its query string.
    fn workspace(&self, at: &str, query: &[(&str, &str)]) -> reqwest::Url {
        let mut url = reqwest::Url::parse(&format!("{}/workspace{at}", self.url)).unwrap();
        url.query_pairs_mut().extend_pairs(query);
        url
    }

    /// Asks for a listing with `at` "", or for search results with `at`
    /// "/search". Returns the status and the body.
    pub async fn asked(&self, at: &str, query: &[(&str, &str)]) -> (StatusCode, Value) {
        let answer = self
            .answered(self.client.get(self.workspace(at, query)))
            .await;
        (answer.status(), answer.json().await.unwrap())
    }

    /// Reads the workspace file at the path, or a range of it.
    /// Returns the status, the Content-Range header, and the body.
    pub async fn content(&self, path: &str, range: Option<&str>) -> (StatusCode, String, Vec<u8>) {
        let (status, headers, body) = self.read(path, range).await;
        let told = headers
            .get("Content-Range")
            .map(|told| told.to_str().unwrap().to_owned())
            .unwrap_or_default();
        (status, told, body)
    }

    /// Reads the workspace file at the path, or a range of it. Returns the
    /// status, the headers, and the body.
    pub async fn read(
        &self,
        path: &str,
        range: Option<&str>,
    ) -> (StatusCode, reqwest::header::HeaderMap, Vec<u8>) {
        let mut request = self
            .client
            .get(self.workspace("/content", &[("path", path)]));
        if let Some(range) = range {
            request = request.header("Range", range);
        }
        let answer = self.answered(request).await;
        (
            answer.status(),
            answer.headers().clone(),
            answer.bytes().await.unwrap().to_vec(),
        )
    }

    /// Writes the workspace file at the path. Returns the status and the
    /// body.
    pub async fn store(
        &self,
        path: &str,
        content: impl Into<reqwest::Body>,
    ) -> (StatusCode, Value) {
        self.store_if(path, content, &[]).await
    }

    /// Writes the workspace file at the path, with the headers, which tell
    /// what the write requires. Returns the status and the body.
    pub async fn store_if(
        &self,
        path: &str,
        content: impl Into<reqwest::Body>,
        headers: &[(&str, &str)],
    ) -> (StatusCode, Value) {
        let url = self.workspace("/content", &[("path", path)]);
        let mut request = self.client.put(url).body(content);
        for (name, value) in headers {
            request = request.header(*name, *value);
        }
        let answer = self.answered(request).await;
        (answer.status(), answer.json().await.unwrap())
    }

    /// Makes the workspace directory at the path. Returns the status and
    /// the body.
    pub async fn make(&self, path: &str) -> (StatusCode, Value) {
        let url = self.workspace("/directory", &[("path", path)]);
        let answer = self.answered(self.client.put(url)).await;
        (answer.status(), answer.json().await.unwrap())
    }

    /// Deletes what is at the path of the workspace. Returns the status,
    /// and the body of a refusal.
    pub async fn delete(&self, path: &str) -> (StatusCode, Value) {
        let url = self.workspace("", &[("path", path)]);
        let answer = self.answered(self.client.delete(url)).await;
        let status = answer.status();
        (status, answer.json().await.unwrap_or(Value::Null))
    }

    /// Moves what is at `from` in the workspace to `to`. Returns the status
    /// and the body.
    pub async fn rename(&self, from: &str, to: &str) -> (StatusCode, Value) {
        let url = self.workspace("/move", &[("from", from), ("to", to)]);
        let answer = self.answered(self.client.post(url)).await;
        (answer.status(), answer.json().await.unwrap())
    }

    /// Reads the workspace directory at the path as an archive.
    /// Returns the status, the Content-Type header, and the body.
    pub async fn archive(&self, path: &str) -> (StatusCode, String, Vec<u8>) {
        let url = self.workspace("/archive", &[("path", path)]);
        let answer = self.answered(self.client.get(url)).await;
        let told = answer.headers()["Content-Type"]
            .to_str()
            .unwrap()
            .to_owned();
        (
            answer.status(),
            told,
            answer.bytes().await.unwrap().to_vec(),
        )
    }

    async fn answered(&self, request: reqwest::RequestBuilder) -> reqwest::Response {
        time::timeout(PATIENCE, request.send())
            .await
            .expect("timed out waiting for the runner")
            .unwrap()
    }

    pub async fn control(&self, command: Value) -> reqwest::Response {
        self.answered(
            self.client
                .post(format!("{}/control", self.url))
                .json(&command),
        )
        .await
    }

    pub async fn replay(&self, execution: &Value, after: u64) -> Following {
        let answer = self
            .control(json!({"events":{"execution":execution,"after":after}}))
            .await;
        assert_eq!(answer.status(), StatusCode::OK);
        Following::new(answer)
    }

    pub async fn events(&self, execution: &Value) -> Vec<Event> {
        self.replay(execution, 0).await.rest().await
    }

    pub async fn run(&self, seq: u64, text: &str) -> Vec<Event> {
        let execution = self.turn(seq, text).await;
        self.events(&execution).await
    }
}

/// Opens a call independently of the harness, so the turn can end while it waits.
pub async fn open_call(runner: &Running, arguments: Value) -> UnixStream {
    let socket = format!("/tmp/aviary-runner-{}.sock", runner.child.id().unwrap());
    let mut call = UnixStream::connect(socket).await.unwrap();
    call.write_all(format!("{arguments}\n").as_bytes())
        .await
        .unwrap();
    call
}

pub async fn status(runner: &Session, command: Value) -> Value {
    let response = runner.control(command).await;
    assert_eq!(response.status(), StatusCode::OK);
    response.json().await.unwrap()
}

pub async fn reserve(runner: &Session, command: Value) -> Value {
    let prepared = status(runner, command.clone()).await;
    let execution = &prepared["execution"];
    assert_eq!(execution["owner"], command["prepare"]["owner"]);
    assert_eq!(
        prepared,
        json!({
            "execution":execution, "state":"prepared", "after":0, "digest":"0".repeat(64), "through":0, "waiting":[],
            "stalled_milliseconds":0,
            "generation":{"bytes":0,"last_second":{"events":0,"bytes":0},"peak":{"events":0,"bytes":0}},
        })
    );
    assert_eq!(
        Uuid::parse_str(execution["execution_id"].as_str().unwrap())
            .unwrap()
            .get_version_num(),
        4
    );
    execution.clone()
}

/// An open event stream of a turn.
pub struct Following {
    bytes: std::pin::Pin<Box<dyn futures::Stream<Item = reqwest::Result<Vec<u8>>> + Send>>,
    read: String,
    /// The beginning of a character whose rest is on its way.
    begun: Vec<u8>,
}

impl Following {
    pub fn new(answer: reqwest::Response) -> Self {
        Following {
            bytes: Box::pin(
                answer
                    .bytes_stream()
                    .map(|bytes| bytes.map(|bytes| bytes.to_vec())),
            ),
            read: String::new(),
            begun: Vec::new(),
        }
    }

    /// Returns the next event, or `None` when the stream ends.
    pub async fn next(&mut self) -> Option<Event> {
        // Keep-alive comments do not make it wait any longer.
        let deadline = time::Instant::now() + PATIENCE;
        loop {
            // An event ends with a blank line. Keep-alive comments, which
            // start with a colon, have no fields and are skipped.
            while let Some(end) = self.read.find("\n\n") {
                let block: String = self.read.drain(..end + 2).collect();
                let field = |name: &str| {
                    block
                        .lines()
                        .find_map(|line| line.strip_prefix(name))
                        .map(|value| value.trim_start().to_owned())
                };
                if let (Some(seq), Some(name), Some(data)) =
                    (field("id:"), field("event:"), field("data:"))
                {
                    return Some(Event {
                        seq: seq.parse().unwrap(),
                        name,
                        data: serde_json::from_str(&data).unwrap(),
                    });
                }
            }
            let bytes = time::timeout_at(deadline, self.bytes.next())
                .await
                .expect("timed out waiting for an event")?;
            self.begun.extend(bytes.unwrap());
            let whole = match std::str::from_utf8(&self.begun) {
                Ok(text) => text.len(),
                Err(error) => error.valid_up_to(),
            };
            let rest = self.begun.split_off(whole);
            let text = std::mem::replace(&mut self.begun, rest);
            self.read.push_str(&String::from_utf8(text).unwrap());
        }
    }
}

impl Following {
    /// Returns the next event named `name`, skipping the others.
    pub async fn until(&mut self, name: &str) -> Event {
        loop {
            let event = self
                .next()
                .await
                .unwrap_or_else(|| panic!("the turn ended before {name}"));
            if event.name == name {
                return event;
            }
        }
    }

    /// Returns the events until the end of the turn.
    pub async fn rest(&mut self) -> Vec<Event> {
        let mut events = Vec::new();
        while let Some(event) = self.next().await {
            events.push(event);
        }
        events
    }
}

/// Returns the agent's message: the text of the message.delta events.
pub fn said(events: &[Event]) -> String {
    events
        .iter()
        .filter(|event| event.name == "message.delta")
        .filter_map(|event| event.data["text"].as_str())
        .collect()
}

/// Returns the events with their bodies back in place, as whoever reads the
/// record has them, and without the pieces. A body is gone once no value of
/// its tool or plan names it, as it is for the Supervisor.
pub fn whole(events: &[Event]) -> Vec<Event> {
    let mut bodies: HashMap<String, String> = HashMap::new();
    // Those that a tool or a plan names, each with the field that has it.
    let mut named: HashMap<String, Vec<(String, String)>> = HashMap::new();
    let mut whole = Vec::new();
    for event in events {
        assert!(event.data.to_string().len() <= 2 << 20, "{}", event.name);
        let mut event = event.clone();
        if event.name == "body" {
            let (id, text) = (event.data["body"].as_str(), event.data["text"].as_str());
            let (id, text) = (id.unwrap().to_owned(), text.unwrap());
            assert!(text.len() <= 256 << 10);
            assert!(bodies.contains_key(&id) || id == event.seq.to_string());
            let body = bodies.entry(id).or_default();
            assert_eq!(event.data["start"], body.len());
            body.push_str(text);
            continue;
        }
        let refs = event.data.as_object_mut().unwrap().remove("bodies");
        let session = event.data["session_id"].to_string();
        // The data of a session's event has the harness beside it.
        let data = match event.data.get("harness_id").is_some() {
            true => &mut event.data["data"],
            false => &mut event.data,
        };
        let refs: Vec<Value> =
            refs.map_or(Vec::new(), |refs| serde_json::from_value(refs).unwrap());
        // An event of a tool has what changed of it, and one of a plan all.
        let item = match event.name.as_str() {
            "tool.call" | "tool.update" => Some(data["id"].to_string()),
            "plan.update" => Some(String::new()),
            _ => None,
        };
        if let Some(item) = item {
            let named = named.entry(session + &item).or_default();
            let before = named.clone();
            named.retain(|(field, _)| event.name != "plan.update" && data.get(field).is_none());
            named.extend(refs.iter().map(|named| {
                let field = named["at"].as_str().unwrap().split('/').nth(1).unwrap();
                let body = named["body"].as_str().unwrap();
                (field.to_owned(), body.to_owned())
            }));
            for (_, body) in before {
                if !named.iter().any(|(_, still)| *still == body) {
                    bodies.remove(&body);
                }
            }
        }
        for named in refs {
            let end = named["end"].as_u64().unwrap() as usize;
            let body = &bodies[named["body"].as_str().unwrap()][..end];
            let value = data.pointer_mut(named["at"].as_str().unwrap()).unwrap();
            *value = match named["json"] == true {
                true => serde_json::from_str(body).unwrap(),
                false if named["appends"] == true => {
                    json!(value.as_str().unwrap().to_owned() + body)
                }
                false => json!(body),
            };
        }
        whole.push(event);
    }
    whole
}

/// Returns how much text the pieces of bodies have.
pub fn sent(events: &[Event]) -> usize {
    let pieces = events.iter().filter(|event| event.name == "body");
    pieces.map(|e| e.data["text"].as_str().unwrap().len()).sum()
}

pub fn names(events: &[Event]) -> Vec<&str> {
    events.iter().map(|event| event.name.as_str()).collect()
}

/// Returns the last event, which ends the turn.
pub fn ending(events: &[Event]) -> &Event {
    events.last().expect("turn has no events")
}
