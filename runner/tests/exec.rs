//! Tests of the commands that a person runs in the sandbox over a WebSocket.

mod support;

use std::fs;
use std::path::Path;
use std::time::Duration;

use futures::{SinkExt, StreamExt};
use serde_json::{Value, json};
use tokio::net::TcpStream;
use tokio::time;
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::{MaybeTlsStream, WebSocketStream};

use support::{Home, PATIENCE, Running, Session, on_path, runner, start};

type Socket = WebSocketStream<MaybeTlsStream<TcpStream>>;

/// Starts a runner in the home, whose commands find programs as the tests'
/// do, and run without bubblewrap, or under the one given.
async fn started_with(home: &Home, bubblewrap: &Path) -> Running {
    let mut command = runner(home);
    command
        .env("PATH", std::env::var_os("PATH").unwrap_or_default())
        .env("AVIARY_BWRAP", bubblewrap);
    start(command).await
}

/// Starts a runner in the home whose commands run without bubblewrap.
async fn started(home: &Home) -> Running {
    started_with(
        home,
        &Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/support/bwrap"),
    )
    .await
}

/// Opens a command in the runner's sandbox with the query.
async fn open(runner: &Session, query: &str) -> Socket {
    let address = format!("{}/exec?{query}", runner.url.replacen("http", "ws", 1));
    let mut request = address.into_client_request().unwrap();
    request.headers_mut().insert(
        "Sec-WebSocket-Protocol",
        "v5.channel.k8s.io".parse().unwrap(),
    );
    let (socket, answer) = tokio_tungstenite::connect_async(request).await.unwrap();
    assert_eq!(
        answer.headers()["Sec-WebSocket-Protocol"],
        "v5.channel.k8s.io"
    );
    socket
}

/// Sends data on the channel.
async fn send(socket: &mut Socket, channel: u8, data: &[u8]) {
    let mut framed = vec![channel];
    framed.extend_from_slice(data);
    socket.send(Message::Binary(framed.into())).await.unwrap();
}

/// What a command sent until it ended: its output and error output, the
/// records of its requests, and its status.
struct Ended {
    output: String,
    errors: String,
    records: Vec<Value>,
    status: Value,
}

/// Reads what the command sends until the socket closes.
async fn finished(socket: &mut Socket) -> Ended {
    let mut ended = Ended {
        output: String::new(),
        errors: String::new(),
        records: Vec::new(),
        status: Value::Null,
    };
    while let Some(message) = time::timeout(PATIENCE, socket.next())
        .await
        .expect("timed out waiting for the command")
    {
        let Message::Binary(data) = message.unwrap() else {
            continue;
        };
        let text = String::from_utf8_lossy(&data[1..]).into_owned();
        match data[0] {
            1 => ended.output += &text,
            2 => ended.errors += &text,
            3 => ended.status = serde_json::from_str(&text).unwrap(),
            5 => ended.records.push(serde_json::from_str(&text).unwrap()),
            other => panic!("the command sent on channel {other}"),
        }
    }
    ended
}

#[tokio::test(flavor = "multi_thread")]
async fn a_command_tells_its_outputs_and_how_it_ended() {
    let home = Home::new();
    let running = started(&home).await;
    let mut socket = open(
        &running,
        "command=sh&command=-c&command=pwd%3B%20echo%20oops%20%3E%262%3B%20exit%203",
    )
    .await;
    let ended = finished(&mut socket).await;
    assert_eq!(
        ended.output,
        format!("{}\n", home.path().join("workspace").display()),
        "{}",
        ended.status
    );
    assert_eq!(ended.errors, "oops\n");
    assert_eq!(ended.status["status"], "Failure");
    assert_eq!(ended.status["reason"], "NonZeroExitCode");
    assert_eq!(ended.status["details"]["causes"][0]["message"], "3");

    let mut socket = open(&running, "command=true").await;
    assert_eq!(
        finished(&mut socket).await.status,
        json!({"metadata": {}, "status": "Success"})
    );
    // A command that does not start says why.
    let mut socket = open(&running, "command=/nowhere/command").await;
    let failed = finished(&mut socket).await.status;
    assert_eq!(failed["reason"], "InternalError");
    assert!(
        failed["message"]
            .as_str()
            .unwrap()
            .contains("/nowhere/command")
    );
}

#[tokio::test(flavor = "multi_thread")]
async fn a_command_reads_utf_8_text_unless_the_image_sets_a_locale() {
    let query = "command=sh&command=-c&command=echo%20%24LANG";
    let home = Home::new();
    let running = started(&home).await;
    let mut socket = open(&running, query).await;
    assert_eq!(finished(&mut socket).await.output, "C.UTF-8\n");

    let home = Home::new();
    let mut command = runner(&home);
    command
        .env("PATH", std::env::var_os("PATH").unwrap_or_default())
        .env(
            "AVIARY_BWRAP",
            Path::new(env!("CARGO_MANIFEST_DIR")).join("tests/support/bwrap"),
        )
        .env("LANG", "ko_KR.UTF-8");
    let running = start(command).await;
    let mut socket = open(&running, query).await;
    assert_eq!(finished(&mut socket).await.output, "ko_KR.UTF-8\n");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_command_reads_its_input_until_the_client_closes_it() {
    let home = Home::new();
    let running = started(&home).await;
    let mut socket = open(&running, "command=cat&stdin=true").await;
    send(&mut socket, 0, b"to do\n").await;
    send(&mut socket, 255, &[0]).await;
    let ended = finished(&mut socket).await;
    assert_eq!(ended.output, "to do\n");
    assert_eq!(ended.status["status"], "Success");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_shell_runs_in_a_terminal_of_the_size_that_the_client_tells() {
    let home = Home::new();
    let running = started(&home).await;
    let mut socket = open(&running, "command=sh&tty=true&stdin=true").await;
    send(&mut socket, 4, br#"{"Width": 123, "Height": 45}"#).await;
    send(&mut socket, 0, b"stty size; tty; exit 7\n").await;
    let ended = finished(&mut socket).await;
    assert!(ended.output.contains("45 123"), "{}", ended.output);
    assert!(ended.output.contains("/dev/pts/"), "{}", ended.output);
    assert!(ended.errors.is_empty());
    assert_eq!(ended.status["details"]["causes"][0]["message"], "7");
}

#[tokio::test(flavor = "multi_thread")]
async fn a_command_whose_client_goes_away_is_hung_up() {
    let home = Home::new();
    let running = started(&home).await;
    let hung_up = home.path().join("workspace/hung-up");
    let mut socket = open(&running, "command=sh&tty=true&stdin=true").await;
    send(
        &mut socket,
        0,
        b"trap 'touch hung-up; exit' HUP; echo ready; while :; do sleep 1; done\n",
    )
    .await;
    while let Some(Ok(message)) = socket.next().await {
        if let Message::Binary(data) = message
            && String::from_utf8_lossy(&data).contains("ready\r\n")
        {
            break;
        }
    }
    drop(socket);
    let deadline = time::Instant::now() + PATIENCE;
    while !hung_up.exists() {
        assert!(time::Instant::now() < deadline, "the shell was not hung up");
        time::sleep(Duration::from_millis(50)).await;
    }
    assert!(fs::metadata(&hung_up).is_ok());
}

#[tokio::test(flavor = "multi_thread")]
async fn a_client_that_does_not_speak_the_protocol_is_refused() {
    let home = Home::new();
    let running = started(&home).await;
    let address = format!("{}/exec", running.url.replacen("http", "ws", 1));
    let refused = tokio_tungstenite::connect_async(address).await;
    assert!(refused.is_err());
}

/// Under bubblewrap, a command changes what the user may, such as the home,
/// but not the runner's state, the files of messages or the runner itself,
/// has a /tmp of its own, sees only its own processes, and cannot make
/// namespaces. The test needs bubblewrap on the PATH.
#[tokio::test(flavor = "multi_thread")]
async fn a_command_runs_confined() {
    let Some(bubblewrap) = on_path("bwrap") else {
        eprintln!("skipped: no bwrap on the PATH");
        return;
    };
    let home = Home::new();
    let own = Path::new(env!("CARGO_BIN_EXE_aviary-runner"))
        .parent()
        .unwrap();
    let temporary = Path::new("/tmp").join(home.path().file_name().unwrap());
    let running = started_with(&home, &bubblewrap).await;
    let script = format!(
        "echo x > probe && echo workspace; \
         mkdir -p {home}/.local/bin && echo x > {home}/.local/bin/probe && echo home; \
         echo x > {temporary} && echo tmp; \
         for kept in {home}/.aviary {home}/.attachments {own}; do \
         (echo x > $kept/probe) 2>/dev/null || echo read-only; done; \
         cat /proc/1/comm; unshare -U true 2>/dev/null || echo no namespaces",
        home = home.path().display(),
        temporary = temporary.display(),
        own = own.display(),
    );
    let query: String = form_urlencoded::Serializer::new(String::new())
        .append_pair("command", "sh")
        .append_pair("command", "-c")
        .append_pair("command", &script)
        .finish();
    let mut socket = open(&running, &query).await;
    let ended = finished(&mut socket).await;
    assert_eq!(
        ended.output,
        "workspace\nhome\ntmp\nread-only\nread-only\nread-only\nbwrap\nno namespaces\n",
        "{} {}",
        ended.errors,
        ended.status
    );
    assert!(home.path().join("workspace/probe").is_file());
    assert!(home.path().join(".local/bin/probe").is_file());
    assert!(!temporary.exists());
    assert!(!own.join("probe").exists());
}

/// A command has a network of its own, with only loopback, where the runner
/// listens as the proxy that the command's environment names, and which does
/// not connect to the sandbox itself. The runner tells the record of each
/// request. The test needs bash, for /dev/tcp.
#[tokio::test(flavor = "multi_thread")]
async fn a_command_reaches_out_only_through_the_runners_proxy() {
    let Some(bash) = on_path("bash") else {
        eprintln!("skipped: no bash on the PATH");
        return;
    };
    let home = Home::new();
    let running = started(&home).await;
    let port = running.url.rsplit(':').next().unwrap();
    let script = format!(
        "readlink /proc/self/ns/net; echo \"$HTTPS_PROXY\"; \
         (exec 4<>/dev/tcp/127.0.0.1/{port}) 2>/dev/null || echo no runner; \
         exec 3<>/dev/tcp/127.0.0.1/3128 && \
         printf 'CONNECT localhost:{port} HTTP/1.1\\r\\nHost: localhost:{port}\\r\\n\\r\\n' >&3 && \
         head -n 1 <&3"
    );
    let query: String = form_urlencoded::Serializer::new(String::new())
        .append_pair("command", bash.to_str().unwrap())
        .append_pair("command", "-c")
        .append_pair("command", &script)
        .finish();
    let mut socket = open(&running, &query).await;
    let ended = finished(&mut socket).await;
    let own = fs::read_link("/proc/self/ns/net").unwrap();
    let lines: Vec<&str> = ended.output.lines().collect();
    assert_eq!(
        lines.len(),
        4,
        "{} {} {}",
        ended.output,
        ended.errors,
        ended.status
    );
    assert_ne!(lines[0], own.to_str().unwrap());
    assert_eq!(
        &lines[1..],
        [
            "http://127.0.0.1:3128",
            "no runner",
            "HTTP/1.1 403 Forbidden"
        ]
    );
    let [record] = ended.records.as_slice() else {
        panic!("records {:?}, want one", ended.records);
    };
    assert_eq!(record["method"], "CONNECT");
    assert_eq!(record["host"], "localhost");
    assert_eq!(record["port"], port.parse::<u16>().unwrap());
    assert_eq!(record["status"], 403);
    assert!(
        record["error"].as_str().is_some_and(|why| !why.is_empty()),
        "{record}"
    );
}
