//! The surfaces that the agent draws in a turn with `show`, the tool of the
//! runner's MCP server: A2UI v1.0 messages, which the A2UI SDK checks against
//! the catalogs that agents draw with before the runner reports them.

use serde::de::Error as _;
use serde::{Deserialize, Deserializer};
use serde_json::{Map, Value, json};

use crate::a2ui::{self, Rules};

/// The catalog of the console's own components for agents.
pub const CATALOG: &str = "urn:aviary:a2ui:v1";

pub const MAX_MESSAGE_BYTES: usize = 256 * 1024;
/// Of all the messages of a turn.
pub const MAX_TURN_BYTES: usize = 2 * 1024 * 1024;
/// That a turn creates.
pub const MAX_SURFACES: usize = 32;

/// The arguments of a call of `show`.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Show {
    #[serde(deserialize_with = "listed")]
    pub messages: Vec<Value>,
    /// The surface on which a person answers before the call returns.
    #[serde(default)]
    pub waits: Option<String>,
}

/// Takes the messages also as the text of their JSON, in which models often
/// give a list.
fn listed<'de, D: Deserializer<'de>>(deserializer: D) -> Result<Vec<Value>, D::Error> {
    match Value::deserialize(deserializer)? {
        Value::Array(messages) => Ok(messages),
        Value::String(text) => serde_json::from_str(&text)
            .map_err(|error| D::Error::custom(format!("messages is not a list: {error}"))),
        _ => Err(D::Error::custom("messages is a list of A2UI messages")),
    }
}

/// What a person did on a surface of an earlier turn, as the Supervisor
/// gives it with a message: the action of a button, with its context. The data
/// of the surface is for drawing it again, and the agent does not get it.
#[derive(Deserialize)]
pub struct Acted {
    surface: String,
    name: String,
    #[serde(default)]
    context: Map<String, Value>,
}

impl Acted {
    /// Returns the action as A2UI tells an agent of one.
    pub fn told(&self) -> String {
        json!({
            "version": "1.0",
            "action": {"name": self.name, "surfaceId": self.surface, "context": self.context},
        })
        .to_string()
    }
}

/// Returns the schemas of the components of the catalog, by name, for the
/// description of the tool: each with its properties and the required ones,
/// its own and those of the schemas that it is made of.
pub fn components(catalog: &str) -> Map<String, Value> {
    let documents: Vec<Value> =
        serde_json::from_str(a2ui::CATALOGS).expect("parse agent-catalogs.json");
    documents
        .into_iter()
        .find(|document| document["catalogId"] == catalog)
        .and_then(|mut document| match document["components"].take() {
            Value::Object(components) => Some(components),
            _ => None,
        })
        .unwrap_or_default()
        .into_iter()
        .map(|(name, schema)| {
            let mut properties = Map::new();
            let mut required = Vec::new();
            let parts = schema["allOf"].as_array().into_iter().flatten();
            for part in std::iter::once(&schema).chain(parts) {
                if let Some(own) = part["properties"].as_object() {
                    properties.extend(own.clone());
                }
                required.extend(part["required"].as_array().into_iter().flatten().cloned());
            }
            (
                name,
                json!({"properties": properties, "required": required}),
            )
        })
        .collect()
}

/// Draws in the turn what a call of show draws, if all of it is right, and
/// returns each message with its surface. Otherwise it draws none of it, and
/// the error says what is wrong.
pub fn take(turn: &str, show: &Show) -> Result<Vec<(String, Value)>, String> {
    let rules = Rules {
        message: MAX_MESSAGE_BYTES,
        turn: MAX_TURN_BYTES,
        surfaces: MAX_SURFACES,
        waits: show.waits.as_deref(),
    };
    let text = Value::Array(show.messages.clone()).to_string();
    let messages = a2ui::draw(turn, &text, &rules)?;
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

#[cfg(test)]
mod tests {
    use super::*;

    fn show(messages: Value) -> Show {
        serde_json::from_value(json!({"messages": messages})).expect("parse show")
    }

    fn create(id: &str, components: Value) -> Value {
        json!({"version": "1.0", "createSurface": {
            "surfaceId": id, "catalogId": CATALOG, "components": components,
        }})
    }

    fn text(id: &str, text: &str) -> Value {
        json!({"id": id, "component": "Text", "text": text})
    }

    /// Returns the surfaces of what the call draws in the turn.
    fn drawn(turn: &str, call: &Show) -> Result<Vec<String>, String> {
        take(turn, call).map(|messages| messages.into_iter().map(|(surface, _)| surface).collect())
    }

    #[test]
    fn every_component_is_in_the_description() {
        let components = components(CATALOG);
        assert!(components.len() > 20, "{components:?}");
        // The properties of a component come with those of its parts.
        let button = &components["Button"];
        for property in ["child", "action", "variant"] {
            assert!(button["properties"].get(property).is_some(), "{button}");
        }
        assert!(
            button["required"]
                .as_array()
                .unwrap()
                .contains(&json!("action"))
        );
    }

    #[test]
    fn surfaces_are_created_changed_and_deleted() {
        let turn = "created";
        let first = show(json!([
            create("plan", json!([text("root", "Plan")])),
            {"version": "1.0", "updateComponents": {"surfaceId": "plan", "components": [
                {"id": "root", "component": "Column", "children": ["title", "go"]},
                text("title", "Plan"),
                {"id": "go", "component": "Button", "child": "go_l", "variant": "primary",
                    "action": {"event": {"name": "go", "context": {"env": {"@path": "/env"}}}}},
                text("go_l", "Go"),
            ]}},
            {"version": "1.0", "updateDataModel": {"surfaceId": "plan", "path": "/env", "value": "staging"}},
        ]));
        assert_eq!(drawn(turn, &first).unwrap(), ["plan", "plan", "plan"]);
        let gone = show(json!([{"version": "1.0", "deleteSurface": {"surfaceId": "plan"}}]));
        assert_eq!(drawn(turn, &gone).unwrap(), ["plan"]);
        // Created again after it was deleted.
        let again = show(json!([create("plan", json!([text("root", "Again")]))]));
        assert_eq!(drawn(turn, &again).unwrap(), ["plan"]);
    }

    #[test]
    fn wrong_messages_are_refused_with_what_is_wrong() {
        let turn = "wrong";
        drawn(
            turn,
            &show(json!([create("s", json!([text("root", "Hi")]))])),
        )
        .unwrap();
        // What the SDK says names what is wrong.
        for (messages, says) in [
            (
                json!([{"version": "0.9", "deleteSurface": {"surfaceId": "s"}}]),
                "0.9",
            ),
            (json!([create("s", json!([text("root", "Again")]))]), "s"),
            (
                json!([{"version": "1.0", "updateComponents": {"surfaceId": "other", "components": [text("root", "Hi")]}}]),
                "other",
            ),
            (
                json!([{"version": "1.0", "updateDataModel": {"surfaceId": "s", "path": "form", "value": 1}}]),
                "form",
            ),
            (
                json!([{"version": "1.0", "createSurface": {"surfaceId": "c", "catalogId": "urn:aviary:a2ui:chat:v1"}}]),
                "urn:aviary:a2ui:chat:v1",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Reply", "text": "Yes"}])
                )]),
                "Reply",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Text", "text": "Hi", "colour": "red"}])
                )]),
                "colour",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Chart", "kind": "pie"}])
                )]),
                "pie",
            ),
            (
                json!([create(
                    "c",
                    json!([
                        {"id": "root", "component": "Button", "child": "l", "action": {"name": "go"}},
                        text("l", "Go"),
                    ])
                )]),
                "action",
            ),
            (
                json!([create(
                    "c",
                    json!([
                        {"id": "root", "component": "Column", "children": ["a", "b"]},
                        text("a", "A"),
                    ])
                )]),
                "'b'",
            ),
            (json!([create("c", json!([text("first", "A")]))]), "root"),
        ] {
            let error = match drawn(turn, &show(messages.clone())) {
                Ok(_) => panic!("{messages} was taken"),
                Err(error) => error,
            };
            assert!(error.contains(says), "{messages}: {error}, want {says}");
        }
        // Nothing of a refused call is taken, not even its first messages.
        let error = drawn(
            turn,
            &show(json!([
                create("c", json!([text("root", "Hi")])),
                {"version": "1.0", "updateComponents": {"surfaceId": "d", "components": [text("root", "Hi")]}},
            ])),
        )
        .unwrap_err();
        assert!(error.contains('d'), "{error}");
        let error = drawn(
            turn,
            &show(json!([{"version": "1.0", "updateComponents": {"surfaceId": "c", "components": [text("root", "Hi")]}}])),
        )
        .unwrap_err();
        assert!(error.contains('c'), "{error}");
    }

    #[test]
    fn a_turn_draws_only_on_its_own_surfaces() {
        drawn(
            "mine",
            &show(json!([create("s", json!([text("root", "Hi")]))])),
        )
        .unwrap();
        let update = show(
            json!([{"version": "1.0", "updateComponents": {"surfaceId": "s", "components": [text("root", "Bye")]}}]),
        );
        assert!(drawn("theirs", &update).is_err());
        drawn("mine", &update).unwrap();
        end("mine");
        assert!(drawn("mine", &update).is_err());
    }

    #[test]
    fn a_call_draws_only_surfaces() {
        let call = json!([{"version": "1.0", "callRendererFunction": {
            "surfaceId": "s", "catalogId": CATALOG, "functionCallId": "1",
            "callFunction": {"@call": "openUrl", "args": {"url": "https://example.com"}},
        }}]);
        assert!(drawn("calls", &show(call)).is_err());
    }

    #[test]
    fn a_component_may_name_its_own_catalog() {
        let basic = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";
        let surface =
            json!({"version": "1.0", "createSurface": {"surfaceId": "s", "catalogId": basic}});
        let stat = json!({"id": "root", "component": "Stat", "label": "Runs", "value": 3});
        let error = drawn(
            "basic",
            &show(json!([surface, {"version": "1.0", "updateComponents": {"surfaceId": "s", "components": [stat]}}])),
        )
        .unwrap_err();
        assert!(error.contains("Stat"), "{error}");
        let mut stat = stat;
        stat["@catalogId"] = json!(CATALOG);
        drawn(
            "basic",
            &show(json!([surface, {"version": "1.0", "updateComponents": {"surfaceId": "s", "components": [stat]}}])),
        )
        .unwrap();
    }

    #[test]
    fn messages_may_be_the_text_of_their_json() {
        let messages = json!([create("s", json!([text("root", "Hi")]))]);
        let call: Show = serde_json::from_value(json!({"messages": messages.to_string()})).unwrap();
        assert_eq!(Value::Array(call.messages), messages);
        for (messages, want) in [
            (
                json!("[{\"version\""),
                "messages is not a list: EOF while parsing",
            ),
            (
                json!({"version": "1.0"}),
                "messages is a list of A2UI messages",
            ),
        ] {
            let error = serde_json::from_value::<Show>(json!({"messages": messages}))
                .err()
                .unwrap()
                .to_string();
            assert!(error.starts_with(want), "{error}, want {want}");
        }
    }

    #[test]
    fn a_call_waits_on_a_surface_of_the_turn() {
        let mut call = show(json!([create("form", json!([text("root", "Name?")]))]));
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
            &show(json!([create("big", json!([text("root", &big)]))])),
        )
        .unwrap_err();
        assert!(error.contains("and a message may have 262144"), "{error}");

        let mut many: Vec<Value> = (0..MAX_SURFACES)
            .map(|surface| create(&format!("s{surface}"), json!([text("root", "Hi")])))
            .collect();
        drawn("many", &show(json!(many))).unwrap();
        many = vec![create("one_more", json!([text("root", "Hi")]))];
        let error = drawn("many", &show(json!(many))).unwrap_err();
        assert_eq!(error, "a turn may create 32 surfaces");

        let turn = "long";
        let first = create("s", json!([text("root", "Hi")]));
        drawn(turn, &show(json!([first]))).unwrap();
        let value = "x".repeat(MAX_MESSAGE_BYTES - 100);
        let data = json!({"version": "1.0", "updateDataModel": {"surfaceId": "s", "path": "/v", "value": value}});
        let fit = (MAX_TURN_BYTES - first.to_string().len()) / data.to_string().len();
        for _ in 0..fit {
            drawn(turn, &show(json!([data]))).unwrap();
        }
        let error = drawn(turn, &show(json!([data]))).unwrap_err();
        assert_eq!(
            error,
            "the messages of a turn may have 2097152 bytes in all"
        );
    }
}
