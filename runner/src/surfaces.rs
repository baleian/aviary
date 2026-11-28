//! The surfaces that the agent draws in a turn with `show`, the tool of the
//! runner's MCP server: A2UI v1.0 messages, which the runner checks against
//! the catalogs that agents draw with before it reports them.

use std::collections::HashMap;
use std::sync::LazyLock;

use jsonschema::error::ValidationErrorKind;
use jsonschema::{ValidationError, Validator};
use serde::de::Error as _;
use serde::{Deserialize, Deserializer};
use serde_json::{Map, Value, json};

/// The catalogs that agents draw with, as the JSON Schemas of their
/// components. The web UI draws the surfaces with the same catalogs and
/// writes this file from them.
const SCHEMAS: &str = include_str!("../../web/src/a2ui/agent-catalogs.json");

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

/// The catalogs that agents draw with, by ID.
static CATALOGS: LazyLock<HashMap<String, Catalog>> = LazyLock::new(|| {
    let schemas: Vec<Value> = serde_json::from_str(SCHEMAS).expect("parse agent-catalogs.json");
    schemas.iter().map(Catalog::new).collect()
});

/// The components of a catalog, each with the validator of its properties.
pub struct Catalog {
    components: HashMap<String, Validator>,
}

impl Catalog {
    fn new(schema: &Value) -> (String, Self) {
        let id = schema["catalogId"]
            .as_str()
            .expect("catalog without catalogId");
        let names = schema["components"]
            .as_object()
            .expect("catalog without components");
        let components = names
            .keys()
            .map(|name| {
                // A component has the properties of its type and those of
                // every component, and no others.
                let mut checked = schema.clone();
                checked["allOf"] = json!([
                    {"$ref": format!("#/components/{name}")},
                    {"properties": {
                        "@catalogId": {"type": "string"},
                        "@accessibility": {
                            "type": "object",
                            "properties": {
                                "label": {"$ref": "#/$defs/DynamicString"},
                                "description": {"$ref": "#/$defs/DynamicString"},
                                "live": {"enum": ["off", "polite", "assertive"]},
                                "hidden": {"$ref": "#/$defs/DynamicBoolean"},
                            },
                            "additionalProperties": false,
                        },
                        "@metadata": {"type": "object"},
                    }},
                ]);
                checked["unevaluatedProperties"] = json!(false);
                let validator = jsonschema::draft202012::new(&checked)
                    .unwrap_or_else(|error| panic!("schema of {name} in {id}: {error}"));
                (name.clone(), validator)
            })
            .collect();
        (id.to_owned(), Self { components })
    }
}

/// Returns the schemas of the components of the catalog, by name, for the
/// description of the tool.
pub fn components(catalog: &str) -> Map<String, Value> {
    let schemas: Vec<Value> = serde_json::from_str(SCHEMAS).expect("parse agent-catalogs.json");
    schemas
        .into_iter()
        .find(|schema| schema["catalogId"] == catalog)
        .and_then(|mut schema| match schema["components"].take() {
            Value::Object(components) => Some(components),
            _ => None,
        })
        .unwrap_or_default()
}

/// What the agent has drawn in a turn.
#[derive(Clone, Default)]
pub struct Drawn {
    /// The catalog of each surface that the turn has created and not
    /// deleted, by ID: `None` if the surface names none, and each of its
    /// components names its own.
    live: HashMap<String, Option<String>>,
    created: usize,
    bytes: usize,
}

impl Drawn {
    /// Takes the messages of a call of `show` and returns the surface of each,
    /// if they are all right. Otherwise it takes none of them, and the error
    /// says what is wrong.
    pub fn take(&mut self, show: &Show) -> Result<Vec<String>, String> {
        let mut drawn = self.clone();
        let surfaces = show
            .messages
            .iter()
            .enumerate()
            .map(|(at, message)| {
                drawn
                    .draw(message)
                    .map_err(|error| format!("messages[{at}]: {error}"))
            })
            .collect::<Result<_, _>>()?;
        if let Some(waits) = &show.waits
            && !drawn.live.contains_key(waits)
        {
            return Err(format!("waits: this turn has no surface {waits:?}"));
        }
        *self = drawn;
        Ok(surfaces)
    }

    fn draw(&mut self, message: &Value) -> Result<String, String> {
        let bytes = message.to_string().len();
        if bytes > MAX_MESSAGE_BYTES {
            return Err(format!(
                "the message has {bytes} bytes, and a message may have {MAX_MESSAGE_BYTES}"
            ));
        }
        if self.bytes + bytes > MAX_TURN_BYTES {
            return Err(format!(
                "the messages of a turn may have {MAX_TURN_BYTES} bytes in all"
            ));
        }
        let message = Message::deserialize(message).map_err(|error| error.to_string())?;
        if message.version != "1.0" {
            return Err(format!("version is {:?}, not \"1.0\"", message.version));
        }
        let surface = match message {
            Message {
                create: Some(create),
                update: None,
                data: None,
                delete: None,
                ..
            } => self.create(create)?,
            Message {
                create: None,
                update: Some(update),
                data: None,
                delete: None,
                ..
            } => {
                let catalog = self.catalog(&update.surface_id)?;
                check(catalog.as_deref(), &update.components)?;
                update.surface_id
            }
            Message {
                create: None,
                update: None,
                data: Some(data),
                delete: None,
                ..
            } => {
                self.catalog(&data.surface_id)?;
                if let Some(path) = &data.path
                    && !path.is_empty()
                    && !path.starts_with('/')
                {
                    return Err(format!(
                        "path {path:?} is not a JSON Pointer, such as /form/name"
                    ));
                }
                data.surface_id
            }
            Message {
                create: None,
                update: None,
                data: None,
                delete: Some(delete),
                ..
            } => {
                self.catalog(&delete.surface_id)?;
                self.live.remove(&delete.surface_id);
                delete.surface_id
            }
            _ => {
                return Err("a message has one of createSurface, updateComponents, \
                     updateDataModel and deleteSurface"
                    .to_owned());
            }
        };
        self.bytes += bytes;
        Ok(surface)
    }

    fn create(&mut self, create: Create) -> Result<String, String> {
        let id = create.surface_id;
        if id.is_empty() {
            return Err("surfaceId is empty".to_owned());
        }
        if self.live.contains_key(&id) {
            return Err(format!(
                "surface {id:?} exists: change it with updateComponents and \
                 updateDataModel, or delete it first"
            ));
        }
        if self.created == MAX_SURFACES {
            return Err(format!("a turn may create {MAX_SURFACES} surfaces"));
        }
        if let Some(catalog) = &create.catalog_id
            && !CATALOGS.contains_key(catalog)
        {
            return Err(unknown(catalog));
        }
        if let Some(components) = &create.components {
            check(create.catalog_id.as_deref(), components)?;
        }
        self.live.insert(id.clone(), create.catalog_id);
        self.created += 1;
        Ok(id)
    }

    /// Returns the catalog of a surface that the turn has drawn.
    fn catalog(&self, surface: &str) -> Result<Option<String>, String> {
        self.live.get(surface).cloned().ok_or_else(|| {
            format!(
                "this turn has no surface {surface:?}: a turn creates its surfaces \
                 with createSurface"
            )
        })
    }
}

/// An A2UI v1.0 message, which has one of its operations.
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Message {
    version: String,
    #[serde(rename = "createSurface")]
    create: Option<Create>,
    #[serde(rename = "updateComponents")]
    update: Option<Update>,
    #[serde(rename = "updateDataModel")]
    data: Option<Data>,
    #[serde(rename = "deleteSurface")]
    delete: Option<Delete>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
#[allow(dead_code)]
struct Create {
    surface_id: String,
    catalog_id: Option<String>,
    send_data_model: Option<bool>,
    components: Option<Vec<Value>>,
    data_model: Option<Map<String, Value>>,
    metadata: Option<Map<String, Value>>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Update {
    surface_id: String,
    components: Vec<Value>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
#[allow(dead_code)]
struct Data {
    surface_id: String,
    path: Option<String>,
    value: Value,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields, rename_all = "camelCase")]
struct Delete {
    surface_id: String,
}

fn unknown(catalog: &str) -> String {
    format!("{catalog} is not a catalog that agents draw with: use {CATALOG}")
}

/// Checks components of a surface whose catalog is `catalog`.
fn check(catalog: Option<&str>, components: &[Value]) -> Result<(), String> {
    if components.is_empty() {
        return Err("components is empty".to_owned());
    }
    for (at, component) in components.iter().enumerate() {
        let failed = |error: String| match component.get("id").and_then(Value::as_str) {
            Some(id) => format!("components[{at}] ({id}): {error}"),
            None => format!("components[{at}]: {error}"),
        };
        let Some(fields) = component.as_object() else {
            return Err(failed("a component is an object".to_owned()));
        };
        let Some(named) = fields.get("@catalogId").and_then(Value::as_str).or(catalog) else {
            return Err(failed(
                "the component and its surface name no catalog".to_owned(),
            ));
        };
        let Some(found) = CATALOGS.get(named) else {
            return Err(failed(unknown(named)));
        };
        let Some(kind) = fields.get("component").and_then(Value::as_str) else {
            return Err(failed(
                "the component has no \"component\", the name of its type".to_owned(),
            ));
        };
        let Some(validator) = found.components.get(kind) else {
            return Err(failed(format!("{kind} is not a component of {named}")));
        };
        // A component with a wrong property fails its schema, which then
        // has evaluated none of its properties: they are unexpected only if
        // nothing else is wrong.
        let unexpected = |error: &ValidationError| {
            matches!(
                error.kind(),
                ValidationErrorKind::UnevaluatedProperties { .. }
            )
        };
        let mut errors: Vec<_> = validator.iter_errors(component).collect();
        if errors.iter().any(|error| !unexpected(error)) {
            errors.retain(|error| !unexpected(error));
        }
        // A few are enough to go on with.
        let errors: Vec<String> = errors
            .iter()
            .take(5)
            .map(|error| match error.instance_path().to_string() {
                at if at.is_empty() => error.to_string(),
                at => format!("{at}: {error}"),
            })
            .collect();
        if !errors.is_empty() {
            return Err(failed(errors.join("; ")));
        }
    }
    Ok(())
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

    #[test]
    fn the_catalogs_compile() {
        assert!(CATALOGS.contains_key(CATALOG));
        assert!(
            CATALOGS
                .contains_key("https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json")
        );
        // Every component of the catalog, in the description too.
        assert_eq!(
            components(CATALOG).len(),
            CATALOGS[CATALOG].components.len()
        );
    }

    #[test]
    fn surfaces_are_created_changed_and_deleted() {
        let mut drawn = Drawn::default();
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
        assert_eq!(drawn.take(&first).unwrap(), ["plan", "plan", "plan"]);
        let gone = show(json!([{"version": "1.0", "deleteSurface": {"surfaceId": "plan"}}]));
        assert_eq!(drawn.take(&gone).unwrap(), ["plan"]);
        // Created again after it was deleted.
        let again = show(json!([create("plan", json!([text("root", "Again")]))]));
        assert_eq!(drawn.take(&again).unwrap(), ["plan"]);
    }

    #[test]
    fn wrong_messages_are_refused_with_what_is_wrong() {
        let mut drawn = Drawn::default();
        drawn
            .take(&show(json!([create("s", json!([text("root", "Hi")]))])))
            .unwrap();
        for (messages, want) in [
            (
                json!([{"version": "0.9", "deleteSurface": {"surfaceId": "s"}}]),
                "messages[0]: version is \"0.9\", not \"1.0\"",
            ),
            (
                json!([{"version": "1.0"}]),
                "messages[0]: a message has one of createSurface",
            ),
            (
                json!([{"version": "1.0", "deleteSurface": {"surfaceId": "s"}, "updateDataModel": {"surfaceId": "s", "value": 1}}]),
                "messages[0]: a message has one of",
            ),
            (
                json!([{"version": "1.0", "removeSurface": {"surfaceId": "s"}}]),
                "messages[0]: unknown field `removeSurface`",
            ),
            (
                json!([{"version": "1.0", "updateDataModel": {"surfaceId": "s"}}]),
                "messages[0]: missing field `value`",
            ),
            (
                json!([{"version": "1.0", "updateDataModel": {"surfaceId": "s", "path": "form", "value": 1}}]),
                "messages[0]: path \"form\" is not a JSON Pointer",
            ),
            (
                json!([create("s", json!([text("root", "Again")]))]),
                "messages[0]: surface \"s\" exists",
            ),
            (
                json!([{"version": "1.0", "updateComponents": {"surfaceId": "other", "components": [text("root", "Hi")]}}]),
                "messages[0]: this turn has no surface \"other\"",
            ),
            (
                json!([{"version": "1.0", "createSurface": {"surfaceId": "c", "catalogId": "urn:aviary:a2ui:chat:v1"}}]),
                "messages[0]: urn:aviary:a2ui:chat:v1 is not a catalog that agents draw with",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Reply", "text": "Yes"}])
                )]),
                "messages[0]: components[0] (root): Reply is not a component of urn:aviary:a2ui:v1",
            ),
            (
                json!([create("c", json!([{"id": "root", "component": "Text"}]))]),
                "messages[0]: components[0] (root): \"text\" is a required property",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Text", "text": "Hi", "colour": "red"}])
                )]),
                "messages[0]: components[0] (root): Unevaluated properties are not allowed ('colour' was unexpected)",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Chart", "kind": "pie"}])
                )]),
                "messages[0]: components[0] (root): /kind: ",
            ),
            (
                json!([create(
                    "c",
                    json!([{"id": "root", "component": "Button", "child": "l", "action": {"name": "go"}}])
                )]),
                "messages[0]: components[0] (root): /action: {\"name\":\"go\"} is not valid under any of the schemas listed in the 'oneOf' keyword",
            ),
            (
                json!([create("c", json!([text("root", "Hi")])), {"version": "1.0", "deleteSurface": {"surfaceId": "d"}}]),
                "messages[1]: this turn has no surface \"d\"",
            ),
        ] {
            let error = match drawn.take(&show(messages.clone())) {
                Ok(_) => panic!("{messages} was taken"),
                Err(error) => error,
            };
            assert!(error.starts_with(want), "{messages}: {error}, want {want}");
            // Only what is wrong.
            assert!(
                want.contains("Unevaluated") || !error.contains("Unevaluated"),
                "{messages}: {error}"
            );
        }
        // Nothing of a refused call is taken, not even its first messages.
        let error = drawn
            .take(&show(json!([{"version": "1.0", "updateComponents": {"surfaceId": "c", "components": [text("root", "Hi")]}}])))
            .unwrap_err();
        assert!(error.contains("no surface \"c\""), "{error}");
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
    fn a_component_may_name_its_own_catalog() {
        let basic = "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json";
        let mut drawn = Drawn::default();
        let surface =
            json!({"version": "1.0", "createSurface": {"surfaceId": "s", "catalogId": basic}});
        let stat = json!({"id": "n", "component": "Stat", "label": "Runs", "value": 3});
        let error = drawn
            .take(&show(json!([surface, {"version": "1.0", "updateComponents": {"surfaceId": "s", "components": [stat]}}])))
            .unwrap_err();
        assert!(
            error.contains(&format!("Stat is not a component of {basic}")),
            "{error}"
        );
        let mut stat = stat;
        stat["@catalogId"] = json!(CATALOG);
        drawn
            .take(&show(json!([surface, {"version": "1.0", "updateComponents": {"surfaceId": "s", "components": [stat]}}])))
            .unwrap();
    }

    #[test]
    fn a_call_waits_on_a_surface_of_the_turn() {
        let mut drawn = Drawn::default();
        let mut call = show(json!([create("form", json!([text("root", "Name?")]))]));
        call.waits = Some("other".to_owned());
        let error = drawn.take(&call).err().unwrap();
        assert_eq!(error, "waits: this turn has no surface \"other\"");
        call.waits = Some("form".to_owned());
        drawn.take(&call).unwrap();
    }

    #[test]
    fn a_turn_draws_within_its_limits() {
        let mut drawn = Drawn::default();
        let big = "x".repeat(MAX_MESSAGE_BYTES);
        let error = drawn
            .take(&show(json!([create("big", json!([text("root", &big)]))])))
            .unwrap_err();
        assert!(error.contains("and a message may have 262144"), "{error}");
        let mut many: Vec<Value> = (0..MAX_SURFACES)
            .map(|surface| create(&surface.to_string(), json!([text("root", "Hi")])))
            .collect();
        drawn.take(&show(json!(many))).unwrap();
        many = vec![create("one more", json!([text("root", "Hi")]))];
        let error = drawn.take(&show(json!(many))).unwrap_err();
        assert_eq!(error, "messages[0]: a turn may create 32 surfaces");

        let mut drawn = Drawn::default();
        let first = create("s", json!([text("root", "Hi")]));
        drawn.take(&show(json!([first]))).unwrap();
        let value = "x".repeat(MAX_MESSAGE_BYTES - 100);
        let data = json!({"version": "1.0", "updateDataModel": {"surfaceId": "s", "value": value}});
        let fit = (MAX_TURN_BYTES - first.to_string().len()) / data.to_string().len();
        for _ in 0..fit {
            drawn.take(&show(json!([data]))).unwrap();
        }
        let error = drawn.take(&show(json!([data]))).unwrap_err();
        assert_eq!(
            error,
            "messages[0]: the messages of a turn may have 2097152 bytes in all"
        );
    }
}
