//! The surfaces that the agent draws in a turn with `show`, the tool of the
//! runner's own MCP server. The agent writes them in A2UI Express, which the
//! A2UI SDK turns into A2UI 1.0 messages and checks against the agents'
//! catalog before the runner reports them. The skill aviary-a2ui tells agents
//! how.
//!
//! The MCP server runs where the harness starts it, and passes each call of
//! show to the runner over a Unix socket in /tmp, which the harness shares
//! with the runner.

use std::env;
use std::fs;
use std::io;
use std::path::{Path, PathBuf};
use std::process;
use std::sync::Arc;
use std::time::Duration;

use serde::Deserialize;
use serde_json::{Map, Value, json};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{UnixListener, UnixStream};

use crate::a2ui::{self, Rules};
use crate::show::Reply;
use crate::turn::{Runner, Shown};

pub const MAX_MESSAGE_BYTES: usize = 256 * 1024;
/// For all of a turn's messages together.
pub const MAX_TURN_BYTES: usize = 2 * 1024 * 1024;
/// Created in one turn.
pub const MAX_SURFACES: usize = 32;

/// The skill that teaches agents to draw surfaces.
pub const SKILL: &str = "aviary-a2ui";

/// The arguments of a call of `show`.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Show {
    /// What the call draws, in A2UI Express.
    pub ui: String,
    /// The surface on which a person answers before the call returns.
    #[serde(default)]
    pub waits: Option<String>,
}

/// What a person did on a surface of an earlier turn, as the Supervisor
/// sends it with a message: a button's action, with its context. The
/// surface's data, if sent, is for drawing the surface again and does not
/// reach the agent.
#[derive(Deserialize)]
pub struct Acted {
    surface: String,
    name: String,
    #[serde(default)]
    context: Map<String, Value>,
}

impl Acted {
    /// Returns the A2UI message that tells an agent of the action.
    pub fn told(&self) -> String {
        json!({
            "version": "1.0",
            "action": {"name": self.name, "surfaceId": self.surface, "context": self.context},
        })
        .to_string()
    }
}

/// Draws what a call of show draws in the turn, and returns each message with
/// its surface. If any of it is wrong, it draws none of it, and the error says
/// what is wrong.
pub fn take(turn: &str, show: &Show) -> Result<Vec<(String, Value)>, String> {
    let rules = Rules {
        message: MAX_MESSAGE_BYTES,
        turn: MAX_TURN_BYTES,
        surfaces: MAX_SURFACES,
        waits: show.waits.as_deref(),
    };
    let messages = a2ui::draw(turn, &show.ui, &rules)?;
    Ok(messages
        .into_iter()
        .map(|message| (surface(&message), message))
        .collect())
}

/// Returns the surface of a message.
fn surface(message: &Value) -> String {
    message
        .as_object()
        .into_iter()
        .flatten()
        .find_map(|(_, operation)| operation.get("surfaceId").and_then(Value::as_str))
        .unwrap_or_default()
        .to_owned()
}

/// Forgets what the turn has drawn.
pub fn end(turn: &str) {
    a2ui::end(turn);
}

/// Writes the skill into a directory named after it in `directory`, replacing
/// what is there.
pub fn install(directory: &Path) -> io::Result<()> {
    remove(directory)?;
    let root = directory.join(SKILL);
    for (path, text) in a2ui::skill() {
        let file = root.join(path);
        if let Some(parent) = file.parent() {
            fs::create_dir_all(parent)?;
        }
        let text = text
            .replace("{surfaces}", &MAX_SURFACES.to_string())
            .replace("{turn}", &MAX_TURN_BYTES.to_string())
            .replace("{message}", &MAX_MESSAGE_BYTES.to_string());
        fs::write(file, text)?;
    }
    Ok(())
}

/// Deletes the skill from `directory`, if it is there.
pub fn remove(directory: &Path) -> io::Result<()> {
    match fs::remove_dir_all(directory.join(SKILL)) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => Err(error),
        _ => Ok(()),
    }
}

/// Returns the path of the socket over which the runner's MCP server passes
/// on the calls of show.
pub fn socket() -> PathBuf {
    env::temp_dir().join(format!("aviary-runner-{}.sock", process::id()))
}

/// Takes the calls of show that the runner's MCP server passes on, one
/// connection per call, until the process exits.
pub async fn listen(runner: Arc<Runner>) -> io::Result<()> {
    let socket = socket();
    match fs::remove_file(&socket) {
        Err(error) if error.kind() != io::ErrorKind::NotFound => return Err(error),
        _ => {}
    }
    let calls = UnixListener::bind(&socket)?;
    tokio::spawn(async move {
        loop {
            match calls.accept().await {
                Ok((call, _)) => {
                    tokio::spawn(called(runner.clone(), call));
                }
                Err(error) => {
                    eprintln!("take a call of show: {error}");
                    tokio::time::sleep(Duration::from_millis(100)).await;
                }
            }
        }
    });
    Ok(())
}

/// Takes a call of show: reads its arguments as a line of JSON and writes
/// the reply as another. The MCP server cancels a call by closing the
/// connection.
async fn called(runner: Arc<Runner>, call: UnixStream) {
    // A call's messages fit within a turn's limit, with room for the JSON
    // around them.
    let longest = MAX_TURN_BYTES as u64 + 65536;
    let (read, mut write) = call.into_split();
    let mut read = BufReader::new(read.take(longest));
    let mut line = String::new();
    if read.read_line(&mut line).await.unwrap_or(0) == 0 {
        return;
    }
    read.get_mut().set_limit(u64::MAX);
    let reply = if !line.ends_with('\n') {
        Reply::Error(format!(
            "The arguments of a call may have {MAX_TURN_BYTES} bytes."
        ))
    } else {
        // Parsed through a Value so that errors in the arguments give no
        // position: the agent did not write this line.
        match serde_json::from_str(&line)
            .and_then(serde_json::from_value)
            .map_err(|error| error.to_string())
            .and_then(|show| runner.show(show))
        {
            Ok(Shown::Now) => Reply::Text("Shown.".to_owned()),
            Ok(Shown::Waiting {
                turn,
                request,
                answered,
            }) => {
                let mut rest = Vec::new();
                tokio::select! {
                    answer = answered => answer.unwrap_or_else(|_| {
                        Reply::Error("The turn has ended.".to_owned())
                    }),
                    _ = read.read_to_end(&mut rest) => {
                        runner.unwait(&turn, request);
                        return;
                    }
                }
            }
            Err(error) => Reply::Error(error),
        }
    };
    let reply = serde_json::to_string(&reply).expect("serialize reply");
    let _ = write.write_all(format!("{reply}\n").as_bytes()).await;
}

#[cfg(test)]
mod tests {
    use super::*;

    fn show(ui: &str) -> Show {
        Show {
            ui: ui.to_owned(),
            waits: None,
        }
    }

    /// Returns the surfaces of what the call draws in the turn.
    fn drawn(turn: &str, call: &Show) -> Result<Vec<String>, String> {
        take(turn, call).map(|messages| messages.into_iter().map(|(surface, _)| surface).collect())
    }

    /// Returns the kind of each message that the call draws in the turn.
    fn kinds(turn: &str, ui: &str) -> Vec<String> {
        take(turn, &show(ui))
            .unwrap()
            .into_iter()
            .map(|(_, message)| {
                message
                    .as_object()
                    .unwrap()
                    .keys()
                    .find(|key| *key != "version")
                    .unwrap()
                    .clone()
            })
            .collect()
    }

    #[test]
    fn a_call_draws_a2ui_messages_from_express() {
        let plan = r#"<a2ui>
surface("plan")
$/env = "staging"
root = Column([Text("Deploy to"), TextField("Environment", $/env)])
</a2ui>"#;
        let messages = take("draws", &show(plan)).unwrap();
        let (surface, message) = &messages[0];
        assert_eq!(surface, "plan");
        let created = &message["createSurface"];
        assert_eq!(created["catalogId"], "urn:aviary:a2ui:v1");
        assert_eq!(created["dataModel"]["env"], "staging");
        // A turn changes the surfaces that it drew, and deletes them.
        let data = "<a2ui>\nsurface(\"plan\", update=true)\n$/env = \"production\"\n</a2ui>";
        assert_eq!(kinds("draws", data), ["updateDataModel"]);
        let layout = "<a2ui>\nsurface(\"plan\", update=true)\nroot = Text(\"Done\")\n</a2ui>";
        assert_eq!(kinds("draws", layout), ["updateComponents"]);
        assert_eq!(
            kinds("draws", "<a2ui>\ndeleteSurface(\"plan\")\n</a2ui>"),
            ["deleteSurface"]
        );
        end("draws");
    }

    #[test]
    fn a_call_may_draw_more_than_one_surface() {
        let two = "<a2ui>\nsurface(\"a\")\nroot = Text(\"A\")\nsurface(\"b\")\nroot = Text(\"B\")\n</a2ui>";
        assert_eq!(drawn("two", &show(two)).unwrap(), ["a", "b"]);
        end("two");
    }

    #[test]
    fn what_is_wrong_draws_nothing_and_says_why() {
        assert!(
            drawn(
                "first",
                &show("<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>")
            )
            .is_ok()
        );
        for (ui, why) in [
            (
                "<a2ui>\nsurface(\"c\")\nroot = Colum([Text(\"A\")])\n</a2ui>",
                "Colum",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Text(\"A\", colour=\"red\")\n</a2ui>",
                "colour",
            ),
            (
                "<a2ui>\nsurface(\"s\")\nroot = Text(\"Again\")\n</a2ui>",
                "s",
            ),
            (
                "<a2ui>\nsurface(\"other\", update=true)\n$/x = 1\n</a2ui>",
                "this turn has no surface \"other\"",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Chart(\"line\", decimals=280)\n</a2ui>",
                "decimals",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Stat(\"Cost\", 3, format=\"currency\", currency=\"dollars\")\n</a2ui>",
                "currency",
            ),
            ("{\"version\": \"1.0\"}", "not JSON"),
            ("<a2ui>\n</a2ui>", "root"),
        ] {
            let error = drawn("first", &show(ui)).unwrap_err();
            assert!(error.contains(why), "{ui}: {error}");
        }
        // A call with one wrong surface draws neither.
        let half = "<a2ui>\nsurface(\"c\")\nroot = Text(\"Hi\")\nsurface(\"d\")\nroot = Txt(\"Hi\")\n</a2ui>";
        assert!(drawn("first", &show(half)).is_err());
        assert!(
            drawn(
                "first",
                &show("<a2ui>\nsurface(\"c\")\nroot = Text(\"Hi\")\n</a2ui>")
            )
            .is_ok()
        );
        end("first");
    }

    #[test]
    fn a_turn_changes_only_the_surfaces_that_it_drew() {
        assert!(
            drawn(
                "earlier",
                &show("<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>")
            )
            .is_ok()
        );
        end("earlier");
        let update = show("<a2ui>\nsurface(\"s\", update=true)\n$/x = 1\n</a2ui>");
        let delete = show("<a2ui>\ndeleteSurface(\"s\")\n</a2ui>");
        for call in [&update, &delete] {
            let error = drawn("later", call).unwrap_err();
            assert!(error.contains("this turn has no surface \"s\""), "{error}");
        }
        end("later");
    }

    #[test]
    fn a_turn_creates_at_most_the_limit_of_surfaces() {
        for n in 0..MAX_SURFACES {
            let call = show(&format!(
                "<a2ui>\nsurface(\"s{n}\")\nroot = Text(\"Hi\")\n</a2ui>"
            ));
            assert!(drawn("many", &call).is_ok(), "{n}");
        }
        let one_more = show("<a2ui>\nsurface(\"last\")\nroot = Text(\"Hi\")\n</a2ui>");
        let error = drawn("many", &one_more).unwrap_err();
        assert!(error.contains("surfaces"), "{error}");
        end("many");
    }

    #[test]
    fn the_skill_has_the_limits_and_a_file_for_each_component() {
        let home = tempfile::tempdir().unwrap();
        install(home.path()).unwrap();
        let root = home.path().join(SKILL);
        let skill = fs::read_to_string(root.join("SKILL.md")).unwrap();
        assert!(skill.starts_with("---\nname: \"aviary-a2ui\"\n"), "{skill}");
        assert!(skill.contains(&MAX_SURFACES.to_string()), "{skill}");
        assert!(!skill.contains("{surfaces}"), "{skill}");
        for component in ["Chart", "Table", "Stat", "TextField"] {
            let file = root.join(format!("components/{component}.md"));
            assert!(file.is_file(), "{}", file.display());
        }
        remove(home.path()).unwrap();
        assert!(!root.exists());
        // Removing what is not there is not an error.
        remove(home.path()).unwrap();
    }
}
