//! Tests that the harness images run sessions as the runner needs them to.
//!
//! A session runs in a container of the image, started the way a sandbox
//! starts it, and the test sends turns to its runner. The containers share an
//! internal network with mock-llm, which serves as their model, their MCP
//! servers over HTTP and a forward proxy that refuses every request, so the
//! test sees anything else they fetch.
//!
//! The tests are ignored unless asked for, since they need the images:
//! AVIARY_HARNESS_IMAGES lists the harness images to test,
//! AVIARY_RUNNER_IMAGE names the runner's image, and AVIARY_MODEL_IMAGE names
//! mock-llm's.

mod support;

use std::future::Future;
use std::process::Stdio;
use std::sync::Arc;
use std::sync::atomic::{AtomicU32, Ordering};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use reqwest::StatusCode;
use serde_json::{Value, json};
use tokio::io::AsyncWriteExt;
use tokio::process::Command;
use tokio::time;

use support::{Event, Following, Session, at, reserve, said, status, stop};
use uuid::Uuid;

/// How long a test waits for a container to start or for the next event of a
/// turn.
const PATIENCE: Duration = Duration::from_secs(120);

/// mock-llm's API key. With no egress gateway in between, the harness is
/// given the real key.
const KEY: &str = "the-key-of-the-model";

/// The value of the provider's header X-Probe, which every model request
/// carries.
const PROVIDER_PROBE: &str = "a-header-of-the-provider";

const PROXY: &str = "http://turn:the-key-of-the-model@model:8080";

/// Forwards a port of the host to the runner, since the internal network
/// publishes no ports.
const FORWARDER_IMAGE: &str =
    "alpine/socat:1.8.1.3@sha256:71131702f671a88b3808a70b7330f9679cd9b9933adcafadc191508edfe55bba";

/// How long a test waits for the runner before it starts another forwarder.
const FORWARDER_PATIENCE: Duration = Duration::from_secs(10);

/// The forwarder's image at Docker Hub, or at the mirror that DOCKER_IO names.
fn forwarder_image() -> String {
    let registry = std::env::var("DOCKER_IO").unwrap_or_else(|_| "docker.io".to_owned());
    format!("{registry}/{FORWARDER_IMAGE}")
}

fn images() -> Vec<String> {
    let images = std::env::var("AVIARY_HARNESS_IMAGES")
        .expect("AVIARY_HARNESS_IMAGES is not set: it lists the harness images to test");
    let names: Vec<_> = images.split_whitespace().map(str::to_owned).collect();
    assert!(!names.is_empty(), "AVIARY_HARNESS_IMAGES is empty");
    names
}

/// The image of mock-llm, if AVIARY_MODEL_IMAGE does not name another.
fn model_image() -> String {
    std::env::var("AVIARY_MODEL_IMAGE").unwrap_or_else(|_| "aviary-mock-llm:dev".to_owned())
}

/// The image of the runner, which a sandbox mounts at /opt/aviary.
fn runner_image() -> String {
    std::env::var("AVIARY_RUNNER_IMAGE")
        .expect("AVIARY_RUNNER_IMAGE is not set: it names the image of the runner")
}

/// Runs docker and returns its trimmed standard output. Panics if it fails.
async fn docker(arguments: &[&str]) -> String {
    let ran = Command::new("docker")
        .args(arguments)
        .output()
        .await
        .expect("run docker");
    assert!(
        ran.status.success(),
        "docker {arguments:?} failed: {}",
        String::from_utf8_lossy(&ran.stderr)
    );
    String::from_utf8_lossy(&ran.stdout).trim().to_owned()
}

/// Returns a unique word that starts with `prefix`.
fn word(prefix: &str) -> String {
    static MADE: AtomicU32 = AtomicU32::new(0);
    let since = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default();
    format!(
        "{prefix}-{:x}{:x}",
        since.as_nanos() & 0xffff_ffff,
        MADE.fetch_add(1, Ordering::Relaxed)
    )
}

/// The test environment of a harness image: a network of its own, with
/// mock-llm on it.
struct Bench {
    image: String,
    /// Unique on the machine. It names and labels the Docker objects of the
    /// bench.
    name: String,
    made: AtomicU32,
}

/// A turn's message, with the agent's instructions and the MCP servers of the
/// session.
#[derive(Default)]
struct Message<'a> {
    text: &'a str,
    /// The turn's prompt, if it is not one text block with text.
    prompt: Option<Value>,
    instructions: &'a str,
    mcp_servers: &'a [Value],
    /// The model of the turn, if not "mock".
    model: &'a str,
    /// Whether the agent draws surfaces in the turn.
    surfaces: bool,
    /// The press of a button on a surface of an earlier turn that the
    /// message reports.
    action: Option<&'a Value>,
}

impl Bench {
    async fn new(image: &str) -> Arc<Self> {
        let bench = Arc::new(Self {
            image: image.to_owned(),
            name: word("aviary-test"),
            made: AtomicU32::new(0),
        });
        let label = bench.label();
        // No route out, as from a sandbox.
        docker(&[
            "network",
            "create",
            "--internal",
            "--label",
            &label,
            &bench.name,
        ])
        .await;
        let model = format!("{}-model", bench.name);
        docker(&[
            "run",
            "--detach",
            "--name",
            &model,
            "--label",
            &label,
            "--network",
            &bench.name,
            "--network-alias",
            "model",
            "--env",
            &format!("MOCK_LLM_API_KEY={KEY}"),
            &model_image(),
        ])
        .await;
        let began = Instant::now();
        while !docker(&["logs", &model]).await.contains("listening") {
            assert!(began.elapsed() < PATIENCE, "mock-llm did not start");
            time::sleep(Duration::from_millis(50)).await;
        }
        bench
    }

    fn label(&self) -> String {
        format!("aviary-test={}", self.name)
    }

    fn next(&self, what: &str) -> String {
        format!(
            "{}-{what}-{}",
            self.name,
            self.made.fetch_add(1, Ordering::Relaxed)
        )
    }

    /// Returns what mock-llm has logged, a JSON object a line.
    async fn logged(&self) -> Vec<Value> {
        let log = docker(&["logs", &format!("{}-model", self.name)]).await;
        log.lines()
            .filter_map(|line| serde_json::from_str(line).ok())
            .collect()
    }

    /// Returns the hosts that the harness and the agent's tools asked the
    /// proxy for.
    async fn asked(&self) -> Vec<String> {
        let mut hosts: Vec<String> = self
            .logged()
            .await
            .iter()
            .filter(|line| line["msg"] == "refused proxy request")
            .filter_map(|line| line["host"].as_str().map(str::to_owned))
            .collect();
        hosts.sort();
        hosts.dedup();
        hosts
    }

    /// Reports whether the model has refused a request because it carried a
    /// picture.
    async fn refused_a_picture(&self) -> bool {
        let logged = self.logged().await;
        logged
            .iter()
            .any(|line| line["failure"] == "the model takes no pictures")
    }

    /// Starts a new session, with a new volume as its home.
    async fn session(&self) -> Sitting {
        let home = self.next("home");
        docker(&["volume", "create", "--label", &self.label(), &home]).await;
        self.sitting(home).await
    }

    /// Moves the session to a new container with the same home, as when a
    /// sandbox wakes from a snapshot that kept only its files.
    async fn again(&self, sitting: Sitting) -> Sitting {
        docker(&["rm", "--force", &sitting.harness]).await;
        let mut resumed = self.sitting(sitting.home).await;
        resumed.session_id = sitting.session_id;
        resumed.turns = sitting.turns;
        resumed
    }

    /// Starts a session container on the `home` volume, run as a sandbox runs
    /// its image: as the agent's user, who cannot become root, in /, with the
    /// runner from its own image, which can make the namespaces that confine
    /// the harness, as in gVisor.
    async fn sitting(&self, home: String) -> Sitting {
        let label = self.label();
        let harness = self.next("harness");
        docker(&[
            "run",
            "--detach",
            "--name",
            &harness,
            "--label",
            &label,
            "--network",
            &self.name,
            "--user",
            "10000:10000",
            "--cap-drop",
            "ALL",
            "--security-opt",
            "no-new-privileges",
            "--security-opt",
            "seccomp=unconfined",
            "--security-opt",
            "apparmor=unconfined",
            "--security-opt",
            "systempaths=unconfined",
            "--workdir",
            "/",
            "--volume",
            &format!("{home}:/home"),
            "--mount",
            &format!("type=image,source={},target=/opt/aviary", runner_image()),
            "--env",
            "HOME=/home",
            &self.image,
            "/opt/aviary/aviary-runner",
        ])
        .await;
        let mut sitting = Sitting {
            image: self.image.clone(),
            harness,
            home,
            runner: Session::at(String::new()),
            session_id: Uuid::new_v4(),
            turns: AtomicU32::new(0),
        };
        // The ways to the runner, one through each forwarder.
        let mut ways: Vec<Session> = Vec::new();
        let began = Instant::now();
        loop {
            // The forwarder starts with its published port and joins the
            // network afterwards: Docker sometimes leaves the port
            // unconnected when a container starts with both.
            let forwarder = self.next("forwarder");
            docker(&[
                "run",
                "--detach",
                "--name",
                &forwarder,
                "--label",
                &label,
                "--publish",
                "127.0.0.1::8700",
                &forwarder_image(),
                "tcp-listen:8700,fork,reuseaddr",
                &format!("tcp-connect:{}:8700", sitting.harness),
            ])
            .await;
            docker(&["network", "connect", &self.name, &forwarder]).await;
            let port = docker(&["port", &forwarder, "8700/tcp"]).await;
            ways.push(Session::at(format!("http://{port}")));
            // Docker sometimes leaves the port unconnected all the same, for
            // a while or for good, so another forwarder joins this one after
            // some time, and the first way that answers is taken.
            let added = Instant::now();
            while added.elapsed() < FORWARDER_PATIENCE {
                for way in 0..ways.len() {
                    if listens(&ways[way]).await {
                        sitting.runner = ways.swap_remove(way);
                        return sitting;
                    }
                }
                time::sleep(Duration::from_millis(50)).await;
            }
            assert!(
                began.elapsed() < PATIENCE,
                "{}: timed out waiting for the runner\n{}",
                self.image,
                sitting.log()
            );
        }
    }
}

/// Reports whether the runner responds. The request times out, since a
/// connection to a container that has just started can hang.
async fn listens(runner: &Session) -> bool {
    let client = reqwest::Client::new();
    let asking = client.get(format!("{}/healthz", runner.url)).send();
    let asked = time::timeout(Duration::from_secs(2), asking).await;
    matches!(asked, Ok(Ok(answer)) if answer.status() == StatusCode::OK)
}

impl Drop for Bench {
    fn drop(&mut self) {
        let docker = |arguments: &[&str]| {
            let ran = std::process::Command::new("docker")
                .args(arguments)
                .output();
            String::from_utf8_lossy(&ran.map(|ran| ran.stdout).unwrap_or_default()).into_owned()
        };
        let filter = format!("label={}", self.label());
        for (list, remove) in [
            (
                vec!["ps", "--all", "--quiet"],
                vec!["rm", "--force", "--volumes"],
            ),
            (
                vec!["volume", "ls", "--quiet"],
                vec!["volume", "rm", "--force"],
            ),
            (vec!["network", "ls", "--quiet"], vec!["network", "rm"]),
        ] {
            let mut list = list;
            list.extend(["--filter", &filter]);
            let found = docker(&list);
            let mut remove = remove;
            remove.extend(found.split_whitespace());
            if found.trim().is_empty() {
                continue;
            }
            docker(&remove);
        }
    }
}

/// A running session: its container, which runs the runner, and its home
/// volume.
struct Sitting {
    image: String,
    harness: String,
    home: String,
    runner: Session,
    session_id: Uuid,
    turns: AtomicU32,
}

impl Sitting {
    async fn uses_v2(&self) -> bool {
        docker(&[
            "exec",
            &self.harness,
            "sh",
            "-c",
            r#"echo "$AVIARY_ACP_VERSION""#,
        ])
        .await
            == "2"
    }

    /// Returns the container's log, which holds the output of the runner and
    /// the harness.
    fn log(&self) -> String {
        let logged = std::process::Command::new("docker")
            .args(["logs", &self.harness])
            .output()
            .expect("run docker");
        format!(
            "{}{}",
            String::from_utf8_lossy(&logged.stdout),
            String::from_utf8_lossy(&logged.stderr)
        )
    }

    /// Starts the next turn of the session.
    async fn start(&self, message: Message<'_>) -> Turn<'_> {
        let owner = json!({
            "session_id": self.session_id,
            "turn_id": Uuid::new_v4(),
            "turn_seq": self.turns.fetch_add(1, Ordering::Relaxed) + 1,
            "control_seq": 1,
        });
        let environment = json!({
            "AVIARY_LLM_BASE_URL": "http://model:8080/v1",
            "AVIARY_LLM_MODEL": if message.model.is_empty() { "mock" } else { message.model },
            "AVIARY_LLM_API_KEY": KEY,
            "AVIARY_LLM_HEADERS": json!({"x-probe": PROVIDER_PROBE}).to_string(),
            // The test sees what else the harness fetches.
            "HTTP_PROXY": PROXY, "HTTPS_PROXY": PROXY, "NO_PROXY": "localhost,127.0.0.1,::1,model",
            "http_proxy": PROXY, "https_proxy": PROXY, "no_proxy": "localhost,127.0.0.1,::1,model",
            "NODE_USE_ENV_PROXY": "1",
        });
        let input = json!({
            "session_events":true,
            "prompt": message.prompt.unwrap_or_else(|| json!([{"type": "text", "text": message.text}])),
            "instructions": message.instructions,
            "environment": environment,
            "mcp_servers": message.mcp_servers,
            "surfaces": message.surfaces,
            "action": message.action,
        });
        let execution = reserve(
            &self.runner,
            json!({"prepare":{"owner":owner, "input":input}}),
        )
        .await;
        let started = status(&self.runner, json!({"activate":execution})).await;
        assert_eq!(started["state"], "active", "{}", self.image);
        let following = self.runner.replay(&execution, 0).await;
        Turn {
            sitting: self,
            execution,
            following,
            events: Vec::new(),
        }
    }

    /// Runs the next turn of the session to its end.
    async fn run(&self, message: Message<'_>) -> Ended {
        self.start(message).await.end().await
    }

    /// Runs a turn with only a message.
    async fn say(&self, text: &str) -> Ended {
        let text = Message {
            text,
            ..Message::default()
        };
        self.run(text).await
    }

    /// Lists the files in the session's workspace.
    async fn files(&self) -> String {
        docker(&["exec", &self.harness, "ls", "/home/workspace"]).await
    }

    /// Writes a file in the session's sandbox, as the agent's user.
    async fn write(&self, path: &str, content: &[u8]) {
        let written = r#"mkdir -p "$(dirname "$1")" && cat > "$1""#;
        let mut writing = Command::new("docker")
            .args(["exec", "--interactive", &self.harness])
            .args(["sh", "-c", written, "sh", path])
            .stdin(Stdio::piped())
            .spawn()
            .expect("run docker");
        let mut input = writing.stdin.take().expect("no stdin");
        input.write_all(content).await.expect("write to docker");
        drop(input);
        let status = writing.wait().await.expect("wait for docker");
        assert!(status.success(), "{}: write {path}", self.image);
    }

    /// Returns the size of the session's home in megabytes.
    async fn megabytes(&self) -> u64 {
        let used = docker(&[
            "exec",
            &self.harness,
            "du",
            "--summarize",
            "--block-size=1M",
            "/home",
        ])
        .await;
        used.split_whitespace().next().unwrap().parse().unwrap()
    }

    /// Kills the harness between turns, as if it had crashed: every child of
    /// the runner, which is PID 1.
    async fn end_harness(&self) {
        let ended = "for stat in /proc/[0-9]*/stat; do read -r pid name state parent rest < $stat; \
                     [ \"$parent\" != 1 ] || kill \"$pid\"; done";
        docker(&["exec", &self.harness, "sh", "-c", ended]).await;
        time::sleep(Duration::from_millis(500)).await;
    }

    /// Returns the CPU seconds that the container has used.
    async fn cpu(&self) -> f64 {
        let stat = docker(&["exec", &self.harness, "cat", "/sys/fs/cgroup/cpu.stat"]).await;
        let used = stat
            .lines()
            .find_map(|line| line.strip_prefix("usage_usec "))
            .expect("no usage_usec in cpu.stat");
        used.trim().parse::<f64>().unwrap() / 1e6
    }
}

/// A running turn.
struct Turn<'a> {
    sitting: &'a Sitting,
    execution: Value,
    following: Following,
    /// The events read so far.
    events: Vec<Event>,
}

/// A turn that has ended.
struct Ended {
    image: String,
    events: Vec<Event>,
    /// The container's log, for failure messages.
    log: String,
}

/// Returns the data of the tool events, concatenated.
fn tools(events: &[Event]) -> String {
    events
        .iter()
        .filter(|event| event.name.starts_with("tool."))
        .map(|event| event.data.to_string())
        .collect()
}

fn find<'a>(events: &'a [Event], name: &str) -> Option<&'a Event> {
    events.iter().find(|event| event.name == name)
}

impl Turn<'_> {
    /// Reads events until `holds` is true of them. Panics with `what` if the
    /// turn ends or times out first.
    async fn until(&mut self, what: &str, holds: impl Fn(&[Event]) -> bool) {
        while !holds(&self.events) {
            let read = time::timeout(PATIENCE, self.following.next()).await;
            match read {
                Ok(Some(event)) => self.events.push(event),
                _ => panic!(
                    "{}: {what}; events: {:?}\n{}",
                    self.sitting.image,
                    self.events,
                    self.sitting.log()
                ),
            }
        }
    }

    async fn cancel(&mut self) {
        let told = status(&self.sitting.runner, stop(&self.execution)).await;
        assert_eq!(told["state"], "stopping");
    }

    /// Waits for the turn to end.
    async fn end(mut self) -> Ended {
        loop {
            let read = time::timeout(PATIENCE, self.following.next()).await;
            match read {
                Ok(Some(event)) => self.events.push(event),
                Ok(None) => break,
                Err(_) => panic!(
                    "{}: timed out waiting for the turn to end; events: {:?}\n{}",
                    self.sitting.image,
                    self.events,
                    self.sitting.log()
                ),
            }
        }
        Ended {
            image: self.sitting.image.clone(),
            events: self.events,
            log: self.sitting.log(),
        }
    }
}

impl Ended {
    /// Returns the stop reason if the turn finished.
    fn stopped(&self) -> Option<&str> {
        let last = self.events.last().filter(|last| last.name == "finished")?;
        last.data["stop_reason"].as_str()
    }

    /// Asserts that the turn finished with end_turn.
    fn completed(&self) -> &Self {
        assert!(
            self.stopped() == Some("end_turn"),
            "{}: last event = {:?}, want finished with end_turn\n{}",
            self.image,
            self.events.last(),
            self.log
        );
        self
    }

    /// Asserts that the turn failed for `reason`, with a message.
    fn failed(&self, reason: &str) -> &Self {
        let last = self.events.last().expect("turn has no events");
        assert!(
            last.name == "failed"
                && last.data["reason"] == reason
                && last.data["message"]
                    .as_str()
                    .is_some_and(|message| !message.is_empty()),
            "{}: last event = {last:?}, want failed with reason {reason}\n{}",
            self.image,
            self.log
        );
        self
    }

    /// Asserts that the agent's message contains `text`.
    fn says(&self, text: &str) -> &Self {
        let said = said(&self.events);
        assert!(
            said.contains(text),
            "{}: agent said {said:?}, want it to contain {text:?}",
            self.image
        );
        self
    }

    /// Returns the harness session ID of the turn.
    fn session(&self) -> String {
        let started = find(&self.events, "started").expect("no started event");
        started.data["harness_session_id"]
            .as_str()
            .unwrap()
            .to_owned()
    }

    /// Returns the subagents that the turn gave work to, by ID.
    fn subagents(&self) -> Vec<&Value> {
        let started = |event: &&Event| event.name == "subagent.started";
        let events = self.events.iter().filter(started);
        events.map(|event| &event.data["id"]).collect()
    }
}

/// Runs `check` for every harness image concurrently, each on a bench of its
/// own.
async fn each<Check, Checking>(check: Check)
where
    Check: Fn(Arc<Bench>) -> Checking,
    Checking: Future<Output = ()> + Send + 'static,
{
    let mut checks = Vec::new();
    for image in images() {
        let bench = Bench::new(&image).await;
        checks.push((image, tokio::spawn(check(bench))));
    }
    let mut failed = Vec::new();
    for (image, checked) in checks {
        if checked.await.is_err() {
            failed.push(image);
        }
    }
    assert!(failed.is_empty(), "failed for images {failed:?}");
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn session_continues_from_its_home() {
    each(|bench| async move {
        let session = bench.session().await;
        let content = word("content");
        let write = format!("run printf {content} > note.txt");
        let first = session.say(&write).await;
        first.completed();
        // The command may be in the tool call or in an update of it.
        assert!(
            tools(&first.events).contains(&content),
            "{}: no tool event contains the command: {:?}",
            first.image,
            first.events
        );
        // A harness reports the usage of its last model response or of all of
        // them, and mock-llm reports the same usage for every response.
        let usage = &first.events.last().unwrap().data["usage"];
        let answers = usage["total_tokens"].as_i64().unwrap_or(0) / 18;
        assert!(
            answers >= 1
                && usage["input_tokens"] == 11 * answers
                && usage["output_tokens"] == 7 * answers,
            "{}: unexpected usage {usage}",
            first.image
        );
        // How full the context is ends as what the last model request held,
        // mock-llm's 18 tokens: as the harness told it, or as the usage of
        // the turn tells it where the harness told none.
        let told = first
            .events
            .iter()
            .rfind(|event| event.name == "context.update")
            .map(|event| &event.data);
        let context = told.unwrap_or(&first.events.last().unwrap().data["context"]);
        assert!(
            context["used"] == 18 && (told.is_none() || context["size"].as_u64() > Some(0)),
            "{}: context {context}",
            first.image
        );

        let second = session.say("recall").await;
        second.completed().says(&write);
        assert_eq!(second.session(), first.session(), "{}", second.image);

        session.end_harness().await;
        let third = session.say("recall").await;
        third.completed().says(&write);
        assert_eq!(third.session(), first.session(), "{}", third.image);
        session
            .say("run cat note.txt")
            .await
            .completed()
            .says(&content);

        // Catches a harness that downloads large data into every new home.
        let megabytes = session.megabytes().await;
        assert!(
            megabytes < 50,
            "{}: session home uses {megabytes} MB, want < 50",
            bench.image
        );

        let elsewhere = bench.session().await;
        elsewhere.say("recall").await.completed().says("nothing");
    })
    .await;
}

// The runner takes the times of a call from when the harness tells of it, so
// a harness has to tell of one as it begins, not only once it has ended.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn tool_call_takes_as_long_as_its_command() {
    each(|bench| async move {
        let session = bench.session().await;
        let turn = session.say("run sleep 3").await;
        turn.completed();
        let told = |field: &str| turn.events.iter().find_map(|event| event.data.get(field));
        let (Some(began), Some(ended)) = (told("started_at"), told("ended_at")) else {
            panic!("{}: no times: {:?}", turn.image, turn.events)
        };
        let took = (at(ended) - at(began)).as_seconds_f64();
        assert!(took > 2.0, "{}: {took} s", turn.image);
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn session_resumes_in_a_new_sandbox() {
    each(|bench| async move {
        let session = bench.session().await;
        let content = word("content");
        let write = format!("run printf {content} > note.txt");
        let first = session.say(&write).await;
        first.completed();

        let later = bench.again(session).await;
        let recalled = later.say("recall").await;
        recalled.completed().says(&write);
        assert_eq!(recalled.session(), first.session(), "{}", recalled.image);
        later
            .say("run cat note.txt")
            .await
            .completed()
            .says(&content);
    })
    .await;
}

/// A Python package that mock-llm serves, for tests to install.
const PACKAGE: &str = "http://model:8080/packages/aviary_probe-1.0-py3-none-any.whl";

/// The agent cannot become root, and npm, pip and uv install into its home.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn agent_installs_into_its_home_without_root() {
    each(|bench| async move {
        let session = bench.session().await;
        let who = session
            .say("run echo I am $(id -un) in $(pwd) with the home $HOME, and npm installs into $(npm config get prefix)")
            .await;
        who.completed();
        let told = tools(&who.events);
        assert!(
            told.contains("I am agent in /home/workspace with the home /home, and npm installs into /home/.local"),
            "{}: {told}",
            who.image
        );
        let installed = session
            .say(&format!(
                "run pip install {PACKAGE} && pip show aviary-probe"
            ))
            .await;
        installed.completed();
        let told = tools(&installed.events);
        assert!(
            told.contains("Location: /home/.local/lib/python3"),
            "{}: {told}",
            installed.image
        );
        // uvx runs a program with the package, in an environment that uv
        // makes for it.
        let ran = session
            .say(&format!(
                "run uvx --no-index --with {PACKAGE} python -c 'import aviary_probe, sys; print(aviary_probe.name + \" runs in \" + sys.prefix)'"
            ))
            .await;
        ran.completed();
        let told = tools(&ran.events);
        assert!(
            told.contains("aviary-probe runs in /home/.cache/uv/"),
            "{}: {told}",
            ran.image
        );
        let root = session
            .say("run sudo -n true || echo nobody becomes root here")
            .await;
        root.completed();
        let told = tools(&root.events);
        assert!(
            told.contains("nobody becomes root here"),
            "{}: {told}",
            root.image
        );
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn instructions_reach_the_model_every_turn() {
    each(|bench| async move {
        let session = bench.session().await;
        let plum = word("plum");
        let (find, instructions) = (
            format!("find {plum}"),
            format!("The word of the day is {plum}."),
        );
        for _ in 0..2 {
            let told = Message {
                text: &find,
                instructions: &instructions,
                ..Message::default()
            };
            session.run(told).await.completed().says("present");
        }
        session.end_harness().await;
        let told = Message {
            text: &find,
            instructions: &instructions,
            ..Message::default()
        };
        session.run(told).await.completed().says("present");

        let plain = bench.session().await;
        plain.say(&find).await.completed().says("absent");
    })
    .await;
}

/// A picture of one white pixel.
const PIXEL: [u8; 69] = [
    0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
    0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53,
    0xde, 0x00, 0x00, 0x00, 0x0c, 0x49, 0x44, 0x41, 0x54, 0x78, 0xda, 0x63, 0xf8, 0xff, 0xff, 0x3f,
    0x00, 0x05, 0xfe, 0x02, 0xfe, 0x33, 0x12, 0x95, 0x14, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e,
    0x44, 0xae, 0x42, 0x60, 0x82,
];

/// PIXEL in base64, as a message carries it.
const PIXEL_BASE64: &str =
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR42mP4//8/AAX+Av4zEpUUAAAAAElFTkSuQmCC";

/// An agent acts without asking: its harness asks nobody before it runs a
/// command, even one that writes outside the workspace, or before it reads a
/// secrets file or a file outside the workspace. That file is a picture,
/// which every harness has a tool to look at.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn agent_acts_without_asking() {
    each(|bench| async move {
        let session = bench.session().await;
        session.write("/home/pictures/pixel.png", &PIXEL).await;
        let made = word("made");
        let mut ended = Vec::new();
        for text in [
            format!("run touch {made} .env /home/{made}"),
            "read /home/workspace/.env".to_owned(),
            "read /home/pictures/pixel.png".to_owned(),
        ] {
            let mut turn = session
                .start(Message {
                    text: &text,
                    ..Message::default()
                })
                .await;
            turn.until("neither an approval request nor the end", |events| {
                find(events, "approval.requested").is_some()
                    || matches!(events.last(), Some(last) if last.name == "finished" || last.name == "failed")
            })
            .await;
            assert!(
                find(&turn.events, "approval.requested").is_none(),
                "{}: asked before {text}: {:?}",
                bench.image,
                turn.events
            );
            let done = turn.end().await;
            done.completed();
            ended.push(done);
        }
        assert!(
            session.files().await.contains(&made),
            "{}: the command did not run: {:?}",
            bench.image,
            ended[0].events
        );
        let read = &ended[2];
        let calls: Vec<_> = read
            .events
            .iter()
            .filter(|event| event.name.starts_with("tool."))
            .collect();
        assert!(
            !calls.is_empty() && !calls.iter().any(|call| call.data["status"] == "failed"),
            "{}: the picture was not read: {:?}",
            read.image,
            read.events
        );
    })
    .await;
}

/// A picture that the agent reads with the harness's tool reaches the model
/// as a picture, and stays in the conversation.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn model_gets_a_picture_that_the_agent_reads_as_a_picture() {
    each(|bench| async move {
        let session = bench.session().await;
        session.write("/home/workspace/pixel.png", &PIXEL).await;
        session
            .say("read /home/workspace/pixel.png")
            .await
            .completed();
        session.say("pictures").await.completed().says("image/png");
    })
    .await;
}

/// A picture in a message, as base64, reaches the model as a picture, and
/// stays in the conversation.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn model_gets_a_picture_in_a_message() {
    each(|bench| async move {
        let session = bench.session().await;
        let prompt = json!([
            {"type": "text", "text": "pictures"},
            {"type": "image", "data": PIXEL_BASE64, "mimeType": "image/png"},
        ]);
        session
            .run(Message {
                prompt: Some(prompt),
                ..Message::default()
            })
            .await
            .completed()
            .says("image/png");
        session.say("pictures").await.completed().says("image/png");
    })
    .await;
}

/// A file that a message names is in the sandbox before the turn. The
/// harness takes a link to it in the message, which reaches the model, and
/// the agent reads the file.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn agent_reads_a_file_that_the_message_names() {
    each(|bench| async move {
        let session = bench.session().await;
        let (status, uri) = session
            .runner
            .file("1/the%20notes.txt", "file-content-42")
            .await;
        assert_eq!(status, StatusCode::OK, "{}", session.image);
        let link = json!({"type": "resource_link", "uri": uri, "name": "the notes.txt"});
        let told = |instruction: &str| Message {
            prompt: Some(json!([{"type": "text", "text": instruction}, link])),
            ..Message::default()
        };
        session
            .run(told("attached"))
            .await
            .completed()
            .says("the notes.txt");
        session
            .run(told("run cat '/home/.attachments/1/the notes.txt'"))
            .await
            .completed()
            .says("file-content-42");
    })
    .await;
}

/// A model that takes no pictures refuses a request with one, and a harness
/// sends its model the whole conversation every time, so a picture given to
/// such a model ends the session for good. A model server does not say what
/// its model takes. An image whose harness must be told asks the model when
/// the harness starts, and then a model that takes no pictures reads one and
/// the session goes on.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn picture_does_not_end_the_session_of_a_model_that_was_asked_and_takes_none() {
    // Returns a message for the model that takes no pictures.
    fn told(text: &str) -> Message<'_> {
        Message {
            text,
            model: "mock-text",
            ..Message::default()
        }
    }
    each(|bench| async move {
        let session = bench.session().await;
        session.write("/home/workspace/pixel.png", &PIXEL).await;
        session
            .run(told("say hello"))
            .await
            .completed()
            .says("hello");
        // Only a question to the model can have carried a picture so far. An
        // image that asks none gives its model whatever a tool reads.
        if !bench.refused_a_picture().await {
            return;
        }
        session
            .run(told("read /home/workspace/pixel.png"))
            .await
            .completed();
        session
            .run(told("say still here"))
            .await
            .completed()
            .says("still here");
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn model_error_fails_the_turn() {
    each(|bench| async move {
        let session = bench.session().await;
        session
            .say("fail the model is out of order")
            .await
            .failed("harness_error");
        session.say("say hello").await.completed().says("hello");
    })
    .await;
}

/// mock-llm refuses the first request with 503, as a busy model provider
/// does.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn unavailable_model_is_retried() {
    each(|bench| async move {
        let session = bench.session().await;
        let later = word("later");
        let turn = session.say(&format!("flaky {later}")).await;
        turn.completed().says(&later);
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn cancelled_turn_is_ended_by_the_harness() {
    each(|bench| async move {
        let session = bench.session().await;
        let words: Vec<String> = (1..=40).map(|word| format!("w{word}")).collect();
        let slow = format!("drawl {}", words.join(" "));
        let slow = Message {
            text: &slow,
            ..Message::default()
        };
        let mut turn = session.start(slow).await;
        turn.until("agent did not start its answer", |events| {
            said(events).contains("w2 ")
        })
        .await;
        turn.cancel().await;
        let ended = turn.end().await;
        assert!(
            ended.stopped() == Some("cancelled"),
            "{}: last event = {:?}, want finished with cancelled\n{}",
            ended.image,
            ended.events.last(),
            ended.log
        );
        let said = said(&ended.events);
        assert!(
            said.contains("w1 w2 ") && !said.contains("w40"),
            "{}: {said:?}",
            ended.image
        );
        session.say("say hello").await.completed().says("hello");
    })
    .await;
}

/// The steps that the agent finishes in a chain turn. In each, the model
/// thinks, says a note and runs a command.
const STEPS: usize = 2;

/// Returns the instruction of a chain turn that takes STEPS steps and then
/// does as `then` says.
fn chain(then: &str) -> String {
    format!("chain {STEPS} {then}")
}

/// Asserts that the turn's events tell each finished step of a chain turn:
/// the thought, the note and the command's output.
fn tells_the_steps(ended: &Ended) {
    let thought: String = ended
        .events
        .iter()
        .filter(|event| event.name == "thought.delta")
        .filter_map(|event| event.data["text"].as_str())
        .collect();
    let (said, tools) = (said(&ended.events), tools(&ended.events));
    for step in 1..=STEPS {
        assert!(
            thought.contains(&format!("thought-{step}"))
                && said.contains(&format!("note-{step}"))
                && tools.contains(&format!("step-{step}-done")),
            "{}: step {step} is not in the events: {:?}",
            ended.image,
            ended.events
        );
    }
}

/// Asserts that the harness sends the model the finished steps of the
/// session's last chain turn, and nothing of a step that did not happen.
async fn keeps_the_steps(session: &Sitting) {
    let words: Vec<String> = (1..=STEPS)
        .flat_map(|step| {
            [
                format!("thought-{step}"),
                format!("note-{step}"),
                format!("step-{step}-done"),
            ]
        })
        .collect();
    let find = format!("find {} thought-{}", words.join(" "), STEPS + 1);
    let found = vec!["present"; words.len()].join("\n") + "\nabsent";
    session.say(&find).await.completed().says(&found);
}

/// What the turn's events tell of the steps that the agent finished before a
/// cancellation is what the harness keeps of them.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn cancelled_turn_keeps_its_finished_steps() {
    each(|bench| async move {
        let session = bench.session().await;
        let words: Vec<String> = (1..=40).map(|word| format!("w{word}")).collect();
        let slow = chain(&format!("drawl {}", words.join(" ")));
        let slow = Message {
            text: &slow,
            ..Message::default()
        };
        let mut turn = session.start(slow).await;
        turn.until("agent did not start its answer", |events| {
            said(events).contains("w2 ")
        })
        .await;
        turn.cancel().await;
        let ended = turn.end().await;
        assert!(
            ended.stopped() == Some("cancelled"),
            "{}: last event = {:?}, want finished with cancelled\n{}",
            ended.image,
            ended.events.last(),
            ended.log
        );
        tells_the_steps(&ended);
        keeps_the_steps(&session).await;
    })
    .await;
}

/// What the turn's events tell of the steps that the agent finished before
/// the model failed is what the harness keeps of them.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn failed_turn_keeps_its_finished_steps() {
    each(|bench| async move {
        let session = bench.session().await;
        let ended = session.say(&chain("fail the model is out of order")).await;
        ended.failed("harness_error");
        tells_the_steps(&ended);
        keeps_the_steps(&session).await;
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn long_answer_is_complete() {
    each(|bench| async move {
        let session = bench.session().await;
        let words: Vec<String> = (1..=1200).map(|word| format!("w{word}")).collect();
        let turn = session.say(&format!("say {}", words.join(" "))).await;
        turn.completed().says(&words.join(" "));
    })
    .await;
}

/// A harness may tell more than what the model said, such as a warning that
/// it does not know the model, but not in the agent's message.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn message_is_what_the_model_said() {
    each(|bench| async move {
        let session = bench.session().await;
        let turn = session.say("say Just this.").await;
        let said = said(&turn.completed().events);
        assert_eq!(said, "Just this.", "{}: the agent's message", turn.image);
    })
    .await;
}

/// A tool can return any byte. Some storage downstream cannot hold U+0000,
/// but the runner reports it unchanged, in the tool call or in the agent's
/// message.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn nul_in_tool_output_is_kept() {
    each(|bench| async move {
        let session = bench.session().await;
        let turn = session.say(r"run printf 'a\0b'").await;
        turn.completed();
        let told: String = turn
            .events
            .iter()
            .map(|event| event.data.to_string())
            .collect();
        assert!(
            told.contains(r"a\u0000b"),
            "{}: no event contains the tool output: {:?}",
            turn.image,
            turn.events
        );
    })
    .await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn waiting_session_uses_little_cpu() {
    each(|bench| async move {
        let session = bench.session().await;
        let wait = Message {
            text: "run sleep 8",
            ..Message::default()
        };
        let mut turn = session.start(wait).await;
        turn.until("no tool call", |events| find(events, "tool.call").is_some())
            .await;
        time::sleep(Duration::from_secs(1)).await;
        let before = session.cpu().await;
        time::sleep(Duration::from_secs(4)).await;
        let taken = session.cpu().await - before;
        assert!(
            taken < 1.0,
            "{}: container used {taken:.1} CPU seconds in 4 seconds of a waiting turn, want < 1",
            session.image
        );
        turn.end().await.completed();

        time::sleep(Duration::from_secs(1)).await;
        let before = session.cpu().await;
        time::sleep(Duration::from_secs(4)).await;
        let taken = session.cpu().await - before;
        assert!(
            taken < 1.0,
            "{}: container used {taken:.1} CPU seconds in 4 seconds between turns, want < 1",
            session.image
        );
    })
    .await;
}

/// A harness fetches nothing on its own: whatever it fetches at startup, it
/// fetches again for every new session home. It asks only the agent's model,
/// with the provider's headers: the provider may not serve a model of the
/// harness's own choosing, such as one that titles the session after its
/// first turn.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_fetches_nothing_on_its_own() {
    each(|bench| async move {
        let session = bench.session().await;
        session.say("say hello").await.completed().says("hello");
        // What a harness asks after a turn has ended reaches the model by then.
        time::sleep(Duration::from_secs(3)).await;
        let asked = bench.asked().await;
        assert!(
            asked.is_empty(),
            "{}: harness sent requests for {asked:?}, want none",
            bench.image
        );
        let models: Vec<String> = bench
            .logged()
            .await
            .iter()
            .filter(|line| line["msg"] == "answered")
            .map(|line| format!("{} with X-Probe {}", line["model"], line["probe"]))
            .collect();
        let want = format!("\"mock\" with X-Probe \"{PROVIDER_PROBE}\"");
        assert!(
            !models.is_empty() && models.iter().all(|asked| *asked == want),
            "{}: harness asked for {models:?}, want only {want}",
            bench.image
        );
    })
    .await;
}

/// Returns an MCP server of mock-llm at the path, with its key and a header
/// that names the server.
fn http_server(id: &str, name: &str, path: &str) -> Value {
    json!({"id": id, "name": name, "transport": "http", "url": format!("http://model:8080{path}"), "headers": [
        {"name": "authorization", "value": format!("Bearer {KEY}")}, {"name": "x-server", "value": name},
    ]})
}

/// Returns the calls of MCP servers' tools in the events, as the servers and
/// tools that they name. A harness may have the model search for the tools of
/// MCP servers first, with a tool of its own.
fn called(events: &[Event]) -> Vec<&Value> {
    events
        .iter()
        .filter(|event| event.name == "tool.call" && !event.data["mcp"].is_null())
        .map(|event| &event.data["mcp"])
        .collect()
}

/// The harness takes a turn's MCP servers over HTTP, and calls their tools
/// with each server's headers. mock-llm serves as the servers, and its tool
/// reports the headers. A server over SSE is left out, and the turn says so.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_calls_the_tools_of_mcp_servers_over_http() {
    each(|bench| async move {
        let session = bench.session().await;
        let mut feed = http_server("12", "feed", "/sse");
        feed["transport"] = json!("sse");
        let servers = [http_server("11", "web", "/mcp"), feed];
        let used = session
            .run(Message {
                text: r#"use web headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await;
        used.completed().says("x-server: web");
        assert_eq!(
            called(&used.events),
            [&json!({"server": "11", "slug": "web", "tool": "headers"})],
            "{}: {:?}",
            used.image,
            used.events
        );

        let fed = session
            .run(Message {
                text: r#"use feed headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await;
        fed.completed()
            .says("the harness offers no tool headers of the MCP server feed");
        for turn in [&used, &fed] {
            let unsupported = find(&turn.events, "mcp.unsupported").map(|event| &event.data);
            assert_eq!(
                unsupported,
                Some(&json!({"servers": [{"id": "12", "name": "feed", "transport": "sse"}]})),
                "{}",
                turn.image
            );
        }
    })
    .await;
}

/// Where a test puts the program of its MCP servers over stdio.
const PROBE: &str = "/home/probe/server.py";

/// An MCP server over stdio, for python3. Its tool, variables, reports the
/// named variables of the server's environment, so that a test sees what
/// reached the server. With PROBE_DELAY, the server starts that many seconds
/// late.
const PROBE_PROGRAM: &str = r#"
import json, os, sys, time

time.sleep(float(os.environ.get("PROBE_DELAY", "0")))
for line in sys.stdin:
    message = json.loads(line)
    if "id" not in message:
        continue
    method, params = message.get("method"), message.get("params") or {}
    answer = {"jsonrpc": "2.0", "id": message["id"]}
    if method == "initialize":
        answer["result"] = {
            "protocolVersion": params.get("protocolVersion"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "probe", "version": "1.0"},
        }
    elif method == "ping":
        answer["result"] = {}
    elif method == "tools/list":
        answer["result"] = {"tools": [{
            "name": "variables",
            "description": "Reports the values of the environment variables with the given names, one per line.",
            "inputSchema": {
                "type": "object",
                "properties": {"names": {"type": "array", "items": {"type": "string"}}},
                "required": ["names"],
            },
        }]}
    elif method == "tools/call":
        names = (params.get("arguments") or {}).get("names") or []
        lines = [name + ": " + os.environ.get(name, "none") for name in names]
        answer["result"] = {"content": [{"type": "text", "text": "\n".join(lines)}]}
    else:
        answer["error"] = {"code": -32601, "message": "Method not found"}
    print(json.dumps(answer), flush=True)
"#;

/// Returns an MCP server over stdio that runs the probe with the variables.
fn stdio_server(id: &str, name: &str, env: Value) -> Value {
    json!({"id": id, "name": name, "transport": "stdio", "command": "python3", "args": [PROBE], "env": env})
}

/// The harness starts a turn's MCP servers over stdio in the sandbox, each
/// with its arguments and variables, and calls their tools. One of the
/// servers is started as a package runner starts one: uvx runs the probe in
/// an environment that it makes with a package.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_calls_the_tools_of_mcp_servers_over_stdio() {
    each(|bench| async move {
        let session = bench.session().await;
        session.write(PROBE, PROBE_PROGRAM.as_bytes()).await;
        let (one, other) = (word("one"), word("other"));
        let mut packaged = stdio_server("22", "packaged", json!({"PROBE_WORD": other}));
        packaged["command"] = json!("uvx");
        packaged["args"] = json!(["--no-index", "--with", PACKAGE, "python", PROBE]);
        let servers = [
            stdio_server("21", "local", json!({"PROBE_WORD": one})),
            packaged,
        ];
        for (server, id, word) in [("local", "21", &one), ("packaged", "22", &other)] {
            let text = format!(r#"use {server} variables {{"names": ["PROBE_WORD", "HOME"]}}"#);
            let used = session
                .run(Message {
                    text: &text,
                    mcp_servers: &servers,
                    ..Message::default()
                })
                .await;
            used.completed()
                .says(&format!("PROBE_WORD: {word}\nHOME: /home"));
            assert_eq!(
                called(&used.events),
                [&json!({"server": id, "slug": server, "tool": "variables"})],
                "{}: {:?}",
                used.image,
                used.events
            );
        }
    })
    .await;
}

/// A server over stdio may take a while to start, as when a package runner
/// fetches it first. The harness's first turn has its tools all the same.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn stdio_server_that_starts_slowly_is_there_for_the_first_turn() {
    each(|bench| async move {
        let session = bench.session().await;
        session.write(PROBE, PROBE_PROGRAM.as_bytes()).await;
        let servers = [stdio_server(
            "21",
            "slow",
            json!({"PROBE_WORD": "late", "PROBE_DELAY": "4"}),
        )];
        session
            .run(Message {
                text: r#"use slow variables {"names": ["PROBE_WORD"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await
            .completed()
            .says("PROBE_WORD: late");
    })
    .await;
}

/// A server that refuses the harness, or whose command does not start, does
/// not hold up the turn: the harness goes on without the server's tools. A
/// harness that reports this as a failed call says why.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_goes_on_without_a_server_that_it_cannot_reach() {
    each(|bench| async move {
        let session = bench.session().await;
        let servers = [
            http_server("11", "web", "/mcp"),
            http_server("13", "locked", "/locked/mcp"),
            json!({"id": "14", "name": "missing", "transport": "stdio", "command": "no-such-program"}),
        ];
        let used = session
            .run(Message {
                text: r#"use web headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await;
        used.completed().says("x-server: web");
        let failed = used
            .events
            .iter()
            .filter(|event| event.name == "tool.call" && event.data["status"] == "failed");
        // A failed call says why in its output or in its content.
        for call in failed {
            let said = |text: &Value| text.as_str().is_some_and(|why| !why.is_empty());
            let content = call.data["content"].as_array();
            assert!(
                said(&call.data["output"])
                    || content.is_some_and(|entries| entries.iter().any(|entry| said(&entry["text"]))),
                "{}: a failed call without a reason: {}",
                used.image,
                call.data
            );
        }
        for server in ["locked", "missing"] {
            let text = format!(r#"use {server} headers {{"names": ["x-server"]}}"#);
            session
                .run(Message {
                    text: &text,
                    mcp_servers: &servers,
                    ..Message::default()
                })
                .await
                .completed()
                .says(&format!(
                    "the harness offers no tool headers of the MCP server {server}"
                ));
        }
    })
    .await;
}

/// Returns the description of show, the tool with which the agent draws
/// surfaces, as the runner's MCP server lists it.
fn show_description() -> String {
    use std::io::{BufRead, BufReader, Write};
    let mut server = std::process::Command::new(env!("CARGO_BIN_EXE_aviary-runner"))
        // As the runner of a sandbox starts it, with the path of the skill
        // in the home.
        .args([
            "mcp",
            "/nonexistent.sock",
            "/home/.aviary/skills/aviary-a2ui/SKILL.md",
        ])
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .expect("start the runner's MCP server");
    let mut input = server.stdin.take().expect("stdin");
    for message in [
        json!({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {
            "protocolVersion": "2025-06-18", "capabilities": {},
            "clientInfo": {"name": "harness-test", "version": "0.0.0"},
        }}),
        json!({"jsonrpc": "2.0", "method": "notifications/initialized"}),
        json!({"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {}}),
    ] {
        writeln!(input, "{message}").expect("write to the MCP server");
    }
    let output = server.stdout.take().expect("stdout");
    let described = BufReader::new(output).lines().find_map(|line| {
        let message: Value =
            serde_json::from_str(&line.expect("read the MCP server")).expect("JSON-RPC");
        (message["id"] == 2).then(|| {
            message["result"]["tools"][0]["description"]
                .as_str()
                .expect("a description")
                .to_owned()
        })
    });
    let _ = server.kill();
    let _ = server.wait();
    described.expect("the runner's MCP server did not list its tools")
}

/// A turn in which the agent draws surfaces.
fn drawing(text: &str) -> Message<'_> {
    Message {
        text,
        surfaces: true,
        ..Message::default()
    }
}

/// A draft that a person answers on, in A2UI Express.
fn draft(surface: &str) -> String {
    format!(
        r#"<a2ui>
surface("{surface}")
$/body = "Hi Kim"
root = Column([TextField("Body", $/body), Button(Text("Send"), action=Event("send_now", {{body: $/body}}))])
</a2ui>"#
    )
}

/// Finds words that, of all that the model is told, only the description of
/// the skill that teaches agents to draw has.
const SKILL: &str = "find tables, Express.";

/// The harness tells its model all that the runner's MCP server says of
/// show, the tool with which the agent draws surfaces.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn the_model_is_told_all_of_show() {
    let described = show_description();
    each(|bench| {
        let described = described.clone();
        async move {
            let session = bench.session().await;
            let ended = session.run(drawing("describe aviary show")).await;
            ended.completed();
            let said = said(&ended.events);
            let told: Value = serde_json::from_str(&said)
                .unwrap_or_else(|_| panic!("{}: the model said {said:?}", bench.image));
            assert_eq!(told["description"], described, "{}", bench.image);
            assert_eq!(
                told["parameters"],
                json!(["ui", "waits"]),
                "{}",
                bench.image
            );
            assert_eq!(told["required"], json!(["ui"]), "{}", bench.image);
        }
    })
    .await;
}

/// In a turn in which the agent draws, the harness has show and the skill
/// that teaches agents to draw, which it reads from where the image says. In
/// a turn in which it does not, the harness has neither, and the session
/// goes on across both.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_draws_only_in_a_turn_that_draws() {
    each(|bench| async move {
        let session = bench.session().await;
        let draw = format!("use aviary show {}", json!({"ui": draft("mail")}));
        let found = |ended: &Ended| said(&ended.events).trim().to_owned();
        let plain = session.say(SKILL).await;
        assert_eq!(
            found(plain.completed()),
            "absent\nabsent",
            "{}",
            plain.image
        );
        session
            .say(&draw)
            .await
            .completed()
            .says("offers no tool show");
        let told = session.run(drawing(SKILL)).await;
        assert_eq!(
            found(told.completed()),
            "present\npresent",
            "{}",
            told.image
        );
        let drawn = session.run(drawing(&draw)).await;
        drawn.completed().says("Shown.");
        let shown = find(&drawn.events, "surface.update").expect("a surface");
        assert_eq!(shown.data["id"], "mail", "{}", drawn.image);
        // A harness may still name to its model the tool that the session
        // had, but the tool is gone.
        let gone = session.say(&draw).await;
        gone.completed();
        assert!(
            find(&gone.events, "surface.update").is_none()
                && !said(&gone.events).contains("Shown."),
            "{}: the agent drew in a turn that does not draw: {:?}",
            gone.image,
            gone.events
        );
        session.say("recall").await.completed().says(SKILL);
    })
    .await;
}

/// For a message that reports the press of a button on a surface of an
/// earlier turn, the model is told of the action apart from the message's
/// text.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn the_model_is_told_the_action_of_a_message() {
    each(|bench| async move {
        let session = bench.session().await;
        let action = json!({"surface": "churn", "name": "win_back", "context": {"segment": "trial"}});
        let told = Message {
            text: "attached",
            surfaces: true,
            action: Some(&action),
            ..Message::default()
        };
        let ended = session.run(told).await;
        ended.completed();
        let said = said(&ended.events);
        let told: Value = serde_json::from_str(said.trim())
            .unwrap_or_else(|_| panic!("{}: the model was told {said:?}", bench.image));
        assert_eq!(
            told,
            json!({"version": "1.0", "action": {"name": "win_back", "surfaceId": "churn", "context": {"segment": "trial"}}}),
            "{}",
            bench.image
        );
    })
    .await;
}

/// Starts a turn whose agent draws a draft with show and waits on it, and
/// returns the turn once the call waits.
async fn waiting(session: &Sitting) -> Turn<'_> {
    let call = json!({"ui": draft("mail"), "waits": "mail"});
    let text = format!("use aviary show {call}");
    let mut turn = session.start(drawing(&text)).await;
    turn.until("the agent did not wait on its surface", |events| {
        find(events, "surface.waiting").is_some()
    })
    .await;
    turn
}

/// The agent draws a surface with show and waits until a person answers on
/// it, and the answer is the result of the call. The call is not a tool call
/// of the turn.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn the_agent_waits_on_a_surface_for_an_answer() {
    each(|bench| async move {
        let session = bench.session().await;
        let turn = waiting(&session).await;
        let waits = find(&turn.events, "surface.waiting").expect("waits");
        assert_eq!(
            waits.data,
            json!({"id": "mail", "request": "1"}),
            "{}",
            bench.image
        );
        let answer = json!({
            "text": "Send it now", "action": {"name": "send_now", "context": {"body": "Hi Kim"}},
            "data": {"body": "Hi Kim"},
        });
        let answered = session
            .runner
            .control(json!({"answer_surface":{
                "execution":turn.execution, "request":"1", "reply":answer,
            }}))
            .await;
        assert_eq!(answered.status(), StatusCode::NO_CONTENT, "{}", bench.image);
        let ended = turn.end().await;
        ended.completed().says("Send it now").says("send_now");
        assert!(
            find(&ended.events, "surface.answered").is_some(),
            "{}",
            ended.image
        );
        // The title of the call, as the image says the harness gives it,
        // keeps the call out of the turn's tool calls.
        assert!(
            !tools(&ended.events).contains("a2ui"),
            "{}: the call of show is a tool call: {:?}",
            ended.image,
            ended.events
        );
    })
    .await;
}

/// A call that waits on a surface ends when its turn is stopped, and the
/// session goes on.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn a_wait_on_a_surface_ends_with_its_turn() {
    each(|bench| async move {
        let session = bench.session().await;
        let mut turn = waiting(&session).await;
        turn.cancel().await;
        let ended = turn.end().await;
        assert!(
            ended.stopped() == Some("cancelled"),
            "{}: last event = {:?}, want finished with cancelled\n{}",
            ended.image,
            ended.events.last(),
            ended.log
        );
        let cancelled = find(&ended.events, "surface.cancelled").expect("cancelled");
        assert_eq!(
            cancelled.data,
            json!({"id": "mail", "request": "1"}),
            "{}",
            ended.image
        );
        session.say("say hello").await.completed().says("hello");
    })
    .await;
}

impl Sitting {
    async fn activity(&self, first: &Ended) -> (Value, Following) {
        let writer = json!({
            "session_id": self.session_id,
            "stream_id": first.events[0].data["session_stream"]["id"],
            "control_seq": 1,
        });
        let response = self
            .runner
            .control(json!({"session_events":{"writer":writer,"after":0}}))
            .await;
        assert_eq!(response.status(), StatusCode::OK);
        (writer, Following::new(response))
    }
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn background_work_follows_the_image_contract() {
    each(|bench| async move {
        let session = bench.session().await;
        let declared = docker(&[
            "exec",
            &session.harness,
            "sh",
            "-c",
            r#"echo "${AVIARY_ACP_VERSION:-1}:$AVIARY_ACP_SUBAGENTS""#,
        ])
        .await;
        let probe = session
            .run(Message {
                text: "say ready",
                ..Message::default()
            })
            .await;
        probe.completed().says("ready");
        let enabled = declared == "1:1" || declared.starts_with("2:");
        for event in [&probe.events[0], probe.events.last().unwrap()] {
            assert_eq!(
                event.data.get("session_stream").is_some(),
                enabled,
                "{}",
                session.image
            );
        }
        if !enabled {
            return;
        }
        // The mock model offers different delegation tools on the two APIs.
        let requests = bench.logged().await;
        match requests.iter().find_map(|line| line["api"].as_str()) {
            Some("responses") => cancel_streaming_child(&session).await,
            Some("messages") => {
                cancel_one_of_two_children(&session, declared.starts_with("2:")).await
            }
            other => panic!("no background scenario for {other:?}"),
        }
    })
    .await;
}

async fn cancel_streaming_child(session: &Sitting) {
    let first = session
        .run(Message {
            text: &format!("background drawl child-output {}", "word ".repeat(80)),
            ..Message::default()
        })
        .await;
    first.completed();
    let (writer, mut stream) = session.activity(&first).await;
    // The registration, the running state and the capability to cancel arrive
    // in updates of their own, and not always in this order.
    let (mut child, mut work, mut cancel) = (Value::Null, Value::Null, false);
    while !cancel || !work["start"].is_number() {
        let event = stream.until("subagent.update").await;
        cancel |= event.data["data"]["capabilities"]["cancel"].is_object();
        child = event.data["data"]["sessionId"].clone();
        work = event.data["work"].clone();
    }
    assert_eq!(first.subagents(), [&child]);
    loop {
        let event = stream.until("message.delta").await;
        if event.data["data"]["text"]
            .as_str()
            .is_some_and(|s| s.contains("child-output"))
        {
            assert_eq!(event.data["work"], work);
            break;
        }
    }
    let stop = json!({"stop_work":{"writer":writer,"work":work["start"],"attempt":1}});
    assert_eq!(
        session.runner.control(stop).await.status(),
        StatusCode::NO_CONTENT
    );
    loop {
        let event = stream.until("subagent.update").await;
        let state = &event.data["data"]["state"];
        if state["state"] == "idle" {
            assert_eq!(state["stopReason"], "cancelled");
            assert_eq!(event.data["work"], work);
            break;
        }
    }
    session
        .run(Message {
            text: "say continued",
            ..Message::default()
        })
        .await
        .completed()
        .says("continued");
}

async fn cancel_one_of_two_children(session: &Sitting, v2: bool) {
    // The lock lasts as long as the command, even if ACP reports idle first.
    session
        .write(
            "/home/workspace/wait.sh",
            br#"set -e
exec 9>"$1.lock"
flock 9
touch "$1.started"
until test -e "$2"; do sleep 0.1; done
touch "$1.done"
echo "$1-done"
"#,
        )
        .await;
    let first = session
        .run(Message {
            text: "background run bash wait.sh first ready | run bash wait.sh sibling ready",
            ..Message::default()
        })
        .await;
    first.completed();
    let parent = first.session();
    let (writer, mut stream) = session.activity(&first).await;
    let mut children = std::collections::HashMap::new();
    while children.len() < 2 {
        let event = stream.until("subagent.update").await;
        let data = &event.data["data"];
        if data["state"]["state"] == "running" {
            children.insert(data["title"].as_str().unwrap().to_owned(), event.data);
        }
    }
    let first_child = &children["Child 1"];
    let a = &first_child["data"]["sessionId"];
    let b = &children["Child 2"]["data"]["sessionId"];
    let told = first.subagents();
    assert!(
        told.len() == 2 && told.contains(&a) && told.contains(&b),
        "{told:?}"
    );

    let mut turn = session
        .start(Message {
            text: "run bash wait.sh prompt continue",
            ..Message::default()
        })
        .await;
    turn.until("second prompt", |log| find(log, "tool.call").is_some())
        .await;
    let workspace = async |check: &str| {
        docker(&[
            "exec",
            "--workdir",
            "/home/workspace",
            &session.harness,
            "timeout",
            "20",
            "sh",
            "-ec",
            check,
        ])
        .await;
    };
    workspace(
        "until test -e first.started && test -e sibling.started && test -e prompt.started; \
                   do sleep 0.1; done; ! flock -n first.lock true",
    )
    .await;
    let stop =
        json!({"stop_work":{"writer":writer,"work":first_child["work"]["start"],"attempt":1}});
    assert_eq!(
        session.runner.control(stop).await.status(),
        StatusCode::NO_CONTENT
    );
    loop {
        let event = stream.until("subagent.update").await;
        let child = &event.data["data"];
        if child["state"]["state"] == "idle" {
            assert_eq!(child["sessionId"], *a);
            assert_eq!(child["state"]["stopReason"], "cancelled");
            assert_eq!(event.data["work"], first_child["work"]);
            break;
        }
    }
    // A pending tool call alone does not show that its shell ever ran.
    // The first shell must let go before either wait is released.
    workspace("flock first.lock true").await;
    session.write("/home/workspace/continue", b"ok").await;
    let second = turn.end().await;
    second.completed().says("prompt-done");
    session.write("/home/workspace/ready", b"ok").await;
    let mut sibling = String::new();
    loop {
        let event = stream.next().await.expect("sibling finishing");
        let data = &event.data["data"];
        if event.name == "message.delta" && event.data["session_id"] == *b {
            assert_eq!(event.data["work"], children["Child 2"]["work"]);
            sibling.push_str(data["text"].as_str().unwrap());
        }
        if event.name == "subagent.update"
            && data["sessionId"] == *b
            && data["state"]["state"] == "idle"
        {
            assert_eq!(data["state"]["stopReason"], "end_turn");
            break;
        }
    }
    assert!(sibling.contains("sibling-done"), "{sibling}");
    let work = if v2 {
        let start = stream.until("parent.running").await;
        assert_eq!(start.data["work"]["start"], start.seq);
        assert!(start.data["work"].get("turn_id").is_none());
        Some(start.data["work"].clone())
    } else {
        None
    };
    let reply = stream.until("message.delta").await;
    assert_eq!(reply.data["session_id"], parent);
    assert_eq!(reply.data.get("work"), work.as_ref());
    assert!(!said(&second.events).contains("sibling-done"));
    workspace("test -e sibling.done && test -e prompt.done && test ! -e first.done").await;
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn terminal_outlives_the_tool_and_stops_independently() {
    each(|bench| async move {
        let session = bench.session().await;
        if !session.uses_v2().await {
            return;
        }
        time::timeout(PATIENCE, check_terminal(&session))
            .await
            .expect("terminal session");
    })
    .await;
}

async fn check_terminal(session: &Sitting) {
    session
        .write(
            "/home/workspace/job.sh",
            br#"set -e
exec 9>"$1.lock"
flock 9
touch "$1.started"
until test -e "$1.release"; do sleep .1; done
touch "$1.done"
echo "$1-done"
"#,
        )
        .await;
    let first = session.say("terminal bash job.sh first").await;
    first.completed();
    let (writer, mut stream) = session.activity(&first).await;
    let start = stream.until("terminal.update").await;
    let data = &start.data["data"];
    assert!(data["command"].as_str().unwrap().ends_with("job.sh first"));
    assert_eq!(start.data["work"]["start"], start.seq);
    assert!(tools(&first.events).contains(data["toolCallId"].as_str().unwrap()));
    let mut next = session
        .start(Message {
            text: "run bash job.sh next",
            ..Message::default()
        })
        .await;
    next.until("second prompt", |log| find(log, "tool.call").is_some())
        .await;
    let workspace = async |check: &str| {
        docker(&[
            "exec",
            "--workdir",
            "/home/workspace",
            &session.harness,
            "timeout",
            "15",
            "sh",
            "-ec",
            check,
        ])
        .await;
    };
    workspace("until test -e first.started && test -e next.started; do sleep .1; done; ! flock -n first.lock true").await;
    let stop = json!({"stop_work":{"writer":writer,"work":start.seq,"attempt":1}});
    let response = session.runner.control(stop).await;
    let cancel = data["capabilities"]["cancel"].is_object();
    if cancel {
        assert_eq!(response.status(), StatusCode::NO_CONTENT);
    } else {
        assert!(!response.status().is_success());
        workspace("touch first.release").await;
    }
    loop {
        let event = stream.until("terminal.update").await;
        assert_eq!(event.data["work"], start.data["work"]);
        assert_eq!(event.data["data"]["terminalId"], data["terminalId"]);
        if event.data["data"]["exitStatus"].is_object() {
            break;
        }
    }
    workspace("flock -w 10 first.lock true; touch first.release next.release").await;
    if cancel {
        workspace("test ! -e first.done").await;
    } else {
        workspace("test -e first.done").await;
    }
    let second = next.end().await;
    second.completed();
    workspace("test -e next.done").await;

    // Verify the output of a shell that finishes normally, after
    // the foreground call has returned and before another prompt.
    let last = session.say("terminal bash job.sh normal").await;
    last.completed();
    use base64::{Engine, engine::general_purpose::STANDARD};
    let normal = stream.until("terminal.update").await;
    assert!(
        normal.data["data"]["command"]
            .as_str()
            .unwrap()
            .ends_with("job.sh normal")
    );
    workspace("touch normal.release").await;
    let mut bytes = Vec::new();
    loop {
        let event = stream.next().await.unwrap();
        if event.data["work"] != normal.data["work"] {
            continue;
        }
        let data = &event.data["data"];
        if event.name == "terminal.output" {
            STANDARD
                .decode_vec(data["data"].as_str().unwrap(), &mut bytes)
                .unwrap();
        } else if let Some(encoded) = data["output"]["data"].as_str() {
            bytes = STANDARD.decode(encoded).unwrap();
        }
        if data["exitStatus"].is_object() {
            break;
        }
    }
    assert!(String::from_utf8_lossy(&bytes).contains("normal-done"));
    let started = stream.until("parent.running").await;
    let end = stream.until("parent.idle").await;
    assert_eq!(started.data["work"]["start"], started.seq);
    assert_eq!(end.data["work"], started.data["work"]);
    // mock-llm reports 18 tokens for every response.
    let used = end.data["data"]["usage"]["total_tokens"].as_i64();
    assert!(used.is_some_and(|n| n > 0 && n % 18 == 0), "{:?}", end.data);
    session.say("say actual").await.completed().says("actual");
}

#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn edits_keep_the_reported_file_changes() {
    each(|bench| async move {
        let session = bench.session().await;
        if !session.uses_v2().await {
            return;
        }
        for (text, operation, expected) in [
            (r#"use - Write {"file_path":"/home/workspace/app.ts","content":"alpha\n"}"#, "add", "+alpha"),
            (r#"use - Edit {"file_path":"/home/workspace/app.ts","old_string":"alpha","new_string":"beta"}"#, "modify", "+beta"),
        ] {
            let result = session.say(text).await;
            result.completed();
            let diff = result.events.iter()
                .filter_map(|e| e.data["content"].as_array())
                .flatten()
                .find(|p| p["type"]=="diff")
                .expect("the adapter reported a file change");
            assert_eq!(diff["changes"][0]["operation"],operation);
            assert_eq!(diff["changes"][0]["path"],"/home/workspace/app.ts");
            assert!(diff["patch"]["text"].as_str().unwrap().contains(expected));
        }
    }).await;
}
