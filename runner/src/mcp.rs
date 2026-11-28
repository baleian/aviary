//! The runner's own MCP server, which every harness gets: `aviary-runner mcp
//! <socket>` serves it on its standard input and output. Its tool `show`
//! draws surfaces in the conversation. It passes each call to the runner over
//! the Unix socket and returns what the runner replies, which for a call that
//! waits on a surface comes once a person answers there.

use std::error::Error;
use std::fmt::Write as _;
use std::io;
use std::path::{Path, PathBuf};
use std::sync::Arc;

use rmcp::model::{
    CallToolRequestParams, CallToolResponse, CallToolResult, ContentBlock, Implementation,
    ListToolsResult, PaginatedRequestParams, ServerCapabilities, ServerConfig, Tool,
    ToolAnnotations,
};
use rmcp::service::{RequestContext, RoleServer};
use rmcp::{ErrorData, ServerHandler, ServiceExt};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixStream;

use crate::surfaces::{self, CATALOG, MAX_MESSAGE_BYTES, MAX_SURFACES, MAX_TURN_BYTES};

/// The name of the server, after which the harness names its tool.
pub const SERVER: &str = "aviary";
pub const SHOW: &str = "show";

/// The runner's reply to a call of `show`, as a line of JSON.
#[derive(Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Reply {
    /// The result of the call.
    Text(String),
    /// Why the call failed, for the agent.
    Error(String),
}

/// Serves the MCP server until the harness closes its standard input.
pub async fn serve(socket: PathBuf) -> Result<(), Box<dyn Error>> {
    let server = Server {
        socket,
        show: show(),
    };
    server
        .serve(rmcp::transport::stdio())
        .await?
        .waiting()
        .await?;
    Ok(())
}

struct Server {
    socket: PathBuf,
    show: Tool,
}

impl ServerHandler for Server {
    fn get_info(&self) -> ServerConfig {
        ServerConfig::new(ServerCapabilities::builder().enable_tools().build())
            .with_server_info(Implementation::new(SERVER, env!("CARGO_PKG_VERSION")))
    }

    async fn list_tools(
        &self,
        _: Option<PaginatedRequestParams>,
        _: RequestContext<RoleServer>,
    ) -> Result<ListToolsResult, ErrorData> {
        Ok(ListToolsResult::with_all_items(vec![self.show.clone()]))
    }

    async fn call_tool(
        &self,
        request: CallToolRequestParams,
        context: RequestContext<RoleServer>,
    ) -> Result<CallToolResponse, ErrorData> {
        if request.name != SHOW {
            return Err(ErrorData::invalid_params(
                format!("there is no tool {}", request.name),
                None,
            ));
        }
        let arguments = Value::Object(request.arguments.unwrap_or_default());
        // A call that the harness cancels ends its connection, and so its
        // wait.
        let reply = tokio::select! {
            reply = ask(&self.socket, &arguments) => reply,
            () = context.ct.cancelled() => Reply::Error("The call was cancelled.".to_owned()),
        };
        Ok(match reply {
            Reply::Text(text) => CallToolResult::success(vec![ContentBlock::text(text)]),
            Reply::Error(error) => CallToolResult::error(vec![ContentBlock::text(error)]),
        }
        .into())
    }
}

/// Passes a call to the runner and returns its reply. The connection stays
/// open until the reply comes: the runner takes its end for the end of the
/// call.
async fn ask(socket: &Path, arguments: &Value) -> Reply {
    let asked = async {
        let stream = UnixStream::connect(socket).await?;
        let (read, mut write) = stream.into_split();
        write.write_all(format!("{arguments}\n").as_bytes()).await?;
        let mut line = String::new();
        BufReader::new(read).read_line(&mut line).await?;
        drop(write);
        serde_json::from_str::<Reply>(&line).map_err(io::Error::other)
    };
    asked
        .await
        .unwrap_or_else(|error| Reply::Error(format!("The runner did not answer: {error}")))
}

/// Returns the tool `show`, with what the agent needs to know to draw: the
/// messages, and the components of the catalog.
fn show() -> Tool {
    let mut description = format!(
        "Shows a surface in the conversation: something that you draw for the person you work \
         with, such as a chart, a table, a few figures or a form. Draw one when it says more \
         than text would.

`messages` are A2UI v1.0 messages, applied in order. Each has \"version\": \"1.0\" and one of:
- \"createSurface\": {{\"surfaceId\", \"catalogId\": \"{CATALOG}\", \"dataModel\"?, \"components\"?}}
- \"updateComponents\": {{\"surfaceId\", \"components\"}}: adds components, or replaces those with the same IDs
- \"updateDataModel\": {{\"surfaceId\", \"path\"?, \"value\"}}: sets the value at a JSON Pointer, or the whole data model
- \"deleteSurface\": {{\"surfaceId\"}}
A surface belongs to the turn that creates it, and one of its components has the ID \"root\". \
A component is {{\"id\", \"component\": <type>, ...properties}} and names its children by their IDs. \
A property takes a value, {{\"@path\": \"/a/b\"}} for a value of the data model, or \
{{\"@call\": <function>, \"args\": {{...}}}}. An input writes its value at the path of its value. \
A List whose children are a template, {{\"componentId\", \"path\"}}, draws the component for each item \
of the list at the path, in which a path without a leading / is relative to the item.

Components:
"
    );
    for (name, schema) in surfaces::components(CATALOG) {
        description += &signature(&name, &schema);
        description.push('\n');
    }
    let _ = write!(
        description,
        "
Chart: \"series\": [{{\"name\", \"values\": [numbers]}}] along \"labels\"; a heatmap has \"rows\" of \
series instead; \"marks\": [{{\"at\": <index>, \"label\"}}]. Table: \"columns\": [{{\"key\", \
\"label\", \"kind\"?}}], \"rows\": [objects with those keys]. KeyValue \"items\": [{{\"label\", \"value\"}}]. Timeline \"items\": \
[{{\"title\", \"time\"?, \"text\"?, \"tone\"?}}]. Tones are neutral, info, good, warn and bad.
Functions: required, regex, length, numeric, email, formatString, formatNumber, formatCurrency, \
formatDate, pluralize, openUrl, and, or, not.
A Button's \"action\" is {{\"event\": {{\"name\", \"userMessage\"?, \"context\"?: {{<key>: <value>}}}}}}.

`waits` names a surface on which a person answers before you go on, such as a form to fill in, a \
choice to make or a draft to agree on. show then returns when the person answers: \
{{\"text\", \"action\": {{\"name\", \"context\"}}}} for a button that they pressed, or {{\"text\"}} for \
what they wrote. To talk a draft over, change the same surface and wait on it again. Without \
`waits`, show returns at once, and a button of the surface that a person presses after the turn \
sends the next message: its text, and after it the action as A2UI tells an agent of one, \
{{\"version\": \"1.0\", \"action\": {{\"name\", \"surfaceId\", \"context\"}}}}.

A message has at most {MAX_MESSAGE_BYTES} bytes, and a turn at most {MAX_TURN_BYTES} bytes of \
messages and {MAX_SURFACES} surfaces."
    );
    let input = json!({
        "type": "object",
        "properties": {
            "messages": {
                "type": "array",
                "items": {"type": "object"},
                "description": "A2UI v1.0 messages, applied in order.",
            },
            "waits": {
                "type": "string",
                "description": "The ID of a surface on which a person answers before show returns.",
            },
        },
        "required": ["messages"],
    });
    let Value::Object(input) = input else {
        unreachable!()
    };
    Tool::new(SHOW, description, Arc::new(input))
        .with_annotations(ToolAnnotations::new().read_only(true).open_world(false))
}

/// Returns how the description names a component and its properties: those
/// that it may leave out with a ?, and the values of those that have a few.
fn signature(name: &str, schema: &Value) -> String {
    let required: Vec<&str> = schema["required"]
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
        .collect();
    let properties = schema["properties"].as_object().into_iter().flatten();
    let named: Vec<String> = properties
        .filter(|(property, _)| !matches!(property.as_str(), "id" | "component" | "weight"))
        .map(|(property, schema)| {
            let mut named = property.clone();
            if !required.contains(&property.as_str()) {
                named.push('?');
            }
            if let Some(values) = schema["enum"].as_array() {
                let values: Vec<&str> = values.iter().filter_map(Value::as_str).collect();
                named += "=";
                named += &values.join("|");
            }
            named
        })
        .collect();
    format!("{name}({})", named.join(", "))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn components_are_named_with_their_properties() {
        let schema = json!({
            "properties": {
                "id": {}, "component": {}, "weight": {},
                "kind": {"enum": ["line", "bar"]}, "title": {}, "rows": {},
            },
            "required": ["id", "component", "kind", "rows"],
        });
        assert_eq!(
            signature("Chart", &schema),
            "Chart(kind=line|bar, title?, rows)"
        );
    }

    #[test]
    fn the_description_names_every_component() {
        let description = show().description.unwrap_or_default();
        for name in surfaces::components(CATALOG).keys() {
            assert!(
                description.contains(&format!("\n{name}(")),
                "{name} is not in the description"
            );
        }
    }
}
