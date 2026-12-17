//! Test helpers: running the runner binary with the fake harness, and a client
//! for its HTTP API.

#![allow(dead_code)]

use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::Duration;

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

impl Session {
    /// Starts a turn with only a message.
    pub async fn turn(&self, id: &str, text: &str) -> StatusCode {
        self.turn_with(id, json!({"prompt": prompt(text)})).await
    }

    /// Starts a turn with the given request body.
    pub async fn turn_with(&self, id: &str, start: Value) -> StatusCode {
        self.sent(
            self.client
                .put(format!("{}/turns/{id}", self.url))
                .json(&start),
        )
        .await
    }

    /// Answers the surface on which a call of show waits.
    pub async fn answer_surface(&self, id: &str, request: &str, answer: Value) -> StatusCode {
        self.sent(
            self.client
                .put(format!("{}/turns/{id}/surfaces/{request}", self.url))
                .json(&answer),
        )
        .await
    }

    pub async fn cancel(&self, id: &str) -> StatusCode {
        self.sent(self.client.post(format!("{}/turns/{id}/cancel", self.url)))
            .await
    }

    pub async fn answer(&self, id: &str, request: &str, option: &str) -> StatusCode {
        self.sent(
            self.client
                .put(format!("{}/turns/{id}/approvals/{request}", self.url))
                .json(&json!({"option_id": option})),
        )
        .await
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
        self.sent(self.client.get(format!("{}/healthz", self.url)))
            .await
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

    async fn sent(&self, request: reqwest::RequestBuilder) -> StatusCode {
        time::timeout(PATIENCE, request.send())
            .await
            .expect("timed out waiting for the runner")
            .unwrap()
            .status()
    }

    /// Opens the turn's event stream after event number `after`, or from the
    /// start if it is 0.
    pub async fn follow(&self, id: &str, after: u64) -> Following {
        let mut request = self.client.get(format!("{}/turns/{id}/events", self.url));
        if after > 0 {
            request = request.header("Last-Event-ID", after);
        }
        Following::new(self.answered(request).await)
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

    /// Returns all events of the turn, once it has ended.
    pub async fn events(&self, id: &str) -> Vec<Event> {
        let mut following = self.follow(id, 0).await;
        assert_eq!(following.status, StatusCode::OK, "GET /turns/{id}/events");
        following.rest().await
    }

    /// Runs a turn to its end and returns its events.
    pub async fn run(&self, id: &str, text: &str) -> Vec<Event> {
        assert_eq!(self.turn(id, text).await, StatusCode::NO_CONTENT);
        self.events(id).await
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
            "execution":execution, "state":"prepared", "after":0, "through":0, "waiting":[],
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
    pub status: StatusCode,
    bytes: std::pin::Pin<Box<dyn futures::Stream<Item = reqwest::Result<Vec<u8>>> + Send>>,
    read: String,
}

impl Following {
    fn new(answer: reqwest::Response) -> Self {
        Following {
            status: answer.status(),
            bytes: Box::pin(
                answer
                    .bytes_stream()
                    .map(|bytes| bytes.map(|bytes| bytes.to_vec())),
            ),
            read: String::new(),
        }
    }

    /// Returns the next event, or `None` when the stream ends.
    pub async fn next(&mut self) -> Option<Event> {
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
            let bytes = time::timeout(PATIENCE, self.bytes.next())
                .await
                .expect("timed out waiting for an event")?;
            self.read
                .push_str(&String::from_utf8(bytes.unwrap()).unwrap());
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

pub fn names(events: &[Event]) -> Vec<&str> {
    events.iter().map(|event| event.name.as_str()).collect()
}

/// Returns the last event, which ends the turn.
pub fn ending(events: &[Event]) -> &Event {
    events.last().expect("turn has no events")
}
