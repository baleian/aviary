//! The surfaces that the agent draws in a turn with `show`, the tool of the
//! runner's MCP server. The agent writes them in A2UI Express, which the A2UI
//! SDK turns into A2UI v1.0 messages and checks against the agents' catalog
//! before the runner reports them. The skill aviary-a2ui tells agents how.

use std::fs;
use std::io;
use std::path::Path;

use serde::Deserialize;
use serde_json::{Map, Value, json};

use crate::a2ui::{self, Rules};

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
/// surface's data, if sent, is for redrawing the surface and does not reach
/// the agent.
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
    fn surfaces_are_created_changed_and_deleted() {
        let turn = "created";
        let plan = r#"<a2ui>
surface("plan")
$/env = "staging"
root = Column([Text("Plan"), Button(Text("Go"), "primary", Event("go", {env: $/env}))])
</a2ui>"#;
        assert_eq!(drawn(turn, &show(plan)).unwrap(), ["plan"]);
        let created = take("created_again", &show(plan)).unwrap();
        let surface = &created[0].1["createSurface"];
        assert_eq!(surface["catalogId"], "urn:aviary:a2ui:v1");
        assert_eq!(surface["dataModel"], json!({"env": "staging"}));
        assert_eq!(surface["components"][0]["id"], "root");
        // The surface changes in place, its data or its components.
        let data = "<a2ui>\nsurface(\"plan\", update=true)\n$/env = \"production\"\n</a2ui>";
        assert_eq!(kinds(turn, data), ["updateDataModel"]);
        let layout = "<a2ui>\nsurface(\"plan\", update=true)\nroot = Text(\"Done\")\n</a2ui>";
        assert_eq!(kinds(turn, layout), ["updateComponents"]);
        assert_eq!(
            kinds(turn, "<a2ui>\ndeleteSurface(\"plan\")\n</a2ui>"),
            ["deleteSurface"]
        );
        // Created again after it was deleted, and without the tags of a block.
        assert_eq!(
            drawn(turn, &show("surface(\"plan\")\nroot = Text(\"Again\")")).unwrap(),
            ["plan"]
        );
        // Two surfaces in one call.
        let two = "<a2ui>\nsurface(\"a\")\nroot = Text(\"A\")\nsurface(\"b\")\nroot = Text(\"B\")\n</a2ui>";
        assert_eq!(drawn(turn, &show(two)).unwrap(), ["a", "b"]);
    }

    #[test]
    fn what_is_wrong_is_refused_with_what_is_wrong() {
        let turn = "wrong";
        drawn(
            turn,
            &show("<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"),
        )
        .unwrap();
        // What the SDK says names what is wrong.
        for (ui, says) in [
            (
                "<a2ui>\nsurface(\"c\")\nroot = Colum([Text(\"A\")])\n</a2ui>",
                "Colum",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Text(\"A\", colour=\"red\")\n</a2ui>",
                "colour",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Chart(\"pie\")\n</a2ui>",
                "pie",
            ),
            (
                "<a2ui>\nsurface(\"c\")\nroot = Reply(\"Yes\")\n</a2ui>",
                "Reply",
            ),
            (
                "<a2ui>\nsurface(\"s\")\nroot = Text(\"Again\")\n</a2ui>",
                "s",
            ),
            (
                "<a2ui>\nsurface(\"other\", update=true)\n$/x = 1\n</a2ui>",
                "other",
            ),
            (
                r#"[{"version": "1.0", "deleteSurface": {"surfaceId": "s"}}]"#,
                "not JSON",
            ),
            ("<a2ui>\n</a2ui>", "root"),
        ] {
            let error = match drawn(turn, &show(ui)) {
                Ok(_) => panic!("{ui} was taken"),
                Err(error) => error,
            };
            assert!(error.contains(says), "{ui}: {error}, want {says}");
        }
        // Nothing of a refused call is taken, not even its first surface.
        let error = drawn(
            turn,
            &show("<a2ui>\nsurface(\"c\")\nroot = Text(\"Hi\")\nsurface(\"d\")\nroot = Txt(\"Hi\")\n</a2ui>"),
        )
        .unwrap_err();
        assert!(error.contains("Txt"), "{error}");
        let error = drawn(
            turn,
            &show("<a2ui>\nsurface(\"c\", update=true)\n$/x = 1\n</a2ui>"),
        )
        .unwrap_err();
        assert!(error.contains('c'), "{error}");
    }

    #[test]
    fn a_turn_draws_only_on_its_own_surfaces() {
        drawn(
            "mine",
            &show("<a2ui>\nsurface(\"s\")\nroot = Text(\"Hi\")\n</a2ui>"),
        )
        .unwrap();
        let update = show("<a2ui>\nsurface(\"s\", update=true)\n$/x = 1\n</a2ui>");
        let delete = show("<a2ui>\ndeleteSurface(\"s\")\n</a2ui>");
        // Another turn neither changes nor deletes it, and is told what to
        // do instead.
        for call in [&update, &delete] {
            let error = drawn("theirs", call).unwrap_err();
            assert!(
                error.starts_with("this turn has no surface \"s\".")
                    && error.contains("draw a new surface"),
                "{error}"
            );
        }
        drawn("mine", &update).unwrap();
        end("mine");
        assert!(drawn("mine", &update).is_err());
        // A turn may delete what it drew, even in the same call, and then no
        // longer has it.
        let drawn_and_deleted =
            "<a2ui>\nsurface(\"t\")\nroot = Text(\"Hi\")\ndeleteSurface(\"t\")\n</a2ui>";
        assert_eq!(
            kinds("closes", drawn_and_deleted),
            ["createSurface", "deleteSurface"]
        );
        assert!(drawn("closes", &show("<a2ui>\ndeleteSurface(\"t\")\n</a2ui>")).is_err());
    }

    #[test]
    fn a_call_waits_on_a_surface_of_the_turn() {
        let mut call = show("<a2ui>\nsurface(\"form\")\nroot = Text(\"Name?\")\n</a2ui>");
        call.waits = Some("other".to_owned());
        let error = drawn("waits", &call).unwrap_err();
        assert_eq!(error, "waits: this turn has no surface \"other\"");
        call.waits = Some("form".to_owned());
        drawn("waits", &call).unwrap();
    }

    #[test]
    fn a_turn_draws_within_its_limits() {
        let big = "x".repeat(MAX_MESSAGE_BYTES);
        let error = drawn(
            "big",
            &show(&format!("surface(\"big\")\nroot = Text(\"{big}\")")),
        )
        .unwrap_err();
        assert!(error.contains("and a message may have 262144"), "{error}");

        let many: String = (0..MAX_SURFACES)
            .map(|at| format!("surface(\"s{at}\")\nroot = Text(\"Hi\")\n"))
            .collect();
        drawn("many", &show(&many)).unwrap();
        let error = drawn("many", &show("surface(\"one_more\")\nroot = Text(\"Hi\")")).unwrap_err();
        assert_eq!(error, "a turn may create 32 surfaces");

        let turn = "long";
        drawn(turn, &show("surface(\"s\")\nroot = Text(\"Hi\")")).unwrap();
        let value = "x".repeat(MAX_MESSAGE_BYTES - 100);
        let data = show(&format!("surface(\"s\", update=true)\n$/v = \"{value}\""));
        let error = loop {
            if let Err(error) = drawn(turn, &data) {
                break error;
            }
        };
        assert_eq!(
            error,
            "the messages of a turn may have 2097152 bytes in all"
        );
    }

    #[test]
    fn the_skill_has_its_files_and_the_limits() {
        let home = tempfile::tempdir().unwrap();
        // What was there before is gone.
        let stale = home.path().join(SKILL).join("old.md");
        fs::create_dir_all(stale.parent().unwrap()).unwrap();
        fs::write(&stale, "old").unwrap();
        install(home.path()).unwrap();
        assert!(!stale.exists());
        let root = home.path().join(SKILL);
        let skill = fs::read_to_string(root.join("SKILL.md")).unwrap();
        assert!(skill.starts_with("---\nname: aviary-a2ui\n"), "{skill}");
        assert!(skill.contains("at most 32 surfaces"), "{skill}");
        assert!(!skill.contains("{surfaces}"), "{skill}");
        for file in [
            "guide.md",
            "functions.md",
            "components/Chart.md",
            "components/TextField.md",
        ] {
            let text = fs::read_to_string(root.join(file)).unwrap();
            assert!(!text.trim().is_empty(), "{file}");
        }
        // SKILL.md has the signatures of the components that most surfaces
        // use, and every other component that it names has its file.
        for component in ["Column", "Row", "Card", "Text", "Button", "TextField"] {
            assert!(skill.contains(&format!("• {component}(")), "{component}");
        }
        let named = skill
            .split("Read the files of the others that you use: ")
            .nth(1)
            .unwrap();
        let named = &named[..named.find('.').unwrap()];
        for component in named.split(", ") {
            let file = root.join("components").join(format!("{component}.md"));
            let text = fs::read_to_string(&file).unwrap();
            assert!(text.contains(&format!("• {component}(")), "{text}");
        }
    }
}
