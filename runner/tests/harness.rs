//! Tests that the harness images meet the contract in
//! docs/src/content/docs/operate/harness-images.md.
//!
//! A session runs in a container of the image, started the way a sandbox
//! starts it, and the test sends turns to its runner. The containers share an
//! internal network with mock-llm, which serves as their model, their MCP
//! servers and a forward proxy that refuses every request, so the test sees
//! anything else they fetch.
//!
//! The tests need the images: run them with `make test-harness`.

mod support;

use std::future::Future;
use std::sync::Arc;
use std::sync::atomic::{AtomicU32, Ordering};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use reqwest::StatusCode;
use serde_json::{Value, json};
use tokio::process::Command;
use tokio::time;

use support::{Event, Following, Session, said};

/// How long a test waits for a container to start or for the next event of a
/// turn.
const PATIENCE: Duration = Duration::from_secs(120);

/// mock-llm's API key. With no egress gateway in between, the harness is
/// given the real key.
const KEY: &str = "the-key-of-the-model";

const PROXY: &str = "http://turn:the-key-of-the-model@model:8080";

/// Forwards a port of the host to the runner, since the internal network
/// publishes no ports.
const FORWARDER_IMAGE: &str =
    "alpine/socat:1.8.1.3@sha256:71131702f671a88b3808a70b7330f9679cd9b9933adcafadc191508edfe55bba";

/// The forwarder's image at Docker Hub, or at the mirror that DOCKER_IO names.
fn forwarder_image() -> String {
    let registry = std::env::var("DOCKER_IO").unwrap_or_else(|_| "docker.io".to_owned());
    format!("{registry}/{FORWARDER_IMAGE}")
}

fn images() -> Vec<String> {
    let images = std::env::var("AVIARY_HARNESS_IMAGES")
        .expect("AVIARY_HARNESS_IMAGES is not set: run the tests with `make test-harness`");
    images.split_whitespace().map(str::to_owned).collect()
}

/// The image of mock-llm, if AVIARY_MODEL_IMAGE does not name another.
fn model_image() -> String {
    std::env::var("AVIARY_MODEL_IMAGE").unwrap_or_else(|_| "aviary-mock-llm:dev".to_owned())
}

/// The image of the runner, which a sandbox mounts at /opt/aviary.
fn runner_image() -> String {
    std::env::var("AVIARY_RUNNER_IMAGE")
        .expect("AVIARY_RUNNER_IMAGE is not set: run the tests with `make test-harness`")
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
    /// The message's files, as paths below the home's attachments directory.
    files: &'a [String],
    /// The files elsewhere that the message names.
    links: &'a [Value],
    instructions: &'a str,
    mcp_servers: &'a [Value],
    /// The model of the turn, if not "mock".
    model: &'a str,
    /// What a person did on a surface, if the message reports that.
    action: Option<&'a Value>,
    /// Set if the message's sender shows no surfaces.
    plain: bool,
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

    /// Returns the hosts that the harness and the agent's tools asked the
    /// proxy for.
    async fn asked(&self) -> Vec<String> {
        let log = docker(&["logs", &format!("{}-model", self.name)]).await;
        let mut hosts: Vec<String> = log
            .lines()
            .filter_map(|line| serde_json::from_str::<Value>(line).ok())
            .filter(|line| line["msg"] == "refused proxy request")
            .filter_map(|line| line["host"].as_str().map(str::to_owned))
            .collect();
        hosts.sort();
        hosts.dedup();
        hosts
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
        self.sitting(sitting.home).await
    }

    /// Starts a session container on the `home` volume, run as a sandbox runs
    /// its image: as the agent's user, who cannot become root, in /, with the
    /// runner from its own image.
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
            "--workdir",
            "/",
            "--volume",
            &format!("{home}:/home"),
            "--mount",
            &format!("type=image,source={},target=/opt/aviary", runner_image()),
            "--env",
            "HOME=/home",
            "--env",
            "AVIARY_MAX_TOOL_OUTPUT_BYTES=65536",
            &self.image,
            "/opt/aviary/aviary-runner",
        ])
        .await;
        // The forwarder starts with its published port and joins the network
        // afterwards: Docker sometimes leaves the port unconnected when a
        // container starts with both.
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
            &format!("tcp-connect:{harness}:8700"),
        ])
        .await;
        docker(&["network", "connect", &self.name, &forwarder]).await;
        let port = docker(&["port", &forwarder, "8700/tcp"]).await;
        let sitting = Sitting {
            image: self.image.clone(),
            harness,
            home,
            runner: Session::at(format!("http://{port}")),
            turns: AtomicU32::new(0),
        };
        let began = Instant::now();
        while !sitting.listens().await {
            assert!(
                began.elapsed() < PATIENCE,
                "{}: timed out waiting for the runner\n{}",
                self.image,
                sitting.log()
            );
            time::sleep(Duration::from_millis(50)).await;
        }
        sitting
    }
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
    turns: AtomicU32,
}

impl Sitting {
    /// Reports whether the runner responds. The request times out, since a
    /// connection to a container that has just started can hang.
    async fn listens(&self) -> bool {
        let client = reqwest::Client::new();
        let asking = client
            .get(format!("{}/turns/none/events", self.runner.url))
            .send();
        let asked = time::timeout(Duration::from_secs(2), asking).await;
        matches!(asked, Ok(Ok(answer)) if answer.status() == StatusCode::NOT_FOUND)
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
        let id = format!("t{}", self.turns.fetch_add(1, Ordering::Relaxed) + 1);
        let environment = json!({
            "AVIARY_LLM_BASE_URL": "http://model:8080/v1",
            "AVIARY_LLM_MODEL": if message.model.is_empty() { "mock" } else { message.model },
            "AVIARY_LLM_API_KEY": KEY,
            "AVIARY_LLM_HEADERS": "{}",
            // The test sees what else the harness fetches.
            "HTTP_PROXY": PROXY, "HTTPS_PROXY": PROXY, "NO_PROXY": "localhost,127.0.0.1,::1,model",
            "http_proxy": PROXY, "https_proxy": PROXY, "no_proxy": "localhost,127.0.0.1,::1,model",
            "NODE_USE_ENV_PROXY": "1",
        });
        let started = self
            .runner
            .turn_with(
                &id,
                json!({
                    "text": message.text,
                    "files": message.files,
                    "links": message.links,
                    "instructions": message.instructions,
                    "environment": environment,
                    "mcp_servers": message.mcp_servers,
                    "action": message.action,
                    "surfaces": !message.plain,
                }),
            )
            .await;
        assert_eq!(started, StatusCode::NO_CONTENT, "{}: {id}", self.image);
        let following = self.runner.follow(&id, 0).await;
        assert_eq!(following.status, StatusCode::OK, "{}: {id}", self.image);
        Turn {
            sitting: self,
            id,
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
    id: String,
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
        let told = self.sitting.runner.cancel(&self.id).await;
        assert_eq!(told, StatusCode::NO_CONTENT);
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

/// The agent cannot become root, and npm and pip install into its home.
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
        // mock-llm serves a package to install.
        let installed = session
            .say("run pip install http://model:8080/packages/aviary_probe-1.0-py3-none-any.whl && pip show aviary-probe")
            .await;
        installed.completed();
        let told = tools(&installed.events);
        assert!(
            told.contains("Location: /home/.local/lib/python3"),
            "{}: {told}",
            installed.image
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

/// An agent acts without asking: its harness asks nobody before it runs a
/// command, even one that writes outside the workspace, or before it reads a
/// secrets file or an attached file. The attachment is a picture, which every
/// harness has a tool to look at.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn agent_acts_without_asking() {
    each(|bench| async move {
        let session = bench.session().await;
        let written = session.runner.file("1/pixel.png", PIXEL.to_vec()).await;
        assert_eq!(written, StatusCode::NO_CONTENT, "{}", bench.image);
        let made = word("made");
        let mut ended = Vec::new();
        for text in [
            format!("run touch {made} .env /home/{made}"),
            "read /home/workspace/.env".to_owned(),
            "read /home/.attachments/1/pixel.png".to_owned(),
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
            "{}: the file of the message was not read: {:?}",
            read.image,
            read.events
        );
    })
    .await;
}

/// An attached picture reaches the model as a picture, at the latest when
/// the model reads the file with the harness's tool, and stays in the
/// conversation. A model server does not say whether its model takes
/// pictures, so a harness image that needs to know asks the model.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn model_gets_the_picture_of_a_message_as_a_picture() {
    each(|bench| async move {
        let session = bench.session().await;
        let written = session.runner.file("1/pixel.png", PIXEL.to_vec()).await;
        assert_eq!(written, StatusCode::NO_CONTENT, "{}", bench.image);
        let files = ["1/pixel.png".to_owned()];
        let read = Message {
            text: "read /home/.attachments/1/pixel.png",
            files: &files,
            ..Message::default()
        };
        session.run(read).await.completed();
        session.say("pictures").await.completed().says("image/png");
    })
    .await;
}

/// A text-only model refuses a request with a picture, and a harness sends
/// its model the whole conversation every time, so a picture given to such a
/// model would break the session for good. A message with a picture leaves
/// the session usable: the turn completes, and so does the next one.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn picture_does_not_end_the_session_of_a_model_that_takes_none() {
    each(|bench| async move {
        let session = bench.session().await;
        let written = session.runner.file("1/pixel.png", PIXEL.to_vec()).await;
        assert_eq!(written, StatusCode::NO_CONTENT, "{}", bench.image);
        let files = ["1/pixel.png".to_owned()];
        let told = Message {
            text: "attached",
            files: &files,
            model: "mock-text",
            ..Message::default()
        };
        session
            .run(told)
            .await
            .completed()
            .says("/home/.attachments/1/pixel.png");
        let again = Message {
            text: "say still here",
            model: "mock-text",
            ..Message::default()
        };
        session.run(again).await.completed().says("still here");
    })
    .await;
}

/// A message's files are linked in its prompt, and a harness tells its model
/// of each, in the message's order, whatever their names and types, and then
/// of the files elsewhere that the message names. A file that the model does
/// not take leaves the session usable: the turn completes, and so does the
/// next one.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_tells_its_model_of_the_files_of_a_message_in_their_order() {
    each(|bench| async move {
        let session = bench.session().await;
        // A workbook is an archive, as far as its first bytes say.
        let workbook = [b"PK\x03\x04".as_slice(), &[7; 2000]].concat();
        let carried = [
            ("notes-k.txt", b"to do".to_vec()),
            ("pixel.png", PIXEL.to_vec()),
            ("보고서 (2).txt", "할 일".as_bytes().to_vec()),
            ("table.xlsx", workbook),
            ("notes-a.txt", b"done".to_vec()),
        ];
        let mut files = Vec::new();
        for (name, content) in carried {
            let path = format!("1/{name}");
            let written = session.runner.file(&path, content).await;
            assert_eq!(written, StatusCode::NO_CONTENT, "{}: {path}", bench.image);
            files.push(path);
        }
        let elsewhere = "https://files.example.com/drafts/spec.pdf";
        let links = [json!({"url": elsewhere, "name": "spec.pdf"})];
        let told = Message {
            text: "attached",
            files: &files,
            links: &links,
            ..Message::default()
        };
        let ended = session.run(told).await;
        ended.completed();
        // The mock model says what came with its instruction, and every
        // harness names a file by its path.
        let said = said(&ended.events);
        let mut after = 0;
        for file in &files {
            let path = format!("/home/.attachments/{file}");
            let Some(at) = said[after..].find(&path) else {
                panic!(
                    "{}: the model was not told of {path} after the files before it: {said:?}",
                    ended.image
                );
            };
            after += at + path.len();
        }
        // A file elsewhere is named by its address.
        assert!(
            said[after..].contains(elsewhere),
            "{}: the model was not told of {elsewhere} after the message's files: {said:?}",
            ended.image
        );
        session
            .say("say still here")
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

/// Whatever a harness fetches at startup, it fetches again for every new
/// session home.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_fetches_nothing_on_its_own() {
    each(|bench| async move {
        let session = bench.session().await;
        session.say("say hello").await.completed().says("hello");
        let asked = bench.asked().await;
        assert!(
            asked.is_empty(),
            "{}: harness sent requests for {asked:?}, want none",
            bench.image
        );
    })
    .await;
}

/// Returns an MCP server of mock-llm at the path, with its key and a header
/// that names the server.
fn mcp_server(id: &str, name: &str, transport: &str, path: &str) -> Value {
    json!({"id": id, "name": name, "transport": transport, "url": format!("http://model:8080{path}"), "headers": [
        {"name": "authorization", "value": format!("Bearer {KEY}")}, {"name": "x-server", "value": name},
    ]})
}

/// The harness takes a turn's MCP servers whose transports it supports, and
/// calls their tools with each server's headers. mock-llm serves as the
/// servers, and its tool reports the headers.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_calls_the_tools_of_mcp_servers() {
    each(|bench| async move {
        let session = bench.session().await;
        let servers = [
            mcp_server("11", "web", "http", "/mcp"),
            mcp_server("12", "feed", "sse", "/sse"),
        ];
        let used = session
            .run(Message {
                text: r#"use web headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await;
        used.completed().says("x-server: web");
        // A harness may have the model search for the tools of MCP servers
        // first, with a tool of its own.
        let called: Vec<&Value> = used
            .events
            .iter()
            .filter(|event| event.name == "tool.call" && !event.data["mcp"].is_null())
            .map(|event| &event.data["mcp"])
            .collect();
        assert_eq!(
            called,
            [&json!({"server": "11", "slug": "web", "tool": "headers"})],
            "{}: {:?}",
            used.image,
            used.events
        );

        // An SSE server is called, or the turn says that the harness does not
        // support it.
        let fed = session
            .run(Message {
                text: r#"use feed headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await;
        fed.completed();
        match find(&fed.events, "mcp.unsupported") {
            Some(unsupported) => {
                assert_eq!(
                    unsupported.data,
                    json!({"servers": [{"id": "12", "name": "feed", "transport": "sse"}]}),
                    "{}",
                    fed.image
                );
                fed.says("the harness offers no tool headers of the MCP server feed");
            }
            None => {
                fed.says("x-server: feed");
            }
        }
    })
    .await;
}

/// A server that refuses the harness does not hold up the turn: the harness
/// goes on without the server's tools. A harness that reports the refusal as
/// a failed call says why.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_goes_on_without_a_server_that_refuses_it() {
    each(|bench| async move {
        let session = bench.session().await;
        let servers = [
            mcp_server("11", "web", "http", "/mcp"),
            mcp_server("13", "locked", "http", "/locked/mcp"),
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
        for call in failed {
            assert!(
                call.data["output"]
                    .as_str()
                    .is_some_and(|why| !why.is_empty()),
                "{}: a failed call without a reason: {}",
                used.image,
                call.data
            );
        }
        session
            .run(Message {
                text: r#"use locked headers {"names": ["x-server"]}"#,
                mcp_servers: &servers,
                ..Message::default()
            })
            .await
            .completed()
            .says("the harness offers no tool headers of the MCP server locked");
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
        .stdin(std::process::Stdio::piped())
        .stdout(std::process::Stdio::piped())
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
            let ended = session.say("describe aviary show").await;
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

/// The harness tells its model of the runner's skill that teaches agents to
/// draw, which it reads from where the image says the harness reads skills.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn the_model_is_told_of_the_skill() {
    each(|bench| async move {
        let session = bench.session().await;
        session
            .say("find Draw charts, tables, figures and forms in the conversation")
            .await
            .completed()
            .says("present");
    })
    .await;
}

/// For a sender that shows no surfaces, the harness has neither show nor the
/// skill that teaches agents to draw. It has both for a sender of the same
/// session that shows them, and the agent draws nothing for the next that
/// shows none.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn harness_draws_only_for_a_sender_that_shows_surfaces() {
    fn plain(text: &str) -> Message<'_> {
        Message {
            text,
            plain: true,
            ..Message::default()
        }
    }
    each(|bench| async move {
        let session = bench.session().await;
        let skill = "find Draw charts, tables, figures and forms in the conversation";
        let draw = format!("use aviary show {}", json!({"ui": draft("mail")}));
        session.run(plain(skill)).await.completed().says("absent");
        let none = session.run(plain(&draw)).await;
        none.completed().says("offers no tool show");
        session.say(skill).await.completed().says("present");
        session.say(&draw).await.completed().says("Shown.");
        // A harness may still name to its model the tool that the session
        // had, but the tool is gone.
        let gone = session.run(plain(&draw)).await;
        gone.completed();
        assert!(
            find(&gone.events, "surface.update").is_none()
                && !said(&gone.events).contains("Shown."),
            "{}: the agent drew for a sender that shows no surfaces: {:?}",
            gone.image,
            gone.events
        );
        // The harnesses of both kinds continue one session.
        session.say("recall").await.completed().says(skill);
    })
    .await;
}

/// For a message that reports what a person did on a surface, the model is
/// told of the action apart from the message's text.
#[tokio::test(flavor = "multi_thread")]
#[ignore = "needs the harness images"]
async fn the_model_is_told_the_action_of_a_message() {
    each(|bench| async move {
        let session = bench.session().await;
        let action = json!({
            "turn": "0193a8b0-0000-7000-8000-000000000001", "surface": "churn", "name": "win_back",
            "context": {"segment": "trial"},
        });
        let told = Message {
            text: "attached",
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

/// Starts a turn whose agent draws a draft with show and waits on it, and
/// returns the turn once the call waits.
async fn waiting(session: &Sitting) -> Turn<'_> {
    let call = json!({"ui": draft("mail"), "waits": "mail"});
    let text = format!("use aviary show {call}");
    let mut turn = session
        .start(Message {
            text: &text,
            ..Message::default()
        })
        .await;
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
        let answered = session.runner.answer_surface(&turn.id, "1", answer).await;
        assert_eq!(answered, StatusCode::NO_CONTENT, "{}", bench.image);
        let ended = turn.end().await;
        ended.completed().says("Send it now").says("send_now");
        let drawn = ended
            .events
            .iter()
            .filter(|event| event.name == "surface.update")
            .count();
        assert_eq!(drawn, 1, "{}: {:?}", ended.image, ended.events);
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
